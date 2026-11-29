// Package nodeproc 复刻 Node child_process.spawn（libuv）的可观察行为：
// 按子进程 env 的 PATH 查找可执行文件（Windows：cwd 优先、.com/.exe、不跑 .cmd）、
// 'error'（spawn <file> ENOENT）后 'close'(-errno, null)、被信号杀死 close(null, 'SIGTERM')、
// stdout/stderr 按块回调（每块独立 UTF-8 解码，同 Buffer.toString('utf8')），
// 回调都在 jsrt 锁内执行（= JS 主线程）。
package nodeproc

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/procbox"
)

// Options：spawn 的 options 子集。
type Options struct {
	Cwd string
	Env []string // nil = 继承 process.env
	// WindowsVerbatimArguments：参数原样拼进命令行（cmd.exe /d /s /c "..."）
	Verbatim bool
	// Detached（Unix：新进程组 setsid；Windows：DETACHED_PROCESS）
	Detached bool
	// Stdio "ignore" 的流（0/1/2）
	IgnoreStdin, IgnoreStdout, IgnoreStderr bool
	// RawCallbacks 为 true 时，不进入 jsrt 全局锁，直接以原生并发安全方式派发子进程回调。
	RawCallbacks bool
	// Setup 可选钩子：在启动 stdout/stderr 读取与 wait goroutine（或 spawn 失败事件）前同步调用，
	// 供 RawCallbacks 模式下零竞态地注册 OnStdout/OnStderr/OnError/OnClose 回调。
	Setup func(*Child)
}

// SpawnError = Node 的 spawn 错误（err.code / err.errno / err.syscall / err.path / err.message）。
type SpawnError struct {
	Code    string
	Errno   int
	Syscall string
	Path    string
}

func (e *SpawnError) Error() string { return e.Syscall + " " + e.Path + " " + e.Code }

// Stdin = child.stdin（Writable）。
type Stdin struct {
	c        *Child
	w        io.WriteCloser
	writable bool
	mu       sync.Mutex
	queue    chan []byte
	// OnWrite：诊断记录（cliTrace.tap 改写 stdin.write）在写入前看到每个块
	OnWrite func(chunk string)
}

func (s *Stdin) Writable() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	w := s.writable
	s.mu.Unlock()
	return w
}

// Write 异步写（不阻塞调用方；EPIPE 等错误被吞）。
func (s *Stdin) Write(chunk string) bool {
	if s != nil && s.OnWrite != nil {
		s.OnWrite(chunk)
	}
	if s == nil {
		return false
	}
	s.mu.Lock()
	if !s.writable {
		s.mu.Unlock()
		return false
	}
	s.queue <- []byte(chunk)
	s.mu.Unlock()
	return true
}

// End = stdin.end()：写完排队的数据后关闭。
func (s *Stdin) End() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.writable {
		s.mu.Unlock()
		return
	}
	s.writable = false
	close(s.queue)
	s.mu.Unlock()
}

// Child = ChildProcess。支持原生并发（RawCallbacks）及过渡期 jsrt 两种回调调度模式。
type Child struct {
	mu           sync.Mutex
	rawCallbacks bool
	Pid          int
	exitCode     *int
	signalCode   string
	killed       bool
	termSignal   string // Windows：libuv 记下发出的信号，退出时报 (null, signal)
	Stdin        *Stdin
	cmd          *exec.Cmd
	box          *procbox.Box

	errFired   bool
	errVal     error
	exitFired  bool
	closeFired bool

	onStdout, onStderr []func(string)
	onStdoutBytes      []func([]byte)
	onClose            []func(code *int, signal string)
	onError            []func(error)
	onExit             []func(code *int, signal string)
}

func (c *Child) ExitCode() *int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exitCode
}

func (c *Child) SignalCode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.signalCode
}

func (c *Child) Killed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.killed
}

func (c *Child) OnStdout(f func(string)) {
	c.mu.Lock()
	c.onStdout = append(c.onStdout, f)
	c.mu.Unlock()
}

// OnStdoutBytes = stdout 'data' 未设编码时收到的 Buffer（原始字节）。
func (c *Child) OnStdoutBytes(f func([]byte)) {
	c.mu.Lock()
	c.onStdoutBytes = append(c.onStdoutBytes, f)
	c.mu.Unlock()
}

func (c *Child) OnStderr(f func(string)) {
	c.mu.Lock()
	c.onStderr = append(c.onStderr, f)
	c.mu.Unlock()
}

func (c *Child) OnClose(f func(code *int, signal string)) {
	c.mu.Lock()
	if c.closeFired && c.rawCallbacks {
		code, sig := c.exitCode, c.signalCode
		c.mu.Unlock()
		go f(code, sig)
		return
	}
	c.onClose = append(c.onClose, f)
	c.mu.Unlock()
}

func (c *Child) OnExit(f func(code *int, signal string)) {
	c.mu.Lock()
	if c.exitFired && c.rawCallbacks {
		code, sig := c.exitCode, c.signalCode
		c.mu.Unlock()
		go f(code, sig)
		return
	}
	c.onExit = append(c.onExit, f)
	c.mu.Unlock()
}

func (c *Child) OnError(f func(error)) {
	c.mu.Lock()
	if c.errFired && c.rawCallbacks && c.errVal != nil {
		err := c.errVal
		c.mu.Unlock()
		go f(err)
		return
	}
	c.onError = append(c.onError, f)
	c.mu.Unlock()
}

func cloneFns[T any](mu *sync.Mutex, src *[]T) []T {
	mu.Lock()
	defer mu.Unlock()
	if len(*src) == 0 {
		return nil
	}
	out := make([]T, len(*src))
	copy(out, *src)
	return out
}

// Spawn 启动子进程；RawCallbacks=false 时事件在 jsrt 宏任务中派发，为 true 时在 goroutine 中直接派发。
func Spawn(file string, args []string, o Options) *Child {
	c := &Child{rawCallbacks: o.RawCallbacks}
	env := o.Env
	if env == nil {
		env = os.Environ()
	} else {
		env = libuvEnv(env)
	}
	path, lerr := lookPath(file, o.Cwd, env)
	fail := func(errno int, code string) *Child {
		c.Stdin = &Stdin{c: c, writable: !o.IgnoreStdin, queue: make(chan []byte, 1024)}
		go func() {
			for range c.Stdin.queue {
			}
		}()
		e := &SpawnError{Code: code, Errno: errno, Syscall: "spawn", Path: file}
		runFail := func() {
			v := errno
			c.mu.Lock()
			c.exitCode = &v
			c.errVal = e
			c.errFired = true
			c.mu.Unlock()
			onErr := cloneFns(&c.mu, &c.onError)
			if o.RawCallbacks {
				for _, f := range onErr {
					f(e)
				}
			} else {
				jsrt.Dispatch(func() {
					for _, f := range onErr {
						f(e)
					}
				})
			}
			c.Stdin.End()
			c.mu.Lock()
			c.closeFired = true
			c.mu.Unlock()
			onCl := cloneFns(&c.mu, &c.onClose)
			if o.RawCallbacks {
				for _, f := range onCl {
					f(&v, "")
				}
			} else {
				jsrt.Dispatch(func() {
					for _, f := range onCl {
						f(&v, "")
					}
				})
			}
		}
		if o.Setup != nil {
			o.Setup(c)
		}
		if o.RawCallbacks {
			go runFail()
		} else {
			jsrt.Go(runFail)
		}
		return c
	}
	if lerr != nil {
		return fail(errnoOf(lerr), codeOf(lerr))
	}
	if o.Cwd != "" {
		if st, err := os.Stat(o.Cwd); err != nil || !st.IsDir() {
			return fail(errnoOf(errENOENT), "ENOENT")
		}
	}
	var stdinW io.WriteCloser
	var stdoutR, stderrR io.ReadCloser
	buildCmd := func() (*exec.Cmd, error) {
		cmd := exec.Command(path, args...)
		cmd.Args = append([]string{file}, args...)
		cmd.Dir = o.Cwd
		cmd.Env = env
		setSysProcAttr(cmd, file, path, args, o)
		var inW io.WriteCloser
		var outR, errR io.ReadCloser
		var err error
		if !o.IgnoreStdin {
			if inW, err = cmd.StdinPipe(); err != nil {
				return nil, err
			}
		}
		if !o.IgnoreStdout {
			if outR, err = cmd.StdoutPipe(); err != nil {
				if inW != nil {
					_ = inW.Close()
				}
				return nil, err
			}
		}
		if !o.IgnoreStderr {
			if errR, err = cmd.StderrPipe(); err != nil {
				if inW != nil {
					_ = inW.Close()
				}
				if outR != nil {
					_ = outR.Close()
				}
				return nil, err
			}
		}
		stdinW, stdoutR, stderrR = inW, outR, errR
		return cmd, nil
	}
	cmd, box, err := startChildCmd(buildCmd)
	if err != nil {
		if stdinW != nil {
			_ = stdinW.Close()
		}
		if stdoutR != nil {
			_ = stdoutR.Close()
		}
		if stderrR != nil {
			_ = stderrR.Close()
		}
		return fail(errnoOf(err), codeOf(err))
	}
	c.cmd = cmd
	c.box = box
	c.Pid = cmd.Process.Pid
	c.Stdin = &Stdin{c: c, w: stdinW, writable: stdinW != nil, queue: make(chan []byte, 4096)}
	if stdinW != nil {
		go func() {
			broken := false
			for b := range c.Stdin.queue {
				if broken {
					continue
				}
				if _, err := stdinW.Write(b); err != nil {
					broken = true // EPIPE：吞掉 stdin 的 error
				}
			}
			_ = stdinW.Close()
		}()
	}
	var wg sync.WaitGroup
	if o.Setup != nil {
		o.Setup(c)
	}
	pump := func(r io.Reader, cbs func() []func(string), raw func() []func([]byte)) {
		defer wg.Done()
		buf := make([]byte, 65536)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				rawc := append([]byte(nil), buf[:n]...)
				chunk := DecodeChunk(rawc)
				if o.RawCallbacks {
					for _, f := range cbs() {
						f(chunk)
					}
					if raw != nil {
						for _, f := range raw() {
							f(rawc)
						}
					}
				} else {
					jsrt.Run(func() {
						jsrt.Dispatch(func() {
							for _, f := range cbs() {
								f(chunk)
							}
							if raw != nil {
								for _, f := range raw() {
									f(rawc)
								}
							}
						})
					})
				}
			}
			if err != nil {
				return
			}
		}
	}
	if stdoutR != nil {
		wg.Add(1)
		go pump(stdoutR, func() []func(string) { return cloneFns(&c.mu, &c.onStdout) }, func() []func([]byte) { return cloneFns(&c.mu, &c.onStdoutBytes) })
	}
	if stderrR != nil {
		wg.Add(1)
		go pump(stderrR, func() []func(string) { return cloneFns(&c.mu, &c.onStderr) }, nil)
	}
	go func() {
		wg.Wait()
		werr := waitCmd(c.box, cmd)
		finish := func() {
			c.mu.Lock()
			ts := c.termSignal
			code, sig := exitStatus(cmd, werr, ts)
			c.exitCode = code
			c.signalCode = sig
			c.exitFired = true
			c.closeFired = true
			releaseCmdBox(c.box, cmd)
			c.mu.Unlock()
			c.Stdin.End()
			onEx := cloneFns(&c.mu, &c.onExit)
			onCl := cloneFns(&c.mu, &c.onClose)
			if o.RawCallbacks {
				for _, f := range onEx {
					f(code, sig)
				}
				for _, f := range onCl {
					f(code, sig)
				}
			} else {
				jsrt.Dispatch(func() {
					for _, f := range onEx {
						f(code, sig)
					}
				})
				jsrt.Dispatch(func() {
					for _, f := range onCl {
						f(code, sig)
					}
				})
			}
		}
		if o.RawCallbacks {
			finish()
		} else {
			jsrt.Run(finish)
		}
	}()
	return c
}

// Kill = child.kill(signal)（默认 SIGTERM）；返回是否送达，送达则 killed = true。
func (c *Child) Kill(signal string) bool {
	if signal == "" {
		signal = "SIGTERM"
	}
	c.mu.Lock()
	if c.cmd == nil || c.cmd.Process == nil || c.exitCode != nil {
		c.mu.Unlock()
		return false
	}
	proc := c.cmd.Process
	c.mu.Unlock()
	if err := killProcess(proc, signal); err != nil {
		return false
	}
	c.mu.Lock()
	c.killed = true
	c.termSignal = signal
	c.mu.Unlock()
	return true
}

// Decoder 保留占位（每块独立 toString，不跨块拼接多字节字符）。
type Decoder struct{}

// DecodeChunk = Buffer.toString('utf8')：WHATWG UTF-8 解码，非法序列按“最大子部分”换成 U+FFFD。
func DecodeChunk(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	i := 0
	for i < len(b) {
		c := b[i]
		if c < 0x80 {
			sb.WriteByte(c)
			i++
			continue
		}
		need, lo, hi := 0, byte(0x80), byte(0xBF)
		switch {
		case c >= 0xC2 && c <= 0xDF:
			need = 1
		case c == 0xE0:
			need, lo = 2, 0xA0
		case c >= 0xE1 && c <= 0xEC, c == 0xEE, c == 0xEF:
			need = 2
		case c == 0xED:
			need, hi = 2, 0x9F
		case c == 0xF0:
			need, lo = 3, 0x90
		case c >= 0xF1 && c <= 0xF3:
			need = 3
		case c == 0xF4:
			need, hi = 3, 0x8F
		default:
			sb.WriteRune(utf8.RuneError)
			i++
			continue
		}
		j := i + 1
		ok := true
		for k := 0; k < need; k++ {
			if j >= len(b) {
				ok = false
				break
			}
			x := b[j]
			l, h := byte(0x80), byte(0xBF)
			if k == 0 {
				l, h = lo, hi
			}
			if x < l || x > h {
				ok = false
				break
			}
			j++
		}
		if ok {
			sb.Write(b[i:j])
		} else {
			sb.WriteRune(utf8.RuneError)
		}
		i = j
	}
	return sb.String()
}

var errENOENT = errors.New("ENOENT")

func envGet(env []string, key string, fold bool) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		kv := env[i]
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if k == key || (fold && strings.EqualFold(k, key)) {
			return v, true
		}
	}
	return "", false
}

// LibuvEnv：给不走 Spawn、直接用 exec.Cmd 的调用方补上 Node child_process 在 Windows 上
// 自动注入的 libuv required_vars（其它平台原样返回）。
func LibuvEnv(env []string) []string { return libuvEnv(env) }
