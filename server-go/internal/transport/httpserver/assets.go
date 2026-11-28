package httpserver

import (
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxFallbackBytes = 20 << 20 // 20 MiB
	defaultNegativeTTL      = 5 * time.Minute
	maxNegativeEntries      = 4096
)

type assetConfig struct {
	WWWDir           string
	R2URL            string
	PreferR2         bool
	FallbackURL      string
	CacheFallback    bool
	HTTPClient       *http.Client
	MaxFallbackBytes int64
	NegativeTTL      time.Duration
	AdvertiseHost    string
	TCPPort          uint16
	Logger           *slog.Logger
}

type assetServer struct {
	wwwDir           string
	r2URL            string
	preferR2         bool
	fallbackURL      string
	cacheFallback    bool
	client           *http.Client
	maxFallbackBytes int64
	negativeTTL      time.Duration
	advertiseHost    string
	tcpPort          uint16
	logger           *slog.Logger

	mu       sync.Mutex
	negative map[string]time.Time
}

func newAssetServer(cfg assetConfig) *assetServer {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	maxBytes := cfg.MaxFallbackBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxFallbackBytes
	}
	negTTL := cfg.NegativeTTL
	if negTTL <= 0 {
		negTTL = defaultNegativeTTL
	}
	advHost := strings.TrimSpace(cfg.AdvertiseHost)
	if advHost == "" {
		advHost = "127.0.0.1"
	}
	tcpPort := cfg.TCPPort
	if tcpPort == 0 {
		tcpPort = 49119
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &assetServer{
		wwwDir:           cfg.WWWDir,
		r2URL:            strings.TrimRight(cfg.R2URL, "/"),
		preferR2:         cfg.PreferR2,
		fallbackURL:      strings.TrimRight(cfg.FallbackURL, "/"),
		cacheFallback:    cfg.CacheFallback,
		client:           client,
		maxFallbackBytes: maxBytes,
		negativeTTL:      negTTL,
		advertiseHost:    advHost,
		tcpPort:          tcpPort,
		logger:           logger,
		negative:         make(map[string]time.Time),
	}
}

func (s *assetServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Path
	if strings.Contains(reqPath, "..") {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	cleaned := path.Clean("/" + reqPath)
	if cleaned == "/" || cleaned == "/index.html" {
		cleaned = "/index.html"
	}
	if isDynamicFlashCub(cleaned) {
		s.serveDynamicFlashCub(w, r, cleaned)
		return
	}

	if s.preferR2 && s.r2URL != "" && isR2AssetPath(cleaned) {
		if s.serveFromR2(w, r, cleaned) {
			return
		}
	}

	var absRoot string
	var target string
	if s.wwwDir != "" {
		var err error
		absRoot, err = filepath.Abs(s.wwwDir)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		target = filepath.Join(absRoot, filepath.FromSlash(strings.TrimPrefix(cleaned, "/")))
		if !isWithinRoot(absRoot, target) && target != absRoot {
			http.Error(w, "Invalid path", http.StatusBadRequest)
			return
		}

		if info, err := os.Stat(target); err == nil {
			if info.IsDir() {
				index := filepath.Join(target, "index.html")
				indexInfo, idxErr := os.Stat(index)
				if idxErr != nil {
					http.NotFound(w, r)
					return
				}
				target = index
				info = indexInfo
			}
			// Avoid Go's http.ServeFile 301 redirect when URL ends with /index.html;
			// Python's SimpleHTTPRequestHandler serves /index.html directly with 200 OK.
			if strings.HasSuffix(r.URL.Path, "/index.html") {
				f, openErr := os.Open(target)
				if openErr != nil {
					http.NotFound(w, r)
					return
				}
				defer func() { _ = f.Close() }()
				http.ServeContent(w, r, "index.html", info.ModTime(), f)
				return
			}
			http.ServeFile(w, r, target)
			return
		}
	}

	if !s.preferR2 && s.r2URL != "" && isR2AssetPath(cleaned) {
		if s.serveFromR2(w, r, cleaned) {
			return
		}
	}

	if s.fallbackURL != "" && isFallbackAssetPath(cleaned) {
		if s.serveFromFallback(w, r, cleaned, absRoot, target) {
			return
		}
	}

	if strings.HasSuffix(strings.ToLower(cleaned), ".xml") {
		emptyXML := []byte(`<?xml version="1.0" encoding="utf-8"?><config><localDatas></localDatas></config>`)
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(emptyXML)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(emptyXML)
		}
		return
	}

	// Fallback for missing pet apparatus SWFs in offline bundles so TankComponentsExhibitLoader
	// does not stall on 404 and hide both the player's tank and pet in battle.
	if s.wwwDir != "" && strings.HasPrefix(cleaned, "/rez/zh_CN/tank/apparatus/") && strings.HasSuffix(strings.ToLower(cleaned), ".swf") {
		fallbackApp := filepath.Join(absRoot, "rez", "zh_CN", "tank", "apparatus", "14632df61753a07b9d7eedc13d3510de.swf")
		if info, statErr := os.Stat(fallbackApp); statErr == nil && !info.IsDir() {
			http.ServeFile(w, r, fallbackApp)
			return
		}
	}

	if s.wwwDir == "" && s.r2URL == "" && s.fallbackURL == "" {
		http.NotFound(w, r)
		return
	}
	s.logger.Debug("asset not found", slog.String("path", cleaned))
	http.NotFound(w, r)
}

func (s *assetServer) serveFromR2(w http.ResponseWriter, r *http.Request, cleaned string) bool {
	method := r.Method
	if method != http.MethodHead {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(r.Context(), method, s.r2URL+cleaned, nil)
	if err != nil {
		return false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		s.logger.Debug("r2 asset fetch failed", slog.String("path", cleaned), slog.Any("err", err))
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return false
	}

	ctype := resp.Header.Get("Content-Type")
	if ctype == "" {
		ctype = mime.TypeByExtension(path.Ext(cleaned))
	}
	if ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	} else if resp.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Asset-Source", "r2")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
	return true
}

func (s *assetServer) serveFromFallback(w http.ResponseWriter, r *http.Request, cleaned, absRoot, target string) bool {
	if s.isNegativelyCached(cleaned) {
		return false
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, s.fallbackURL+cleaned, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 BB-asset-fallback")

	resp, err := s.client.Do(req)
	if err != nil {
		s.logger.Debug("fallback asset fetch failed", slog.String("path", cleaned), slog.Any("err", err))
		s.recordNegative(cleaned)
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		s.recordNegative(cleaned)
		return false
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, s.maxFallbackBytes+1))
	if err != nil {
		s.logger.Debug("fallback asset read failed", slog.String("path", cleaned), slog.Any("err", err))
		s.recordNegative(cleaned)
		return false
	}
	if int64(len(data)) > s.maxFallbackBytes {
		s.logger.Warn("fallback asset exceeds size limit",
			slog.String("path", cleaned),
			slog.Int64("max_bytes", s.maxFallbackBytes),
		)
		s.recordNegative(cleaned)
		return false
	}

	if s.cacheFallback && absRoot != "" && isWithinRoot(absRoot, target) {
		if err := writeAtomicFile(target, data); err != nil {
			s.logger.Warn("failed to cache fallback asset to disk",
				slog.String("path", cleaned),
				slog.String("target", target),
				slog.Any("err", err),
			)
		}
	}

	ctype := resp.Header.Get("Content-Type")
	if ctype == "" {
		ctype = mime.TypeByExtension(path.Ext(cleaned))
	}
	if ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Asset-Source", "fallback")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
	return true
}

func (s *assetServer) isNegativelyCached(cleaned string) bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.negative[cleaned]
	if !ok {
		return false
	}
	if now.After(exp) {
		delete(s.negative, cleaned)
		return false
	}
	return true
}

func (s *assetServer) recordNegative(cleaned string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.negative) >= maxNegativeEntries {
		for k, exp := range s.negative {
			if now.After(exp) {
				delete(s.negative, k)
			}
		}
		if len(s.negative) >= maxNegativeEntries {
			s.negative = make(map[string]time.Time)
		}
	}
	s.negative[cleaned] = now.Add(s.negativeTTL)
}

func writeAtomicFile(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".asset-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isWithinRoot(absRoot, target string) bool {
	return strings.HasPrefix(target, absRoot+string(filepath.Separator))
}

func isAdminOrAPIPath(cleaned string) bool {
	return cleaned == "/admin" ||
		strings.HasPrefix(cleaned, "/admin/") ||
		cleaned == "/api" ||
		strings.HasPrefix(cleaned, "/api/")
}

func isDynamicFlashCub(cleaned string) bool {
	return cleaned == "/rez/server.cub" || cleaned == "/rez/serverList.cub"
}

func (s *assetServer) serveDynamicFlashCub(w http.ResponseWriter, r *http.Request, cleaned string) {
	proto := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]))
	if proto != "http" && proto != "https" {
		if r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	host := r.Host
	if host == "" {
		host = s.advertiseHost
	}
	baseURL := fmt.Sprintf("%s://%s", proto, host)

	var xmlBody string
	if cleaned == "/rez/server.cub" {
		xmlBody = fmt.Sprintf(
			"<?xml version=\"1.0\" encoding=\"utf-8\"?>\n"+
				"<config><localDatas><localData>\n"+
				"<serverIp>%s</serverIp><port>%d</port><loginType>1</loginType>\n"+
				"<localeDefine>vi_VN</localeDefine><redirectUrl>%s/offline.html</redirectUrl>\n"+
				"<homeUrl>%s/offline.html</homeUrl><sourceRootPath></sourceRootPath>\n"+
				"<templetLoadType>0</templetLoadType><serverListPath>rez/serverList.cub</serverListPath>\n"+
				"<loginFailUrl>%s/offline.html</loginFailUrl><regionUrl>%s/capi</regionUrl>\n"+
				"<chargeUrl>%s/offline.html</chargeUrl><bulletinUrl>%s/offline.html</bulletinUrl>\n"+
				"<multiClient>1</multiClient><isNeedCheckActive>0</isNeedCheckActive><datadiff>8</datadiff>\n"+
				"<regionHead>299000</regionHead>\n"+
				"</localData></localDatas></config>\n",
			s.advertiseHost, s.tcpPort, baseURL, baseURL, baseURL, baseURL, baseURL, baseURL,
		)
	} else {
		xmlBody = fmt.Sprintf(
			"<?xml version=\"1.0\" encoding=\"utf-8\"?>\n"+
				"<config><localDatas><localData><region name=\"Private\">"+
				"<server ip=\"%s\" port=\"%d\" name=\"Private-01\" sid=\"299001\" isNew=\"1\" isHot=\"1\" isDefault=\"1\" />"+
				"</region></localData></localDatas></config>\n",
			s.advertiseHost, s.tcpPort,
		)
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Content-Length", strconv.Itoa(len(xmlBody)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, xmlBody)
	}
}

func isR2AssetPath(cleaned string) bool {
	if isAdminOrAPIPath(cleaned) || isDynamicFlashCub(cleaned) {
		return false
	}
	if strings.HasPrefix(cleaned, "/rez/") ||
		strings.HasPrefix(cleaned, "/assets/") ||
		strings.HasPrefix(cleaned, "/html5/assets/") ||
		strings.HasPrefix(cleaned, "/html5/assets_") ||
		strings.HasPrefix(cleaned, "/html5/vendor_m82/") {
		return true
	}
	if strings.HasPrefix(cleaned, "/html5/") {
		rest := strings.TrimPrefix(cleaned, "/html5/")
		return !strings.Contains(rest, "/") && strings.HasSuffix(rest, "_catalog.json")
	}
	if cleaned == "/mdlist.xml" {
		return true
	}
	top := strings.TrimPrefix(cleaned, "/")
	if strings.Contains(top, "/") {
		return false
	}
	switch strings.ToLower(path.Ext(top)) {
	case ".dat", ".swf", ".swz", ".cub":
		return true
	default:
		return false
	}
}

func isFallbackAssetPath(cleaned string) bool {
	if isAdminOrAPIPath(cleaned) || isDynamicFlashCub(cleaned) || cleaned == "/html5" || strings.HasPrefix(cleaned, "/html5/") {
		return false
	}
	if strings.HasPrefix(cleaned, "/rez/") {
		return true
	}
	switch strings.ToLower(path.Ext(cleaned)) {
	case ".swf", ".png", ".jpg", ".dat", ".cub", ".xml":
		return true
	default:
		return false
	}
}
