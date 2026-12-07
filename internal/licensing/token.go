package licensing

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var rawB64 = base64.RawURLEncoding

func parseVendorPublicKey(v string) (ed25519.PublicKey, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, errors.New("license public key is not configured")
	}
	b, err := rawB64.DecodeString(v)
	if err != nil {
		if b2, e2 := base64.StdEncoding.DecodeString(v); e2 == nil {
			b = b2
		} else {
			return nil, fmt.Errorf("decode license public key: %w", err)
		}
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("license public key has %d bytes; want %d", len(b), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(b), nil
}

func EncodeEnvelope(payload []byte, privateKey ed25519.PrivateKey) (string, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", errors.New("invalid signing key")
	}
	env := TokenEnvelope{
		Payload:   rawB64.EncodeToString(payload),
		Signature: rawB64.EncodeToString(ed25519.Sign(privateKey, payload)),
	}
	b, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	return rawB64.EncodeToString(b), nil
}

func VerifyToken(token string, publicKey ed25519.PublicKey) (Claims, error) {
	var claims Claims
	token = strings.TrimSpace(token)
	if token == "" {
		return claims, errors.New("empty license token")
	}
	outer, err := rawB64.DecodeString(token)
	if err != nil {
		return claims, fmt.Errorf("decode token envelope: %w", err)
	}
	var env TokenEnvelope
	if err := json.Unmarshal(outer, &env); err != nil {
		return claims, fmt.Errorf("parse token envelope: %w", err)
	}
	payload, err := rawB64.DecodeString(env.Payload)
	if err != nil {
		return claims, fmt.Errorf("decode token payload: %w", err)
	}
	sig, err := rawB64.DecodeString(env.Signature)
	if err != nil {
		return claims, fmt.Errorf("decode token signature: %w", err)
	}
	if len(publicKey) != ed25519.PublicKeySize || !ed25519.Verify(publicKey, payload, sig) {
		return claims, errors.New("invalid license signature")
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return claims, fmt.Errorf("parse token claims: %w", err)
	}
	if claims.Version != 1 {
		return claims, fmt.Errorf("unsupported license token version %d", claims.Version)
	}
	if strings.TrimSpace(claims.LicenseID) == "" || strings.TrimSpace(claims.HostID) == "" {
		return claims, errors.New("license token is missing required identity")
	}
	if _, err := parseRFC3339(claims.IssuedAt); err != nil {
		return claims, fmt.Errorf("invalid issued_at: %w", err)
	}
	if _, err := parseRFC3339(claims.LicenseExpiresAt); err != nil {
		return claims, fmt.Errorf("invalid license_expires_at: %w", err)
	}
	if _, err := parseRFC3339(claims.LeaseExpiresAt); err != nil {
		return claims, fmt.Errorf("invalid lease_expires_at: %w", err)
	}
	if claims.NotBefore != "" {
		if _, err := parseRFC3339(claims.NotBefore); err != nil {
			return claims, fmt.Errorf("invalid not_before: %w", err)
		}
	}
	return claims, nil
}

func parseRFC3339(v string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(v))
}
