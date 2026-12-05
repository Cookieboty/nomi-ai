//go:build windows

package procbox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// syncBuffer guards bytes.Buffer for concurrent stdout copy vs test reads (-race).
type syncBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

const helperEnv = "NOMI_PROCBOX_TEST_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		os.Exit(runHelper(mode))
	}
	os.Exit(m.Run())
}

type tokenReport struct {
	Restricted           bool     `json:"restricted"`
	AdminMember          bool     `json:"adminMember"`
	AdminDenyOnly        bool     `json:"adminDenyOnly"`
	AdminGroupPresent    bool     `json:"adminGroupPresent"`
	PrivilegeCount       int      `json:"privilegeCount"`
	EnabledPrivCount     int      `json:"enabledPrivCount"`
	HasDangerousPriv     bool     `json:"hasDangerousPriv"`
	PrivilegeQueryError  string   `json:"privilegeQueryError,omitempty"`
	MembershipQueryError string   `json:"membershipQueryError,omitempty"`
	Warnings             []string `json:"warnings,omitempty"`
}

func runHelper(mode string) int {
	switch mode {
	case "sleep":
		time.Sleep(60 * time.Second)
		return 0

	case "spawn-grandchild":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		gc := exec.Command(exe)
		gc.Env = append(os.Environ(), helperEnv+"=sleep")
		if err := gc.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		if err := os.WriteFile(os.Getenv("NOMI_PROCBOX_GC_PID_FILE"), []byte(strconv.Itoa(gc.Process.Pid)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 4
		}
		fmt.Println("ready")
		time.Sleep(60 * time.Second)
		return 0

	case "inspect-token":
		rep := inspectCurrentToken()
		_ = json.NewEncoder(os.Stdout).Encode(rep)
		return 0

	case "clipboard-write-read":
		// 先写 mark 再读回：成功说明当前（非 Strict）档位能正常使用剪贴板
		mark := os.Getenv("NOMI_PROCBOX_CLIP_MARK")
		fmt.Println("WRITE_" + clipboardWrite(mark))
		fmt.Println("READ_" + clipboardRead(mark))
		return 0

	case "clipboard-read-write":
		// 先读（期望读不到 CLI 写下的 mark，才说明读限制生效）再写（期望写失败），报告两项
		fmt.Println("READ_" + clipboardRead(os.Getenv("NOMI_PROCBOX_CLIP_MARK")))
		fmt.Println("WRITE_" + clipboardWrite(os.Getenv("NOMI_PROCBOX_CLIP_MARK2")))
		return 0

	case "active-limit":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		c1 := exec.Command(exe)
		c1.Env = append(os.Environ(), helperEnv+"=sleep")
		err1 := c1.Start()
		c2 := exec.Command(exe)
		c2.Env = append(os.Environ(), helperEnv+"=sleep")
		err2 := c2.Start()
		fmt.Printf("C1=%v|C2=%v\n", err1 == nil, err2 == nil)
		if err1 == nil && c1.Process != nil {
			_ = c1.Process.Kill()
			_ = c1.Wait()
		}
		if err2 == nil && c2.Process != nil {
			_ = c2.Process.Kill()
			_ = c2.Wait()
		}
		return 0
	}
	return 1
}

func inspectCurrentToken() tokenReport {
	var rep tokenReport
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &tok); err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
		return rep
	}
	defer tok.Close()

	if r, err := tok.IsRestricted(); err == nil {
		rep.Restricted = r
	} else {
		rep.Warnings = append(rep.Warnings, "IsRestricted:"+err.Error())
	}

	adminSid, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err == nil {
		// CheckTokenMembership 需要 impersonation token。
		var imp windows.Token
		if derr := windows.DuplicateTokenEx(tok, windows.TOKEN_QUERY, nil, windows.SecurityIdentification, windows.TokenImpersonation, &imp); derr == nil {
			m, merr := imp.IsMember(adminSid)
			_ = imp.Close()
			if merr != nil {
				rep.MembershipQueryError = merr.Error()
			} else {
				rep.AdminMember = m
			}
		}
		if gs, gerr := tok.GetTokenGroups(); gerr == nil {
			for _, g := range gs.AllGroups() {
				if windows.EqualSid(g.Sid, adminSid) {
					rep.AdminGroupPresent = true
					if g.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY != 0 && g.Attributes&windows.SE_GROUP_ENABLED == 0 {
						rep.AdminDenyOnly = true
					}
				}
			}
		}
	}

	var need uint32
	_ = windows.GetTokenInformation(tok, windows.TokenPrivileges, nil, 0, &need)
	if need > 0 {
		buf := make([]byte, need)
		if perr := windows.GetTokenInformation(tok, windows.TokenPrivileges, &buf[0], need, &need); perr != nil {
			rep.PrivilegeQueryError = perr.Error()
		} else {
			tp := (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0]))
			privs := tp.AllPrivileges()
			rep.PrivilegeCount = len(privs)
			for _, p := range privs {
				if p.Attributes&windows.SE_PRIVILEGE_ENABLED != 0 {
					rep.EnabledPrivCount++
				}
				if isDangerousPrivilege(p.Luid) {
					rep.HasDangerousPriv = true
				}
			}
		}
	}
	return rep
}

func isDangerousPrivilege(luid windows.LUID) bool {
	adv := windows.NewLazySystemDLL("advapi32.dll")
	lookupName := adv.NewProc("LookupPrivilegeNameW")
	buf := make([]uint16, 128)
	n := uint32(len(buf))
	r, _, _ := lookupName.Call(0, uintptr(unsafe.Pointer(&luid)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return false
	}
	name := windows.UTF16ToString(buf[:n])
	switch name {
	case "SeDebugPrivilege", "SeBackupPrivilege", "SeRestorePrivilege", "SeTakeOwnershipPrivilege", "SeImpersonatePrivilege", "SeLoadDriverPrivilege":
		return true
	}
	return false
}

func helperCmd(t *testing.T, mode string, extraEnv ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(append(os.Environ(), helperEnv+"="+mode), extraEnv...)
	return cmd
}

func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

// runTokenReport：起一个（是否在盒子里都行）辅助进程，读回它自己的令牌属性作为基线 / 盒内快照
func runTokenReport(t *testing.T, box *Box) tokenReport {
	t.Helper()
	var out bytes.Buffer
	cmd := helperCmd(t, "inspect-token")
	cmd.Stdout = &out
	if box != nil {
		if err := box.Start(cmd); err != nil {
			t.Fatalf("box.Start: %v", err)
		}
		if err := box.Wait(); err != nil {
			t.Fatalf("box.Wait: %v", err)
		}
	} else if err := cmd.Run(); err != nil {
		t.Fatalf("baseline helper: %v", err)
	}
	var rep tokenReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal tokenReport (%q): %v", out.String(), err)
	}
	return rep
}

// 产品用 CreateRestrictedToken(DISABLE_MAX_PRIVILEGE|LUA_TOKEN)、不传 SidsToRestrict 创建受限令牌。
// Win32 的 IsTokenRestricted 只表示「令牌里有 restricting SIDs 列表」，这种情况必然为 false，
// 所以这里不断言 IsRestricted，改断言产品真正承诺的属性：管理员组转 deny-only（不再是有效成员）、
// 高危特权被去掉、特权数降到基线以下（通常只剩 SeChangeNotifyPrivilege）。
// 先在盒子外跑同一个 helper 拿基线，再在 ProfileStrict 盒子里跑，避免依赖 CI runner 恰好以管理员身份运行。
func TestRestrictedTokenStripsPrivilegesAndAdminSID(t *testing.T) {
	base := runTokenReport(t, nil)

	box := New(Config{Profile: ProfileStrict})
	defer box.Close()
	inBox := runTokenReport(t, box)
	if restrictedTokenDisabled.Load() {
		t.Skip("host denied CreateProcessAsUser with restricted token")
	}

	if inBox.AdminMember {
		t.Fatalf("admin SID must not be an effective member in the restricted token: %+v", inBox)
	}
	if inBox.MembershipQueryError != "" && base.MembershipQueryError == "" {
		t.Fatalf("Could not check admin membership inside the box: %+v", inBox)
	}
	if inBox.HasDangerousPriv {
		t.Fatalf("dangerous privileges must be stripped, in box: %+v", inBox)
	}
	if inBox.PrivilegeQueryError != "" {
		t.Fatalf("Could not read privileges inside the box: %+v", inBox)
	}
	if inBox.PrivilegeCount > 1 {
		t.Fatalf("restricted token must keep at most one privilege (SeChangeNotifyPrivilege): %+v", inBox)
	}
	if base.PrivilegeCount > 1 && inBox.PrivilegeCount >= base.PrivilegeCount {
		t.Fatalf("restricted token must drop privileges: baseline %d, in box %d", base.PrivilegeCount, inBox.PrivilegeCount)
	}
	if baseHasAdminGroup(base) && !inBox.AdminDenyOnly {
		t.Fatalf("Administrators group must be deny-only in the restricted token: %+v", inBox)
	}
}

// baseHasAdminGroup：基线令牌里有 Administrators 组（无论是否启用 / deny-only），盒内就必须转成 deny-only
func baseHasAdminGroup(rep tokenReport) bool {
	return rep.AdminGroupPresent
}

func TestJobObjectKillsGrandchildTree(t *testing.T) {
	box := New(Config{Profile: ProfileStrict})
	defer box.Close()

	pidFile := filepath.Join(t.TempDir(), "gc.pid")
	var out syncBuffer
	cmd := helperCmd(t, "spawn-grandchild", "NOMI_PROCBOX_GC_PID_FILE="+pidFile)
	cmd.Stdout = &out
	if err := box.Start(cmd); err != nil {
		t.Fatalf("box.Start: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var gpid int
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
			gpid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if gpid > 0 && strings.Contains(out.String(), "ready") {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if gpid == 0 {
		_ = box.Terminate()
		t.Fatalf("grandchild pid not ready; stdout=%q", out.String())
	}
	if !processAlive(cmd.Process.Pid) || !processAlive(gpid) {
		_ = box.Terminate()
		t.Fatalf("parent (%d) or grandchild (%d) not alive before Terminate", cmd.Process.Pid, gpid)
	}

	if err := box.Terminate(); err != nil {
		t.Fatalf("box.Terminate: %v", err)
	}
	_ = box.Wait()

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive(cmd.Process.Pid) && !processAlive(gpid) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("process tree survived Terminate: parentAlive=%v grandchildAlive=%v", processAlive(cmd.Process.Pid), processAlive(gpid))
}

// 剪贴板探针：OpenClipboard → EmptyClipboard → SetClipboardData(CF_UNICODETEXT) 报告 WRITE_OK / WRITE_FAIL；
// GetClipboardData(CF_UNICODETEXT) 读回并比对报告 READ_OK / READ_FAIL。
// JOB_OBJECT_UILIMIT_READCLIPBOARD / WRITECLIPBOARD 拦的正是这两步；OpenClipboard 本身不在限制内，
// 所以不能用能不能打开剪贴板当探针，只能看这两个调用是否成功。
// 数据在 GlobalLock 得到的地址与 Go 切片之间只用 RtlMoveMemory 拷贝：Go 指针只在 Call 的实参表达式里转成 uintptr
// （syscall 允许的模式），不把 uintptr 转回 unsafe.Pointer，vet 与 -race 的 checkptr 都不会抱怨。
const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
	clipReadUnits = 512 // 读回时最多拷这么多 UTF-16 单元（1 KiB），避免越过分配长度
)

func clipboardWrite(mark string) string {
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	globalAlloc := k32.NewProc("GlobalAlloc")
	globalFree := k32.NewProc("GlobalFree")
	globalLock := k32.NewProc("GlobalLock")
	globalUnlock := k32.NewProc("GlobalUnlock")
	rtlMoveMemory := k32.NewProc("RtlMoveMemory")
	u32 := windows.NewLazySystemDLL("user32.dll")
	openCB := u32.NewProc("OpenClipboard")
	closeCB := u32.NewProc("CloseClipboard")
	emptyCB := u32.NewProc("EmptyClipboard")
	setCB := u32.NewProc("SetClipboardData")

	text, err := windows.UTF16FromString(mark)
	if err != nil || len(text) == 0 {
		return "FAIL"
	}
	if r, _, _ := openCB.Call(0); r == 0 {
		return "FAIL"
	}
	defer closeCB.Call()

	h, _, _ := globalAlloc.Call(gmemMoveable, uintptr(len(text))*2)
	if h == 0 {
		return "FAIL"
	}
	owned := true // SetClipboardData 成功后剪贴板接管这块内存，不能再 GlobalFree
	defer func() {
		if owned {
			globalFree.Call(h)
		}
	}()
	p, _, _ := globalLock.Call(h)
	if p == 0 {
		return "FAIL"
	}
	rtlMoveMemory.Call(p, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text))*2)
	globalUnlock.Call(h)
	if emptyOK, _, _ := emptyCB.Call(); emptyOK == 0 {
		return "FAIL"
	}
	if setOK, _, _ := setCB.Call(cfUnicodeText, h); setOK == 0 {
		return "FAIL"
	}
	owned = false
	return "OK"
}

func clipboardRead(want string) string {
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	globalLock := k32.NewProc("GlobalLock")
	globalUnlock := k32.NewProc("GlobalUnlock")
	globalSize := k32.NewProc("GlobalSize")
	rtlMoveMemory := k32.NewProc("RtlMoveMemory")
	u32 := windows.NewLazySystemDLL("user32.dll")
	openCB := u32.NewProc("OpenClipboard")
	closeCB := u32.NewProc("CloseClipboard")
	getCB := u32.NewProc("GetClipboardData")

	if r, _, _ := openCB.Call(0); r == 0 {
		return "FAIL"
	}
	defer closeCB.Call()

	h, _, _ := getCB.Call(cfUnicodeText)
	if h == 0 {
		return "FAIL"
	}
	p, _, _ := globalLock.Call(h)
	if p == 0 {
		return "FAIL"
	}
	defer globalUnlock.Call(h)

	n, _, _ := globalSize.Call(h)
	if n < 2 {
		return "FAIL"
	}
	units := min(n/2, clipReadUnits)
	buf := make([]uint16, units)
	rtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), p, units*2)
	if windows.UTF16ToString(buf) != want {
		return "FAIL"
	}
	return "OK"
}

// boxUIRestrictions：读回盒子 job 上的 JOB_OBJECT_UILIMIT_* 位（确定性断言，不依赖交互会话）
func boxUIRestrictions(t *testing.T, box *Box) uint32 {
	t.Helper()
	box.mu.Lock()
	job := box.job
	box.mu.Unlock()
	if job == 0 {
		t.Fatal("box has no job object")
	}
	var ui windows.JOBOBJECT_BASIC_UI_RESTRICTIONS
	var ret uint32
	if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicUIRestrictions,
		uintptr(unsafe.Pointer(&ui)), uint32(unsafe.Sizeof(ui)), &ret); err != nil {
		t.Fatalf("QueryInformationJobObject(JobObjectBasicUIRestrictions): %v", err)
	}
	return ui.UIRestrictionsClass
}

// runInBox：在盒子里跑一个 helper，返回标准输出；同时回读 job 上的 UI 限制位。
func runInBox(t *testing.T, box *Box, mode string, extraEnv ...string) (string, uint32) {
	t.Helper()
	var out bytes.Buffer
	cmd := helperCmd(t, mode, extraEnv...)
	cmd.Stdout = &out
	if err := box.Start(cmd); err != nil {
		t.Fatalf("box.Start(%s): %v", mode, err)
	}
	ui := boxUIRestrictions(t, box)
	if err := box.Wait(); err != nil {
		t.Fatalf("box.Wait(%s): %v", mode, err)
	}
	return strings.TrimSpace(out.String()), ui
}

// reportHas：helper 报告按行输出（如 "READ_OK"/"WRITE_FAIL"），精确匹配某一行。
func reportHas(report, line string) bool {
	for _, l := range strings.Split(report, "\n") {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}

func TestUILimitBlocksClipboardInStrictProfile(t *testing.T) {
	mark := "nomi-procbox-ui-mark-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	mark2 := "nomi-procbox-ui-mark2-" + strconv.FormatInt(time.Now().UnixNano(), 10)

	// 1) CLI 档：先写 mark 再读回，同时确定性校验 job 上没有剪贴板限制位、且含 CLI 策略的全部位
	cliBox := New(Config{Profile: ProfileCLI})
	defer cliBox.Close()
	cliReport, cliUI := runInBox(t, cliBox, "clipboard-write-read",
		"NOMI_PROCBOX_CLIP_MARK="+mark)
	cliPolicy := BuildWindowsPolicy(Config{Profile: ProfileCLI})
	if cliUI&(UILimitReadClipboard|UILimitWriteClipboard) != 0 {
		t.Fatalf("cli job must keep the clipboard unrestricted: %#x", cliUI)
	}
	if cliUI&cliPolicy.UIRestrictionFlags != cliPolicy.UIRestrictionFlags {
		t.Fatalf("cli job UI restrictions %#x must include policy bits %#x", cliUI, cliPolicy.UIRestrictionFlags)
	}
	if !reportHas(cliReport, "WRITE_OK") || !reportHas(cliReport, "READ_OK") {
		t.Skipf("interactive clipboard unavailable in this session (%s)", cliReport)
	}

	// 2) Strict 档：先读（剪贴板里此时确实有 CLI 写下的 mark，读不到只可能是限制生效），再写 mark2。
	// helper 先读后写保证 Strict 侧的空剪贴板 / 写操作不会掩盖读限制。
	strictBox := New(Config{Profile: ProfileStrict})
	defer strictBox.Close()
	strictReport, strictUI := runInBox(t, strictBox, "clipboard-read-write",
		"NOMI_PROCBOX_CLIP_MARK="+mark,
		"NOMI_PROCBOX_CLIP_MARK2="+mark2)
	strictPolicy := BuildWindowsPolicy(Config{Profile: ProfileStrict})
	for _, bit := range []uint32{UILimitReadClipboard, UILimitWriteClipboard, strictPolicy.UIRestrictionFlags} {
		if strictUI&bit != bit {
			t.Fatalf("strict job UI restrictions %#x must include %#x", strictUI, bit)
		}
	}
	if !reportHas(strictReport, "READ_FAIL") {
		t.Fatalf("ProfileStrict must block reading the CLI-written clipboard text %q, got %q", mark, strictReport)
	}
	if !reportHas(strictReport, "WRITE_FAIL") {
		t.Fatalf("ProfileStrict must block writing clipboard data, got %q", strictReport)
	}

	// 3) Strict 跑完后在测试进程里再读一次：内容必须仍是 mark，证明 Strict 的写确实被拦下
	if got := clipboardRead(mark); got != "OK" {
		t.Fatalf("clipboard must still hold the CLI-written %q after the strict box (write must be blocked), got %s", mark, got)
	}
	if got := clipboardRead(mark2); got != "FAIL" {
		t.Fatalf("strict box must not have written %q into the clipboard, got %s", mark2, got)
	}
}

func TestActiveProcessLimitEnforced(t *testing.T) {
	box := New(Config{
		Profile:      ProfileStrict,
		MaxProcesses: 2,
	})
	defer box.Close()

	var out bytes.Buffer
	cmd := helperCmd(t, "active-limit")
	cmd.Stdout = &out
	if err := box.Start(cmd); err != nil {
		t.Fatalf("box.Start: %v", err)
	}
	if err := box.Wait(); err != nil {
		t.Fatalf("box.Wait: %v", err)
	}

	got := strings.TrimSpace(out.String())
	if got != "C1=true|C2=false" {
		t.Fatalf("expected C1=true|C2=false under MaxProcesses=2, got %q", got)
	}
}
