package mobilecp

import (
	"errors"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// ErrQRTooLong：内容超过二维码（byte 模式，版本 40，纠错等级 M）能放下的字节数。
var ErrQRTooLong = errors.New("qr: content too long")

// qrNew / qrPNG：抽成变量只为测试里覆盖「超长」分支（库只回一句固定错误文本）。
var qrNew = func(text string) (*qrcode.QRCode, error) { return qrcode.New(text, qrcode.Medium) }

var qrPNG = func(q *qrcode.QRCode, size int) ([]byte, error) { return q.PNG(size) }

// QRPNG：把 text 编成 PNG。scale = 每个模块几像素（≤0 按 8），四周的静区由库负责
// （Bitmap 已含 4 个模块的静区，边长按模块数等比放大，所以每个模块正好是 scale 像素）。
//
// 配对链接是口令：这里不做任何日志，返回的错误也不带原文。
func QRPNG(text string, scale int) ([]byte, error) {
	if text == "" {
		return nil, errors.New("qr: empty content")
	}
	if scale <= 0 {
		scale = 8
	}
	q, err := qrNew(text)
	if err != nil {
		if strings.Contains(err.Error(), "too long") {
			return nil, ErrQRTooLong
		}
		return nil, errors.New("qr: encode failed")
	}
	side := len(q.Bitmap()) * scale
	png, err := qrPNG(q, side)
	if err != nil {
		return nil, errors.New("qr: png encode failed")
	}
	return png, nil
}
