package pingx

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func ProbeICMPv4Windows(ipStr string, timeout time.Duration) (int, error) {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return 0, &net.AddrError{Err: "invalid ip", Addr: ipStr}
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return 0, &net.AddrError{Err: "not ipv4", Addr: ipStr}
	}
	h, err := icmpCreateFile()
	if err != nil {
		return 0, err
	}
	defer icmpClose(h)
	ip32 := binary.LittleEndian.Uint32(ip4)
	return icmpSendEcho(h, ip32, timeout)
}

func ProbeTCPConn(ipStr string, port int, timeout time.Duration) (int, error) {
	start := time.Now()
	c, err := net.DialTimeout("tcp", net.JoinHostPort(ipStr, itoa(port)), timeout)
	if err != nil {
		return 0, err
	}
	_ = c.Close()
	return int(time.Since(start).Milliseconds()), nil
}

// ProbeHTTPURL performs a bounded HTTP reachability probe tied to the managed
// device IP. Contract:
//   - empty URL => http://<device-ip>/
//   - /path     => http://<device-ip>/path
//   - absolute http(s) URL may use {ip}; after expansion its host MUST equal the
//     managed device IP. Redirects are not followed to avoid probing another host.
//
// Any valid HTTP response proves HTTP reachability, regardless of status code.
func ProbeHTTPURL(ipStr, rawURL string, timeout time.Duration) (int, error) {
	target, err := resolveHTTPProbeURL(ipStr, rawURL)
	if err != nil {
		return 0, err
	}
	transport := &http.Transport{
		Proxy:           nil,
		DialContext:     (&net.Dialer{Timeout: timeout}).DialContext,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}
	client := &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse },
	}
	start := time.Now()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return int(time.Since(start).Milliseconds()), nil
}

func resolveHTTPProbeURL(ipStr, raw string) (string, error) {
	if net.ParseIP(ipStr) == nil {
		return "", errors.New("invalid device ip")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "http://" + net.JoinHostPort(ipStr, "80") + "/", nil
	}
	if strings.HasPrefix(raw, "/") {
		return "http://" + net.JoinHostPort(ipStr, "80") + raw, nil
	}
	raw = strings.ReplaceAll(raw, "{ip}", ipStr)
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("http probe url must use http or https")
	}
	host := u.Hostname()
	if host == "" || !strings.EqualFold(host, ipStr) {
		return "", errors.New("http probe url host must match managed device ip or use {ip}")
	}
	return u.String(), nil
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	b := make([]byte, 0, 6)
	n := v
	var tmp [16]byte
	i := 0
	for n > 0 {
		tmp[i] = byte('0' + (n % 10))
		i++
		n /= 10
	}
	for j := i - 1; j >= 0; j-- {
		b = append(b, tmp[j])
	}
	return string(b)
}

var probeICMP = ProbeICMPv4Windows
var probeTCP = ProbeTCPConn
var probeHTTP = ProbeHTTPURL

// ExecuteProbePolicy runs the configured reachability methods in priority order.
func ExecuteProbePolicy(ip string, policy ProbePolicy, timeout time.Duration) (ProbeType, bool, int, string) {
	return ExecuteProbePolicyWithGate(ip, policy, timeout, nil)
}

// ExecuteProbePolicyWithGate is identical to ExecuteProbePolicy, but calls gate
// before every actual network attempt. Returning false aborts the sequence.
// The engine uses this hook to enforce the global MaxProbesPerSecond limit over
// ICMP, every TCP port, and HTTP attempts (not merely device cycles).
func ExecuteProbePolicyWithGate(ip string, policy ProbePolicy, timeout time.Duration, gate func() bool) (ProbeType, bool, int, string) {
	allow := func() bool { return gate == nil || gate() }
	lastType := ProbeICMP
	lastErr := "no probe enabled"

	if policy.ICMPEnabled {
		if !allow() {
			return ProbeICMP, false, 0, "probe cancelled"
		}
		lastType = ProbeICMP
		lat, err := probeICMP(ip, timeout)
		if err == nil {
			return ProbeICMP, true, lat, ""
		}
		lastErr = err.Error()
	}

	if policy.TCPEnabled {
		for _, port := range policy.TCPPorts {
			if port <= 0 || port > 65535 {
				continue
			}
			if !allow() {
				return ProbeTCP, false, 0, "probe cancelled"
			}
			lastType = ProbeTCP
			lat, err := probeTCP(ip, port, timeout)
			if err == nil {
				return ProbeTCP, true, lat, ""
			}
			lastErr = err.Error()
		}
	}

	if policy.HTTPEnabled {
		if !allow() {
			return ProbeHTTP, false, 0, "probe cancelled"
		}
		lastType = ProbeHTTP
		httpTimeout := timeout
		if policy.HTTPTimeoutMs > 0 {
			httpTimeout = time.Duration(policy.HTTPTimeoutMs) * time.Millisecond
		}
		lat, err := probeHTTP(ip, policy.HTTPURL, httpTimeout)
		if err == nil {
			return ProbeHTTP, true, lat, ""
		}
		lastErr = err.Error()
	}

	return lastType, false, 0, lastErr
}
