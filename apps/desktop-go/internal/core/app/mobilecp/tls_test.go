package mobilecp

// tls_test.go：证书存储与固定值的单元测试（端到端见 mobilecp_test.go 的 TLS 一节）。
//
// 核心不变式：固定的是公钥（SPKI 的 SHA-256），不是整张证书。
//   - 同一把密钥重签（换 SAN / 续期 / 证书文件被删）：固定值不变；
//   - 换一把密钥：固定值一定变（手机要重新接受）；
//   - 固定值不是 32 字节 hex 时一律失败，而不是「不校验」。

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testCertStore(t *testing.T) *certStore {
	t.Helper()
	clk := &fakeClock{t: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}
	return newCertStore(filepath.Join(t.TempDir(), TLSDir), "test-mac", clk.Now)
}

func mustLoad(t *testing.T, c *certStore, want []string) []string {
	t.Helper()
	sans, err := c.load(want)
	if err != nil {
		t.Fatal(err)
	}
	return sans
}

func TestCertStorePinStableAcrossReissue(t *testing.T) {
	c := testCertStore(t)
	lan := []string{"198.51.100.23"}
	if sans := mustLoad(t, c, lan); strings.Join(sans, ",") != "127.0.0.1,localhost,198.51.100.23" {
		t.Fatalf("sans %v", sans)
	}
	pin := c.pin()
	if !isSHA256Hex(pin) {
		t.Fatalf("pin %q is not a sha256 hex", pin)
	}
	cert1 := c.certBytes()

	// 地址没变：不重签，pin 不变
	mustLoad(t, c, lan)
	if c.pin() != pin || string(c.certBytes()) != string(cert1) {
		t.Fatal("loading with the same SANs must keep the same certificate and pin")
	}

	// 地址变了：同一把密钥重签（证书不同），pin 相同
	mustLoad(t, c, []string{"198.51.100.99"})
	if c.pin() != pin {
		t.Fatalf("pin changed on re-issue with the same key: %s -> %s", pin, c.pin())
	}
	if string(c.certBytes()) == string(cert1) {
		t.Fatal("certificate should have been re-issued for the new SANs")
	}
	// 手上有旧证书的客户端（按旧 pin 固定）仍然能校验新证书
	if err := PinnedLeaf(leafOf(t, c.certBytes()), pin); err != nil {
		t.Fatalf("old pin rejected the re-issued certificate: %v", err)
	}

	// 模拟续期（时钟走 5 年）：同一把密钥再签一次，pin 还是不变
	c.now = func() time.Time { return time.Date(2031, 3, 1, 10, 0, 0, 0, time.UTC) }
	mustLoad(t, c, []string{"198.51.100.99"})
	if c.pin() != pin {
		t.Fatalf("pin changed on renewal: %s -> %s", pin, c.pin())
	}

	// 证书文件被删：同一把密钥重签，pin 不变
	if err := os.Remove(c.path(tlsCertFile)); err != nil {
		t.Fatal(err)
	}
	mustLoad(t, c, []string{"198.51.100.99"})
	if c.pin() != pin {
		t.Fatalf("pin changed after the certificate was re-issued from scratch: %s -> %s", pin, c.pin())
	}

	// 重新打开同一个目录（重启）：密钥与证书都还在，pin 不变
	c2 := newCertStore(c.dir, "test-mac", c.now)
	mustLoad(t, c2, []string{"198.51.100.99"})
	if c2.pin() != pin {
		t.Fatalf("pin changed across a reopen: %s -> %s", pin, c2.pin())
	}
}

func TestCertStoreDifferentKeyDifferentPin(t *testing.T) {
	a, b := testCertStore(t), testCertStore(t)
	mustLoad(t, a, nil)
	mustLoad(t, b, nil)
	if a.pin() == "" || a.pin() == b.pin() {
		t.Fatalf("two fresh keys share a pin: %q / %q", a.pin(), b.pin())
	}
	// 密钥坏了（读不懂）：只能换新密钥，pin 随之变（手机要重新接受新的公钥）
	old := a.pin()
	if err := os.WriteFile(a.path(tlsKeyFile), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustLoad(t, a, nil)
	if a.pin() == old {
		t.Fatal("pin must change when the key had to be regenerated")
	}
	// 新证书配的是新密钥：能够握手（用新 pin）
	srv := tlsServerConfig(t, a)
	client := PinnedTLSConfig(a.pin())
	checkHandshake(t, srv, client, true)
	checkHandshake(t, srv, PinnedTLSConfig(old), false)
}

func TestCertStoreFilesArePrivate(t *testing.T) {
	c := testCertStore(t)
	mustLoad(t, c, nil)
	// Windows 下 os.Stat 默认返回 0666（由系统 ACL 保护私有目录），不能按 POSIX 权限位断言；
	// 与 readTLSFile 同一条规则。密钥格式与「证书里没有私钥」在所有平台都检查。
	if runtime.GOOS != "windows" {
		for _, name := range []string{tlsKeyFile, tlsCertFile} {
			fi, err := os.Stat(c.path(name))
			if err != nil {
				t.Fatal(err)
			}
			if perm := fi.Mode().Perm(); perm&0o077 != 0 {
				t.Fatalf("%s has permissions %o, want 0600", name, perm)
			}
		}
	}
	key, err := os.ReadFile(c.path(tlsKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if block, _ := pem.Decode(key); block == nil || block.Type != "PRIVATE KEY" {
		t.Fatal("key.pem is not a PKCS#8 private key")
	}
	if strings.Contains(string(c.certBytes()), "PRIVATE KEY") {
		t.Fatal("cert.pem contains the private key")
	}
	if runtime.GOOS == "windows" {
		return
	}
	// 别人能改写的证书不读（能把别的公钥塞给手机）：按 0600 重读，必要时重签
	if err := os.Chmod(c.path(tlsCertFile), 0o644); err != nil {
		t.Fatal(err)
	}
	pin := c.pin()
	mustLoad(t, c, nil)
	if c.pin() != pin {
		t.Fatal("re-reading a world-writable certificate must keep the same pin")
	}
	fi, err := os.Stat(c.path(tlsCertFile))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("re-issued certificate permissions %o, want 0600", perm)
	}
}

func TestPinnedTLSConfigRejectsWrongPin(t *testing.T) {
	a, b := testCertStore(t), testCertStore(t)
	mustLoad(t, a, nil)
	mustLoad(t, b, nil)
	srv := tlsServerConfig(t, a)
	checkHandshake(t, srv, PinnedTLSConfig(a.pin()), true)
	// 冒号分隔的写法也是同一个固定值
	if err := PinnedLeaf(leafOf(t, a.certBytes()), colonPin(a.pin())); err != nil {
		t.Fatalf("colon-separated pin rejected: %v", err)
	}
	// 别的密钥的 pin：证书本身没问题，但不是固定的那把 → 拒绝
	checkHandshake(t, srv, PinnedTLSConfig(b.pin()), false)
	// 没有 pin / 形状不对：一律拒绝（不是「不校验」）
	for _, bad := range []string{"", "xyz", strings.Repeat("0", 63), strings.Repeat("g", 64)} {
		checkHandshake(t, srv, PinnedTLSConfig(bad), false)
		if err := PinnedLeaf(leafOf(t, a.certBytes()), bad); err == nil {
			t.Fatalf("PinnedLeaf(%q) accepted", bad)
		}
	}
	// 大小写、冒号、空格、sha256/ 前缀：都规范到小写 hex
	for _, v := range []string{strings.ToUpper(a.pin()), "sha256/" + a.pin(), colonPin(a.pin()), " " + a.pin() + " "} {
		checkHandshake(t, srv, PinnedTLSConfig(v), true)
	}
	if err := PinnedLeaf(nil, a.pin()); err == nil {
		t.Fatal("no leaf must fail")
	}
}

func TestNormalizePin(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	cases := map[string]string{
		pin:                              pin,
		strings.ToUpper(pin):             pin,
		"sha256/" + pin:                  pin,
		"SHA256/" + strings.ToUpper(pin): pin,
		" " + pin + "\n":                 pin,
		colonPin(pin):                    pin,
		"ab cd":                          "",
		"":                               "",
		"sha256/":                        "",
		strings.Repeat("a", 62):          "",
		strings.Repeat("a", 66):          "",
		"sha1/" + pin:                    "",
		pin + "zz":                       "",
	}
	for in, want := range cases {
		if got := NormalizePin(in); got != want {
			t.Errorf("NormalizePin(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeSANs(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{nil, "127.0.0.1,localhost"},
		{[]string{"192.168.1.20"}, "127.0.0.1,localhost,192.168.1.20"},
		{[]string{"192.168.1.20", "127.0.0.1", "localhost", "192.168.1.20"}, "127.0.0.1,localhost,192.168.1.20"},
		{[]string{" 10.0.0.5 ", "192.168.1.20"}, "127.0.0.1,localhost,10.0.0.5,192.168.1.20"},
		// 不该进证书的：IPv6、链路本地、未指定、不是主机名的、空
		{[]string{"::1", "fe80::1", "0.0.0.0", "*.example.com", "bad name", "1.2.3.4.5", "", "8.8.8.8"}, "127.0.0.1,localhost,8.8.8.8"},
		// 用户填的「对外公布的地址」：主机名小写进 DNS SAN（IP 在前面，主机名按字母序在后）
		{[]string{"192.168.1.20", "Studio.Tail1abc.TS.NET"}, "127.0.0.1,localhost,192.168.1.20,studio.tail1abc.ts.net"},
	}
	for _, c := range cases {
		if got := strings.Join(normalizeSANs(c.in), ","); got != c.want {
			t.Errorf("normalizeSANs(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// ---- 工具 ----

// colonPin：AB:CD:… 的写法（配置里常见）
func colonPin(pin string) string {
	var parts []string
	for i := 0; i+2 <= len(pin); i += 2 {
		parts = append(parts, pin[i:i+2])
	}
	return strings.Join(parts, ":")
}

// tlsServerConfig：把 store 的证书放到一个本地 TLS 服务端配置里（用 GetCertificate，与 Service 一致）
func tlsServerConfig(t *testing.T, c *certStore) *tls.Config {
	t.Helper()
	cfg := c.tlsConfig()
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("min version %x", cfg.MinVersion)
	}
	return cfg
}

func leafOf(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatal("no certificate in PEM")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// checkHandshake：真跑一次 TLS 握手（服务端用 srv，客户端用 client，经内存管道），断言成功 / 失败。
func checkHandshake(t *testing.T, srv, client *tls.Config, want bool) {
	t.Helper()
	start := time.Now()
	defer func() { t.Logf("handshake want=%v took %v", want, time.Since(start)) }()
	serverSide, clientSide := net.Pipe()
	defer serverSide.Close()
	defer clientSide.Close()
	s := tls.Server(serverSide, srv)
	c := tls.Client(clientSide, client)
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	srvErr := make(chan error, 1)
	go func() { srvErr <- s.Handshake() }()
	cerr := c.Handshake()
	if cerr != nil {
		// 客户端已经失败：关掉服务端那一半，让它立刻报错而不是等到超时
		_ = c.Close()
	}
	serr := <-srvErr
	if want {
		if cerr != nil || serr != nil {
			t.Fatalf("handshake failed (client %v, server %v), want success", cerr, serr)
		}
		return
	}
	if cerr == nil || serr == nil {
		t.Fatalf("handshake succeeded (client %v, server %v) with a bad pin, want failure", cerr, serr)
	}
}
