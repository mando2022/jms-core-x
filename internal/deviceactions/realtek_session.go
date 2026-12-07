package deviceactions

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// One bounded operation owns one cookie jar. Only audited login routes are
// followed; reboot responses are never followed or retried by this session.
type realtekWebSession struct {
	client                    *http.Client
	base                      *url.URL
	req                       RebootRequest
	basic, skb, mcr, loggedIn bool
}

func newRealtekWebSession(req RebootRequest, scheme Scheme) (*realtekWebSession, error) {
	basic, err := realtekBasicAuth(req)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(baseURL(req.IP, scheme))
	if err != nil || base.Host == "" || base.User != nil || base.Path != "" || base.RawQuery != "" || base.Fragment != "" {
		return nil, securityError("invalid Realtek management address")
	}
	return &realtekWebSession{client: newHTTPClient(req, 8*time.Second), base: base, req: req, basic: basic}, nil
}

func realtekSamePath(raw string, page *url.URL, paths ...string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" {
		return false
	}
	u = page.ResolveReference(u)
	if u.Scheme != page.Scheme || !strings.EqualFold(u.Host, page.Host) || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	for _, path := range paths {
		if u.Path == path {
			return true
		}
	}
	return false
}

func (s *realtekWebSession) read(ctx context.Context, path string) (*http.Response, []byte, *url.URL, error) {
	page := s.base.ResolveReference(&url.URL{Path: path})
	get, err := http.NewRequestWithContext(ctx, http.MethodGet, page.String(), nil)
	if err != nil {
		return nil, nil, page, err
	}
	get.Header.Set("Cache-Control", "no-cache")
	if s.basic && !s.skb && !s.mcr {
		get.SetBasicAuth(s.req.Username, s.req.Password)
	}
	r, b, err := realtekDo(s.client, get)
	return r, b, page, err
}

func (s *realtekWebSession) get(ctx context.Context, path string) (*http.Response, []byte, *url.URL, error) {
	if s.mcr {
		if path == "/status.htm" || path == "/skb_status.htm" {
			path = "/asp/status.asp"
		} else if path == "/reboot.htm" {
			path = "/asp/sysmanagement.asp"
		}
	}
	if s.skb {
		if path == "/status.htm" {
			path = "/skb_status.htm"
		} else if path == "/reboot.htm" {
			path = "/skb_saveconf.htm"
		}
	}
	r, b, page, err := s.read(ctx, path)
	if err != nil {
		return r, b, page, err
	}
	mcrLogin := ((r.StatusCode == 301 || r.StatusCode == 302 || r.StatusCode == 303) && realtekSamePath(r.Header.Get("Location"), page, "/start.asp")) || (r.StatusCode == 200 && realtekMCRLoginPage(b, page))
	if mcrLogin {
		if s.loggedIn {
			return r, b, page, authError("Realtek session authentication denied")
		}
		s.mcr = true
		if err := s.loginMCR(ctx); err != nil {
			return r, b, page, err
		}
		if path == "/status.htm" || path == "/skb_status.htm" || path == "/asp/status.asp" {
			path = "/asp/status.asp"
		} else {
			path = "/asp/sysmanagement.asp"
		}
		r, b, page, err = s.read(ctx, path)
		if err == nil && (realtekMCRLoginPage(b, page) || ((r.StatusCode == 301 || r.StatusCode == 302 || r.StatusCode == 303) && realtekSamePath(r.Header.Get("Location"), page, "/start.asp"))) {
			err = authError("Realtek protected page rejected the login session")
		}
		return r, b, page, err
	}
	login := (r.StatusCode == 301 || r.StatusCode == 302 || r.StatusCode == 303) && realtekSamePath(r.Header.Get("Location"), page, "/skb_login.htm")
	if !login && r.StatusCode == 200 {
		login = realtekLoginPage(b, page)
	}
	if !login {
		return r, b, page, nil
	}
	if s.loggedIn {
		return r, b, page, authError("Realtek session authentication denied")
	}
	s.skb = true
	if err := s.login(ctx); err != nil {
		return r, b, page, err
	}
	if path == "/status.htm" {
		path = "/skb_status.htm"
	} else if path != "/skb_status.htm" {
		path = "/skb_saveconf.htm"
	}
	r, b, page, err = s.read(ctx, path)
	if err == nil && (realtekLoginPage(b, page) || ((r.StatusCode == 301 || r.StatusCode == 302 || r.StatusCode == 303) && realtekSamePath(r.Header.Get("Location"), page, "/skb_login.htm", "/skb_fail_login.htm"))) {
		err = authError("Realtek protected page rejected the login session")
	}
	return r, b, page, err
}

// The firmware uses a fixed Base64 form password, not HTTP Basic. Recognize
// actual same-origin form controls; script strings and saved filenames do not
// establish a supported login protocol. Never evaluate firmware JavaScript.
func realtekLoginPage(body []byte, page *url.URL) bool {
	z := html.NewTokenizer(bytes.NewReader(body))
	inside, found := false, false
	fields := map[string]int{}
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return found && !inside
		}
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			t := z.Token()
			a := map[string]string{}
			for _, v := range t.Attr {
				a[v.Key] = v.Val
			}
			if t.Data == "form" {
				if inside {
					return false
				}
				inside = strings.EqualFold(a["method"], "post") && realtekSamePath(a["action"], page, "/boafrm/formLogin")
				fields = map[string]int{}
			} else if inside && t.Data == "input" {
				if _, disabled := a["disabled"]; disabled {
					continue
				}
				switch a["name"] {
				case "username":
					fields["username"]++
				case "tmp_passwd":
					if a["type"] == "password" {
						fields["tmp_passwd"]++
					}
				case "password":
					if a["type"] == "hidden" {
						fields["password"]++
					}
				case "hidden_action":
					if a["type"] == "hidden" && a["value"] == "Login" {
						fields["hidden_action"]++
					}
				}
			}
		} else if tt == html.EndTagToken && z.Token().Data == "form" && inside {
			if fields["username"] != 1 || fields["tmp_passwd"] != 1 || fields["password"] != 1 || fields["hidden_action"] != 1 || found {
				return false
			}
			found, inside = true, false
		}
	}
}

func (s *realtekWebSession) login(ctx context.Context) error {
	if !s.basic {
		return authError("Realtek form login requires enabled credentials")
	}
	// Audited JS encodes character codes, not UTF-8. ASCII is identical; do
	// not silently send a different encoding for unsupported credentials.
	for _, c := range s.req.Password {
		if c > 127 {
			return authError("Realtek form password encoding requires ASCII credentials")
		}
	}
	r, b, page, err := s.read(ctx, "/skb_login.htm")
	if err != nil {
		return err
	}
	if r.StatusCode != 200 || !realtekLoginPage(b, page) {
		return endpointError("Realtek supported login form not found; no login submitted")
	}
	form := url.Values{"username": {s.req.Username}, "password": {base64.StdEncoding.EncodeToString([]byte(s.req.Password))}, "tmp_passwd": {""}, "hidden_action": {"Login"}}
	endpoint := s.base.ResolveReference(&url.URL{Path: "/boafrm/formLogin"})
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("Referer", page.String())
	post.Header.Set("Origin", s.base.String())
	r, b, err = realtekDo(s.client, post)
	if err != nil {
		return err
	}
	if (r.StatusCode == 301 || r.StatusCode == 302 || r.StatusCode == 303) && realtekSamePath(r.Header.Get("Location"), page, "/skb_home.htm", "/skb_status.htm", "/skb_saveconf.htm", "/") {
		s.loggedIn = true
		return nil
	}
	// Even a 200 login reply is not proof: only a recognized protected page
	// read can establish access. The cookie jar, not credentials in URLs, is used.
	if r.StatusCode == 200 && !realtekLoginPage(b, page) {
		s.loggedIn = true
		return nil
	}
	return authError("Realtek form login rejected; no reboot POST sent")
}

func (s *realtekWebSession) authLabel() string {
	if s.loggedIn {
		return "auth=session"
	}
	return realtekAuthLabel(s.basic)
}
