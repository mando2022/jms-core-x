package deviceactions

import (
	"bytes"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

const realtekSaveConfigPath = "/boafrm/formSaveConfig"

// The original firmware template encloses these controls in saveConfig. The
// saved browser DOM repairs malformed table markup and moves controls outside
// the form; that serialization is not sufficient authority to submit them.
func realtekSKBRebootForm(body []byte, page *url.URL) (url.Values, error) {
	z := html.NewTokenizer(bytes.NewReader(body))
	inside, found := false, false
	resetValue, reboot := 0, 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if inside {
				return nil, endpointError("Realtek restart form is incomplete")
			}
			if found {
				return url.Values{"reset_val": {"Reboot"}, "reboot": {"Restart  "}}, nil
			}
			return nil, nil
		}
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			t := z.Token()
			a := map[string]string{}
			for _, v := range t.Attr {
				a[v.Key] = v.Val
			}
			if t.Data == "form" {
				if inside {
					return nil, endpointError("Realtek nested restart forms are unsupported")
				}
				if realtekSamePath(a["action"], page, realtekSaveConfigPath) {
					if !strings.EqualFold(a["method"], "post") {
						return nil, endpointError("Realtek restart form must use POST")
					}
					inside = true
					resetValue, reboot = 0, 0
				} else if strings.Contains(a["action"], realtekSaveConfigPath) {
					return nil, securityError("Realtek restart form action is outside the approved endpoint")
				}
			} else if inside && t.Data == "input" {
				if _, disabled := a["disabled"]; disabled {
					continue
				}
				if a["name"] == "reset_val" && strings.EqualFold(a["type"], "hidden") {
					resetValue++
				}
				if a["name"] == "reboot" && strings.EqualFold(a["type"], "submit") {
					reboot++
				}
			}
		} else if tt == html.EndTagToken && z.Token().Data == "form" && inside {
			if resetValue != 1 || reboot != 1 || found {
				return nil, endpointError("Realtek restart form controls are missing or ambiguous")
			}
			inside, found = false, true
		}
	}
}

// Audited V62 publishes exact seconds in this one data source, even though
// the visible dashboard rounds to minutes. Arbitrary hidden text is ignored.
func parseRealtekSKBUptime(body []byte) (int64, bool, error) {
	if err := validateRealtekUptimeSource(body, "jmsState", "data-uptime"); err != nil {
		return 0, false, err
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return 0, false, endpointError("invalid Realtek status HTML")
	}
	count := 0
	var seconds int64
	var parseErr error
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "template") {
			return
		}
		if n.Type == html.ElementNode {
			idCount, uptimeCount := 0, 0
			id, raw := "", ""
			for _, a := range n.Attr {
				if a.Key == "id" {
					idCount++
					id = a.Val
				}
				if a.Key == "data-uptime" {
					uptimeCount++
					raw = a.Val
				}
			}
			if id == "jmsState" {
				count++
				m := realtekUptimeValue.FindStringSubmatch(strings.ToLower(strings.TrimSpace(raw)))
				if idCount != 1 || uptimeCount != 1 || m == nil {
					parseErr = endpointError("invalid Realtek dashboard uptime source")
				} else {
					v := make([]int64, 4)
					for i := range v {
						v[i], err = strconv.ParseInt(m[i+1], 10, 64)
						if err != nil {
							parseErr = endpointError("invalid Realtek dashboard uptime")
						}
					}
					if v[1] >= 24 || v[2] >= 60 || v[3] >= 60 {
						parseErr = endpointError("invalid Realtek dashboard uptime range")
					}
					seconds = v[0]*86400 + v[1]*3600 + v[2]*60 + v[3]
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if count > 1 {
		return 0, false, endpointError("ambiguous Realtek dashboard uptime sources")
	}
	if parseErr != nil {
		return 0, false, parseErr
	}
	return seconds, count == 1, nil
}
