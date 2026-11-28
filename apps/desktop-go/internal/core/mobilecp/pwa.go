package mobilecp

// pwa.go：控制服务自己的 HTTPS 来源上，直接提供手机用的 PWA（docs/design/mobile-control-plane.md 方案 1）。
//
// 这里只给静态文件（界面；测试文件不在这里，见 pwaFile）与公共的自签证书（/cert.pem）：没有口令、
// 没有设置、没有 token、没有私钥，认证全部在 WebSocket 握手与首帧上（见 service.go 的 serveWS 与
// protocol.go）。因为页面与本服务同源，浏览器从它发起的 WebSocket 会带 Origin = 本服务的来源，
// 这正是 originAllowed 唯一放行的那个。

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
)

//go:embed pwa
var pwaFS embed.FS

var pwaRoot, _ = fs.Sub(pwaFS, "pwa")

// pwaFile：这个文件能不能作为界面的一部分被服务出去。
// 只给界面本身（脚本 / 样式 / 清单 / 图标 / 字体…）；测试、源码映射、编辑器 / 系统垃圾文件一律不算，
// 即使有人把它们放进了 pwa/ 目录也不会被嵌入后的静态服务暴露出去。
func pwaFile(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.HasSuffix(name, ".test.mjs") || strings.HasSuffix(name, ".test.js") ||
		strings.HasSuffix(name, ".spec.mjs") || strings.HasSuffix(name, ".spec.js") ||
		strings.HasSuffix(name, ".map") || name == "README.md" || name == "AGENTS.md" {
		return false
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".js", ".css", ".webmanifest", ".json", ".svg", ".png", ".ico", ".webp", ".woff", ".woff2", ".txt":
		return true
	}
	return false
}

// pwaFiles：PWA 的全部静态文件（嵌入；只有下面这些，别的一律 404）。
func pwaFiles() map[string][]byte {
	entries, err := fs.ReadDir(pwaRoot, ".")
	if err != nil {
		return nil
	}
	out := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if e.IsDir() || !pwaFile(e.Name()) {
			continue
		}
		b, err := fs.ReadFile(pwaRoot, e.Name())
		if err != nil {
			continue
		}
		out[e.Name()] = b
	}
	return out
}

// certPath：下载控制服务自签证书的路径（GET /cert.pem）。只给公共证书，用户把它装进手机 /
// 系统信任后，浏览器（PWA）才愿意打开 https 页面；原生外壳不靠它，直接按配对载荷里的公钥固定。
const certPath = "/cert.pem"

func contentType(name string) string {
	switch {
	case strings.HasSuffix(name, ".pem"):
		return "application/x-pem-file"
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".webmanifest"):
		return "application/manifest+json; charset=utf-8"
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// connectSrc：CSP 的 connect-src。中继关着 = 'self'；开着 = 'self' + 中继的确切来源（CleanRelayURL 校验过）
func (s *Service) connectSrc() string {
	s.mu.Lock()
	r := s.relay
	s.mu.Unlock()
	if !r.Enabled || r.URL == "" {
		return "'self'"
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Host == "" || strings.ContainsAny(u.Host, " ;,'\"") {
		return "'self'"
	}
	return "'self' " + u.Scheme + "://" + u.Host
}

// servePWA：GET 静态文件；只认文件名（不允许子路径、不允许别的方法）。
// 不做缓存协商以外的任何事：没有 cookie、没有会话、没有秘密。
func (s *Service) servePWA(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-cache")
	// 纯本地页面：不连任何外部资源（脚本 / 样式 / 图片都是同源静态文件）。
	// connect-src 只放 'self'：页面和控制服务是同一个来源，WebSocket 也连回它自己。
	// 配对链接里有别的来源时先跳转到那个来源，再在那边同源连接，所以不需要 http: / ws: 这类通配。
	// 唯一的例外是用户自己开着的中继：只多放那一个确切的来源（wss://主机[:端口]），不放通配。
	h.Set("Content-Security-Policy", "default-src 'self'; connect-src "+s.connectSrc()+"; img-src 'self' data:; "+
		"style-src 'self'; script-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	default:
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.hostsHeaderOK(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.URL.Path == certPath {
		s.serveCert(w, r)
		return
	}
	name := "index.html"
	if p := strings.TrimPrefix(r.URL.Path, "/"); p != "" {
		if strings.Contains(p, "/") || p != path.Base(p) || strings.HasPrefix(p, ".") {
			http.NotFound(w, r)
			return
		}
		name = p
	}
	body, ok := pwaFiles()[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	sum := sha256.Sum256(body)
	h.Set("Content-Type", contentType(name))
	h.Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
	if r.Header.Get("If-None-Match") == h.Get("ETag") {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(body)
}

// serveCert：GET /cert.pem —— 控制服务的自签证书（只有公钥证书）。它能让用户把证书装进手机的系统 /
// 浏览器信任里，PWA 才能在不跳「不安全」的情况下打开；私钥与配对密钥都不在这里。
// 缓存策略与页面一致（no-cache + ETag）：换证书后手机能拿到新的那张。
func (s *Service) serveCert(w http.ResponseWriter, r *http.Request) {
	body := s.CertPEM()
	if len(body) == 0 {
		http.Error(w, "no certificate", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Disposition", `attachment; filename="mobile-control-cert.pem"`)
	sum := sha256.Sum256(body)
	h.Set("Content-Type", "application/x-pem-file")
	h.Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
	if r.Header.Get("If-None-Match") == h.Get("ETag") {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(body)
}
