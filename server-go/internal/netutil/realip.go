// Package netutil provides trusted-proxy HTTP IP extraction and PROXY protocol v1/v2 parsing.
package netutil

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

var proxyV2Signature = [12]byte{
	0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51, 0x55, 0x49, 0x54, 0x0a,
}

const (
	proxyV1MaxLen    = 107
	proxyV2HeaderLen = 16
	proxyV2MaxAddr   = 512
)

// ParseTrustedProxies parses a comma-separated list of IP addresses or CIDR prefixes.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]netip.Prefix, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		if strings.Contains(token, "/") {
			pfx, err := netip.ParsePrefix(token)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q: %w", token, err)
			}
			addr := pfx.Addr().Unmap()
			bits := pfx.Bits()
			if pfx.Addr().Is4In6() && bits >= 96 {
				bits -= 96
			}
			out = append(out, netip.PrefixFrom(addr, bits).Masked())
			continue
		}
		addr, err := netip.ParseAddr(token)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy IP %q: %w", token, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

// ParseRemoteAddrIP parses an IP or host:port string into a normalized netip.Addr.
func ParseRemoteAddrIP(remoteAddr string) (netip.Addr, bool) {
	raw := strings.TrimSpace(remoteAddr)
	if raw == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.TrimPrefix(raw, "[")
	raw = strings.TrimSuffix(raw, "]")
	if zoneIdx := strings.IndexByte(raw, '%'); zoneIdx >= 0 {
		raw = raw[:zoneIdx]
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// IsTrustedAddr reports whether addr belongs to any prefix in trusted.
func IsTrustedAddr(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() || len(trusted) == 0 {
		return false
	}
	u := addr.Unmap()
	for _, pfx := range trusted {
		if pfx.Contains(u) {
			return true
		}
	}
	return false
}

// HasProxyHeaders reports whether r carries common reverse-proxy or CDN forwarding headers.
func HasProxyHeaders(h http.Header) bool {
	if h == nil {
		return false
	}
	for _, key := range []string{
		"CF-Connecting-IP",
		"Cf-Ray",
		"X-Forwarded-For",
		"X-Real-IP",
		"Forwarded",
	} {
		if strings.TrimSpace(h.Get(key)) != "" {
			return true
		}
	}
	return false
}

// ExtractHTTPClientIP extracts the real client IP for r, honoring proxy headers only when
// r.RemoteAddr belongs to trusted.
func ExtractHTTPClientIP(r *http.Request, trusted []netip.Prefix) string {
	if r == nil {
		return ""
	}
	remoteAddr, ok := ParseRemoteAddrIP(r.RemoteAddr)
	if !ok {
		return strings.TrimSpace(r.RemoteAddr)
	}
	if !IsTrustedAddr(remoteAddr, trusted) {
		return remoteAddr.String()
	}

	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		if addr, err := netip.ParseAddr(cf); err == nil {
			return addr.Unmap().String()
		}
	}

	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		var leftmost netip.Addr
		for _, p := range parts {
			if addr, err := netip.ParseAddr(strings.TrimSpace(p)); err == nil {
				leftmost = addr.Unmap()
				break
			}
		}
		for i := len(parts) - 1; i >= 0; i-- {
			addr, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
			if err != nil {
				continue
			}
			u := addr.Unmap()
			if !IsTrustedAddr(u, trusted) {
				return u.String()
			}
		}
		if leftmost.IsValid() {
			return leftmost.String()
		}
	}

	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if addr, err := netip.ParseAddr(xri); err == nil {
			return addr.Unmap().String()
		}
	}

	return remoteAddr.String()
}

// ReadProxyHeader reads a HAProxy PROXY protocol v1 or v2 header from r.
// Any bytes read beyond a v1 CRLF terminator are returned in leftover so callers
// can prepend them to subsequent reads without losing pipelined payload data.
func ReadProxyHeader(r io.Reader) (clientIP string, leftover []byte, err error) {
	var first [6]byte
	if _, err := io.ReadFull(r, first[:]); err != nil {
		return "", nil, fmt.Errorf("read proxy header prefix: %w", err)
	}

	if bytes.Equal(first[:], proxyV2Signature[:6]) {
		var hdr [proxyV2HeaderLen]byte
		copy(hdr[:6], first[:])
		if _, err := io.ReadFull(r, hdr[6:]); err != nil {
			return "", nil, fmt.Errorf("read proxy v2 header: %w", err)
		}
		if !bytes.Equal(hdr[:12], proxyV2Signature[:]) {
			return "", nil, errors.New("invalid proxy v2 signature")
		}
		verCmd := hdr[12]
		if verCmd&0xF0 != 0x20 {
			return "", nil, fmt.Errorf("unsupported proxy v2 version: 0x%02x", verCmd)
		}
		cmd := verCmd & 0x0F
		if cmd != 0x00 && cmd != 0x01 {
			return "", nil, fmt.Errorf("unsupported proxy v2 command: 0x%02x", cmd)
		}
		famProto := hdr[13]
		addrLen := binary.BigEndian.Uint16(hdr[14:16])
		if addrLen > proxyV2MaxAddr {
			return "", nil, fmt.Errorf("proxy v2 addr length too large: %d", addrLen)
		}
		var addrBuf []byte
		if addrLen > 0 {
			addrBuf = make([]byte, addrLen)
			if _, err := io.ReadFull(r, addrBuf); err != nil {
				return "", nil, fmt.Errorf("read proxy v2 payload: %w", err)
			}
		}
		if cmd == 0x00 {
			// LOCAL command (e.g. healthcheck) keeps transport peer IP.
			return "", nil, nil
		}
		switch famProto & 0xF0 {
		case 0x00:
			// AF_UNSPEC
			return "", nil, nil
		case 0x10:
			if len(addrBuf) < 12 {
				return "", nil, errors.New("proxy v2 IPv4 payload truncated")
			}
			var ip4 [4]byte
			copy(ip4[:], addrBuf[:4])
			return netip.AddrFrom4(ip4).String(), nil, nil
		case 0x20:
			if len(addrBuf) < 36 {
				return "", nil, errors.New("proxy v2 IPv6 payload truncated")
			}
			var ip6 [16]byte
			copy(ip6[:], addrBuf[:16])
			return netip.AddrFrom16(ip6).Unmap().String(), nil, nil
		default:
			return "", nil, fmt.Errorf("unsupported proxy v2 address family: 0x%02x", famProto)
		}
	}

	if string(first[:]) != "PROXY " {
		return "", nil, errors.New("missing PROXY protocol header")
	}

	var buf [proxyV1MaxLen]byte
	copy(buf[:6], first[:])
	n := 6
	crlfIdx := -1
	for {
		if idx := bytes.Index(buf[:n], []byte("\r\n")); idx >= 0 {
			crlfIdx = idx
			break
		}
		if n >= len(buf) {
			return "", nil, errors.New("proxy v1 header exceeds 107 bytes")
		}
		readN, readErr := r.Read(buf[n:])
		if readN > 0 {
			n += readN
			if idx := bytes.Index(buf[:n], []byte("\r\n")); idx >= 0 {
				crlfIdx = idx
				break
			}
		}
		if readErr != nil {
			return "", nil, fmt.Errorf("read proxy v1 header: %w", readErr)
		}
	}

	line := string(buf[:crlfIdx])
	if crlfIdx+2 < n {
		leftover = append([]byte(nil), buf[crlfIdx+2:n]...)
	}

	fields := strings.Split(line, " ")
	if len(fields) < 2 || fields[0] != "PROXY" {
		return "", nil, errors.New("malformed proxy v1 header")
	}
	if fields[1] == "UNKNOWN" {
		return "", leftover, nil
	}
	if len(fields) != 6 {
		return "", nil, fmt.Errorf("unexpected proxy v1 field count: %d", len(fields))
	}
	srcIP, err := netip.ParseAddr(fields[2])
	if err != nil {
		return "", nil, fmt.Errorf("invalid proxy v1 src IP %q: %w", fields[2], err)
	}
	dstIP, err := netip.ParseAddr(fields[3])
	if err != nil {
		return "", nil, fmt.Errorf("invalid proxy v1 dst IP %q: %w", fields[3], err)
	}
	switch fields[1] {
	case "TCP4":
		if !srcIP.Is4() || !dstIP.Is4() {
			return "", nil, errors.New("proxy v1 TCP4 with non-IPv4 address")
		}
	case "TCP6":
		if !srcIP.Is6() || !dstIP.Is6() {
			return "", nil, errors.New("proxy v1 TCP6 with non-IPv6 address")
		}
	default:
		return "", nil, fmt.Errorf("unsupported proxy v1 protocol %q", fields[1])
	}
	if _, err := strconv.ParseUint(fields[4], 10, 16); err != nil {
		return "", nil, fmt.Errorf("invalid proxy v1 src port %q", fields[4])
	}
	if _, err := strconv.ParseUint(fields[5], 10, 16); err != nil {
		return "", nil, fmt.Errorf("invalid proxy v1 dst port %q", fields[5])
	}
	return srcIP.Unmap().String(), leftover, nil
}
