package mobilecp

// tls.go：控制端口的 TLS（docs/design/mobile-control-plane.md「TLS 与证书固定」）。
//
// 控制服务只在 TLS 上说话（HTTPS + WSS），包括开关关着的回环监听：0.0.0.0 上没有任何明文 HTTP 口，
// 也不做「TLS 失败就退回明文」。
//
// 密钥长期、证书可换：
//   - 私钥只在第一次运行时生成（ECDSA P-256，PKCS#8），写在 userData/mobile-control/tls/key.pem（0600，
//     utils.WritePrivateFileAtomic），之后每次启动原样复用；它不随证书换、不进日志、不进诊断。
//   - 自签证书（ECDSA、SHA-256、5 年有效）的 SAN 是本服务实际用到的地址：127.0.0.1、localhost 与当前局域网
//     IPv4（开关关着 / 没有局域网地址时只有回环那两个）。局域网地址变了就用同一把密钥重新签发一张，
//     写进 cert.pem（0600），同时记下这张证书覆盖的地址清单（cert.sans.json）；地址没变就不重签。
//   - 手机固定的是公钥（SPKI 的 SHA-256），不是整张证书：重签证书、换 SAN、换有效期，公钥不变，手机上的
//     固定照样有效；只有换密钥（key.pem 丢了 / 坏了时只能重新生成）才会变。
//
// 手机 App / 测试校验这张证书：固定的公钥必须对得上（见 PinnedTLSConfig）；不信任系统根证书，
// 也不需要用户把证书装进手机。

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
)

// TLSDir：控制服务证书目录（相对 userData/mobile-control）
const TLSDir = "tls"

const (
	tlsKeyFile  = "key.pem"
	tlsCertFile = "cert.pem"
	// tlsSANsFile：当前证书覆盖的地址（按它判断局域网地址变了没有，不必每次重新解析证书）
	tlsSANsFile = "cert.sans.json"

	// certValidity：自签证书的有效期。重签用同一把密钥：到期前（宿主每次启动都会检查）按新时间重签，
	// 手机上的固定值不变。
	certValidity = 5 * 365 * 24 * time.Hour
	// certRenewBefore：有效期剩这么多就重签（也覆盖系统时间被大幅调回的情况）
	certRenewBefore = 30 * 24 * time.Hour
)

// certStore：长期密钥 + 自签证书（userData/mobile-control/tls/）
type certStore struct {
	dir  string // <userData>/mobile-control/tls
	host string // 证书的 CommonName（电脑名，只给人看）
	now  func() time.Time

	mu      sync.Mutex
	key     *ecdsa.PrivateKey
	cert    *tls.Certificate
	sans    []string
	certPEM []byte // 当前的 cert.pem（只有公共证书；不经网络提供）
}

func newCertStore(dir, host string, now func() time.Time) *certStore {
	return &certStore{dir: dir, host: host, now: now}
}

// load：读出长期密钥与当前证书；证书缺了 / 不配这把密钥 / 快过期 / 覆盖的地址对不上时用同一把密钥重签。
// 返回当前证书覆盖的地址（已排序、去重）。
func (c *certStore) load(want []string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	want = normalizeSANs(want)
	key, keyPEM, err := c.loadKey()
	if err != nil {
		return nil, err
	}
	var cert *tls.Certificate
	if raw, perr := readTLSFile(c.path(tlsCertFile)); perr == nil {
		if pair, lerr := tls.X509KeyPair(raw, keyPEM); lerr == nil && c.certMatchesKey(&pair, key) {
			cert = &pair
		}
	}
	sans := want
	if cert == nil || !c.certFresh(cert) || !slices.Equal(c.certSANs(cert), want) {
		pair, pemBytes, ierr := c.issue(key, keyPEM, want)
		if ierr != nil {
			return nil, ierr
		}
		if werr := utils.WritePrivateFileAtomic(c.path(tlsCertFile), pemBytes); werr != nil {
			return nil, errors.New("mobile control tls: could not store the certificate")
		}
		if b, jerr := json.Marshal(sansFile{Version: 1, SANs: want}); jerr == nil {
			_ = utils.WritePrivateFileAtomic(c.path(tlsSANsFile), append(b, '\n'))
		}
		cert, c.certPEM = pair, pemBytes
	} else {
		c.certPEM, _ = os.ReadFile(c.path(tlsCertFile))
		sans = c.certSANs(cert)
	}
	c.key, c.cert, c.sans = key, cert, sans
	return append([]string(nil), sans...), nil
}

// current：当前证书与它覆盖的地址（load 之后才非空）
func (c *certStore) current() (*tls.Certificate, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cert, append([]string(nil), c.sans...)
}

// pin：当前证书公钥的 SPKI SHA-256（小写 hex）
func (c *certStore) pin() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return spkiPin(c.cert)
}

// certBytes：公共证书的 PEM（不含私钥）
func (c *certStore) certBytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.certPEM...)
}

// tlsConfig：控制端口的 tls.Config：TLS 1.2 起，只出这一张证书。
func (c *certStore) tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, _ := c.current()
			if cert == nil {
				return nil, errors.New("mobile control tls: no certificate")
			}
			return cert, nil
		},
	}
}

func (c *certStore) path(name string) string { return filepath.Join(c.dir, name) }

// readTLSFile：读证书目录里的文件。密钥 / 证书 / 地址清单都是私有的：权限比 0640 宽的（别人能改写
// cert.pem = 能把别的公钥塞给手机）一律不读。
func readTLSFile(p string) ([]byte, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	// Windows 下 os.Stat 默认返回 0666（由系统 ACL 保护私有目录），不能按 POSIX 权限位拒绝读取
	if runtime.GOOS != "windows" {
		if perm := fi.Mode().Perm(); perm&0o137 != 0 {
			return nil, fmt.Errorf("%s has permissions %o; want 0600", filepath.Base(p), perm)
		}
	}
	return os.ReadFile(p)
}

// normalizeSANs：证书必须覆盖的地址：127.0.0.1 与 localhost 固定在前，其余是当前用的局域网 IPv4
// 与用户填的「对外公布的地址」（主机名小写进 DNS SAN，IP 进 IP SAN；见 certSANs）。
func normalizeSANs(in []string) []string {
	out := []string{"127.0.0.1", "localhost"}
	seen := map[string]bool{"127.0.0.1": true, "localhost": true}
	var v4s, names []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || s == "localhost" {
			continue
		}
		if ip := net.ParseIP(trimBrackets(s)); ip != nil {
			if ip.To4() == nil || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
				continue
			}
			v4 := ip.To4().String()
			if seen[v4] {
				continue
			}
			seen[v4] = true
			v4s = append(v4s, v4)
			continue
		}
		name := strings.ToLower(s)
		if !validHostname(name) || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	sort.Strings(v4s)
	sort.Strings(names)
	return append(append(out, v4s...), names...)
}

// certSANs：证书里实际的地址（IP SAN + localhost）。与 normalizeSANs(want) 直接比：
// 证书缺了回环或 localhost、多了已经没在用的局域网地址，都会再安全地重签一张。
func (c *certStore) certSANs(cert *tls.Certificate) []string {
	if cert == nil || len(cert.Certificate) == 0 {
		return nil
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range leaf.DNSNames {
		// localhost 与用户填的「对外公布的地址」（别的不算：证书里多出来的名字说明该重签了）
		if d == "localhost" || validHostname(d) {
			out = append(out, d)
		}
	}
	for _, ip := range leaf.IPAddresses {
		out = append(out, ip.String())
	}
	return normalizeSANs(out)
}

// certMatchesKey：证书的公钥就是这把密钥（私钥没换）
func (c *certStore) certMatchesKey(cert *tls.Certificate, key *ecdsa.PrivateKey) bool {
	if cert == nil || len(cert.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return false
	}
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return false
	}
	cert.Leaf = leaf
	return pub.Equal(&key.PublicKey)
}

// certFresh：有效期还够（现在在有效期内，且离到期还超过 certRenewBefore）
func (c *certStore) certFresh(cert *tls.Certificate) bool {
	if cert == nil || len(cert.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return false
	}
	now := c.now()
	return now.After(leaf.NotBefore) && now.Add(certRenewBefore).Before(leaf.NotAfter)
}

type sansFile struct {
	Version int      `json:"version"`
	SANs    []string `json:"sans"`
}

// loadKey：读长期密钥；没有 / 读不懂 / 不是 ECDSA P-256 时才重新生成一把（旧密钥坏了只能换，
// 手机需要重新接受新公钥）。
func (c *certStore) loadKey() (*ecdsa.PrivateKey, []byte, error) {
	if raw, err := readTLSFile(c.path(tlsKeyFile)); err == nil {
		if block, _ := pem.Decode(raw); block != nil && block.Type == "PRIVATE KEY" {
			if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
				if ec, ok := k.(*ecdsa.PrivateKey); ok && ec.Curve == elliptic.P256() {
					return ec, raw, nil
				}
			}
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, errors.New("mobile control tls: could not generate a key")
	}
	keyPEM, err := keyPEMOf(key)
	if err != nil {
		return nil, nil, errors.New("mobile control tls: could not generate a key")
	}
	if err := utils.WritePrivateFileAtomic(c.path(tlsKeyFile), keyPEM); err != nil {
		return nil, nil, errors.New("mobile control tls: could not store the key")
	}
	return key, keyPEM, nil
}

func keyPEMOf(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// issue：用同一把密钥签一张覆盖 sans（已规范化）的自签证书。
func (c *certStore) issue(key *ecdsa.PrivateKey, keyPEM []byte, sans []string) (*tls.Certificate, []byte, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, errors.New("mobile control tls: could not issue a certificate")
	}
	cn := c.host
	if cn == "" {
		cn = "mobile-control"
	}
	now := c.now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"Nomi"}},
		// NotBefore 往前挪一小时：手机与电脑时钟差几秒也认
		NotBefore:             now.Add(-time.Hour).UTC(),
		NotAfter:              now.Add(certValidity).UTC(),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
	}
	for _, s := range sans {
		if ip := net.ParseIP(s); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else if validHostname(s) {
			// localhost 与用户填的「对外公布的地址」（Tailscale 的 MagicDNS 名、Cloudflare Tunnel 的主机名……）
			tmpl.DNSNames = append(tmpl.DNSNames, s)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, errors.New("mobile control tls: could not issue a certificate")
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, nil, errors.New("mobile control tls: could not pair the certificate")
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, errors.New("mobile control tls: could not issue a certificate")
	}
	pair.Leaf = leaf
	return &pair, certPEM, nil
}

// spkiPin：证书公钥的固定值 = SHA-256(SubjectPublicKeyInfo) 的小写 hex（64 个字符）。
// 配对载荷的 tls.spkiSha256 与手机 App 校验用的是同一个值；换证书、换 SAN 都不变，只有换密钥才变。
func spkiPin(cert *tls.Certificate) string {
	if cert == nil {
		return ""
	}
	if cert.Leaf == nil {
		if len(cert.Certificate) == 0 {
			return ""
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return ""
		}
		cert.Leaf = leaf
	}
	return SPKIPin(cert.Leaf)
}

// SPKIPin：leaf 公钥的固定值（小写 hex）
func SPKIPin(leaf *x509.Certificate) string {
	if leaf == nil {
		return ""
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

// NormalizePin：把手机报回来的固定值规范成小写 hex：接受 "AB:CD:…"、带空格的写法，也接受
// "sha256/…" 这种配置里常见的写法。不是 32 字节 hex 就返回空。
func NormalizePin(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256/")
	s = strings.NewReplacer(":", "", " ", "").Replace(s)
	if !isSHA256Hex(s) {
		return ""
	}
	return s
}

// PinnedLeaf：leaf 的公钥对不固定值 pin（hex）就返回错误。
func PinnedLeaf(leaf *x509.Certificate, pin string) error {
	want := NormalizePin(pin)
	if want == "" {
		return errors.New("invalid tls pin")
	}
	if SPKIPin(leaf) != want {
		return errors.New("tls certificate does not match the pinned key")
	}
	return nil
}

// PinnedTLSConfig：给 Go 客户端（测试、命令行）的 tls.Config；手机 App 的 Dart 客户端按同一规则固定。证书是自签的，
// 不按系统 CA 验链，而是**只认固定的公钥**：VerifyPeerCertificate 里比 SPKI 的 SHA-256，对不上就失败。
// 这正是「固定」而不是「不验」：没有对得上的 pin，任何证书都过不去。
func PinnedTLSConfig(pin string) *tls.Config {
	want := NormalizePin(pin)
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// 自签证书没有系统 CA 能验：跳过默认的链校验，下面按固定值验公钥（见 PinnedLeaf）。
		InsecureSkipVerify: true, //nolint:gosec // 自签证书：由 VerifyPeerCertificate 按 SPKI pin 强制校验
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("tls: no certificate")
			}
			if !isSHA256Hex(want) {
				return errors.New("invalid tls pin")
			}
			leaf, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return errors.New("tls: unreadable certificate")
			}
			return PinnedLeaf(leaf, want)
		},
	}
}
