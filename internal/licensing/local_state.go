package licensing

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type localState struct {
	LastTrustedServerUTC string `json:"last_trusted_server_utc,omitempty"`
	MaxObservedUTC       string `json:"max_observed_utc,omitempty"`
	LastError            string `json:"last_error,omitempty"`
	IssuerDenial         string `json:"issuer_denial,omitempty"`
	RegistryBound        bool   `json:"registry_bound,omitempty"`
}

type signedLocalState struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

func loadLocalState(path string, publicKey ed25519.PublicKey) (localState, bool, error) {
	var st localState
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	var env signedLocalState
	if err := json.Unmarshal(b, &env); err != nil {
		return st, true, err
	}
	payload, err := rawB64.DecodeString(env.Payload)
	if err != nil {
		return st, true, err
	}
	sig, err := rawB64.DecodeString(env.Signature)
	if err != nil || !ed25519.Verify(publicKey, payload, sig) {
		return st, true, errors.New("local license state signature invalid")
	}
	if err := json.Unmarshal(payload, &st); err != nil {
		return st, true, err
	}
	return st, true, nil
}

func saveLocalState(path string, st localState, privateKey ed25519.PrivateKey) error {
	payload, err := json.Marshal(st)
	if err != nil {
		return err
	}
	env := signedLocalState{Payload: rawB64.EncodeToString(payload), Signature: rawB64.EncodeToString(ed25519.Sign(privateKey, payload))}
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
