package deviceactions

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Family string

const (
	FamilyUBNT     Family = "ubnt"
	FamilyDDWRT    Family = "ddwrt"
	FamilyOpenWrt  Family = "openwrt"
	FamilyMikroTik Family = "mikrotik"
	FamilyRealtek  Family = "realtek"
)

type Scheme string

const (
	SchemeAuto  Scheme = "auto"
	SchemeHTTP  Scheme = "http"
	SchemeHTTPS Scheme = "https"
)

type RebootRequest struct {
	IP                string
	Family            Family
	Username          string
	Password          string
	Auth              AuthMode // Realtek only; zero retains required authentication.
	Scheme            Scheme
	DB                *sql.DB
	MAC               string
	HTTPSPinCandidate *string
}

type RebootResult struct {
	Accepted bool   `json:"accepted"`
	Family   Family `json:"family"`
	Adapter  string `json:"adapter"`
	Scheme   string `json:"scheme"`
	Detail   string `json:"detail,omitempty"`
}

type actionError struct {
	Kind string
	Err  error
}

func (e *actionError) Error() string { return e.Err.Error() }
func (e *actionError) Unwrap() error { return e.Err }

func authError(msg string) error     { return &actionError{Kind: "auth", Err: errors.New(msg)} }
func endpointError(msg string) error { return &actionError{Kind: "endpoint", Err: errors.New(msg)} }
func transportError(err error) error { return &actionError{Kind: "transport", Err: err} }
func securityError(msg string) error { return &actionError{Kind: "security", Err: errors.New(msg)} }
func OutcomeUnknown(err error) error { return &actionError{Kind: "outcome_unknown", Err: err} }

func IsAuthError(err error) bool {
	var ae *actionError
	return errors.As(err, &ae) && ae.Kind == "auth"
}

func IsSecurityError(err error) bool {
	var ae *actionError
	return errors.As(err, &ae) && ae.Kind == "security"
}

// A mutation may have reached the device even when its reply is lost. Such
// errors must never advance to another adapter or transport automatically.
func IsOutcomeUnknown(err error) bool {
	var ae *actionError
	return errors.As(err, &ae) && ae.Kind == "outcome_unknown"
}

func canFallbackScheme(err error) bool {
	var ae *actionError
	if !errors.As(err, &ae) {
		return false
	}
	return ae.Kind == "transport" || ae.Kind == "endpoint"
}

func normalizeScheme(s Scheme) Scheme {
	switch Scheme(strings.ToLower(strings.TrimSpace(string(s)))) {
	case SchemeHTTP:
		return SchemeHTTP
	case SchemeHTTPS:
		return SchemeHTTPS
	default:
		return SchemeAuto
	}
}

// Realtek Auto starts with the HTTP interface used by the supported Boa firmware.
// Explicit HTTP/HTTPS choices are preserved. Other families retain HTTPS first.
func managementSchemes(family Family, scheme Scheme) []Scheme {
	if scheme != SchemeAuto {
		return []Scheme{scheme}
	}
	if family == FamilyRealtek {
		return []Scheme{SchemeHTTP, SchemeHTTPS}
	}
	return []Scheme{SchemeHTTPS, SchemeHTTP}
}

func Reboot(ctx context.Context, req RebootRequest) (RebootResult, error) {
	req.IP = strings.TrimSpace(req.IP)
	req.Username = strings.TrimSpace(req.Username)
	req.Scheme = normalizeScheme(req.Scheme)
	if req.IP == "" {
		return RebootResult{}, errors.New("missing device IP")
	}
	if req.Username == "" && req.Family != FamilyRealtek {
		return RebootResult{}, errors.New("username required")
	}

	schemes := managementSchemes(req.Family, req.Scheme)

	var lastErr error
	for _, scheme := range schemes {
		var pinCandidate string
		if scheme == SchemeHTTPS {
			req.HTTPSPinCandidate = &pinCandidate
		} else {
			req.HTTPSPinCandidate = nil
		}
		var res RebootResult
		var err error
		switch req.Family {
		case FamilyOpenWrt:
			res, err = rebootOpenWrt(ctx, req, scheme)
		case FamilyDDWRT:
			res, err = rebootDDWRT(ctx, req, scheme)
		case FamilyUBNT:
			res, err = rebootAirOS(ctx, req, scheme)
		case FamilyMikroTik:
			res, err = rebootMikroTik(ctx, req, scheme)
		case FamilyRealtek:
			res, err = rebootRealtek(ctx, req, scheme)
		default:
			return RebootResult{}, errors.New("unsupported device family")
		}
		if err == nil {
			if scheme == SchemeHTTPS && pinCandidate != "" {
				if pinErr := CommitHTTPSCertCandidate(req.DB, req.MAC, pinCandidate); pinErr != nil {
					return RebootResult{}, pinErr
				}
			}
			return res, nil
		}
		lastErr = err
		if req.Scheme != SchemeAuto || !canFallbackScheme(err) || IsAuthError(err) {
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("reboot failed")
	}
	return RebootResult{}, lastErr
}

func newHTTPClient(req RebootRequest, timeout time.Duration) *http.Client {
	jar, _ := cookiejar.New(nil)
	tlsCfg := &tls.Config{InsecureSkipVerify: true} // verified by Core-X TOFU below
	tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return securityError("https peer certificate missing")
		}
		return CheckHTTPSCertCandidate(req.DB, req.MAC, cs.PeerCertificates[0], req.HTTPSPinCandidate)
	}
	tr := &http.Transport{Proxy: nil, TLSClientConfig: tlsCfg}
	return &http.Client{Timeout: timeout, Jar: jar, Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
}

func baseURL(ip string, scheme Scheme) string {
	return fmt.Sprintf("%s://%s", scheme, strings.TrimSpace(ip))
}

func readSmallBody(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 128<<10))
}

func do(client *http.Client, req *http.Request) (*http.Response, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, transportError(err)
	}
	body, readErr := readSmallBody(resp)
	if readErr != nil {
		return resp, nil, transportError(readErr)
	}
	return resp, body, nil
}

// ---------------- OpenWrt / rpcd ubus ----------------

type ubusResponse struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      any               `json:"id"`
	Result  []json.RawMessage `json:"result"`
	Error   any               `json:"error,omitempty"`
}

func ubusCall(ctx context.Context, client *http.Client, endpoint string, sid, object, method string, args map[string]any) (ubusResponse, error) {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "call",
		"params":  []any{sid, object, method, args},
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return ubusResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, body, err := do(client, req)
	if err != nil {
		return ubusResponse{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ubusResponse{}, authError("OpenWrt authentication denied")
	}
	if resp.StatusCode == http.StatusNotFound {
		return ubusResponse{}, endpointError("OpenWrt /ubus endpoint not found")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ubusResponse{}, fmt.Errorf("OpenWrt ubus HTTP %d", resp.StatusCode)
	}
	var out ubusResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return ubusResponse{}, endpointError("OpenWrt /ubus returned non-JSON response")
	}
	if len(out.Result) == 0 {
		return ubusResponse{}, endpointError("OpenWrt ubus response missing result")
	}
	var code int
	if err := json.Unmarshal(out.Result[0], &code); err != nil {
		return ubusResponse{}, endpointError("OpenWrt ubus result code invalid")
	}
	if code != 0 {
		if code == 6 {
			return ubusResponse{}, authError("OpenWrt ubus permission denied")
		}
		return ubusResponse{}, fmt.Errorf("OpenWrt ubus status %d", code)
	}
	return out, nil
}

func rebootOpenWrt(ctx context.Context, req RebootRequest, scheme Scheme) (RebootResult, error) {
	client := newHTTPClient(req, 8*time.Second)
	endpoint := baseURL(req.IP, scheme) + "/ubus"
	login, err := ubusCall(ctx, client, endpoint, strings.Repeat("0", 32), "session", "login", map[string]any{
		"username": req.Username,
		"password": req.Password,
		"timeout":  60,
	})
	if err != nil {
		return RebootResult{}, err
	}
	if len(login.Result) < 2 {
		return RebootResult{}, authError("OpenWrt login did not return a session")
	}
	var session map[string]any
	if err := json.Unmarshal(login.Result[1], &session); err != nil {
		return RebootResult{}, authError("OpenWrt login session response invalid")
	}
	sid, _ := session["ubus_rpc_session"].(string)
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return RebootResult{}, authError("OpenWrt login did not return a session")
	}
	if _, err := ubusCall(ctx, client, endpoint, sid, "system", "reboot", map[string]any{}); err != nil {
		if IsAuthError(err) {
			return RebootResult{}, err
		}
		return RebootResult{}, OutcomeUnknown(errors.New("OpenWrt reboot reply unavailable; verify without resending"))
	}
	return RebootResult{Accepted: true, Family: FamilyOpenWrt, Adapter: "openwrt-ubus", Scheme: string(scheme), Detail: "system.reboot accepted"}, nil
}

// ---------------- DD-WRT / web management ----------------

func rebootDDWRT(ctx context.Context, req RebootRequest, scheme Scheme) (RebootResult, error) {
	client := newHTTPClient(req, 8*time.Second)
	base := baseURL(req.IP, scheme)
	form := url.Values{}
	form.Set("submit_button", "Management")
	form.Set("change_action", "")
	form.Set("submit_type", "")
	form.Set("action", "Reboot")
	form.Set("commit", "0")
	form.Set("wait_time", "25")

	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/apply.cgi", strings.NewReader(form.Encode()))
	if err != nil {
		return RebootResult{}, err
	}
	hreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hreq.Header.Set("Referer", base+"/Management.asp")
	hreq.SetBasicAuth(req.Username, req.Password)

	resp, body, err := do(client, hreq)
	if err != nil {
		return RebootResult{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return RebootResult{}, authError("DD-WRT authentication denied")
	}
	if resp.StatusCode == http.StatusNotFound {
		return RebootResult{}, endpointError("DD-WRT /apply.cgi endpoint not found")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return RebootResult{}, fmt.Errorf("DD-WRT reboot HTTP %d", resp.StatusCode)
	}
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "authorization required") || strings.Contains(lower, "401 unauthorized") {
		return RebootResult{}, authError("DD-WRT authentication denied")
	}
	return RebootResult{Accepted: true, Family: FamilyDDWRT, Adapter: "ddwrt-web", Scheme: string(scheme), Detail: "apply.cgi action=Reboot accepted"}, nil
}

// ---------------- Ubiquiti airOS 8/6 ----------------

func rebootAirOS(ctx context.Context, req RebootRequest, scheme Scheme) (RebootResult, error) {
	client := newHTTPClient(req, 8*time.Second)
	base := baseURL(req.IP, scheme)

	// airOS 8: JSON /api/auth. A 404 indicates older airOS and triggers the
	// verified airOS 6 login flow below.
	csrf, v8, err := airOS8Login(ctx, client, base, req.Username, req.Password)
	if err != nil {
		var ae *actionError
		if !errors.As(err, &ae) || ae.Kind != "endpoint" {
			return RebootResult{}, err
		}
	}
	if v8 {
		return airOSReboot(ctx, client, base, csrf, FamilyUBNT, "airos8-web", scheme)
	}

	if err := airOS6Login(ctx, client, base, req.Username, req.Password); err != nil {
		return RebootResult{}, err
	}
	return airOSReboot(ctx, client, base, "", FamilyUBNT, "airos6-web", scheme)
}

func airOS8Login(ctx context.Context, client *http.Client, base, username, password string) (csrf string, ok bool, err error) {
	raw, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/auth", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, body, err := do(client, req)
	if err != nil {
		return "", false, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", false, endpointError("airOS 8 auth endpoint not found")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", false, authError("airOS authentication denied")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", false, fmt.Errorf("airOS auth HTTP %d", resp.StatusCode)
	}
	// A successful airOS 8 login returns JSON and session material via cookie
	// and, on some releases, X-CSRF-ID.
	var js any
	if len(bytes.TrimSpace(body)) > 0 && json.Unmarshal(body, &js) != nil {
		return "", false, endpointError("airOS 8 auth returned non-JSON response")
	}
	csrf = strings.TrimSpace(resp.Header.Get("X-CSRF-ID"))

	// Verify the authenticated session against status.cgi; airOS UIs may return
	// HTTP 200 login content on failed credentials on some releases.
	sreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/status.cgi", nil)
	if csrf != "" {
		sreq.Header.Set("X-CSRF-ID", csrf)
	}
	sresp, sbody, err := do(client, sreq)
	if err != nil {
		return "", false, err
	}
	if sresp.StatusCode == http.StatusUnauthorized || sresp.StatusCode == http.StatusForbidden {
		return "", false, authError("airOS authentication verification failed")
	}
	if sresp.StatusCode < 200 || sresp.StatusCode >= 300 {
		return "", false, authError("airOS authentication verification failed")
	}
	var status any
	if json.Unmarshal(sbody, &status) != nil {
		return "", false, authError("airOS authentication verification failed")
	}
	return csrf, true, nil
}

func airOS6Login(ctx context.Context, client *http.Client, base, username, password string) error {
	// 1) Prime the AIROS_* session cookie.
	greq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/login.cgi", nil)
	gresp, _, err := do(client, greq)
	if err != nil {
		return err
	}
	if gresp.StatusCode == http.StatusNotFound {
		return endpointError("airOS /login.cgi endpoint not found")
	}

	// 2) Submit credentials; verified airOS 6 flow returns 302.
	form := url.Values{}
	form.Set("username", username)
	form.Set("password", password)
	form.Set("uri", "/index.cgi")
	preq, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/login.cgi", strings.NewReader(form.Encode()))
	preq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	preq.Header.Set("Origin", base)
	preq.Header.Set("Referer", base+"/login.cgi")
	presp, _, err := do(client, preq)
	if err != nil {
		return err
	}
	if presp.StatusCode != http.StatusFound {
		if presp.StatusCode == http.StatusUnauthorized || presp.StatusCode == http.StatusForbidden {
			return authError("airOS 6 authentication denied")
		}
		return authError("airOS 6 login failed")
	}

	// 3) Activate/verify the session. A redirect back to login means auth failed.
	vreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/index.cgi", nil)
	vreq.Header.Set("Referer", base+"/login.cgi")
	vresp, _, err := do(client, vreq)
	if err != nil {
		return err
	}
	if loc := strings.ToLower(vresp.Header.Get("Location")); strings.Contains(loc, "login.cgi") {
		return authError("airOS 6 session activation failed")
	}
	if vresp.StatusCode == http.StatusUnauthorized || vresp.StatusCode == http.StatusForbidden {
		return authError("airOS 6 session activation failed")
	}
	return nil
}

func airOSReboot(ctx context.Context, client *http.Client, base, csrf string, family Family, adapter string, scheme Scheme) (RebootResult, error) {
	form := url.Values{}
	form.Set("reboot", "yes")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/reboot.cgi", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if csrf != "" {
		req.Header.Set("X-CSRF-ID", csrf)
	}
	resp, body, err := do(client, req)
	if err != nil {
		return RebootResult{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return RebootResult{}, authError("airOS reboot authentication denied")
	}
	if resp.StatusCode == http.StatusNotFound {
		return RebootResult{}, endpointError("airOS /reboot.cgi endpoint not found")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return RebootResult{}, fmt.Errorf("airOS reboot HTTP %d", resp.StatusCode)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return RebootResult{}, endpointError("airOS reboot returned non-JSON response")
	}
	ok, _ := out["ok"].(bool)
	if !ok {
		if s, isString := out["ok"].(string); isString {
			ok = strings.EqualFold(strings.TrimSpace(s), "true")
		}
	}
	if !ok {
		return RebootResult{}, errors.New("airOS did not confirm reboot command")
	}
	return RebootResult{Accepted: true, Family: family, Adapter: adapter, Scheme: string(scheme), Detail: "reboot.cgi reboot=yes accepted"}, nil
}

// ---------------- MikroTik RouterOS v7 REST ----------------

func mikrotikREST(ctx context.Context, req RebootRequest, scheme Scheme, path string, body []byte) (*http.Response, []byte, error) {
	client := newHTTPClient(req, 8*time.Second)
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		method = http.MethodPost
		reader = bytes.NewReader(body)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, baseURL(req.IP, scheme)+"/rest"+path, reader)
	if err != nil {
		return nil, nil, err
	}
	hreq.SetBasicAuth(req.Username, req.Password)
	if body != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	resp, raw, err := do(client, hreq)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return resp, raw, authError("MikroTik REST authentication denied")
	}
	if resp.StatusCode == http.StatusNotFound {
		return resp, raw, endpointError("MikroTik REST endpoint not found")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, raw, fmt.Errorf("MikroTik REST HTTP %d", resp.StatusCode)
	}
	return resp, raw, nil
}

func rebootMikroTik(ctx context.Context, req RebootRequest, scheme Scheme) (RebootResult, error) {
	_, _, err := mikrotikREST(ctx, req, scheme, "/system/reboot", []byte(`{}`))
	if err != nil {
		return RebootResult{}, err
	}
	return RebootResult{Accepted: true, Family: FamilyMikroTik, Adapter: "mikrotik-rest", Scheme: string(scheme), Detail: "/system/reboot accepted"}, nil
}

// Uptime queries are used as strong reboot verification where the management
// profile exposes a stable uptime value. Unsupported profiles return ok=false.
func Uptime(ctx context.Context, req RebootRequest) (seconds int64, ok bool, err error) {
	req.IP = strings.TrimSpace(req.IP)
	req.Username = strings.TrimSpace(req.Username)
	req.Scheme = normalizeScheme(req.Scheme)
	if req.IP == "" || (req.Username == "" && req.Family != FamilyRealtek) {
		return 0, false, errors.New("missing device access data")
	}
	schemes := managementSchemes(req.Family, req.Scheme)
	var last error
	for _, scheme := range schemes {
		var pinCandidate string
		if scheme == SchemeHTTPS {
			req.HTTPSPinCandidate = &pinCandidate
		} else {
			req.HTTPSPinCandidate = nil
		}
		var sec int64
		var supported bool
		var e error
		switch req.Family {
		case FamilyOpenWrt:
			sec, supported, e = uptimeOpenWrt(ctx, req, scheme)
		case FamilyUBNT:
			sec, supported, e = uptimeAirOS(ctx, req, scheme)
		case FamilyMikroTik:
			sec, supported, e = uptimeMikroTik(ctx, req, scheme)
		case FamilyRealtek:
			sec, supported, e = uptimeRealtek(ctx, req, scheme)
		default:
			return 0, false, nil
		}
		if e == nil {
			if scheme == SchemeHTTPS && pinCandidate != "" {
				if pinErr := CommitHTTPSCertCandidate(req.DB, req.MAC, pinCandidate); pinErr != nil {
					return 0, false, pinErr
				}
			}
			return sec, supported, nil
		}
		last = e
		if req.Scheme != SchemeAuto || !canFallbackScheme(e) || IsAuthError(e) {
			break
		}
	}
	return 0, false, last
}

func loginOpenWrt(ctx context.Context, req RebootRequest, scheme Scheme) (*http.Client, string, string, error) {
	client := newHTTPClient(req, 8*time.Second)
	endpoint := baseURL(req.IP, scheme) + "/ubus"
	login, err := ubusCall(ctx, client, endpoint, strings.Repeat("0", 32), "session", "login", map[string]any{"username": req.Username, "password": req.Password, "timeout": 60})
	if err != nil {
		return nil, "", "", err
	}
	if len(login.Result) < 2 {
		return nil, "", "", authError("OpenWrt login did not return a session")
	}
	var session map[string]any
	if err := json.Unmarshal(login.Result[1], &session); err != nil {
		return nil, "", "", authError("OpenWrt login session response invalid")
	}
	sid, _ := session["ubus_rpc_session"].(string)
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return nil, "", "", authError("OpenWrt login did not return a session")
	}
	return client, endpoint, sid, nil
}

func uptimeOpenWrt(ctx context.Context, req RebootRequest, scheme Scheme) (int64, bool, error) {
	client, endpoint, sid, err := loginOpenWrt(ctx, req, scheme)
	if err != nil {
		return 0, false, err
	}
	out, err := ubusCall(ctx, client, endpoint, sid, "system", "info", map[string]any{})
	if err != nil {
		return 0, false, err
	}
	if len(out.Result) < 2 {
		return 0, false, endpointError("OpenWrt system.info response missing data")
	}
	var m map[string]any
	if err := json.Unmarshal(out.Result[1], &m); err != nil {
		return 0, false, err
	}
	v, ok := numericSeconds(m["uptime"])
	return v, ok, nil
}

func uptimeMikroTik(ctx context.Context, req RebootRequest, scheme Scheme) (int64, bool, error) {
	_, raw, err := mikrotikREST(ctx, req, scheme, "/system/resource", nil)
	if err != nil {
		return 0, false, err
	}
	var arr []map[string]any
	if err := json.Unmarshal(raw, &arr); err != nil {
		return 0, false, endpointError("MikroTik resource response invalid")
	}
	if len(arr) == 0 {
		return 0, false, endpointError("MikroTik resource response empty")
	}
	text := fmt.Sprint(arr[0]["uptime"])
	v, ok := parseRouterOSDuration(text)
	return v, ok, nil
}

func uptimeAirOS(ctx context.Context, req RebootRequest, scheme Scheme) (int64, bool, error) {
	client := newHTTPClient(req, 8*time.Second)
	base := baseURL(req.IP, scheme)
	csrf, v8, err := airOS8Login(ctx, client, base, req.Username, req.Password)
	if err != nil {
		var ae *actionError
		if !errors.As(err, &ae) || ae.Kind != "endpoint" {
			return 0, false, err
		}
	}
	if !v8 {
		if err := airOS6Login(ctx, client, base, req.Username, req.Password); err != nil {
			return 0, false, err
		}
	}
	hreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/status.cgi", nil)
	if csrf != "" {
		hreq.Header.Set("X-CSRF-ID", csrf)
	}
	resp, raw, err := do(client, hreq)
	if err != nil {
		return 0, false, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, false, fmt.Errorf("airOS status HTTP %d", resp.StatusCode)
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0, false, endpointError("airOS status response invalid")
	}
	if sec, ok := findUptime(v); ok {
		return sec, true, nil
	}
	return 0, false, nil
}

func findUptime(v any) (int64, bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, vv := range x {
			lk := strings.ToLower(strings.ReplaceAll(k, "_", ""))
			if lk == "uptime" || lk == "uptimesec" || lk == "uptimeseconds" {
				if s, ok := numericSeconds(vv); ok {
					return s, true
				}
			}
		}
		for _, vv := range x {
			if s, ok := findUptime(vv); ok {
				return s, true
			}
		}
	case []any:
		for _, vv := range x {
			if s, ok := findUptime(vv); ok {
				return s, true
			}
		}
	}
	return 0, false
}

func numericSeconds(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), x >= 0
	case json.Number:
		n, e := x.Int64()
		return n, e == nil && n >= 0
	case string:
		if n, e := strconv.ParseInt(strings.TrimSpace(x), 10, 64); e == nil && n >= 0 {
			return n, true
		}
		return parseRouterOSDuration(x)
	}
	return 0, false
}

func parseRouterOSDuration(v string) (int64, bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return 0, false
	}
	var total int64
	var n int64
	have := false
	for i := 0; i < len(s); {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			n = n*10 + int64(s[i]-'0')
			i++
		}
		if i >= len(s) {
			return 0, false
		}
		switch s[i] {
		case 'w':
			total += n * 7 * 24 * 3600
			i++
		case 'd':
			total += n * 24 * 3600
			i++
		case 'h':
			total += n * 3600
			i++
		case 'm':
			total += n * 60
			i++
		case 's':
			total += n
			i++
		default:
			return 0, false
		}
		have = true
	}
	return total, have
}
