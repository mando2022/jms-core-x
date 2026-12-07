package deviceactions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

type SSHCommandResult struct {
	Output     string `json:"output,omitempty"`
	HostKeySHA string `json:"host_key_sha256,omitempty"`
}

func sshTOFUCallback(db *sql.DB, mac string, seen *string, firstUse *bool) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		if seen != nil {
			*seen = fp
		}
		if db == nil {
			return errors.New("trusted DB not initialized")
		}
		mac = CanonicalMAC(mac)
		var stored string
		err := db.QueryRow(`SELECT host_key_sha256 FROM device_action_ssh_host_keys WHERE lower(replace(mac,'-',':'))=?`, mac).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			// First-use pin is committed only after SSH authentication succeeds.
			// This avoids poisoning the stored key with a failed login attempt.
			if firstUse != nil {
				*firstUse = true
			}
			return nil
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(stored) != fp {
			return fmt.Errorf("ssh host key changed: expected %s got %s", strings.TrimSpace(stored), fp)
		}
		_, _ = db.Exec(`UPDATE device_action_ssh_host_keys SET last_seen=? WHERE lower(replace(mac,'-',':'))=?`, time.Now().UTC().Format(time.RFC3339), mac)
		return nil
	}
}

func openSSHClient(ctx context.Context, db *sql.DB, mac, ip string, port int, cred EffectiveCredential, auth AuthMode) (*ssh.Client, string, error) {
	return openSSHClientWithHostKey(ctx, db, mac, ip, port, cred, auth, nil)
}

// An override is used only by explicit, user-directed maintenance. Ordinary
// management/reboot retains its persisted TOFU policy unchanged.
func openSSHClientWithHostKey(ctx context.Context, db *sql.DB, mac, ip string, port int, cred EffectiveCredential, auth AuthMode, override ssh.HostKeyCallback) (*ssh.Client, string, error) {
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(strings.TrimSpace(ip), strconv.Itoa(port))
	if strings.TrimSpace(ip) == "" {
		return nil, "", errors.New("missing device IP")
	}
	// SSH always carries a protocol username, even when the server permits
	// the SSH "none" authentication method. Password presence is independent.
	if !cred.UsernameAvailable || strings.TrimSpace(cred.Username) == "" {
		return nil, "", errors.New("missing effective username")
	}
	cfg := &ssh.ClientConfig{
		User:            strings.TrimSpace(cred.Username),
		HostKeyCallback: nil,
		Timeout:         8 * time.Second,
	}
	switch auth {
	case AuthRequired:
		if !cred.PasswordAvailable {
			return nil, "", errors.New("missing effective password")
		}
		cfg.Auth = []ssh.AuthMethod{ssh.Password(cred.Password)}
	case AuthOptional:
		if cred.PasswordAvailable {
			cfg.Auth = []ssh.AuthMethod{ssh.Password(cred.Password)}
		}
	case AuthNone:
		// Leave Auth empty: x/crypto/ssh still attempts the protocol's "none"
		// authentication request with the configured username.
	default:
		return nil, "", errors.New("unsupported ssh auth mode")
	}
	var hostKey string
	firstUse := false
	cfg.HostKeyCallback = sshTOFUCallback(db, mac, &hostKey, &firstUse)
	if override != nil {
		cfg.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			hostKey = ssh.FingerprintSHA256(key)
			return override(hostname, remote, key)
		}
	}

	d := net.Dialer{Timeout: 8 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, hostKey, transportError(err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		if override != nil && time.Now().Add(8*time.Second).Before(deadline) {
			deadline = time.Now().Add(8 * time.Second)
		}
		_ = raw.SetDeadline(deadline)
	}
	// Manual maintenance must also stop promptly on cancellation during negotiation.
	handshakeDone := make(chan struct{})
	if override != nil {
		go func() {
			select {
			case <-ctx.Done():
				_ = raw.Close()
			case <-handshakeDone:
			}
		}()
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, addr, cfg)
	close(handshakeDone)
	if err != nil {
		_ = raw.Close()
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unable to authenticate") || strings.Contains(lower, "permission denied") || strings.Contains(lower, "no supported methods remain") {
			return nil, hostKey, authError("SSH authentication denied")
		}
		if strings.Contains(lower, "ssh host key changed") {
			return nil, hostKey, securityError(err.Error())
		}
		return nil, hostKey, transportError(err)
	}
	if override != nil {
		if deadline, ok := ctx.Deadline(); ok {
			_ = raw.SetDeadline(deadline)
		}
	}
	if firstUse && hostKey != "" {
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := db.Exec(`INSERT OR IGNORE INTO device_action_ssh_host_keys(mac,host_key_sha256,first_seen,last_seen) VALUES(?,?,?,?)`, CanonicalMAC(mac), hostKey, now, now); err != nil {
			_ = conn.Close()
			return nil, hostKey, err
		}
		// Close the small TOFU race: another authenticated connection may have
		// pinned the same device between callback and INSERT OR IGNORE. Re-read the
		// authoritative pin before allowing any command to execute.
		var pinned string
		if err := db.QueryRow(`SELECT host_key_sha256 FROM device_action_ssh_host_keys WHERE lower(replace(mac,'-',':'))=?`, CanonicalMAC(mac)).Scan(&pinned); err != nil {
			_ = conn.Close()
			return nil, hostKey, err
		}
		if strings.TrimSpace(pinned) != hostKey {
			_ = conn.Close()
			return nil, hostKey, securityError("ssh host key changed during first-use pin")
		}
	}
	return ssh.NewClient(conn, chans, reqs), hostKey, nil
}

func RunSSHCommand(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential) (SSHCommandResult, error) {
	if method.Type != MethodSSH {
		return SSHCommandResult{}, errors.New("method is not ssh")
	}
	if strings.TrimSpace(method.Command) == "" {
		return SSHCommandResult{}, errors.New("ssh command not configured")
	}
	client, hostKey, err := openSSHClient(ctx, db, mac, ip, method.SSHPort, cred, method.Auth)
	if err != nil {
		return SSHCommandResult{}, err
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return SSHCommandResult{}, transportError(err)
	}
	defer session.Close()

	var b strings.Builder
	session.Stdout = &b
	session.Stderr = &b
	if err := session.Start(method.Command); err != nil {
		return SSHCommandResult{}, OutcomeUnknown(errors.New("SSH execution acknowledgement unavailable; verify without resending"))
	}
	waitErr := session.Wait()
	out := strings.TrimSpace(b.String())
	if waitErr == nil {
		return SSHCommandResult{Output: out, HostKeySHA: hostKey}, nil
	}
	var ee *ssh.ExitError
	if errors.As(waitErr, &ee) {
		return SSHCommandResult{Output: out, HostKeySHA: hostKey}, authError(fmt.Sprintf("SSH command rejected (exit %d)", ee.ExitStatus()))
	}
	if method.DisconnectOK && (strings.Contains(strings.ToLower(waitErr.Error()), "eof") || strings.Contains(strings.ToLower(waitErr.Error()), "connection reset") || strings.Contains(strings.ToLower(waitErr.Error()), "closed network connection")) {
		return SSHCommandResult{Output: out, HostKeySHA: hostKey}, nil
	}
	return SSHCommandResult{Output: out, HostKeySHA: hostKey}, OutcomeUnknown(errors.New("SSH command reply lost; verify without resending"))
}

func SSHUptime(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential) (int64, bool, error) {
	cmd := strings.TrimSpace(method.UptimeCommand)
	if cmd == "" {
		return 0, false, nil
	}
	copyMethod := method
	copyMethod.Command = cmd
	copyMethod.DisconnectOK = false
	res, err := RunSSHCommand(ctx, db, mac, ip, copyMethod, cred)
	if err != nil {
		return 0, false, err
	}
	return parseSSHUptime(res.Output)
}

func parseSSHUptime(raw string) (int64, bool, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return 0, false, nil
	}
	// OpenWrt: ubus call system info -> JSON with numeric uptime.
	var anyv any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if dec.Decode(&anyv) == nil {
		if sec, ok := findUptime(anyv); ok {
			return sec, true, nil
		}
	}
	// Linux /proc/uptime: first token is seconds, possibly fractional.
	fields := strings.Fields(text)
	if len(fields) > 0 {
		if f, err := strconv.ParseFloat(strings.TrimSpace(fields[0]), 64); err == nil && f >= 0 {
			return int64(f), true, nil
		}
	}
	// RouterOS duration, e.g. 2d20h12m20s.
	if sec, ok := parseRouterOSDuration(strings.TrimSpace(text)); ok {
		return sec, true, nil
	}
	return 0, false, nil
}

func SSHHostKeyInfo(db *sql.DB, mac string) (map[string]string, error) {
	if db == nil {
		return nil, errors.New("trusted DB not initialized")
	}
	var fp, first, last string
	err := db.QueryRow(`SELECT host_key_sha256,first_seen,last_seen FROM device_action_ssh_host_keys WHERE lower(replace(mac,'-',':'))=?`, CanonicalMAC(mac)).Scan(&fp, &first, &last)
	if err != nil {
		return nil, err
	}
	return map[string]string{"mac": CanonicalMAC(mac), "host_key_sha256": fp, "first_seen": first, "last_seen": last}, nil
}

func ResetSSHHostKey(db *sql.DB, mac string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	_, err := db.Exec(`DELETE FROM device_action_ssh_host_keys WHERE lower(replace(mac,'-',':'))=?`, CanonicalMAC(mac))
	return err
}
