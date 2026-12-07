package deviceactions

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/text/encoding/korean"
)

const realtekMCRRestartPath = "/goform/mcr_setRestart"

// This is a physical restart form. The adjacent mcr_setFactory, NTP and
// DDNS forms must never contribute fields to this request.
func realtekMCRRestartForm(body []byte, page *url.URL) (url.Values, error) {
	f, err := realtekApprovedForm(body, page, realtekMCRRestartPath)
	if err != nil || f == nil {
		return f, err
	}
	if len(f) != 1 || len(f["btn"]) != 1 || f.Get("btn") != "Reset System" {
		return nil, endpointError("unsupported Realtek restart controls; no restart submitted")
	}
	return f, nil
}

func realtekMCRLoginPage(body []byte, page *url.URL) bool {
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
				inside = strings.EqualFold(a["method"], "post") && realtekSamePath(a["action"], page, "/goform/mcr_verifyLoginPasswd")
				fields = map[string]int{}
			} else if inside && t.Data == "input" {
				if _, disabled := a["disabled"]; disabled {
					continue
				}
				switch a["name"] {
				case "UserID":
					if a["type"] == "text" {
						fields["user"]++
					}
				case "Password":
					if a["type"] == "password" {
						fields["password"]++
					}
				case "captchatext":
					if a["type"] == "hidden" && a["value"] == "000000" {
						fields["captcha"]++
					} else {
						return false
					}
				default:
					if a["type"] == "hidden" {
						return false
					}
				}
			}
		} else if tt == html.EndTagToken && z.Token().Data == "form" && inside {
			if found || fields["user"] != 1 || fields["password"] != 1 || fields["captcha"] != 1 {
				return false
			}
			inside, found = false, true
		}
	}
}

func (s *realtekWebSession) loginMCR(ctx context.Context) error {
	if !s.basic || s.req.Username == "" || s.req.Password == "" {
		return authError("Realtek form login requires enabled username and password")
	}
	r, b, page, err := s.read(ctx, "/start.asp")
	if err != nil {
		return err
	}
	if r.StatusCode != 200 || !realtekMCRLoginPage(b, page) {
		return endpointError("supported Realtek form login not found; no login submitted")
	}
	// Match the captured page's initialization. The blank GIF read primes
	// the server session; it is not a user challenge or a fabricated auth cookie.
	s.client.Jar.SetCookies(s.base, []*http.Cookie{{Name: "language", Value: "kr", Path: "/"}})
	captchaRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base.ResolveReference(&url.URL{Path: "/captcha.gif"}).String(), nil)
	if err != nil {
		return err
	}
	captchaRequest.Header.Set("Referer", page.String())
	captchaRequest.Header.Set("Cache-Control", "no-cache")
	r, b, err = realtekDo(s.client, captchaRequest)
	if err != nil {
		return err
	}
	if r.StatusCode != 200 || !bytes.Equal(b, realtekMCRBlankCaptcha) {
		return endpointError("Realtek login challenge differs from the audited blank image; no login submitted")
	}
	f := url.Values{"UserID": {s.req.Username}, "Password": {s.req.Password}, "captchatext": {"000000"}}
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base.ResolveReference(&url.URL{Path: "/goform/mcr_verifyLoginPasswd"}).String(), strings.NewReader(f.Encode()))
	if err != nil {
		return err
	}
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("Origin", s.base.String())
	post.Header.Set("Referer", page.String())
	r, b, err = realtekDo(s.client, post)
	if err != nil {
		return err
	}
	if (r.StatusCode == 301 || r.StatusCode == 302 || r.StatusCode == 303) && realtekSamePath(r.Header.Get("Location"), page, "/main.asp", "/asp/status.asp", "/asp/sysmanagement.asp") {
		s.loggedIn = true
		return nil
	}
	if r.StatusCode == 200 && !realtekMCRLoginPage(b, page) {
		s.loggedIn = true
		return nil
	}
	return authError("Realtek form login rejected; no restart POST sent")
}

var realtekMCRKoreanUptime = regexp.MustCompile(`^(?:([0-9]{1,12})\s*일\s*)?(?:([0-9]{1,2})\s*시간\s*)?(?:([0-9]{1,2})\s*분\s*)?(?:([0-9]{1,2})\s*초\s*)?$`)
var realtekMCREnglishUptime = regexp.MustCompile(`^(?:([0-9]{1,12})\s*days?\s*)?(?:([0-9]{1,2})\s*hours?\s*)?(?:([0-9]{1,2})\s*min\s*)?(?:([0-9]{1,2})\s*sec\s*)?$`)

func parseRealtekMCRUptime(body []byte, contentType string) (int64, bool, error) {
	if err := validateRealtekUptimeSource(body, "statusSysUptimeValue", ""); err != nil {
		return 0, false, err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return 0, false, endpointError("invalid Realtek status HTML")
	}
	count := 0
	raw := ""
	eucKR := strings.Contains(strings.ToLower(contentType), "euc-kr")
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "template" || realtekHiddenNode(n)) {
			return
		}
		if n.Type == html.ElementNode {
			ids := 0
			for _, a := range n.Attr {
				if n.Data == "meta" && (a.Key == "charset" || a.Key == "content") && strings.Contains(strings.ToLower(a.Val), "euc-kr") {
					eucKR = true
				}
				if a.Key == "id" && a.Val == "statusSysUptimeValue" {
					ids++
				}
			}
			if ids > 0 {
				count += ids
				raw = realtekVisibleText(n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if count == 0 {
		return 0, false, nil
	}
	if count != 1 {
		return 0, false, endpointError("ambiguous Realtek uptime source")
	}
	if !utf8.ValidString(raw) {
		if !eucKR {
			return 0, false, endpointError("unsupported Realtek uptime encoding")
		}
		decoded, e := korean.EUCKR.NewDecoder().Bytes([]byte(raw))
		if e != nil {
			return 0, false, endpointError("invalid Realtek uptime encoding")
		}
		raw = string(decoded)
	}
	raw = strings.ToLower(strings.TrimSpace(raw))
	m := realtekMCRKoreanUptime.FindStringSubmatch(raw)
	if m == nil {
		m = realtekMCREnglishUptime.FindStringSubmatch(raw)
	}
	if m == nil || (m[1] == "" && m[2] == "" && m[3] == "" && m[4] == "") {
		return 0, false, endpointError("unsupported Realtek uptime value; units are required")
	}
	v := make([]int64, 4)
	for i := range v {
		if m[i+1] != "" {
			v[i], err = strconv.ParseInt(m[i+1], 10, 64)
			if err != nil {
				return 0, false, endpointError("invalid Realtek uptime")
			}
		}
	}
	if v[1] >= 24 || v[2] >= 60 || v[3] >= 60 {
		return 0, false, endpointError("invalid Realtek uptime component range")
	}
	return v[0]*86400 + v[1]*3600 + v[2]*60 + v[3], true, nil
}

var realtekMCRBlankCaptcha = []byte{0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x1, 0x0, 0x1, 0x0, 0x80, 0x0, 0x0, 0x0, 0x0, 0x0, 0xff, 0xff, 0xff, 0x21, 0xf9, 0x4, 0x1, 0x0, 0x0, 0x0, 0x0, 0x2c, 0x0, 0x0, 0x0, 0x0, 0x1, 0x0, 0x1, 0x0, 0x0, 0x2, 0x2, 0x44, 0x1, 0x0, 0x3b}
