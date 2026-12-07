package deviceactions

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"golang.org/x/net/html"
)

// The DOM parser may coalesce duplicate attributes. Check the original
// tokens before relying on the parsed uptime source as reboot evidence.
func validateRealtekUptimeSource(body []byte, marker, valueAttr string) error {
	z := html.NewTokenizer(bytes.NewReader(body))
	templateDepth := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			if errors.Is(z.Err(), io.EOF) {
				return nil
			}
			return endpointError("invalid Realtek status markup")
		case html.EndTagToken:
			if z.Token().Data == "template" && templateDepth > 0 {
				templateDepth--
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			raw := string(z.Raw())
			t := z.Token()
			if t.Data == "template" {
				templateDepth++
				continue
			}
			if templateDepth > 0 {
				continue
			}
			matched := false
			for _, a := range t.Attr {
				matched = matched || a.Key == "id" && a.Val == marker
			}
			if !matched && strings.Contains(raw, marker) {
				// The tokenizer can retain the other of two conflicting IDs.
				matched = true
			}
			if !matched {
				continue
			}
			counts := realtekRawAttributeCounts(raw)
			if counts["id"] > 1 || (valueAttr != "" && counts[valueAttr] > 1) {
				return endpointError("ambiguous Realtek uptime attributes")
			}
		}
	}
}

// Count source attribute names without interpreting text inside values.
func realtekRawAttributeCounts(raw string) map[string]int {
	counts := map[string]int{}
	space := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' }
	delimiter := func(c byte) bool { return space(c) || c == '=' || c == '>' || c == '/' }
	i := 1 // start tag's opening '<'
	for i < len(raw) && !delimiter(raw[i]) {
		i++
	}
	for i < len(raw) {
		for i < len(raw) && (space(raw[i]) || raw[i] == '/') {
			i++
		}
		if i == len(raw) || raw[i] == '>' {
			break
		}
		first := i
		for i < len(raw) && !delimiter(raw[i]) {
			i++
		}
		if i == first {
			i++
			continue
		}
		counts[strings.ToLower(raw[first:i])]++
		for i < len(raw) && space(raw[i]) {
			i++
		}
		if i == len(raw) || raw[i] != '=' {
			continue
		}
		i++
		for i < len(raw) && space(raw[i]) {
			i++
		}
		if i < len(raw) && (raw[i] == '"' || raw[i] == '\'') {
			quote := raw[i]
			i++
			for i < len(raw) && raw[i] != quote {
				i++
			}
			if i < len(raw) {
				i++
			}
		} else {
			for i < len(raw) && !space(raw[i]) && raw[i] != '>' {
				i++
			}
		}
	}
	return counts
}
