package deviceactions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

const realtekRebootPath = "/boafrm/formDevRebootCheck"
const realtekSysCmdPath = "/boafrm/formSysCmd"

// This profile implements the explicit reboot handler in the audited KT506
// and T-Broad 2021 Boa images. formRebootCheck applies settings and is NOT an
// interchangeable reboot endpoint. Never execute response JavaScript or submit
// a device/MAC form as part of reboot. The tested 724 variant instead uses
// its explicit system-command form, with a fixed reboot command only. V62
// uses the separately audited formSaveConfig Reboot branch and cookie login.
func rebootRealtek(ctx context.Context, req RebootRequest, scheme Scheme) (RebootResult, error) {
	session, err := newRealtekWebSession(req, scheme)
	if err != nil {
		return RebootResult{}, err
	}
	base, client, useBasic := session.base, session.client, session.basic
	defer client.CloseIdleConnections()
	var form url.Values
	var page *url.URL
	var trace []string
	handler := realtekRebootPath
	// The inspected variant uses lowercase jms.htm. A filename alone never identifies a supported
	// firmware: only an explicit same-origin POST form for the audited handler
	// qualifies. This also primes Boa's short-lived client/form registration.
	for _, path := range []string{"/reboot.htm", "/jms.htm", "/device.htm", "/syscmd.htm", "/skb_saveconf.htm", "/asp/sysmanagement.asp"} {
		var resp *http.Response
		var body []byte
		resp, body, page, err = session.get(ctx, path)
		if err != nil {
			return RebootResult{}, fmt.Errorf("Realtek GET %s (%s): %w", page.String(), session.authLabel(), err)
		}
		attempt := fmt.Sprintf("GET %s HTTP %d", page.String(), resp.StatusCode)
		trace = append(trace, attempt)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return RebootResult{}, authError(attempt + " (" + session.authLabel() + "); web authentication denied; no reboot POST sent")
		}
		if resp.StatusCode == http.StatusNotFound {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			// Unrecognized redirects are never followed. The session helper
			// handles only the audited same-origin login flow before mutation.
			return RebootResult{}, endpointError("Realtek " + attempt + " (" + session.authLabel() + ")" + realtekLocationDiagnostic(resp.Header.Get("Location")) + "; no reboot POST sent; pages: " + strings.Join(trace, "; "))
		}
		if page.Path == "/asp/sysmanagement.asp" {
			handler = realtekMCRRestartPath
			session.mcr = true
			form, err = realtekMCRRestartForm(body, page)
		} else if page.Path == "/skb_saveconf.htm" {
			handler = realtekSaveConfigPath
			session.skb = true
			form, err = realtekSKBRebootForm(body, page)
		} else if path == "/syscmd.htm" {
			handler = realtekSysCmdPath
			form, err = realtekSysCmdForm(body, page)
		} else {
			form, err = realtekRebootForm(body, page)
		}
		if err != nil {
			return RebootResult{}, fmt.Errorf("Realtek GET %s HTTP %d: %w", page.String(), resp.StatusCode, err)
		}
		if form != nil {
			break
		}
		if realtekHasApplyForm(body, page) {
			trace[len(trace)-1] += " (formRebootCheck apply/network restart; not physical reboot)"
		} else {
			trace[len(trace)-1] += " (no supported physical reboot form)"
		}
	}
	if form == nil {
		return RebootResult{}, endpointError("Realtek firmware exposes no supported explicit physical reboot form; no reboot POST sent; pages: " + strings.Join(trace, "; "))
	}
	// Do not forward the firmware's literal %s placeholder, an external URL,
	// or a stale lastUrl. Preserve actual hidden tokens from the fresh page.
	if handler != realtekSaveConfigPath && handler != realtekMCRRestartPath {
		form.Set("submit-url", page.Path)
	}
	if handler == realtekSysCmdPath {
		form.Set("sysCmd", "reboot")
	}
	endpoint := base.ResolveReference(&url.URL{Path: handler})
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return RebootResult{}, err
	}
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("Referer", page.String())
	post.Header.Set("Origin", base.String())
	if useBasic && !session.skb && !session.mcr {
		post.SetBasicAuth(req.Username, req.Password)
	}
	resp, body, err := realtekDo(client, post)
	if err != nil {
		return RebootResult{}, realtekOutcomeUnknown("POST " + endpoint.String() + " response lost after sending reboot")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return RebootResult{}, authError(fmt.Sprintf("Realtek POST %s HTTP %d; reboot authentication denied", endpoint.String(), resp.StatusCode))
	}
	if handler == realtekMCRRestartPath {
		// The saved UI proves the restart request, but not the backend reply.
		// Readback/uptime must prove the reboot; never invent an acknowledgement
		// or resend a possibly delivered restart based on HTTP 200 alone.
		return RebootResult{}, realtekOutcomeUnknown(fmt.Sprintf("POST %s HTTP %d", endpoint.String(), resp.StatusCode) + realtekLocationDiagnostic(resp.Header.Get("Location")) + "; restart sent once; awaiting recovery and uptime proof")
	}
	if handler == realtekSaveConfigPath {
		if (resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound) && realtekSamePath(resp.Header.Get("Location"), page, "/skb_countDownPage.htm") {
			return RebootResult{Accepted: true, Family: FamilyRealtek, Adapter: string(ProfileRealtekBoa), Scheme: string(scheme), Detail: "explicit Boa restart acknowledged; awaiting recovery verification"}, nil
		}
		return RebootResult{}, realtekOutcomeUnknown(fmt.Sprintf("POST %s HTTP %d", endpoint.String(), resp.StatusCode) + realtekLocationDiagnostic(resp.Header.Get("Location")) + "; restart acknowledgement uncertain")
	}
	if handler == realtekSysCmdPath {
		// Boa's audited formSysCmd returns a redirect after system(). Never
		// follow it or resend the command; a redirect is acknowledgement only.
		if resp.StatusCode == http.StatusFound && realtekSysCmdRedirect(resp.Header.Get("Location"), page) {
			return RebootResult{Accepted: true, Family: FamilyRealtek, Adapter: string(ProfileRealtekBoa), Scheme: string(scheme), Detail: "fixed system reboot command returned the expected Boa redirect; awaiting recovery verification"}, nil
		}
		return RebootResult{}, realtekOutcomeUnknown(fmt.Sprintf("POST %s HTTP %d", endpoint.String(), resp.StatusCode) + realtekLocationDiagnostic(resp.Header.Get("Location")) + "; system reboot response uncertain")
	}
	// HTTP 200 alone also describes firmware form-guard errors. Accept only the
	// countdown page proven to be returned by the audited explicit handler.
	text := strings.ToLower(string(body))
	if resp.StatusCode != http.StatusOK || !strings.Contains(text, "do_count_down") || !strings.Contains(text, "show_sec") || !strings.Contains(text, "reboot now") {
		return RebootResult{}, realtekOutcomeUnknown(fmt.Sprintf("POST %s HTTP %d", endpoint.String(), resp.StatusCode) + realtekLocationDiagnostic(resp.Header.Get("Location")) + "; reboot reply did not contain the expected countdown acknowledgement")
	}
	return RebootResult{Accepted: true, Family: FamilyRealtek, Adapter: string(ProfileRealtekBoa), Scheme: string(scheme), Detail: "explicit Boa reboot acknowledged; awaiting shared recovery verification"}, nil
}

func realtekAuthLabel(basic bool) string {
	if basic {
		return "auth=Basic"
	}
	return "auth=none"
}

// Never log raw redirects: they can contain passwords, session tokens or control
// characters. Keep the origin and only recognized static management paths.
func realtekLocationDiagnostic(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if len(raw) > 2048 || err != nil || u.Opaque != "" || (u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https") {
		return "; Location=[redacted invalid/unsupported URL]"
	}
	u.User, u.RawQuery, u.Fragment, u.RawPath, u.RawFragment = nil, "", "", "", ""
	u.ForceQuery = false
	switch u.Path {
	case "", "/", "/reboot.htm", "/jms.htm", "/device.htm", "/status.htm", "/index.htm", "/index.html", "/login.htm", "/login.html", "/syscmd.htm", "/boafrm/formSysCmd", "/boafrm/formDevRebootCheck", "/skb_login.htm", "/skb_fail_login.htm", "/skb_home.htm", "/skb_status.htm", "/skb_saveconf.htm", "/skb_countDownPage.htm", "/start.asp", "/main.asp", "/asp/status.asp", "/asp/sysmanagement.asp", "/goform/mcr_setRestart":
	default:
		u.Path = "/[path-redacted]"
	}
	return fmt.Sprintf("; Location=%q (credentials/query/fragment redacted)", u.String())
}

// Report a known incompatible variant without executing settings forms or
// treating an apply countdown as proof of a physical reboot.
func realtekHasApplyForm(body []byte, page *url.URL) bool {
	z := html.NewTokenizer(bytes.NewReader(body))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return false
		case html.StartTagToken:
			t := z.Token()
			if t.Data != "form" {
				continue
			}
			attrs := map[string]string{}
			for _, a := range t.Attr {
				attrs[a.Key] = a.Val
			}
			action, err := url.Parse(strings.TrimSpace(attrs["action"]))
			if err != nil || !strings.EqualFold(strings.TrimSpace(attrs["method"]), "post") {
				continue
			}
			u := page.ResolveReference(action)
			if u.Path == "/boafrm/formRebootCheck" && u.Scheme == page.Scheme && strings.EqualFold(u.Host, page.Host) && u.User == nil && u.RawQuery == "" && u.Fragment == "" {
				return true
			}
		}
	}
}

func realtekOutcomeUnknown(reason string) error {
	return &actionError{Kind: "outcome_unknown", Err: errors.New("Realtek " + reason + "; device may have received the request; reboot was not resent")}
}

func realtekDo(client *http.Client, req *http.Request) (*http.Response, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		if IsSecurityError(err) {
			return nil, nil, err
		}
		return nil, nil, transportError(err)
	}
	defer resp.Body.Close()
	const limit = 128 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp, nil, transportError(err)
	}
	if len(body) > limit {
		return resp, nil, endpointError("Realtek response exceeds supported page size")
	}
	return resp, body, nil
}

// Use an HTML tokenizer, not JavaScript evaluation or string matching of
// arbitrary action= text. Only real form elements and hidden fields qualify.
func realtekRebootForm(body []byte, page *url.URL) (url.Values, error) {
	return realtekApprovedForm(body, page, realtekRebootPath)
}

func realtekSysCmdForm(body []byte, page *url.URL) (url.Values, error) {
	return realtekApprovedForm(body, page, realtekSysCmdPath)
}

func realtekSysCmdRedirect(raw string, page *url.URL) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	u = page.ResolveReference(u)
	return u.Scheme == page.Scheme && strings.EqualFold(u.Host, page.Host) && u.User == nil && u.Path == page.Path && u.RawQuery == "" && u.Fragment == ""
}

func realtekApprovedForm(body []byte, page *url.URL, handler string) (url.Values, error) {
	z := html.NewTokenizer(bytes.NewReader(body))
	var active url.Values
	var found url.Values
	inside := false
	commandInputs := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return nil, endpointError("Realtek reboot page is invalid HTML")
			}
			if inside {
				return nil, endpointError("Realtek reboot form is incomplete")
			}
			return found, nil
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			attrs := map[string]string{}
			for _, a := range t.Attr {
				attrs[a.Key] = a.Val
			}
			if t.Data == "form" {
				if inside {
					return nil, endpointError("Realtek nested reboot forms are unsupported")
				}
				action, err := url.Parse(strings.TrimSpace(attrs["action"]))
				if err != nil {
					continue
				}
				resolved := page.ResolveReference(action)
				if resolved.Path != handler {
					continue
				}
				if resolved.Scheme != page.Scheme || !strings.EqualFold(resolved.Host, page.Host) || resolved.User != nil || resolved.RawQuery != "" || resolved.Fragment != "" {
					return nil, securityError("Realtek reboot form action is outside the approved endpoint")
				}
				if !strings.EqualFold(strings.TrimSpace(attrs["method"]), "post") {
					return nil, endpointError("Realtek reboot form must use POST")
				}
				inside, active, commandInputs = true, url.Values{}, 0
			} else if inside && t.Data == "input" {
				if handler == realtekSysCmdPath && attrs["name"] == "sysCmd" {
					_, disabled := attrs["disabled"]
					typ := strings.ToLower(attrs["type"])
					if !disabled && (typ == "" || typ == "text" || typ == "hidden") {
						commandInputs++
					}
				}
				if !strings.EqualFold(attrs["type"], "hidden") {
					continue
				}
				name := attrs["name"]
				if _, disabled := attrs["disabled"]; disabled || name == "" {
					continue
				}
				if len(active) >= 32 || len(name) > 128 || len(attrs["value"]) > 4096 {
					return nil, endpointError("Realtek reboot form fields exceed supported limits")
				}
				// Never transmit MAC/settings fields even in a malformed page.
				if strings.HasPrefix(strings.ToLower(name), "device") || name == "save_apply" {
					return nil, securityError("Realtek reboot form contains device settings")
				}
				active.Add(name, attrs["value"])
			}
		case html.EndTagToken:
			if z.Token().Data == "form" && inside {
				if handler == realtekSysCmdPath && commandInputs != 1 {
					return nil, endpointError("Realtek system-command form must contain exactly one enabled sysCmd input")
				}
				if found != nil {
					return nil, endpointError("Realtek reboot page contains ambiguous explicit reboot forms")
				}
				found, inside, active = active, false, nil
			}
		}
	}
}

func realtekBasicAuth(req RebootRequest) (bool, error) {
	useBasic := false
	switch req.Auth {
	case AuthNone:
	case AuthOptional:
		useBasic = req.Username != ""
		if !useBasic && req.Password != "" {
			return false, authError("Realtek password provided without username")
		}
	case "", AuthRequired:
		if req.Username == "" {
			return false, authError("Realtek username required")
		}
		useBasic = true
	default:
		return false, authError("invalid Realtek authentication mode")
	}
	return useBasic, nil
}
