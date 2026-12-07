package deviceactions

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var realtekUptimeValue = regexp.MustCompile(`^([0-9]{1,12})days?:([0-9]{1,2})h:([0-9]{1,2})m:([0-9]{1,2})s$`)

// Read audited status sources only. Cookie variants may POST their login
// form; no reboot, settings or factory-reset command is sent here.
func uptimeRealtek(ctx context.Context, req RebootRequest, scheme Scheme) (int64, bool, error) {
	session, err := newRealtekWebSession(req, scheme)
	if err != nil {
		return 0, false, err
	}
	defer session.client.CloseIdleConnections()
	for _, path := range []string{"/status.htm", "/skb_status.htm", "/asp/status.asp"} {
		resp, body, page, err := session.get(ctx, path)
		if err != nil {
			return 0, false, err
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return 0, false, authError("Realtek uptime web authentication denied")
		}
		if resp.StatusCode == http.StatusNotFound {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return 0, false, endpointError(fmt.Sprintf("Realtek uptime GET %s HTTP %d", page.String(), resp.StatusCode) + realtekLocationDiagnostic(resp.Header.Get("Location")))
		}
		if page.Path == "/asp/status.asp" {
			return parseRealtekMCRUptime(body, resp.Header.Get("Content-Type"))
		}
		if page.Path == "/skb_status.htm" {
			return parseRealtekSKBUptime(body)
		}
		seconds, ok, err := parseRealtekStatusUptime(body)
		if err != nil || ok {
			return seconds, ok, err
		}
	}
	return 0, false, nil
}

// Require one actual table row labelled Uptime and its adjacent visible value.
// Numbers in scripts, comments, clocks, text paragraphs and other rows do not count.
func parseRealtekStatusUptime(body []byte) (int64, bool, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return 0, false, endpointError("invalid Realtek status HTML")
	}
	var seconds int64
	count := 0
	var parseErr error
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "template" || realtekHiddenNode(n)) {
			return
		}
		if n.Type == html.ElementNode && n.Data == "tr" {
			var cells []*html.Node
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
					cells = append(cells, c)
				}
			}
			if len(cells) == 2 && strings.EqualFold(strings.TrimSpace(realtekVisibleText(cells[0])), "Uptime") {
				count++
				raw := strings.ToLower(strings.Join(strings.Fields(realtekVisibleText(cells[1])), ""))
				m := realtekUptimeValue.FindStringSubmatch(raw)
				if m == nil {
					parseErr = endpointError("unsupported Realtek uptime value")
					return
				}
				v := make([]int64, 4)
				for i := range v {
					v[i], err = strconv.ParseInt(m[i+1], 10, 64)
					if err != nil {
						parseErr = endpointError("invalid Realtek uptime value")
						return
					}
				}
				if v[1] >= 24 || v[2] >= 60 || v[3] >= 60 {
					parseErr = endpointError("invalid Realtek uptime component range")
					return
				}
				seconds = v[0]*86400 + v[1]*3600 + v[2]*60 + v[3]
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if count > 1 {
		return 0, false, endpointError("ambiguous Realtek uptime rows")
	}
	if parseErr != nil {
		return 0, false, parseErr
	}
	return seconds, count == 1, nil
}

func realtekHiddenNode(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key == "hidden" {
			return true
		}
		if a.Key == "style" {
			s := strings.ToLower(strings.Join(strings.Fields(a.Val), ""))
			if strings.Contains(s, "display:none") || strings.Contains(s, "visibility:hidden") {
				return true
			}
		}
	}
	return false
}

func realtekVisibleText(n *html.Node) string {
	if n.Type == html.CommentNode {
		return ""
	}
	if n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style" || n.Data == "template" || realtekHiddenNode(n)) {
		return ""
	}
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(realtekVisibleText(c))
	}
	return b.String()
}
