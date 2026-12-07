package discovery

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Silent Fingerprint V2 deliberately separates evidence collection from
// classification. A model/firmware value is only returned when it is present
// in collected evidence; the classifier never invents a model from a device
// family.

const (
	fingerprintHTTPTimeout = 1200 * time.Millisecond
	fingerprintTCPTimeout  = 550 * time.Millisecond
	fingerprintBodyLimit   = 128 * 1024
	fingerprintBannerLimit = 2048
)

type FPEvidence struct {
	Source    string `json:"source"`
	Kind      string `json:"kind"`
	Value     string `json:"value"`
	Candidate string `json:"candidate,omitempty"`
	Weight    int    `json:"weight,omitempty"`
}

type FPService struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	State    string `json:"state"`
	Detail   string `json:"detail,omitempty"`
}

type FPResult struct {
	// Legacy fields kept for existing Core-X scan/onboarding behavior.
	Type     string `json:"type"`
	Model    string `json:"model,omitempty"`
	Accuracy int    `json:"accuracy"`
	Source   string `json:"source,omitempty"`
	Banner   string `json:"banner,omitempty"`

	// V2 fields.
	Vendor     string       `json:"vendor,omitempty"`
	Family     string       `json:"family,omitempty"`
	Firmware   string       `json:"firmware,omitempty"`
	Confidence int          `json:"confidence"`
	Evidence   []FPEvidence `json:"evidence,omitempty"`
	Services   []FPService  `json:"services,omitempty"`
}

type httpFingerprintProbe struct {
	Source     string
	StatusCode int
	Server     string
	Auth       string
	Location   string
	Title      string
	Body       string
	Err        string
}

type fpCandidate struct {
	Type   string
	Vendor string
	Family string
	Score  int
}

type fpCollector struct {
	mu       sync.Mutex
	evidence []FPEvidence
	services []FPService
	texts    []string
}

func (c *fpCollector) addEvidence(e FPEvidence) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, existing := range c.evidence {
		if existing.Source == e.Source && existing.Kind == e.Kind && existing.Value == e.Value && existing.Candidate == e.Candidate {
			return
		}
	}
	c.evidence = append(c.evidence, e)
}

func (c *fpCollector) addService(s FPService) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, existing := range c.services {
		if existing.Protocol == s.Protocol && existing.Port == s.Port {
			return
		}
	}
	c.services = append(c.services, s)
}

func (c *fpCollector) addText(source, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.texts = append(c.texts, source+"\n"+text)
}

var htmlTitleRE = regexp.MustCompile(`(?is)<title[^>]*>\s*(.*?)\s*</title>`)
var htmlTagRE = regexp.MustCompile(`(?s)<[^>]+>`)
var whitespaceRE = regexp.MustCompile(`\s+`)
var explicitModelRE = regexp.MustCompile(`(?i)(?:device\s+model|model|product\s*name)\s*[:=]\s*([A-Za-z0-9][A-Za-z0-9._ /+-]{1,48})`)
var localModelTokenRE = regexp.MustCompile(`(?i)\b(?:KT[- ]?\d+[A-Z0-9-]*|SK[- ]?(?:SMART|\d+[A-Z0-9-]*)|LG[- ]?\d+[A-Z0-9-]*)\b`)
var explicitFirmwareRE = regexp.MustCompile(`(?i)(?:firmware(?:\s+version)?|software\s+version|routeros\s+version|openwrt\s+version)\s*[:=]\s*([A-Za-z0-9][A-Za-z0-9._+()/-]{1,48})`)

func compactText(v string, max int) string {
	v = strings.TrimSpace(whitespaceRE.ReplaceAllString(v, " "))
	if len(v) > max {
		return v[:max]
	}
	return v
}

func htmlTitle(body string) string {
	m := htmlTitleRE.FindStringSubmatch(body)
	if len(m) < 2 {
		return ""
	}
	return compactText(htmlTagRE.ReplaceAllString(m[1], " "), 180)
}

func httpFingerprintClient() *http.Client {
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			// Fingerprinting is a read-only local-network probe. Device UIs commonly
			// use self-signed certificates; accepting them here does not assert
			// identity and the classification still requires independent evidence.
			InsecureSkipVerify: true, // #nosec G402 -- intentional for fingerprint probing only.
		},
		DialContext: (&net.Dialer{Timeout: fingerprintTCPTimeout}).DialContext,
	}
	return &http.Client{
		Timeout:   fingerprintHTTPTimeout,
		Transport: tr,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// Never follow redirects during fingerprinting. This prevents a device
			// page from turning a LAN scan into a request to another host.
			return http.ErrUseLastResponse
		},
	}
}

func fpHTTPProbe(ip, scheme string, port int) httpFingerprintProbe {
	source := scheme
	if port != 80 && port != 443 {
		source += ":" + strconv.Itoa(port)
	}
	p := httpFingerprintProbe{Source: source}

	host := net.JoinHostPort(ip, strconv.Itoa(port))
	url := fmt.Sprintf("%s://%s/", scheme, host)
	resp, err := httpFingerprintClient().Get(url)
	if err != nil {
		p.Err = err.Error()
		return p
	}
	defer resp.Body.Close()

	p.StatusCode = resp.StatusCode
	p.Server = compactText(resp.Header.Get("Server"), 180)
	p.Auth = compactText(resp.Header.Get("WWW-Authenticate"), 240)
	p.Location = compactText(resp.Header.Get("Location"), 240)

	limited := io.LimitReader(resp.Body, fingerprintBodyLimit+1)
	body, _ := io.ReadAll(limited)
	if len(body) > fingerprintBodyLimit {
		body = body[:fingerprintBodyLimit]
	}
	p.Body = string(body)
	p.Title = htmlTitle(p.Body)
	return p
}

func fpSSHProbe(ip string) (string, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "22"), fingerprintTCPTimeout)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(fingerprintTCPTimeout))

	buf := make([]byte, 512)
	n, err := conn.Read(buf)
	if n <= 0 {
		return "", err
	}
	return compactText(string(buf[:n]), 400), nil
}

func fpTCPProbe(ip string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), fingerprintTCPTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func addHTTPProbeEvidence(c *fpCollector, p httpFingerprintProbe) {
	if p.StatusCode == 0 {
		return
	}
	c.addService(FPService{Protocol: p.Source, Port: func() int {
		if strings.HasPrefix(p.Source, "https") {
			if strings.Contains(p.Source, ":") {
				if n, err := strconv.Atoi(strings.TrimPrefix(p.Source, "https:")); err == nil {
					return n
				}
			}
			return 443
		}
		if strings.Contains(p.Source, ":") {
			if n, err := strconv.Atoi(strings.TrimPrefix(p.Source, "http:")); err == nil {
				return n
			}
		}
		return 80
	}(), State: "open", Detail: "HTTP " + strconv.Itoa(p.StatusCode)})

	if p.Server != "" {
		c.addEvidence(FPEvidence{Source: p.Source, Kind: "http_header", Value: "Server: " + p.Server})
	}
	if p.Auth != "" {
		c.addEvidence(FPEvidence{Source: p.Source, Kind: "http_header", Value: "WWW-Authenticate: " + p.Auth})
	}
	if p.Location != "" {
		c.addEvidence(FPEvidence{Source: p.Source, Kind: "http_header", Value: "Location: " + p.Location})
	}
	if p.Title != "" {
		c.addEvidence(FPEvidence{Source: p.Source, Kind: "title", Value: p.Title})
	}
	c.addText(p.Source, strings.Join([]string{p.Server, p.Auth, p.Location, p.Title, p.Body}, "\n"))
}

func addRuleEvidence(c *fpCollector, source, text, candidate, marker, kind string, weight int) {
	if strings.Contains(strings.ToLower(text), strings.ToLower(marker)) {
		c.addEvidence(FPEvidence{Source: source, Kind: kind, Value: marker, Candidate: candidate, Weight: weight})
	}
}

func applyFingerprintRules(c *fpCollector) {
	c.mu.Lock()
	texts := append([]string(nil), c.texts...)
	services := append([]FPService(nil), c.services...)
	c.mu.Unlock()

	for _, entry := range texts {
		parts := strings.SplitN(entry, "\n", 2)
		source := parts[0]
		text := ""
		if len(parts) == 2 {
			text = parts[1]
		}
		// DD-WRT
		addRuleEvidence(c, source, text, "ddwrt", "dd-wrt", "marker", 60)
		addRuleEvidence(c, source, text, "ddwrt", `realm="dd-wrt"`, "marker", 55)
		addRuleEvidence(c, source, text, "ddwrt", "wl_basic.asp", "marker", 40)
		addRuleEvidence(c, source, text, "ddwrt", "apply.cgi", "marker", 12)

		// OpenWrt/LuCI
		addRuleEvidence(c, source, text, "openwrt", "openwrt", "marker", 60)
		addRuleEvidence(c, source, text, "openwrt", "/cgi-bin/luci", "marker", 55)
		addRuleEvidence(c, source, text, "openwrt", "luci-static", "marker", 40)
		addRuleEvidence(c, source, text, "openwrt", "powered by luci", "marker", 50)
		addRuleEvidence(c, source, text, "openwrt", "uhttpd", "marker", 20)

		// Ubiquiti/AirOS
		addRuleEvidence(c, source, text, "ubnt", "ubiquiti", "marker", 65)
		addRuleEvidence(c, source, text, "ubnt", "airos", "marker", 60)
		addRuleEvidence(c, source, text, "ubnt", "ubnt", "marker", 50)
		addRuleEvidence(c, source, text, "ubnt", "airmax", "marker", 35)
		addRuleEvidence(c, source, text, "ubnt", "unifi", "marker", 45)

		// Realtek SDK
		addRuleEvidence(c, source, text, "realtek", "realtek", "marker", 60)
		addRuleEvidence(c, source, text, "realtek", "/boafrm/formdevice", "marker", 55)
		addRuleEvidence(c, source, text, "realtek", "/boafrm/formreboot", "marker", 55)
		addRuleEvidence(c, source, text, "realtek", "rtl", "marker", 18)

		// MikroTik/RouterOS
		addRuleEvidence(c, source, text, "mikrotik", "mikrotik", "marker", 65)
		addRuleEvidence(c, source, text, "mikrotik", "routeros", "marker", 65)
		addRuleEvidence(c, source, text, "mikrotik", "routerboard", "marker", 55)

		// Cisco. Keep IOS alone weak because the token is otherwise ambiguous.
		addRuleEvidence(c, source, text, "cisco", "cisco", "marker", 65)
		addRuleEvidence(c, source, text, "cisco", "cisco ios", "marker", 70)
	}

	for _, s := range services {
		switch s.Port {
		case 8291:
			c.addEvidence(FPEvidence{Source: "tcp", Kind: "service", Value: "tcp/8291 open", Candidate: "mikrotik", Weight: 25})
		case 8728:
			c.addEvidence(FPEvidence{Source: "tcp", Kind: "service", Value: "tcp/8728 open", Candidate: "mikrotik", Weight: 20})
		}
	}
}

func candidateDefinition(key string) fpCandidate {
	switch key {
	case "ddwrt":
		return fpCandidate{Type: "DD-WRT", Vendor: "", Family: "DD-WRT"}
	case "openwrt":
		return fpCandidate{Type: "OpenWRT-LuCI", Vendor: "", Family: "OpenWrt/LuCI"}
	case "ubnt":
		return fpCandidate{Type: "Ubiquiti-AirOS", Vendor: "Ubiquiti", Family: "AirOS"}
	case "realtek":
		return fpCandidate{Type: "Realtek-SDK", Vendor: "Realtek", Family: "Realtek SDK"}
	case "mikrotik":
		return fpCandidate{Type: "MikroTik", Vendor: "MikroTik", Family: "RouterOS"}
	case "cisco":
		return fpCandidate{Type: "Cisco", Vendor: "Cisco", Family: "Cisco"}
	default:
		return fpCandidate{Type: "Unknown"}
	}
}

func scoreCandidates(evidence []FPEvidence) (fpCandidate, string, int, int) {
	// The same fact observed on HTTP/80, HTTPS/443 and HTTP/8080 is still one
	// fact. Count each candidate/kind/value at its strongest weight only so weak
	// repeated evidence cannot become a false high-confidence classification.
	facts := map[string]int{}
	for _, e := range evidence {
		if e.Candidate == "" || e.Weight <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(e.Candidate)) + "|" + strings.ToLower(strings.TrimSpace(e.Kind)) + "|" + strings.ToLower(strings.TrimSpace(e.Value))
		if e.Weight > facts[key] {
			facts[key] = e.Weight
		}
	}
	scores := map[string]int{}
	for key, weight := range facts {
		candidate := strings.SplitN(key, "|", 2)[0]
		scores[candidate] += weight
	}
	if len(scores) == 0 {
		return candidateDefinition(""), "", 0, 0
	}
	type pair struct {
		key   string
		score int
	}
	arr := make([]pair, 0, len(scores))
	for k, v := range scores {
		arr = append(arr, pair{k, v})
	}
	sort.Slice(arr, func(i, j int) bool {
		if arr[i].score == arr[j].score {
			return arr[i].key < arr[j].key
		}
		return arr[i].score > arr[j].score
	})
	second := 0
	if len(arr) > 1 {
		second = arr[1].score
	}
	winner := arr[0]
	// Zero-guess rule: one weak marker or ambiguous candidates remain Unknown.
	if winner.score < 50 || winner.score-second < 15 {
		return candidateDefinition(""), "", winner.score, second
	}
	c := candidateDefinition(winner.key)
	c.Score = winner.score
	return c, winner.key, winner.score, second
}

func trimObservedModelBoundary(v string) string {
	v = strings.TrimSpace(v)
	lower := strings.ToLower(v)
	// explicitModelRE intentionally accepts human-readable model strings. Stop
	// before a following identity label when multiple fields share one line, e.g.
	// "Model: KT708H Firmware Version: 1.2.3".
	boundaries := []string{
		" firmware version", " firmware:", " firmware=",
		" software version", " software:", " software=",
		" routeros version", " openwrt version",
	}
	cut := len(v)
	for _, b := range boundaries {
		if i := strings.Index(lower, b); i >= 0 && i < cut {
			cut = i
		}
	}
	return strings.TrimSpace(v[:cut])
}

func extractObservedIdentityWithSource(texts []string) (model, modelSource, firmware, firmwareSource string) {
	for _, entry := range texts {
		parts := strings.SplitN(entry, "\n", 2)
		source := "observed"
		text := entry
		if len(parts) == 2 {
			source = parts[0]
			text = parts[1]
		}
		if model == "" {
			if m := explicitModelRE.FindStringSubmatch(text); len(m) > 1 {
				model = compactText(trimObservedModelBoundary(strings.Trim(m[1], `"'<>`)), 64)
				modelSource = source
			} else if m := localModelTokenRE.FindString(text); m != "" {
				model = compactText(m, 64)
				modelSource = source
			}
		}
		if firmware == "" {
			if m := explicitFirmwareRE.FindStringSubmatch(text); len(m) > 1 {
				firmware = compactText(strings.Trim(m[1], `"'<>`), 64)
				firmwareSource = source
			}
		}
		if model != "" && firmware != "" {
			break
		}
	}
	return model, modelSource, firmware, firmwareSource
}

func extractObservedIdentity(texts []string) (model, firmware string) {
	model, _, firmware, _ = extractObservedIdentityWithSource(texts)
	return model, firmware
}

func resultSources(evidence []FPEvidence, winner string) string {
	seen := map[string]bool{}
	var out []string
	for _, e := range evidence {
		if winner != "" && e.Candidate != winner {
			continue
		}
		if e.Source != "" && !seen[e.Source] {
			seen[e.Source] = true
			out = append(out, e.Source)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "+")
}

func resultBanner(evidence []FPEvidence) string {
	var parts []string
	for _, e := range evidence {
		if e.Kind == "title" || e.Kind == "http_header" || e.Kind == "ssh_banner" || e.Kind == "model" || e.Kind == "firmware" {
			parts = append(parts, e.Source+": "+e.Value)
		}
		if len(parts) >= 8 {
			break
		}
	}
	return compactText(strings.Join(parts, " | "), fingerprintBannerLimit)
}

// DetectFingerprintV2 probes a single ARP-resolved device. It does not discover
// hosts and it never adds devices to inventory; Scan remains responsible for the
// local-L2 search lifecycle.
func DetectFingerprintV2(ip, mac string) FPResult {
	_ = mac // Reserved for a future authoritative local OUI database; never guess from prefixes.
	collector := &fpCollector{}

	var wg sync.WaitGroup
	for _, target := range []struct {
		scheme string
		port   int
	}{{"http", 80}, {"https", 443}, {"http", 8080}} {
		target := target
		wg.Add(1)
		go func() {
			defer wg.Done()
			addHTTPProbeEvidence(collector, fpHTTPProbe(ip, target.scheme, target.port))
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		if banner, err := fpSSHProbe(ip); err == nil && banner != "" {
			collector.addService(FPService{Protocol: "ssh", Port: 22, State: "open", Detail: banner})
			collector.addEvidence(FPEvidence{Source: "ssh", Kind: "ssh_banner", Value: banner})
			collector.addText("ssh", banner)
		}
	}()

	for _, port := range []int{23, 8291, 8728} {
		port := port
		wg.Add(1)
		go func() {
			defer wg.Done()
			if fpTCPProbe(ip, port) {
				collector.addService(FPService{Protocol: "tcp", Port: port, State: "open"})
			}
		}()
	}
	wg.Wait()

	applyFingerprintRules(collector)

	collector.mu.Lock()
	evidence := append([]FPEvidence(nil), collector.evidence...)
	services := append([]FPService(nil), collector.services...)
	texts := append([]string(nil), collector.texts...)
	collector.mu.Unlock()

	model, modelSource, firmware, firmwareSource := extractObservedIdentityWithSource(texts)
	if model != "" {
		evidence = append(evidence, FPEvidence{Source: modelSource, Kind: "model", Value: model})
	}
	if firmware != "" {
		evidence = append(evidence, FPEvidence{Source: firmwareSource, Kind: "firmware", Value: firmware})
	}

	sort.Slice(evidence, func(i, j int) bool {
		if evidence[i].Source != evidence[j].Source {
			return evidence[i].Source < evidence[j].Source
		}
		if evidence[i].Kind != evidence[j].Kind {
			return evidence[i].Kind < evidence[j].Kind
		}
		if evidence[i].Candidate != evidence[j].Candidate {
			return evidence[i].Candidate < evidence[j].Candidate
		}
		return evidence[i].Value < evidence[j].Value
	})

	candidate, winner, topScore, _ := scoreCandidates(evidence)
	confidence := topScore
	if confidence > 100 {
		confidence = 100
	}
	if candidate.Type == "Unknown" {
		confidence = 0
	}

	sort.Slice(services, func(i, j int) bool {
		if services[i].Port == services[j].Port {
			return services[i].Protocol < services[j].Protocol
		}
		return services[i].Port < services[j].Port
	})

	return FPResult{
		Type:       candidate.Type,
		Model:      model,
		Accuracy:   confidence,
		Source:     resultSources(evidence, winner),
		Banner:     resultBanner(evidence),
		Vendor:     candidate.Vendor,
		Family:     candidate.Family,
		Firmware:   firmware,
		Confidence: confidence,
		Evidence:   evidence,
		Services:   services,
	}
}

// DetectFingerprint is kept as a compatibility wrapper for callers/tests that
// predate Silent Fingerprint V2.
func DetectFingerprint(ip string) FPResult {
	return DetectFingerprintV2(ip, "")
}

// Legacy helper names are retained for source compatibility, but now close
// connections/bodies and use bounded reads.
func fpHTTP(ip string) (string, error) {
	p := fpHTTPProbe(ip, "http", 80)
	if p.StatusCode == 0 {
		return "", nil
	}
	return p.Body, nil
}

func fpSSH(ip string) string {
	banner, _ := fpSSHProbe(ip)
	return banner
}
