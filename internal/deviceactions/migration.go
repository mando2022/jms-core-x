package deviceactions

import (
	"database/sql"
	"errors"
	"strings"
)

// MigrateLegacyActionData upgrades the V1.8 SmartManagedReboot storage into the
// group-capability + inherited-credential model. It is idempotent. Legacy
// credential rows are copied and the obsolete secret table is removed afterward.
func MigrateLegacyActionData(db *sql.DB) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}

	// Clean V1.8 databases do not get a reboot_profile column. If an earlier
	// SmartManagedReboot intermediate release added that column, import it once
	// into the generic group_action_capabilities table for upgrade compatibility.
	hasLegacyProfile := false
	if cols, e := db.Query(`PRAGMA table_info(groups)`); e == nil {
		for cols.Next() {
			var cid int
			var name, typ string
			var notnull, pk int
			var def any
			if cols.Scan(&cid, &name, &typ, &notnull, &def, &pk) == nil && strings.EqualFold(name, "reboot_profile") {
				hasLegacyProfile = true
			}
		}
		cols.Close()
	}
	if hasLegacyProfile {
		rows, err := db.Query(`SELECT id,name,COALESCE(reboot_profile,'') FROM groups WHERE lower(group_type)='firmware'`)
		if err != nil {
			return err
		}
		type fw struct{ id, name, profile string }
		var groups []fw
		for rows.Next() {
			var g fw
			if err := rows.Scan(&g.id, &g.name, &g.profile); err != nil {
				rows.Close()
				return err
			}
			groups = append(groups, g)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, g := range groups {
			if strings.TrimSpace(g.profile) == "" {
				continue
			}
			if _, err := GetGroupCapability(db, g.id, ActionReboot); err == nil {
				continue
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			c, err := LegacyCapabilityFromProfile(g.id, g.name, g.profile)
			if err != nil {
				continue
			}
			if err := SaveGroupCapability(db, c); err != nil {
				return err
			}
		}
	}

	// Preserve any credentials saved by the previous redesign. Old passwords
	// used V1 key/AAD material, so decrypt once and re-encrypt with the V2 store.
	crows, err := db.Query(`SELECT mac,username,password_enc,transport FROM device_action_credentials`)
	if err != nil {
		// A pre-reboot V1.8 database legitimately has no legacy table.
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil
		}
		return err
	}
	type old struct{ mac, user, enc, transport string }
	var olds []old
	for crows.Next() {
		var o old
		if err := crows.Scan(&o.mac, &o.user, &o.enc, &o.transport); err != nil {
			crows.Close()
			return err
		}
		olds = append(olds, o)
	}
	if err := crows.Err(); err != nil {
		crows.Close()
		return err
	}
	crows.Close()
	for _, o := range olds {
		if _, err := GetDeviceCredentialOverride(db, o.mac, ActionReboot); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		pass, err := decryptLegacyPassword(o.enc)
		if err != nil {
			return err
		}
		if err := SaveDeviceCredentialOverride(db, DeviceCredentialOverride{
			MAC: o.mac, Action: ActionReboot,
			UsernameMode: CredentialCustom, Username: o.user,
			PasswordMode: CredentialCustom, Password: pass,
			TransportMode: CredentialCustom, Transport: o.transport,
		}); err != nil {
			return err
		}
	}
	// Once every row has been copied (or was already present), remove the old
	// secret table so V3 has one authoritative credential model. History is kept.
	if _, err := db.Exec(`DROP TABLE IF EXISTS device_action_credentials`); err != nil {
		return err
	}
	return nil
}
