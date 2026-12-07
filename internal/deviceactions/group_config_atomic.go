package deviceactions

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// SaveGroupActionConfigAtomic persists a Firmware Group action capability and
// its default credentials in one SQLite transaction. The password is encrypted
// before the transaction starts; no plaintext secret is written to SQLite.
func SaveGroupActionConfigAtomic(db *sql.DB, c GroupActionCapability, d GroupCredentialDefaults) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	var err error
	c, err = NormalizeCapability(c)
	if err != nil {
		return err
	}
	d.GroupID = strings.TrimSpace(d.GroupID)
	d.Action = normalizeAction(d.Action)
	if d.GroupID == "" {
		d.GroupID = c.GroupID
	}
	if d.Action == "" {
		d.Action = c.Action
	}
	if d.GroupID != c.GroupID || d.Action != c.Action {
		return errors.New("capability/credential scope mismatch")
	}

	var typ string
	if err := db.QueryRow(`SELECT lower(group_type) FROM groups WHERE id=?`, c.GroupID).Scan(&typ); err != nil {
		return err
	}
	if typ != "firmware" {
		return errors.New("action configuration can only be attached to firmware groups")
	}

	d.UsernameMode = normalizeGroupMode(d.UsernameMode)
	d.PasswordMode = normalizeGroupMode(d.PasswordMode)
	if d.UsernameMode == CredentialCustom && strings.TrimSpace(d.Username) == "" {
		return errors.New("custom group username cannot be empty; choose none if no username should be configured")
	}
	username := strings.TrimSpace(d.Username)
	if d.UsernameMode != CredentialCustom {
		username = ""
	}
	passwordEnc := ""
	if d.PasswordMode == CredentialCustom {
		passwordEnc, err = encryptPassword(d.Password)
		if err != nil {
			return err
		}
	}

	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var previousRaw, previousRevision string
	if e := tx.QueryRow(`SELECT capability_json,updated_at FROM group_action_capabilities WHERE group_id=? AND action=?`, c.GroupID, c.Action).Scan(&previousRaw, &previousRevision); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	var previous GroupActionCapability
	capabilityRevision := now
	if json.Unmarshal([]byte(previousRaw), &previous) == nil {
		previous.UpdatedAt = ""
		previous.GroupName = ""
		compare := c
		compare.UpdatedAt = ""
		compare.GroupName = ""
		a, _ := json.Marshal(previous)
		b, _ := json.Marshal(compare)
		if string(a) == string(b) {
			capabilityRevision = previousRevision
		}
	}
	if _, err = tx.Exec(`INSERT INTO group_action_capabilities(group_id,action,enabled,capability_json,updated_at)
		VALUES(?,?,?,?,?) ON CONFLICT(group_id,action) DO UPDATE SET enabled=excluded.enabled,capability_json=excluded.capability_json,updated_at=excluded.updated_at`,
		c.GroupID, c.Action, boolInt(c.Enabled), string(raw), capabilityRevision); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO group_action_credentials(group_id,action,username_mode,username_value,password_mode,password_enc,transport,updated_at)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(group_id,action) DO UPDATE SET username_mode=excluded.username_mode,username_value=excluded.username_value,password_mode=excluded.password_mode,password_enc=excluded.password_enc,transport=excluded.transport,updated_at=excluded.updated_at`,
		d.GroupID, d.Action, string(d.UsernameMode), username, string(d.PasswordMode), passwordEnc, normalizeTransport(d.Transport), now); err != nil {
		return err
	}
	return tx.Commit()
}
