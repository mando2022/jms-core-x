package deviceactions

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"sync"

	"golang.org/x/crypto/ssh"
)

// The administrator selects the endpoint for each manual job. Its first SSH
// key is recorded as an observation, not proof of the previous device's identity.
// All later connections in that job must match; persisted management pins are
// neither erased nor replaced. This policy is never used by scheduled actions.
type MaintenanceSSHIdentity struct {
	Fingerprint string
	Progress    func(string)
}

type maintenanceProgressKey struct{}

func (identity *MaintenanceSSHIdentity) check(_ string, _ net.Addr, key ssh.PublicKey) error {
	fingerprint := ssh.FingerprintSHA256(key)
	if identity.Fingerprint == "" {
		identity.Fingerprint = fingerprint
	}
	if identity.Fingerprint != fingerprint {
		return errors.New("ssh host key changed during maintenance")
	}
	return nil
}

type supportOutput struct {
	mu       sync.Mutex
	data     []byte
	overflow bool
	limit    int
}

func (b *supportOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	limit := b.limit
	if limit == 0 {
		limit = 128 * 1024
	}
	remain := limit - len(b.data)
	if len(p) > remain {
		b.overflow = true
		p = p[:remain]
	}
	b.data = append(b.data, p...)
	return n, nil
}

// RunMaintenanceSSH shares credentials and the existing host-key transport,
// but requires a pre-existing pin and has bounded, cancellation-aware output.
// Commands are supplied by registered server operations, never HTTP clients.
func RunMaintenanceSSH(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential, command string) (string, error) {
	var pin string
	if err := db.QueryRow(`SELECT host_key_sha256 FROM device_action_ssh_host_keys WHERE lower(replace(mac,'-',':'))=?`, CanonicalMAC(mac)).Scan(&pin); err != nil || pin == "" {
		return "", errors.New("existing SSH identity pin required; establish Management Access first")
	}
	return runMaintenanceSSH(ctx, db, mac, ip, method, cred, command, nil)
}

func RunUserMaintenanceSSH(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential, command string, identity *MaintenanceSSHIdentity) (string, error) {
	if identity == nil {
		return "", errors.New("manual maintenance identity required")
	}
	identity.progress("Connecting to SSH and authenticating (connection and handshake limits: 8 seconds each)")
	ctx = context.WithValue(ctx, maintenanceProgressKey{}, identity.Progress)
	return runMaintenanceSSH(ctx, db, mac, ip, method, cred, command, identity.callback())
}

func (identity *MaintenanceSSHIdentity) progress(detail string) {
	if identity.Progress != nil {
		identity.Progress(detail)
	}
}

func (identity *MaintenanceSSHIdentity) callback() ssh.HostKeyCallback {
	return func(host string, addr net.Addr, key ssh.PublicKey) error {
		if err := identity.check(host, addr, key); err != nil {
			return err
		}
		return nil
	}
}

func runMaintenanceSSH(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential, command string, callback ssh.HostKeyCallback) (string, error) {
	output, err := runMaintenanceTransfer(ctx, db, mac, ip, method, cred, command, callback, nil, 128*1024)
	return string(output), err
}

// Binary factory transfers have a fixed bound and share the approved job/session key.
func RunUserMaintenanceTransfer(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential, command string, identity *MaintenanceSSHIdentity, input []byte) ([]byte, error) {
	if identity == nil || len(input) > 262144 {
		return nil, errors.New("invalid maintenance transfer")
	}
	return runMaintenanceTransfer(ctx, db, mac, ip, method, cred, command, identity.callback(), input, 512*1024)
}

// G500 Config transfers are separately bounded; existing factory transfer limits
// remain unchanged. No caller can choose an arbitrary limit through HTTP.
func RunUserMaintenanceConfigTransfer(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential, command string, identity *MaintenanceSSHIdentity, input []byte) ([]byte, error) {
	if identity == nil || (len(input) != 0 && len(input) != 524288) {
		return nil, errors.New("complete 512 KiB Config image required")
	}
	return runMaintenanceTransfer(ctx, db, mac, ip, method, cred, command, identity.callback(), input, 512*1024)
}

func runMaintenanceTransfer(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential, command string, callback ssh.HostKeyCallback, input []byte, outputLimit int) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("maintenance deadline required")
	}
	client, _, err := openSSHClientWithHostKey(ctx, db, mac, ip, method.SSHPort, cred, method.Auth, callback)
	if err != nil {
		return nil, maintenanceConnectionError(ctx, err)
	}
	defer client.Close()
	if progress, ok := ctx.Value(maintenanceProgressKey{}).(func(string)); ok && progress != nil {
		progress("SSH login accepted; reading device IP, interface MACs and OpenWrt profile")
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = client.Close()
		case <-done:
		}
	}()
	session, err := client.NewSession()
	if err != nil {
		return nil, errors.New("SSH session unavailable")
	}
	defer session.Close()
	stdout := supportOutput{limit: outputLimit}
	var stderr supportOutput
	if input != nil {
		session.Stdin = bytes.NewReader(input)
	}
	session.Stdout = &stdout
	session.Stderr = &stderr
	if err = session.Run(command); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("registered maintenance command failed or disconnected")
	}
	stdout.mu.Lock()
	defer stdout.mu.Unlock()
	stderr.mu.Lock()
	defer stderr.mu.Unlock()
	if stdout.overflow || stderr.overflow {
		return nil, errors.New("maintenance output limit exceeded")
	}
	if len(stderr.data) > 0 {
		return nil, errors.New("maintenance command reported an error")
	}
	if len(stdout.data) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	return stdout.data, nil
}

// Report categories only: remote errors can contain sensitive endpoint data.
func maintenanceConnectionError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errors.New("SSH verification deadline reached or request cancelled")
	}
	var action *actionError
	if errors.As(err, &action) {
		if action.Kind == "auth" {
			return errors.New("SSH login rejected; check username and password in Management Access")
		}
		if action.Kind == "security" {
			return errors.New("SSH identity changed during maintenance; verify the device again")
		}
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return errors.New("SSH connection or handshake timed out; check device reachability and SSH service")
	}
	return errors.New("SSH connection could not be established; check IP, port and SSH service")
}
