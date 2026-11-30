package httpserver

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAssetServerLocalFirst(t *testing.T) {
	www := t.TempDir()
	localPath := filepath.Join(www, "rez", "local.png")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte("local-png"), 0o644); err != nil {
		t.Fatal(err)
	}

	var r2Calls, fbCalls atomic.Int32
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2Calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer r2.Close()
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fbCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer fb.Close()

	mux := NewMux(Options{
		WWWDir:             www,
		AssetR2URL:         r2.URL,
		AssetFallbackURL:   fb.URL,
		AssetCacheFallback: true,
	})

	req := httptest.NewRequest(http.MethodGet, "/rez/local.png", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != "local-png" {
		t.Fatalf("body = %q, want local-png", rec.Body.String())
	}
	if r2Calls.Load() != 0 || fbCalls.Load() != 0 {
		t.Fatalf("expected 0 upstream calls, got r2=%d fb=%d", r2Calls.Load(), fbCalls.Load())
	}
}

func TestAssetServerR2ProxyDoesNotWriteDisk(t *testing.T) {
	www := t.TempDir()

	var r2Calls, fbCalls atomic.Int32
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2Calls.Add(1)
		if r.URL.Path == "/html5/assets_m6/tank.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("r2-png"))
			return
		}
		http.NotFound(w, r)
	}))
	defer r2.Close()
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fbCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer fb.Close()

	mux := NewMux(Options{
		WWWDir:             www,
		AssetR2URL:         r2.URL,
		AssetFallbackURL:   fb.URL,
		AssetCacheFallback: true,
	})

	req := httptest.NewRequest(http.MethodGet, "/html5/assets_m6/tank.png", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("X-Asset-Source") != "r2" {
		t.Fatalf("X-Asset-Source = %q, want r2", rec.Header().Get("X-Asset-Source"))
	}
	if rec.Body.String() != "r2-png" {
		t.Fatalf("body = %q, want r2-png", rec.Body.String())
	}
	if r2Calls.Load() != 1 || fbCalls.Load() != 0 {
		t.Fatalf("unexpected call counts: r2=%d fb=%d", r2Calls.Load(), fbCalls.Load())
	}
	if _, err := os.Stat(filepath.Join(www, "html5", "assets_m6", "tank.png")); !os.IsNotExist(err) {
		t.Fatalf("R2 response should not be cached to disk, stat err=%v", err)
	}
}

func TestAssetServerFallbackCachesAtomically(t *testing.T) {
	www := t.TempDir()

	var r2Calls, fbCalls atomic.Int32
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2Calls.Add(1)
		http.NotFound(w, r)
	}))
	defer r2.Close()
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fbCalls.Add(1)
		if r.URL.Path == "/rez/zh_CN/tank/hero.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("netzone-hero"))
			return
		}
		http.NotFound(w, r)
	}))
	defer fb.Close()

	mux := NewMux(Options{
		WWWDir:             www,
		AssetR2URL:         r2.URL,
		AssetFallbackURL:   fb.URL,
		AssetCacheFallback: true,
	})

	// First request hits R2 (404) -> fallback (200) -> cached to disk.
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/rez/zh_CN/tank/hero.png", nil))
	if rec1.Code != http.StatusOK || rec1.Header().Get("X-Asset-Source") != "fallback" || rec1.Body.String() != "netzone-hero" {
		t.Fatalf("first resp = (%d, %q, %q)", rec1.Code, rec1.Header().Get("X-Asset-Source"), rec1.Body.String())
	}

	cached, err := os.ReadFile(filepath.Join(www, "rez", "zh_CN", "tank", "hero.png"))
	if err != nil || string(cached) != "netzone-hero" {
		t.Fatalf("cached file = (%q, %v), want netzone-hero", string(cached), err)
	}

	// Second request hits local disk without calling R2 or fallback again.
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/rez/zh_CN/tank/hero.png", nil))
	if rec2.Code != http.StatusOK || rec2.Header().Get("X-Asset-Source") != "" || rec2.Body.String() != "netzone-hero" {
		t.Fatalf("second resp = (%d, %q, %q)", rec2.Code, rec2.Header().Get("X-Asset-Source"), rec2.Body.String())
	}
	if r2Calls.Load() != 1 || fbCalls.Load() != 1 {
		t.Fatalf("expected r2=1 fb=1 total, got r2=%d fb=%d", r2Calls.Load(), fbCalls.Load())
	}
}

func TestAssetServerNegativeCacheAndXMLFallback(t *testing.T) {
	www := t.TempDir()

	var fbCalls atomic.Int32
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer r2.Close()
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fbCalls.Add(1)
		http.NotFound(w, r)
	}))
	defer fb.Close()

	srv := newAssetServer(assetConfig{
		WWWDir:      www,
		R2URL:       r2.URL,
		FallbackURL: fb.URL,
		NegativeTTL: time.Minute,
	})

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rez/missing.xml", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want 200 empty XML", i+1, rec.Code)
		}
		if !bytes.Contains(rec.Body.Bytes(), []byte("<localDatas></localDatas>")) {
			t.Fatalf("unexpected xml fallback body: %q", rec.Body.String())
		}
	}
	if fbCalls.Load() != 1 {
		t.Fatalf("expected negative cache to limit fallback calls to 1, got %d", fbCalls.Load())
	}
}

func TestAssetServerNonWhitelistedPathsNeverProxied(t *testing.T) {
	www := t.TempDir()

	var r2Calls, fbCalls atomic.Int32
	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2Calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer r2.Close()
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fbCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer fb.Close()

	mux := NewMux(Options{
		WWWDir:           www,
		AssetR2URL:       r2.URL,
		AssetFallbackURL: fb.URL,
	})

	for _, tc := range []struct {
		path     string
		wantCode int
	}{
		{"/html5/app.js", http.StatusNotFound},
		{"/admin/buff/", http.StatusForbidden},
		{"/../etc/passwd", http.StatusTemporaryRedirect},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.wantCode {
			t.Fatalf("path %q status = %d, want %d", tc.path, rec.Code, tc.wantCode)
		}
	}

	direct := newAssetServer(assetConfig{
		WWWDir:        www,
		R2URL:         r2.URL,
		FallbackURL:   fb.URL,
		CacheFallback: true,
	})
	recDirect := httptest.NewRecorder()
	direct.ServeHTTP(recDirect, httptest.NewRequest(http.MethodGet, "/../etc/passwd", nil))
	if recDirect.Code != http.StatusBadRequest {
		t.Fatalf("direct traversal status = %d, want 400", recDirect.Code)
	}
	if r2Calls.Load() != 0 || fbCalls.Load() != 0 {
		t.Fatalf("expected 0 upstream calls for non-whitelisted paths, got r2=%d fb=%d", r2Calls.Load(), fbCalls.Load())
	}
}

func TestAssetServerFallbackOversizedRejected(t *testing.T) {
	www := t.TempDir()
	fb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "0123456789abcdef") // 16 bytes
	}))
	defer fb.Close()

	srv := newAssetServer(assetConfig{
		WWWDir:           www,
		FallbackURL:      fb.URL,
		CacheFallback:    true,
		MaxFallbackBytes: 8,
	})

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rez/huge.png", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("oversized fallback status = %d, want 404", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(www, "rez", "huge.png")); !os.IsNotExist(err) {
		t.Fatalf("oversized fallback should not be cached to disk, stat err=%v", err)
	}
}

func TestAssetServerDefaultEmptyURLsLocalOnly(t *testing.T) {
	www := t.TempDir()
	mux := NewMux(Options{WWWDir: www})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rez/missing.png", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestDynamicFlashCubs(t *testing.T) {
	t.Parallel()
	mux := NewMux(Options{
		WWWDir:        t.TempDir(),
		AdvertiseHost: "192.168.10.19",
		TCPPort:       49119,
	})

	req := httptest.NewRequest(http.MethodGet, "/rez/server.cub", nil)
	req.Host = "bangbang.ttuanthanh.tech"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("server.cub status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<serverIp>192.168.10.19</serverIp>",
		"<port>49119</port>",
		"<redirectUrl>https://bangbang.ttuanthanh.tech/offline.html</redirectUrl>",
		"<regionUrl>https://bangbang.ttuanthanh.tech/capi</regionUrl>",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("server.cub missing %q in:\n%s", want, body)
		}
	}

	recList := httptest.NewRecorder()
	mux.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/rez/serverList.cub", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("serverList.cub status = %d, want 200", recList.Code)
	}
	if !strings.Contains(recList.Body.String(), `ip="192.168.10.19" port="49119"`) {
		t.Fatalf("serverList.cub unexpected body:\n%s", recList.Body.String())
	}
}

func TestAssetServerPreferR2HeadXMLAndAdminHeaders(t *testing.T) {
	t.Parallel()
	www := t.TempDir()
	localPath := filepath.Join(www, "rez", "pref.png")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte("local-old"), 0o644); err != nil {
		t.Fatal(err)
	}
	adminIndex := filepath.Join(www, "admin", "buff", "index.html")
	if err := os.MkdirAll(filepath.Dir(adminIndex), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adminIndex, []byte("<h1>Admin</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	r2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rez/pref.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("r2-fresh"))
			return
		}
		http.NotFound(w, r)
	}))
	defer r2.Close()

	mux := NewMux(Options{
		WWWDir:          www,
		AssetR2URL:      r2.URL,
		AssetPreferR2:   true,
		EnableAdminBuff: true,
	})

	// 1. AssetPreferR2 serves R2 before local www file.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rez/pref.png", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "r2-fresh" || rec.Header().Get("X-Asset-Source") != "r2" {
		t.Fatalf("preferR2 = (%d, %q, %q), want (200, r2-fresh, r2)", rec.Code, rec.Header().Get("X-Asset-Source"), rec.Body.String())
	}

	// 2. HEAD missing .xml returns 200 with Content-Length and empty body.
	recHead := httptest.NewRecorder()
	mux.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/rez/missing.xml", nil))
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 || recHead.Header().Get("Content-Length") == "" {
		t.Fatalf("HEAD missing.xml = (%d, bodyLen=%d, CL=%q)", recHead.Code, recHead.Body.Len(), recHead.Header().Get("Content-Length"))
	}

	// 3. Loopback /admin/buff/ sets strict CSP and Referrer-Policy: no-referrer.
	reqAdmin := httptest.NewRequest(http.MethodGet, "/admin/buff/", nil)
	reqAdmin.RemoteAddr = "127.0.0.1:12345"
	recAdmin := httptest.NewRecorder()
	mux.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Fatalf("loopback /admin/buff/ = %d, want 200", recAdmin.Code)
	}
	if recAdmin.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(recAdmin.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("missing admin security headers: RP=%q CSP=%q", recAdmin.Header().Get("Referrer-Policy"), recAdmin.Header().Get("Content-Security-Policy"))
	}
}

func TestAssetServerEmptyBattleFallbacks(t *testing.T) {
	t.Parallel()
	www := t.TempDir()
	mux := NewMux(Options{WWWDir: www})

	recPNG := httptest.NewRecorder()
	mux.ServeHTTP(recPNG, httptest.NewRequest(http.MethodGet, "/rez/zh_CN/tank/bullet/missing.png", nil))
	if recPNG.Code != http.StatusOK || recPNG.Header().Get("X-Asset-Source") != "empty-fallback" || !bytes.HasPrefix(recPNG.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("missing battle png = (%d, %q, len=%d)", recPNG.Code, recPNG.Header().Get("X-Asset-Source"), recPNG.Body.Len())
	}

	recSWF := httptest.NewRecorder()
	mux.ServeHTTP(recSWF, httptest.NewRequest(http.MethodGet, "/rez/zh_CN/swf/skills/missing.swf", nil))
	if recSWF.Code != http.StatusOK || recSWF.Header().Get("X-Asset-Source") != "empty-fallback" || !bytes.HasPrefix(recSWF.Body.Bytes(), []byte("FWS")) {
		t.Fatalf("missing battle swf = (%d, %q, len=%d)", recSWF.Code, recSWF.Header().Get("X-Asset-Source"), recSWF.Body.Len())
	}

	recOther := httptest.NewRecorder()
	mux.ServeHTTP(recOther, httptest.NewRequest(http.MethodGet, "/rez/zh_CN/other/missing.png", nil))
	if recOther.Code != http.StatusNotFound {
		t.Fatalf("non-battle missing png = %d, want 404", recOther.Code)
	}
}

func TestAssetServerR2RedirectAndClientConfig(t *testing.T) {
	t.Parallel()
	www := t.TempDir()
	localPath := filepath.Join(www, "rez", "local.png")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte("local-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	mux := NewMux(Options{
		WWWDir:          www,
		AssetR2URL:      "https://assets.ttuanthanh.tech",
		AssetPreferR2:   true,
		AssetR2Redirect: true,
		AdvertiseHost:   "tcp.ttuanthanh.tech",
	})

	// Public host redirects static R2 assets with 302 and query preserved.
	reqPub := httptest.NewRequest(http.MethodGet, "/rez/local.png?v=123", nil)
	reqPub.Host = "bangbang.ttuanthanh.tech"
	recPub := httptest.NewRecorder()
	mux.ServeHTTP(recPub, reqPub)
	if recPub.Code != http.StatusFound || recPub.Header().Get("Location") != "https://assets.ttuanthanh.tech/rez/local.png?v=123" {
		t.Fatalf("public R2 redirect = (%d, %q)", recPub.Code, recPub.Header().Get("Location"))
	}

	// Dynamic server.cub is never redirected even on public host.
	reqCub := httptest.NewRequest(http.MethodGet, "/rez/server.cub", nil)
	reqCub.Host = "bangbang.ttuanthanh.tech"
	recCub := httptest.NewRecorder()
	mux.ServeHTTP(recCub, reqCub)
	if recCub.Code != http.StatusOK || !strings.Contains(recCub.Body.String(), "<serverIp>tcp.ttuanthanh.tech</serverIp>") {
		t.Fatalf("dynamic server.cub = (%d, %q)", recCub.Code, recCub.Body.String())
	}

	// Loopback host serves local file without redirect (keeps offline dev working).
	reqLocal := httptest.NewRequest(http.MethodGet, "/rez/local.png", nil)
	reqLocal.Host = "127.0.0.1:19083"
	recLocal := httptest.NewRecorder()
	mux.ServeHTTP(recLocal, reqLocal)
	if recLocal.Code != http.StatusOK || recLocal.Body.String() != "local-bytes" {
		t.Fatalf("loopback asset = (%d, %q)", recLocal.Code, recLocal.Body.String())
	}

	// /api/client-config returns assetBaseUrl on public host and empty on loopback.
	cfgPubReq := httptest.NewRequest(http.MethodGet, "/api/client-config", nil)
	cfgPubReq.Host = "bangbang.ttuanthanh.tech"
	cfgPubRec := httptest.NewRecorder()
	mux.ServeHTTP(cfgPubRec, cfgPubReq)
	if cfgPubRec.Code != http.StatusOK || !strings.Contains(cfgPubRec.Body.String(), `"assetBaseUrl":"https://assets.ttuanthanh.tech/"`) {
		t.Fatalf("public client-config = (%d, %q)", cfgPubRec.Code, cfgPubRec.Body.String())
	}

	cfgLocalReq := httptest.NewRequest(http.MethodGet, "/api/client-config", nil)
	cfgLocalReq.Host = "localhost:19083"
	cfgLocalRec := httptest.NewRecorder()
	mux.ServeHTTP(cfgLocalRec, cfgLocalReq)
	if cfgLocalRec.Code != http.StatusOK || !strings.Contains(cfgLocalRec.Body.String(), `"assetBaseUrl":""`) {
		t.Fatalf("loopback client-config = (%d, %q)", cfgLocalRec.Code, cfgLocalRec.Body.String())
	}
}
