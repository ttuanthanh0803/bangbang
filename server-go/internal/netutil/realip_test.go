package netutil_test

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bangbang/server-go/internal/netutil"
)

func TestParseTrustedProxiesAndExtractClientIP(t *testing.T) {
	trusted, err := netutil.ParseTrustedProxies("127.0.0.1/32, ::1, 10.66.66.0/24")
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}
	if len(trusted) != 3 {
		t.Fatalf("len(trusted) = %d, want 3", len(trusted))
	}

	if _, err := netutil.ParseTrustedProxies("not-a-cidr"); err == nil {
		t.Fatal("expected invalid CIDR error")
	}

	// Untrusted client cannot spoof CF-Connecting-IP or X-Forwarded-For.
	reqSpoof := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	reqSpoof.RemoteAddr = "198.51.100.42:54321"
	reqSpoof.Header.Set("CF-Connecting-IP", "203.0.113.10")
	reqSpoof.Header.Set("X-Forwarded-For", "203.0.113.11")
	if got := netutil.ExtractHTTPClientIP(reqSpoof, trusted); got != "198.51.100.42" {
		t.Fatalf("untrusted spoof got %q, want 198.51.100.42", got)
	}

	// Trusted proxy honors CF-Connecting-IP.
	reqCF := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	reqCF.RemoteAddr = "127.0.0.1:44444"
	reqCF.Header.Set("CF-Connecting-IP", "203.0.113.77")
	reqCF.Header.Set("X-Forwarded-For", "198.51.100.99")
	if got := netutil.ExtractHTTPClientIP(reqCF, trusted); got != "203.0.113.77" {
		t.Fatalf("CF-Connecting-IP got %q, want 203.0.113.77", got)
	}

	// Trusted proxy without CF header uses rightmost untrusted IP in XFF.
	reqXFF := httptest.NewRequest(http.MethodPost, "/api/login", nil)
	reqXFF.RemoteAddr = "10.66.66.2:44444"
	reqXFF.Header.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.88, 10.66.66.5")
	if got := netutil.ExtractHTTPClientIP(reqXFF, trusted); got != "203.0.113.88" {
		t.Fatalf("XFF got %q, want 203.0.113.88", got)
	}

	// HasProxyHeaders detection.
	if !netutil.HasProxyHeaders(reqCF.Header) {
		t.Fatal("expected HasProxyHeaders true")
	}
	reqDirect := httptest.NewRequest(http.MethodGet, "/admin/buff", nil)
	if netutil.HasProxyHeaders(reqDirect.Header) {
		t.Fatal("expected HasProxyHeaders false")
	}
}

func TestReadProxyHeaderV1AndV2(t *testing.T) {
	// v1 with pipelined policy request in the same read buffer
	v1Payload := "PROXY TCP4 203.0.113.55 10.66.66.1 49200 49119\r\n<policy-file-request/>\x00"
	ip, leftover, err := netutil.ReadProxyHeader(bytes.NewBufferString(v1Payload))
	if err != nil {
		t.Fatalf("v1 ReadProxyHeader: %v", err)
	}
	if ip != "203.0.113.55" {
		t.Fatalf("v1 ip = %q, want 203.0.113.55", ip)
	}
	if string(leftover) != "<policy-file-request/>\x00" {
		t.Fatalf("v1 leftover = %q, want policy request", string(leftover))
	}

	// v1 TCP6
	ip6, _, err := netutil.ReadProxyHeader(bytes.NewBufferString("PROXY TCP6 2001:db8::1 ::1 1234 49119\r\n"))
	if err != nil || ip6 != "2001:db8::1" {
		t.Fatalf("v1 TCP6 = (%q, %v), want (2001:db8::1, nil)", ip6, err)
	}

	// v2 TCPv4
	var v2 bytes.Buffer
	v2.Write([]byte{0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51, 0x55, 0x49, 0x54, 0x0a})
	v2.WriteByte(0x21) // v2 PROXY
	v2.WriteByte(0x11) // AF_INET + STREAM
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], 12)
	v2.Write(lenBuf[:])
	v2.Write([]byte{198, 51, 100, 99}) // src IP
	v2.Write([]byte{10, 66, 66, 1})    // dst IP
	v2.Write([]byte{0x12, 0x34, 0xc0, 0x2f})
	v2.WriteString("extra-bytes")

	r := bytes.NewReader(v2.Bytes())
	gotV2, leftoverV2, err := netutil.ReadProxyHeader(r)
	if err != nil {
		t.Fatalf("v2 ReadProxyHeader: %v", err)
	}
	if gotV2 != "198.51.100.99" || len(leftoverV2) != 0 {
		t.Fatalf("v2 = (%q, %v), want (198.51.100.99, empty)", gotV2, leftoverV2)
	}
	var rest bytes.Buffer
	_, _ = rest.ReadFrom(r)
	if rest.String() != "extra-bytes" {
		t.Fatalf("v2 over-read! remaining = %q, want extra-bytes", rest.String())
	}

	// Invalid header must fail.
	if _, _, err := netutil.ReadProxyHeader(bytes.NewBufferString("GET / HTTP/1.1\r\n")); err == nil {
		t.Fatal("expected error for non-PROXY header")
	}
}
