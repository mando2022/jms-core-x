package licensing

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Only a structured, definitive response from the configured issuer can
// override a previously signed offline lease. A proxy HTML error cannot.
type issuerError struct {
	status int
	code   string
}

func (e *issuerError) Error() string {
	if e.code != "" {
		return fmt.Sprintf("license server HTTP %d: %s", e.status, e.code)
	}
	return fmt.Sprintf("license server HTTP %d", e.status)
}

func issuerDenial(err error) string {
	var e *issuerError
	if !errors.As(err, &e) {
		return ""
	}
	if e.status == http.StatusForbidden {
		switch e.code {
		case "license_suspended":
			return "LICENSE_SUSPENDED"
		case "license_revoked":
			return "LICENSE_REVOKED"
		case "license_expired", "trial_already_used":
			return "EXPIRED"
		case "license_binding_mismatch", "license_bound_to_different_host", "license_host_mismatch":
			return "HOST_MISMATCH"
		}
	}
	if e.status == http.StatusNotFound && e.code == "license_not_found" {
		return "LICENSE_REVOKED"
	}
	if e.status == http.StatusBadRequest && e.code == "license_not_bound" {
		return "HOST_MISMATCH"
	}
	return ""
}

func requestProof(priv ed25519.PrivateKey, fields ...string) (timestamp, nonce, proof string, err error) {
	timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	rawNonce := make([]byte, 24)
	if _, err = rand.Read(rawNonce); err != nil {
		return "", "", "", err
	}
	nonce = rawB64.EncodeToString(rawNonce)
	msg := strings.Join(append(fields, timestamp, nonce), "\n")
	proof = rawB64.EncodeToString(ed25519.Sign(priv, []byte(msg)))
	return timestamp, nonce, proof, nil
}

func postJSON(ctx context.Context, client *http.Client, baseURL, path string, req any) (LicenseResponse, error) {
	var out LicenseResponse
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return out, errors.New("license server is not configured")
	}
	u, err := url.Parse(baseURL + path)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return out, errors.New("invalid license server URL")
	}
	if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
		return out, errors.New("license server requires HTTPS")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return out, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "Core-X-License/1")
	// Bind requests to the configured issuer; never redirect a code/proof to
	// another host or downgrade HTTPS.
	direct := *client
	direct.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := direct.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("license issuer could not be reached or verified")
	}
	defer resp.Body.Close()
	limited, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return out, err
	}
	if resp.StatusCode/100 != 2 {
		var body struct {
			OK    *bool  `json:"ok"`
			Error string `json:"error"`
		}
		code := ""
		if json.Unmarshal(limited, &body) == nil && body.OK != nil && !*body.OK &&
			len(body.Error) <= 80 && strings.Trim(body.Error, "abcdefghijklmnopqrstuvwxyz0123456789_") == "" {
			code = body.Error
		}
		return out, &issuerError{status: resp.StatusCode, code: code}
	}
	if err := json.Unmarshal(limited, &out); err != nil {
		return out, fmt.Errorf("invalid license server response: %w", err)
	}
	if strings.TrimSpace(out.Token) == "" {
		return out, errors.New("license server returned an empty token")
	}
	return out, nil
}

func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(strings.ToLower(host))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
