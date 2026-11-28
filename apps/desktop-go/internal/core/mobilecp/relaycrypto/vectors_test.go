package relaycrypto

// vectors_test.go：共享测试向量 testdata/vectors.json 的读写、生成/校验与 Go↔JS 互通。
//
//   go test ./internal/core/mobilecp/relaycrypto -run 'Vectors'            # 校验提交的文件
//   go test ./internal/core/mobilecp/relaycrypto -run 'Vectors' -update    # 重新生成（工具变了才用）
//
// 这个文件同时被 relaycrypto.js 的 node --test 读取（apps/desktop-go/internal/core/mobilecp/relaycrypto.test.mjs）：
// 两边用同一份 relayKey、盐与明文，必须封出逐字节相同的帧、派生相同的 mailboxId / relayAuth。

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/repotest"
)

var updateVectors = flag.Bool("update", false, "重新生成 relaycrypto/testdata/vectors.json")

// 固定的测试输入（JS 测试里照抄同一组十六进制）。
const (
	testRelayKeyHex    = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	testDesktopSaltHex = "f0e1d2c3b4a5968778695a4b3c2d1e0f00ffeeddccbbaa998877665544332211"
	testPhoneSaltHex   = "102132435465768798a9bacbdcedfe0f00112233445566778899aabbccddeeff"
)

type testVectorFrame struct {
	Counter       uint64 `json:"counter"`
	PlaintextUTF8 string `json:"plaintextUtf8"`
	Frame         string `json:"frame"` // base64url（无补位），整帧
}

type testVectors struct {
	Note          string            `json:"note"`
	RelayKeyHex   string            `json:"relayKeyHex"`
	DesktopSalt   string            `json:"desktopSaltHex"`
	PhoneSalt     string            `json:"phoneSaltHex"`
	MailboxID     string            `json:"mailboxId"`
	RelayAuth     string            `json:"relayAuth"`
	D2PFrames     []testVectorFrame `json:"d2pFrames"` // 桌面→手机
	P2DFrames     []testVectorFrame `json:"p2dFrames"` // 手机→桌面
	VectorVersion int               `json:"vectorVersion"`
}

const vectorsFile = "testdata/vectors.json"

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex %q: %v", s, err)
	}
	return b
}

// buildVectors 用固定的 relayKey / 盐 / 明文，按规范封帧（Go 实现），生成向量文件的内容。
func buildVectors(t *testing.T) testVectors {
	t.Helper()
	relayKey := mustHex(t, testRelayKeyHex)
	desktopSalt := mustHex(t, testDesktopSaltHex)
	phoneSalt := mustHex(t, testPhoneSaltHex)
	mailboxID, relayAuth, err := Derive(relayKey)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	desktop, err := NewSession(relayKey, RoleDesktop, desktopSalt, phoneSalt, mailboxID)
	if err != nil {
		t.Fatalf("desktop session: %v", err)
	}
	phone, err := NewSession(relayKey, RolePhone, desktopSalt, phoneSalt, mailboxID)
	if err != nil {
		t.Fatalf("phone session: %v", err)
	}
	// 明文就是 mobilecp.v1 的消息（请求、响应、事件各一条；手机侧含中文与多字节 UTF-8）。
	d2p := []string{
		`{"v":1,"id":"1","method":"sessions.list","params":{}}`,
		`{"v":1,"id":"2","result":{"sessions":[]}}`,
		`{"v":1,"event":{"type":"session.update","seq":7}}`,
	}
	p2d := []string{
		`{"v":1,"id":"a","method":"message.send","params":{"sessionId":"s1","text":"你好"}}`,
		`{"v":1,"id":"b","result":{"ok":true}}`,
		`{"v":1,"id":"c","method":"session.stop","params":{"sessionId":"s1"}}`,
	}
	frames := func(sealer, opener *Session, texts []string) []testVectorFrame {
		out := make([]testVectorFrame, 0, len(texts))
		for i, text := range texts {
			frame := sealer.Seal([]byte(text))
			got, err := opener.Open(frame)
			if err != nil {
				t.Fatalf("open vector %d: %v", i, err)
			}
			if string(got) != text {
				t.Fatalf("vector %d round trip mismatch", i)
			}
			out = append(out, testVectorFrame{
				Counter:       uint64(i),
				PlaintextUTF8: text,
				Frame:         base64.RawURLEncoding.EncodeToString(frame),
			})
		}
		return out
	}
	return testVectors{
		Note: "nomi mobilecp relay v1 end-to-end crypto vectors; Go relaycrypto.go and pwa/relaycrypto.js must " +
			"produce these byte-for-byte. Regenerate with: go test -run Vectors -update",
		RelayKeyHex:   testRelayKeyHex,
		DesktopSalt:   testDesktopSaltHex,
		PhoneSalt:     testPhoneSaltHex,
		MailboxID:     mailboxID,
		RelayAuth:     relayAuth,
		D2PFrames:     frames(desktop, phone, d2p),
		P2DFrames:     frames(phone, desktop, p2d),
		VectorVersion: 1,
	}
}

func TestVectorsMatchCommitted(t *testing.T) {
	want := buildVectors(t)
	raw, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	raw = append(raw, '\n')
	if *updateVectors {
		if err := os.MkdirAll(filepath.Dir(vectorsFile), 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(vectorsFile, raw, 0o644); err != nil {
			t.Fatalf("write %s: %v", vectorsFile, err)
		}
		t.Logf("wrote %s", vectorsFile)
	}
	got, err := os.ReadFile(vectorsFile)
	if err != nil {
		t.Fatalf("read %s (run with -update to create): %v", vectorsFile, err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("%s does not match this implementation; regenerate with: go test -run Vectors -update", vectorsFile)
	}
}

// TestVectorsOpen 从文件读回向量并逐帧解开（不只是自己刚生成的那份），确保文件内容真的可用。
func TestVectorsOpen(t *testing.T) {
	raw, err := os.ReadFile(vectorsFile)
	if err != nil {
		t.Fatalf("read %s: %v", vectorsFile, err)
	}
	var v testVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("parse: %v", err)
	}
	relayKey := mustHex(t, v.RelayKeyHex)
	mailboxID, relayAuth, err := Derive(relayKey)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if mailboxID != v.MailboxID || relayAuth != v.RelayAuth {
		t.Fatalf("derived values differ from vectors")
	}
	desktop, err := NewSession(relayKey, RoleDesktop, mustHex(t, v.DesktopSalt), mustHex(t, v.PhoneSalt), v.MailboxID)
	if err != nil {
		t.Fatalf("desktop: %v", err)
	}
	phone, err := NewSession(relayKey, RolePhone, mustHex(t, v.DesktopSalt), mustHex(t, v.PhoneSalt), v.MailboxID)
	if err != nil {
		t.Fatalf("phone: %v", err)
	}
	if len(v.D2PFrames) != 3 || len(v.P2DFrames) != 3 {
		t.Fatalf("want 3 frames per direction, got %d / %d", len(v.D2PFrames), len(v.P2DFrames))
	}
	check := func(name string, opener *Session, frames []testVectorFrame) {
		for _, f := range frames {
			frame, err := base64.RawURLEncoding.DecodeString(f.Frame)
			if err != nil {
				t.Fatalf("%s counter %d: base64: %v", name, f.Counter, err)
			}
			// 帧头就是规范里的 1 字节版本 + 8 字节大端 counter。
			if frame[0] != Version {
				t.Fatalf("%s counter %d: version byte %#x", name, f.Counter, frame[0])
			}
			got, err := opener.Open(frame)
			if err != nil {
				t.Fatalf("%s counter %d: %v", name, f.Counter, err)
			}
			if string(got) != f.PlaintextUTF8 {
				t.Fatalf("%s counter %d: plaintext mismatch", name, f.Counter)
			}
		}
	}
	check("d2p", phone, v.D2PFrames)
	check("p2d", desktop, v.P2DFrames)
}

// goNode 找 node；本地没有就跳过（CI 必须失败）。
func goNode(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		repotest.SkipOrFail(t, "node not found in PATH")
	}
	return node
}

// TestVectorsInteropJS 跑 relaycrypto.test.mjs（node --test）：JS 从同一份向量读，封同样的帧、
// 解 Go 封的帧，并把 JS 封的帧交回 Go 解（互通两个方向）。
func TestVectorsInteropJS(t *testing.T) {
	node := goNode(t)
	script := repotest.RepoPath("apps", "desktop-go", "internal", "core", "mobilecp", "relaycrypto.test.mjs")
	cmd := exec.Command(node, "--test", script)
	cmd.Dir = repotest.RepoRoot()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --test %s: %v\n%s", filepath.Base(script), err, strings.TrimSpace(string(out)))
	}
}
