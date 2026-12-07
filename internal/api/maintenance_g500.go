package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"

	"discoverypro/internal/deviceactions"
	"discoverypro/internal/maintenance"
	"discoverypro/internal/trusted"
)

// Config replacement is never selected by changing-MAC repair or by model text.
func (s *Server) runG500Replacement(ctx context.Context, j maintenance.Job, method deviceactions.ActionMethod, cred deviceactions.EffectiveCredential, approved supportVerification, identity *deviceactions.MaintenanceSSHIdentity, probe *maintenance.Probe, value string, state, detail *string, backupAvailable *bool, backupSHA *string, flashVerified, resetRequested *bool) {
	progress := func(message string) {
		s.controlPlane.withRead(func() { _ = maintenance.SetProgress(trusted.DB(), j.ID, message) })
	}
	if approved.Operation != "connect" || probe.Board != "mercury,mc-g500" {
		*detail = "G500 manual replacement requires a fresh selected-endpoint SSH connection and matching board"
		return
	}
	progress("Checking the live G500 Config partition layout; duplicate-address replacement only")
	output, err := deviceactions.RunUserMaintenanceSSH(ctx, trusted.DB(), j.MAC, j.IP, method, cred, maintenance.G500LayoutCommand, identity)
	if err != nil {
		*detail = "G500 Config layout check failed; no flash write sent"
		return
	}
	probe.G500, err = maintenance.ParseG500Layout(*probe, output)
	if err != nil {
		*detail = err.Error()
		return
	}
	original, err := deviceactions.RunUserMaintenanceConfigTransfer(ctx, trusted.DB(), j.MAC, j.IP, method, cred, "cat /dev/mtd1ro", identity, nil)
	if err != nil || len(original) != maintenance.G500ConfigSize {
		*detail = "Complete G500 Config backup could not be read; no write sent"
		return
	}
	probe.G500.BeforeHash = maintenance.ImageHash(original)
	probe.G500.BaseMAC = net.HardwareAddr(original[maintenance.G500BaseOffset : maintenance.G500BaseOffset+6]).String()
	probe.G500.Addresses, err = maintenance.ReplacementAddresses(j.Operation, value)
	if err != nil {
		*detail = err.Error()
		return
	}
	patched, err := maintenance.PatchG500Config(*probe, original, value)
	if err != nil {
		*detail = err.Error()
		return
	}
	if bytes.Equal(original, patched) {
		*state = "succeeded"
		*detail = "G500 Base MAC already matches; no flash write, factory reset or reboot sent"
		return
	}
	if err = saveSupportBackup(j.ID, original); err != nil {
		*detail = "G500 server backup could not be persisted; no flash write sent"
		return
	}
	*backupAvailable = true
	*backupSHA = probe.G500.BeforeHash
	probe.G500.AfterHash = maintenance.ImageHash(patched)
	command, err := maintenance.G500WriteCommand(*probe, *backupSHA, probe.G500.AfterHash, maintenance.Hash(j.ID))
	if err != nil {
		*detail = err.Error()
		return
	}
	ready := false
	s.controlPlane.withRead(func() {
		t, _, _, e := supportContext(j.MAC)
		if e != nil || t.Hash != j.SnapshotHash || t.IP != j.IP {
			return
		}
		if _, e = loadSupportVerification(approved.ID, t, j.Actor); e != nil {
			return
		}
		if e = maintenance.CheckReplacementConflicts(trusted.DB(), j.Operation, value, j.MAC, j.IP, j.ID); e != nil {
			*detail = e.Error()
			return
		}
		ready = maintenance.SetState(trusted.DB(), j.ID, "writing") == nil
	})
	if !ready {
		*detail = "Device settings, session or replacement address availability changed; no write sent"
		return
	}
	progress("Writing G500 Config; only six Base-MAC bytes differ; no reset has been sent")
	outputBytes, err := deviceactions.RunUserMaintenanceConfigTransfer(ctx, trusted.DB(), j.MAC, j.IP, method, cred, command, identity, patched)
	if err != nil || strings.TrimSpace(string(outputBytes)) != "COREX_G500_CONFIG_SAVED_OK" {
		*state = "unknown_result"
		*detail = "G500 flash result is unconfirmed; server backup retained. No reset/reboot or automatic retry sent."
		return
	}
	after, err := deviceactions.RunUserMaintenanceConfigTransfer(ctx, trusted.DB(), j.MAC, j.IP, method, cred, "cat /dev/mtd1ro", identity, nil)
	if err != nil || !bytes.Equal(after, patched) {
		*state = "unknown_result"
		*detail = "Independent full G500 Config read-back did not match; backup retained. No reset/reboot sent."
		return
	}
	*flashVerified = true
	*state = "permanent_saved_pending_reset"
	*detail = "G500 Config full read-back passed; factory reset and reboot have not yet been requested"
	// Persist the verified flash checkpoint before the disruptive reset. A crash
	// remains unknown_result on recovery and is never replayed.
	checkpoint, _ := json.Marshal(map[string]any{"requested_mac": value, "request_payload_hash": j.RequestHash, "managed_mac": j.MAC, "probe": probe, "backup_available": true, "backup_sha256": *backupSHA, "flash_readback_verified": true, "factory_reset_requested": false, "ssh_host_key_sha256": identity.Fingerprint})
	ready = false
	s.controlPlane.withRead(func() {
		t, _, _, e := supportContext(j.MAC)
		if e != nil || t.Hash != j.SnapshotHash || t.IP != j.IP {
			return
		}
		if _, e = loadSupportVerification(approved.ID, t, j.Actor); e != nil {
			return
		}
		result, e := trusted.DB().Exec(`UPDATE maintenance_jobs SET evidence=?,detail=? WHERE id=? AND state='writing'`, string(checkpoint), *detail, j.ID)
		if e == nil {
			n, e := result.RowsAffected()
			ready = e == nil && n == 1
		}
	})
	if !ready {
		*detail = "G500 Config is verified and saved, but reset was not sent because the checkpoint/session check failed"
		return
	}
	progress("G500 Config read-back passed; sending the explicitly confirmed factory reset and reboot schedule")
	output, err = deviceactions.RunUserMaintenanceSSH(ctx, trusted.DB(), j.MAC, j.IP, method, cred, maintenance.G500ResetCommand, identity)
	if err != nil || strings.Count(output, "COREX_G500_RESET_REBOOT_REQUESTED") != 1 {
		*state = "unknown_result"
		*detail = "G500 Config is verified. Reset/reboot result is unconfirmed; inspect the device before any retry. Settings or SSH keys may already have changed."
		return
	}
	*resetRequested = true
	*state = "reset_reboot_requested"
	*detail = "G500 Base MAC saved and full Config read-back passed. Factory reset command succeeded and reboot was scheduled. Physical restart, new IP and derived runtime MACs remain unverified. Reconnect using the device's reset settings; verify any new SSH key explicitly. Managed identity and topology were not automatically moved."
}
