package deviceactions

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultRouterOSAPIPort  = 8728
	maxRouterOSAPIWordBytes = 16 << 20
)

// MikroTikInterfaceCounter is a read-only RouterOS interface counter snapshot.
// It intentionally contains only fields required by Traffic Monitoring.
type MikroTikInterfaceCounter struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Running bool   `json:"running"`
	RXBytes uint64 `json:"rx_bytes"`
	TXBytes uint64 `json:"tx_bytes"`
}

// RouterOSAPIConfig defines the native RouterOS API endpoint used by Traffic
// Monitoring. This collector speaks only the RouterOS API protocol over TCP.
// It does not use web management, SSH, certificates, or automatic fallback
// to another management transport.
type RouterOSAPIConfig struct {
	IP       string
	Port     int
	Username string
	Password string
}

type routerOSAPISentence []string

type routerOSAPIConn struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
}

func encodeRouterOSWordLength(n int) ([]byte, error) {
	if n < 0 {
		return nil, errors.New("negative RouterOS API word length")
	}
	if n > maxRouterOSAPIWordBytes {
		return nil, fmt.Errorf("RouterOS API word exceeds %d bytes", maxRouterOSAPIWordBytes)
	}
	u := uint64(n)
	switch {
	case u < 0x80:
		return []byte{byte(u)}, nil
	case u < 0x4000:
		u |= 0x8000
		return []byte{byte(u >> 8), byte(u)}, nil
	case u < 0x200000:
		u |= 0xC00000
		return []byte{byte(u >> 16), byte(u >> 8), byte(u)}, nil
	case u < 0x10000000:
		u |= 0xE0000000
		return []byte{byte(u >> 24), byte(u >> 16), byte(u >> 8), byte(u)}, nil
	case u <= 0xFFFFFFFF:
		return []byte{0xF0, byte(u >> 24), byte(u >> 16), byte(u >> 8), byte(u)}, nil
	default:
		return nil, errors.New("RouterOS API word too large")
	}
}

func decodeRouterOSWordLength(r *bufio.Reader) (int, error) {
	b0, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	var n uint64
	switch {
	case b0 < 0x80:
		n = uint64(b0)
	case b0 < 0xC0:
		b1, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		n = uint64(b0&0x3F)<<8 | uint64(b1)
	case b0 < 0xE0:
		b := make([]byte, 2)
		if _, err := io.ReadFull(r, b); err != nil {
			return 0, err
		}
		n = uint64(b0&0x1F)<<16 | uint64(b[0])<<8 | uint64(b[1])
	case b0 < 0xF0:
		b := make([]byte, 3)
		if _, err := io.ReadFull(r, b); err != nil {
			return 0, err
		}
		n = uint64(b0&0x0F)<<24 | uint64(b[0])<<16 | uint64(b[1])<<8 | uint64(b[2])
	case b0 == 0xF0:
		b := make([]byte, 4)
		if _, err := io.ReadFull(r, b); err != nil {
			return 0, err
		}
		n = uint64(b[0])<<24 | uint64(b[1])<<16 | uint64(b[2])<<8 | uint64(b[3])
	default:
		return 0, fmt.Errorf("unsupported RouterOS API control byte 0x%02x", b0)
	}
	if n > maxRouterOSAPIWordBytes {
		return 0, fmt.Errorf("RouterOS API word exceeds %d bytes", maxRouterOSAPIWordBytes)
	}
	return int(n), nil
}

func (c *routerOSAPIConn) writeSentence(words ...string) error {
	for _, word := range words {
		prefix, err := encodeRouterOSWordLength(len(word))
		if err != nil {
			return err
		}
		if _, err := c.w.Write(prefix); err != nil {
			return err
		}
		if _, err := c.w.WriteString(word); err != nil {
			return err
		}
	}
	if err := c.w.WriteByte(0); err != nil {
		return err
	}
	return c.w.Flush()
}

func (c *routerOSAPIConn) readSentence() (routerOSAPISentence, error) {
	words := routerOSAPISentence{}
	for {
		n, err := decodeRouterOSWordLength(c.r)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return words, nil
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(c.r, buf); err != nil {
			return nil, err
		}
		words = append(words, string(buf))
	}
}

func routerOSAttrs(s routerOSAPISentence) map[string]string {
	out := map[string]string{}
	for _, word := range s {
		if !strings.HasPrefix(word, "=") {
			continue
		}
		body := word[1:]
		idx := strings.IndexByte(body, '=')
		if idx < 0 {
			out[body] = ""
			continue
		}
		out[body[:idx]] = body[idx+1:]
	}
	return out
}

func routerOSTrapError(s routerOSAPISentence) error {
	attrs := routerOSAttrs(s)
	msg := strings.TrimSpace(attrs["message"])
	if msg == "" {
		msg = "RouterOS API command failed"
	}
	return errors.New(msg)
}

func (c *routerOSAPIConn) command(words ...string) ([]map[string]string, error) {
	if err := c.writeSentence(words...); err != nil {
		return nil, err
	}
	rows := []map[string]string{}
	for {
		s, err := c.readSentence()
		if err != nil {
			return nil, err
		}
		if len(s) == 0 {
			continue
		}
		switch s[0] {
		case "!re":
			rows = append(rows, routerOSAttrs(s))
		case "!done", "!empty":
			return rows, nil
		case "!trap":
			return nil, routerOSTrapError(s)
		case "!fatal":
			return nil, fmt.Errorf("RouterOS API fatal: %w", routerOSTrapError(s))
		default:
			return nil, fmt.Errorf("unexpected RouterOS API reply %q", s[0])
		}
	}
}

func (c *routerOSAPIConn) login(username, password string) error {
	if err := c.writeSentence("/login", "=name="+username, "=password="+password); err != nil {
		return err
	}
	for {
		s, err := c.readSentence()
		if err != nil {
			return err
		}
		if len(s) == 0 {
			continue
		}
		switch s[0] {
		case "!done":
			attrs := routerOSAttrs(s)
			challenge := strings.TrimSpace(attrs["ret"])
			if challenge == "" {
				return nil
			}
			// Legacy pre-v6.43 challenge/response compatibility.
			challengeBytes, err := hex.DecodeString(challenge)
			if err != nil {
				return errors.New("invalid RouterOS API login challenge")
			}
			h := md5.New() // RouterOS legacy login algorithm.
			h.Write([]byte{0})
			h.Write([]byte(password))
			h.Write(challengeBytes)
			response := "00" + hex.EncodeToString(h.Sum(nil))
			rows, err := c.command("/login", "=name="+username, "=response="+response)
			_ = rows
			return err
		case "!trap", "!fatal":
			return authError(routerOSTrapError(s).Error())
		default:
			return fmt.Errorf("unexpected RouterOS API login reply %q", s[0])
		}
	}
}

func deadlineFromContext(ctx context.Context, fallback time.Duration) time.Time {
	limit := time.Now().Add(fallback)
	if d, ok := ctx.Deadline(); ok && d.Before(limit) {
		return d
	}
	return limit
}

func dialRouterOSAPI(ctx context.Context, cfg RouterOSAPIConfig) (*routerOSAPIConn, error) {
	ip := strings.TrimSpace(cfg.IP)
	if ip == "" {
		return nil, errors.New("managed device has no IPv4 address")
	}
	port := cfg.Port
	if port == 0 {
		port = DefaultRouterOSAPIPort
	}
	if port < 1 || port > 65535 {
		return nil, errors.New("invalid RouterOS API port")
	}

	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return nil, transportError(err)
	}
	if err := conn.SetDeadline(deadlineFromContext(ctx, 12*time.Second)); err != nil {
		_ = conn.Close()
		return nil, transportError(err)
	}
	return &routerOSAPIConn{conn: conn, r: bufio.NewReader(conn), w: bufio.NewWriter(conn)}, nil
}

func parseRouterOSUint(v string) uint64 {
	n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
	return n
}

func parseRouterOSBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "1":
		return true
	default:
		return false
	}
}

// MikroTikAPIInterfaceCounters reads interface counters through the native
// RouterOS API service (default TCP/8728). It never falls back to REST, HTTP,
// web management or SSH.
func MikroTikAPIInterfaceCounters(ctx context.Context, cfg RouterOSAPIConfig) ([]MikroTikInterfaceCounter, error) {
	cfg.Username = strings.TrimSpace(cfg.Username)
	if cfg.Username == "" {
		return nil, errors.New("Management Access username is not configured for this device")
	}
	if cfg.Port == 0 {
		cfg.Port = DefaultRouterOSAPIPort
	}
	c, err := dialRouterOSAPI(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer c.conn.Close()

	if err := c.login(cfg.Username, cfg.Password); err != nil {
		return nil, err
	}
	rows, err := c.command(
		"/interface/print",
		"=stats=",
		"=.proplist=name,type,running,rx-byte,tx-byte",
	)
	if err != nil {
		return nil, endpointError(err.Error())
	}
	out := make([]MikroTikInterfaceCounter, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(row["name"])
		if name == "" {
			continue
		}
		out = append(out, MikroTikInterfaceCounter{
			Name:    name,
			Type:    strings.TrimSpace(row["type"]),
			Running: parseRouterOSBool(row["running"]),
			RXBytes: parseRouterOSUint(row["rx-byte"]),
			TXBytes: parseRouterOSUint(row["tx-byte"]),
		})
	}
	if len(out) == 0 {
		return nil, endpointError("RouterOS API returned no interfaces")
	}
	return out, nil
}
