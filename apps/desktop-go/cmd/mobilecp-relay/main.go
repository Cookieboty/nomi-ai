// Command mobilecp-relay：可选的自托管中继（三期）。
//
// 这是 internal/mobilecprelay 的薄命令行外壳：解析参数 → 建中继 → 挂到 http.Server 上 → 等信号退出。
// 默认只监听 127.0.0.1；要给别人用就自己放在带 TLS 的反向代理后面（Caddy / nginx），见 README.md。
//
// 它不碰任何密钥：不读 relayKey，不存帧，不落盘；参数里唯一像秘密的是访问口令，只读一次文件、
// 交给 mobilecprelay.Config，从不进日志。
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/mobilecprelay"
)

const (
	defaultListen = "127.0.0.1:47910"

	// shutdownTimeout：收到信号后等在途的请求 / 升级收尾的时间，到点再强关所有中继连接。
	shutdownTimeout = 10 * time.Second
	// readHeaderTimeout：握手前读请求头的上限（挡住慢慢吞吞的连接）。
	readHeaderTimeout = 10 * time.Second
)

// options 是解析后的全部参数（纯数据，方便测试）。
type options struct {
	listen           string
	accessSecretFile string
	maxFrame         int
	idle             time.Duration
	maxMailboxes     int
	tlsCert          string
	tlsKey           string
}

// parseOptions 解析参数并做与文件无关的校验（不读文件、不开监听）。
func parseOptions(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("mobilecp-relay", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.listen, "listen", defaultListen, "监听地址（默认只在本机回环上）")
	fs.StringVar(&o.accessSecretFile, "access-secret-file", "",
		"可选：访问口令文件。文件内容去掉首尾空白后作为口令，只允许 [A-Za-z0-9._~-]")
	fs.IntVar(&o.maxFrame, "max-frame", mobilecprelay.DefaultMaxFrame, "单条消息的字节上限")
	fs.DurationVar(&o.idle, "idle", mobilecprelay.DefaultIdle, "空闲多久开始探活（静默超过 3 倍才断开）")
	fs.IntVar(&o.maxMailboxes, "max-mailboxes", mobilecprelay.DefaultMaxMailboxes, "内存里同时存在的邮箱上限")
	fs.StringVar(&o.tlsCert, "tls-cert", "", "可选：TLS 证书文件（与 -tls-key 一起给，或都不给）")
	fs.StringVar(&o.tlsKey, "tls-key", "", "可选：TLS 私钥文件（与 -tls-cert 一起给，或都不给）")
	if err := fs.Parse(args); err != nil {
		return options{}, usageError(err)
	}
	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("多余的参数：%q（只接受 -flag 形式）", fs.Args())
	}
	if err := o.validate(); err != nil {
		return options{}, err
	}
	return o, nil
}

func usageError(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return fmt.Errorf("%v（-h 看全部参数）", err)
}

// validate 是纯校验：地址能解析、体积 / 时长 / 数量是正数、TLS 要么都给要么都不给。
func (o options) validate() error {
	if strings.TrimSpace(o.listen) == "" {
		return errors.New("-listen 不能为空")
	}
	if _, _, err := net.SplitHostPort(o.listen); err != nil {
		return fmt.Errorf("-listen %q 不是 host:port：%v", o.listen, err)
	}
	if o.maxFrame <= 0 {
		return fmt.Errorf("-max-frame 必须是正数，收到 %d", o.maxFrame)
	}
	if o.idle < time.Second || o.idle > 24*time.Hour {
		return fmt.Errorf("-idle 必须在 1s 到 24h 之间，收到 %s", o.idle)
	}
	if o.maxMailboxes <= 0 {
		return fmt.Errorf("-max-mailboxes 必须是正数，收到 %d", o.maxMailboxes)
	}
	if (o.tlsCert == "") != (o.tlsKey == "") {
		return errors.New("-tls-cert 与 -tls-key 要么都给，要么都不给")
	}
	return nil
}

// tlsEnabled：是否自己终止 TLS（否则应该放在反向代理后面）。
func (o options) tlsEnabled() bool { return o.tlsCert != "" && o.tlsKey != "" }

// validAccessSecret：访问口令会作为 WebSocket 子协议令牌
// （nomi-relay-access.<口令>）发出去，所以只能是 URL 安全的令牌字符，且不能为空。
// 允许 . _ ~ - 与字母数字，其余（空白、逗号、冒号、非 ASCII 等）一律拒绝。
func validAccessSecret(s string) bool {
	if s == "" || len(s) > maxSecretLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '.', c == '_', c == '~', c == '-':
		default:
			return false
		}
	}
	return true
}

// readAccessSecret 读访问口令文件：去掉首尾空白，再按 validAccessSecret 校验。
// 错误信息里只有文件名，绝不带文件内容。
func readAccessSecret(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取访问口令文件 %s 失败：%v", path, err)
	}
	secret := strings.TrimSpace(string(raw))
	if secret == "" {
		return "", fmt.Errorf("访问口令文件 %s 是空的（先往里面写一个口令，权限建议 0600）", path)
	}
	if !validAccessSecret(secret) {
		return "", fmt.Errorf("访问口令文件 %s 里的口令不合法：长度须为 1–%d 字节，只能用字母、数字与 . _ ~ -"+
			"（它作为 WebSocket 子协议发送，不能有空白、逗号，也不能是非 ASCII 字符）", path, maxSecretLen)
	}
	return secret, nil
}

// resolveAccessSecret：没给文件就没有口令；给了就必须读得出合法口令。
func resolveAccessSecret(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	return readAccessSecret(path)
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	// os.Exit 不跑 defer，所以真正的逻辑放在 mainMain 里，错误码在这里统一退。
	os.Exit(mainMain(os.Args[1:], os.Stdout, os.Stderr, logger))
}

// mainMain 返回进程退出码：0 正常退出（含 -h），1 运行期出错，2 参数 / 口令文件不合法。
func mainMain(args []string, stdout, stderr io.Writer, logger *slog.Logger) int {
	o, err := parseOptions(args)
	if errors.Is(err, flag.ErrHelp) {
		printUsage(stdout)
		return 0
	}
	if err != nil {
		logger.Error("invalid arguments", "err", err)
		printUsage(stderr)
		return 2
	}
	secret, err := resolveAccessSecret(o.accessSecretFile)
	if err != nil {
		// 错误里没有口令内容，只有文件名。
		logger.Error("invalid access secret", "err", err)
		return 2
	}
	if err := run(o, secret, logger); err != nil {
		logger.Error("relay exited", "err", err)
		return 1
	}
	return 0
}

func printUsage(w io.Writer) {
	o := options{
		listen:       defaultListen,
		maxFrame:     mobilecprelay.DefaultMaxFrame,
		idle:         mobilecprelay.DefaultIdle,
		maxMailboxes: mobilecprelay.DefaultMaxMailboxes,
	}
	fmt.Fprintf(w, `mobilecp-relay：可选的 Nomi 自托管中继（默认不用；Nomi 不运营任何公共中继）。

用法：mobilecp-relay [参数]

  -listen %s
        监听地址（默认只在本机回环上；对外请放在带 TLS 的反向代理后面）
  -access-secret-file <文件>（可选）
        访问口令（%d 字节以内，只用 [A-Za-z0-9._~-]）。
  -max-frame %d
        单条消息的字节上限。
  -idle %s
        空闲探活间隔，静默超过 3 倍才断开。
  -max-mailboxes %d
        内存里同时存在的邮箱上限。
  -tls-cert <文件> -tls-key <文件>（可选，要么都给要么都不给）
        自己终止 TLS，不放在反向代理后面时用。

端点：GET /healthz（健康检查）、GET %s{mailboxId}（WebSocket，子协议 %s）。
详见 README.md。
`, o.listen, maxSecretLen, o.maxFrame, o.idle, o.maxMailboxes, mobilecprelay.PathPrefix, mobilecprelay.Protocol)
}

// maxSecretLen：口令上限。子协议头总长按 WebSocket 的惯例控制在 128 字节内
// （"nomi-relay-access." 占 18 字节），留点余量给别的子协议。
const maxSecretLen = 110

// run 建中继、开监听、等 SIGINT / SIGTERM，然后优雅退出。
func run(o options, accessSecret string, logger *slog.Logger) error {
	relay := mobilecprelay.New(mobilecprelay.Config{
		AccessSecret: accessSecret,
		MaxFrame:     o.maxFrame,
		IdleTimeout:  o.idle,
		MaxMailboxes: o.maxMailboxes,
		Logger:       logger,
	})
	// BaseContext 让 Shutdown 取消在途处理（包括还在跑读循环的 WebSocket）。
	base, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv := &http.Server{
		Handler:           relay.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return base },
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	ln, err := net.Listen("tcp", o.listen)
	if err != nil {
		return fmt.Errorf("监听 %s 失败：%w", o.listen, err)
	}
	scheme := "http"
	if o.tlsEnabled() {
		cert, err := tls.LoadX509KeyPair(o.tlsCert, o.tlsKey)
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("加载 TLS 证书失败（-tls-cert / -tls-key）：%w", err)
		}
		ln = tls.NewListener(ln, &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		})
		scheme = "https"
	}

	// 启动行：只听地址、TLS 与有没有口令，绝不打印口令本身。
	logger.Info("mobilecp-relay starting",
		"listen", ln.Addr().String(),
		"url", scheme+"://"+ln.Addr().String(),
		"tls", onOff(o.tlsEnabled()),
		"access_secret", onOff(accessSecret != ""),
		"max_frame", o.maxFrame,
		"idle", o.idle.String(),
		"max_mailboxes", o.maxMailboxes,
	)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var runErr error
	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			runErr = fmt.Errorf("serve: %w", err)
		}
	case <-ctx.Done():
		logger.Info("mobilecp-relay stopping", "reason", "signal")
	}

	// 优雅退出：先让 HTTP 收尾（最多 10s），再以 CloseShutdown 关掉所有中继连接。
	logger.Info("mobilecp-relay shutting down", "timeout", shutdownTimeout.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	relay.CloseAll()
	// Shutdown 只关了监听与空闲连接；升级过的 WebSocket 不在 HTTP 的管辖内，直接关服务器收尾。
	_ = srv.Close()
	logger.Info("mobilecp-relay stopped", "mailboxes_left", relay.MailboxCount())
	if shutdownErr != nil && !errors.Is(shutdownErr, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", shutdownErr)
	}
	return runErr
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
