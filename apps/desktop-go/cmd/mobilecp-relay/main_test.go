package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/mobilecprelay"
)

// 这些测试只碰纯函数：不监听端口、不建中继。

func TestParseOptionsDefaults(t *testing.T) {
	t.Parallel()
	o, err := parseOptions(nil)
	if err != nil {
		t.Fatalf("parseOptions(nil): %v", err)
	}
	if o.listen != "127.0.0.1:47910" {
		t.Errorf("listen = %q, want 127.0.0.1:47910", o.listen)
	}
	if o.accessSecretFile != "" {
		t.Errorf("accessSecretFile = %q, want empty", o.accessSecretFile)
	}
	if o.maxFrame != 1048576 {
		t.Errorf("maxFrame = %d, want 1048576", o.maxFrame)
	}
	if o.maxFrame != mobilecprelay.DefaultMaxFrame {
		t.Errorf("maxFrame = %d, want mobilecprelay.DefaultMaxFrame = %d", o.maxFrame, mobilecprelay.DefaultMaxFrame)
	}
	if o.idle != 10*time.Minute {
		t.Errorf("idle = %s, want 10m", o.idle)
	}
	if o.idle != mobilecprelay.DefaultIdle {
		t.Errorf("idle = %s, want mobilecprelay.DefaultIdle = %s", o.idle, mobilecprelay.DefaultIdle)
	}
	if o.maxMailboxes != 10000 {
		t.Errorf("maxMailboxes = %d, want 10000", o.maxMailboxes)
	}
	if o.maxMailboxes != mobilecprelay.DefaultMaxMailboxes {
		t.Errorf("maxMailboxes = %d, want mobilecprelay.DefaultMaxMailboxes = %d", o.maxMailboxes, mobilecprelay.DefaultMaxMailboxes)
	}
	if o.tlsCert != "" || o.tlsKey != "" {
		t.Errorf("tls = (%q, %q), want empty", o.tlsCert, o.tlsKey)
	}
	if o.tlsEnabled() {
		t.Error("tlsEnabled() = true by default, want false")
	}
}

func TestParseOptionsValues(t *testing.T) {
	t.Parallel()
	o, err := parseOptions([]string{
		"-listen", "127.0.0.1:0",
		"-access-secret-file", "/nonexistent/secret",
		"-max-frame", "4096",
		"-idle", "90s",
		"-max-mailboxes", "7",
		"-tls-cert", "cert.pem",
		"-tls-key", "key.pem",
	})
	if err != nil {
		t.Fatalf("parseOptions: %v", err)
	}
	if o.listen != "127.0.0.1:0" || o.accessSecretFile != "/nonexistent/secret" ||
		o.maxFrame != 4096 || o.idle != 90*time.Second || o.maxMailboxes != 7 ||
		o.tlsCert != "cert.pem" || o.tlsKey != "key.pem" {
		t.Errorf("unexpected options %+v", o)
	}
	if !o.tlsEnabled() {
		t.Error("tlsEnabled() = false with both cert and key")
	}
}

func TestParseOptionsRejects(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unknown flag", []string{"-nope"}, "flag provided but not defined"},
		{"positional", []string{"extra"}, "多余的参数"},
		{"empty listen", []string{"-listen", " "}, "-listen 不能为空"},
		{"listen no port", []string{"-listen", "127.0.0.1"}, "不是 host:port"},
		{"zero frame", []string{"-max-frame", "0"}, "-max-frame"},
		{"negative frame", []string{"-max-frame", "-1"}, "-max-frame"},
		{"half second idle", []string{"-idle", "500ms"}, "-idle"},
		{"idle too long", []string{"-idle", "48h"}, "-idle"},
		{"zero mailboxes", []string{"-max-mailboxes", "0"}, "-max-mailboxes"},
		{"cert only", []string{"-tls-cert", "c.pem"}, "-tls-cert 与 -tls-key"},
		{"key only", []string{"-tls-key", "k.pem"}, "-tls-cert 与 -tls-key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseOptions(tc.args)
			if err == nil {
				t.Fatalf("parseOptions(%q) = nil error, want error", tc.args)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestParseOptionsHelp(t *testing.T) {
	t.Parallel()
	_, err := parseOptions([]string{"-h"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseOptions(-h) = %v, want flag.ErrHelp", err)
	}
}

func TestValidAccessSecret(t *testing.T) {
	t.Parallel()
	valid := []string{
		"a",
		"Z9",
		"abc123",
		"AZaz09._~-",
		strings.Repeat("x", maxSecretLen),
	}
	for _, s := range valid {
		if !validAccessSecret(s) {
			t.Errorf("validAccessSecret(%q) = false, want true", s)
		}
	}
	invalid := []string{
		"",
		"has space",
		" leading",
		"trailing ",
		"a,b",
		"a:b",
		"tab\there",
		"line\nbreak",
		"slash/here",
		"plus+here",
		"eq=here",
		"密码",
		"caf\u00e9",
		strings.Repeat("x", maxSecretLen+1),
	}
	for _, s := range invalid {
		if validAccessSecret(s) {
			t.Errorf("validAccessSecret(%q) = true, want false", s)
		}
	}
}

func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func TestReadAccessSecret(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"plain", "s3cret-token_1.~", "s3cret-token_1.~"},
		{"trailing newline", "s3cret\n", "s3cret"},
		{"crlf and spaces", "  s3cret \r\n\t", "s3cret"},
		{"no trailing newline", "abc", "abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := writeTempFile(t, "secret", tc.content)
			got, err := readAccessSecret(p)
			if err != nil {
				t.Fatalf("readAccessSecret: %v", err)
			}
			if got != tc.want {
				t.Errorf("readAccessSecret = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadAccessSecretEmptyPath(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"", "   "} {
		got, err := readAccessSecret(p)
		if err != nil || got != "" {
			t.Errorf("readAccessSecret(%q) = (%q, %v), want (\"\", nil)", p, got, err)
		}
	}
}

func TestReadAccessSecretRejects(t *testing.T) {
	t.Parallel()
	t.Run("empty file", func(t *testing.T) {
		t.Parallel()
		p := writeTempFile(t, "secret", "\n\t \n")
		_, err := readAccessSecret(p)
		if err == nil || !strings.Contains(err.Error(), "是空的") {
			t.Fatalf("readAccessSecret(empty) = %v, want empty-file error", err)
		}
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error %q should name the file", err)
		}
	})
	t.Run("bad characters", func(t *testing.T) {
		t.Parallel()
		p := writeTempFile(t, "secret", "bad secret,\u00e9\n")
		_, err := readAccessSecret(p)
		if err == nil || !strings.Contains(err.Error(), "不合法") {
			t.Fatalf("readAccessSecret(bad) = %v, want invalid-secret error", err)
		}
		if strings.Contains(err.Error(), "bad secret") {
			t.Errorf("error leaks the file content: %q", err)
		}
	})
	t.Run("too long", func(t *testing.T) {
		t.Parallel()
		p := writeTempFile(t, "secret", strings.Repeat("a", maxSecretLen+1))
		if _, err := readAccessSecret(p); err == nil {
			t.Fatal("readAccessSecret(too long) = nil error, want error")
		}
	})
	t.Run("missing file", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(t.TempDir(), "does-not-exist")
		_, err := readAccessSecret(p)
		if err == nil || !strings.Contains(err.Error(), "读取访问口令文件") {
			t.Fatalf("readAccessSecret(missing) = %v, want read error", err)
		}
	})
}

func TestResolveAccessSecret(t *testing.T) {
	t.Parallel()
	got, err := resolveAccessSecret("")
	if err != nil || got != "" {
		t.Fatalf("resolveAccessSecret(\"\") = (%q, %v), want (\"\", nil)", got, err)
	}
	p := writeTempFile(t, "secret", "tok.en\n")
	got, err = resolveAccessSecret(p)
	if err != nil || got != "tok.en" {
		t.Fatalf("resolveAccessSecret(file) = (%q, %v), want (\"tok.en\", nil)", got, err)
	}
}

func TestPrintUsage(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	printUsage(&buf)
	out := buf.String()
	for _, want := range []string{
		"mobilecp-relay",
		"-listen",
		"127.0.0.1:47910",
		"-access-secret-file",
		"-max-frame",
		"-idle",
		"-max-mailboxes",
		"-tls-cert",
		"-tls-key",
		mobilecprelay.PathPrefix,
		mobilecprelay.Protocol,
		"/healthz",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("usage output missing %q", want)
		}
	}
}

func TestMainMain(t *testing.T) {
	t.Parallel()
	newLogger := func(t *testing.T, w io.Writer) *slog.Logger {
		return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}

	t.Run("help", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		code := mainMain([]string{"-h"}, &stdout, &stderr, newLogger(t, &stderr))
		if code != 0 {
			t.Fatalf("mainMain(-h) = %d, want 0", code)
		}
		if !strings.Contains(stdout.String(), "-listen") {
			t.Errorf("help should go to stdout, got %q", stdout.String())
		}
	})

	t.Run("bad flag", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		code := mainMain([]string{"-bogus"}, &stdout, &stderr, newLogger(t, &stderr))
		if code != 2 {
			t.Fatalf("mainMain(-bogus) = %d, want 2", code)
		}
		if strings.Contains(stdout.String(), "-listen") {
			t.Error("usage on error should go to stderr, not stdout")
		}
		if !strings.Contains(stderr.String(), "invalid arguments") {
			t.Errorf("stderr = %q, want invalid-arguments log", stderr.String())
		}
	})

	t.Run("bad secret file", func(t *testing.T) {
		t.Parallel()
		p := writeTempFile(t, "secret", "has space")
		var stdout, stderr bytes.Buffer
		code := mainMain([]string{"-access-secret-file", p}, &stdout, &stderr, newLogger(t, &stderr))
		if code != 2 {
			t.Fatalf("mainMain(bad secret) = %d, want 2", code)
		}
		if strings.Contains(stderr.String(), "has space") {
			t.Errorf("stderr leaks the secret: %q", stderr.String())
		}
		if !strings.Contains(stderr.String(), "invalid access secret") {
			t.Errorf("stderr = %q, want invalid-access-secret log", stderr.String())
		}
	})
}
