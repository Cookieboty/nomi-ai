package mobilecp

import (
	"bytes"
	"errors"
	"image/png"
	"strings"
	"testing"
)

func TestQRPNGPairingLink(t *testing.T) {
	link := "nomi-phone://pair#" + EncodePairPayload(PairPayload{
		Version: PairPayloadVersion, Host: "192.168.1.23", Port: 47821,
		Secret: strings.Repeat("0123456789abcdef", 4), Hostname: "studio-mac",
	})
	b, err := QRPNG(link, 6)
	if err != nil {
		t.Fatalf("QRPNG: %v", err)
	}
	if len(b) < 100 || !bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("not a PNG (%d bytes)", len(b))
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	// 16 字节 secret 的链接大约版本 8：25+8*4 = 57 个模块，6 像素 → ~342 px
	if s := img.Bounds().Dx(); s < 200 || s != img.Bounds().Dy() || s%6 != 0 {
		t.Fatalf("image side %d, want square multiple of scale", s)
	}
	if _, ok := img.(interface{ Opaque() bool }); ok && !img.(interface{ Opaque() bool }).Opaque() {
		t.Fatal("QR image should be opaque")
	}
}

func TestQRPNGRejects(t *testing.T) {
	if _, err := QRPNG("", 4); err == nil {
		t.Fatal("empty content: want error")
	}
	// 字节模式 40-M 的容量是 2331：再多就是超长
	if _, err := QRPNG(strings.Repeat("a", 2400), 1); !errors.Is(err, ErrQRTooLong) {
		t.Fatalf("err = %v, want ErrQRTooLong", err)
	}
	if _, err := QRPNG(strings.Repeat("a", 2000), 1); err != nil {
		t.Fatalf("2000 bytes should fit: %v", err)
	}
}

func TestQRPNGErrorCarriesNoContent(t *testing.T) {
	secret := strings.Repeat("SECRET-", 600)
	_, err := QRPNG(secret, 2)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("error leaks content: %v", err)
	}
}
