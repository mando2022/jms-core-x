package deviceactions

import (
	"context"
	"database/sql"
	"errors"
	"golang.org/x/crypto/ssh"
	"io"
	"strings"
)

// Acceptance is distinct from a confirmed restart; never retry this command here.
func RunUserMaintenanceReboot(ctx context.Context, db *sql.DB, mac, ip string, method ActionMethod, cred EffectiveCredential, identity *MaintenanceSSHIdentity) (bool, error) {
	if identity == nil || strings.TrimSpace(method.Command) == "" {
		return false, errors.New("registered SSH reboot command required")
	}
	client, _, err := openSSHClientWithHostKey(ctx, db, mac, ip, method.SSHPort, cred, method.Auth, identity.callback())
	if err != nil {
		return false, maintenanceConnectionError(ctx, err)
	}
	defer client.Close()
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
		return false, errors.New("SSH reboot session unavailable")
	}
	defer session.Close()
	session.Stdout = io.Discard
	session.Stderr = io.Discard
	if err = session.Start(method.Command); err != nil {
		return false, errors.New("SSH reboot command was not accepted")
	}
	err = session.Wait()
	if err == nil {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, errors.New("reboot result unknown after SSH acceptance; do not retry automatically")
	}
	var missing *ssh.ExitMissingError
	if method.DisconnectOK && (errors.Is(err, io.EOF) || errors.As(err, &missing)) {
		return true, nil
	}
	return false, errors.New("SSH reboot command returned an error or an unconfirmed disconnect")
}
