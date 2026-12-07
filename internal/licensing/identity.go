package licensing

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type deviceIdentityFile struct {
	InstallID           string `json:"install_id"`
	DevicePublicKey     string `json:"device_public_key"`
	ProtectedPrivateKey string `json:"protected_private_key"`
}

type deviceIdentity struct {
	InstallID  string
	PublicKey  ed25519.PublicKey
	PrivateKey ed25519.PrivateKey
}

func loadOrCreateIdentity(dir string) (deviceIdentity, error) {
	var out deviceIdentity
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return out, err
	}
	path := filepath.Join(dir, "device_identity.json")
	if b, err := os.ReadFile(path); err == nil {
		var f deviceIdentityFile
		if err := json.Unmarshal(b, &f); err != nil {
			return out, fmt.Errorf("parse device identity: %w", err)
		}
		pub, err := rawB64.DecodeString(strings.TrimSpace(f.DevicePublicKey))
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return out, errors.New("invalid stored device public key")
		}
		enc, err := base64.StdEncoding.DecodeString(strings.TrimSpace(f.ProtectedPrivateKey))
		if err != nil {
			return out, errors.New("invalid stored protected device key")
		}
		priv, err := unprotectMachine(enc)
		if err != nil || len(priv) != ed25519.PrivateKeySize {
			return out, errors.New("stored device key cannot be opened on this machine")
		}
		if !equalBytes(priv[32:], pub) {
			return out, errors.New("stored device key pair mismatch")
		}
		if !validInstallID(f.InstallID) {
			return out, errors.New("invalid stored install id")
		}
		return deviceIdentity{InstallID: f.InstallID, PublicKey: ed25519.PublicKey(pub), PrivateKey: ed25519.PrivateKey(priv)}, nil
	} else if !os.IsNotExist(err) {
		return out, err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return out, err
	}
	protected, err := protectMachine(priv)
	if err != nil {
		return out, err
	}
	installID, err := newInstallID()
	if err != nil {
		return out, err
	}
	f := deviceIdentityFile{
		InstallID:           installID,
		DevicePublicKey:     rawB64.EncodeToString(pub),
		ProtectedPrivateKey: base64.StdEncoding.EncodeToString(protected),
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return out, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return out, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return out, err
	}
	return deviceIdentity{InstallID: f.InstallID, PublicKey: pub, PrivateKey: priv}, nil
}

func newInstallID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

func validInstallID(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	if len(v) != 36 || v[8] != '-' || v[13] != '-' || v[18] != '-' || v[23] != '-' {
		return false
	}
	_, err := hex.DecodeString(strings.ReplaceAll(v, "-", ""))
	return err == nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var x byte
	for i := range a {
		x |= a[i] ^ b[i]
	}
	return x == 0
}
