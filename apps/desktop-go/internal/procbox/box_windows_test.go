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
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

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

	case "clipboard":
		u32 := windows.NewLazySystemDLL("user32.dll")
		openCB := u32.NewProc("OpenClipboard")
		closeCB := u32.NewProc("CloseClipboard")
		r, _, err := openCB.Call(0)
		if r != 0 {
			_, _, _ = closeCB.Call()
			fmt.Println("OPEN_OK")
			return 0
		}
		fmt.Printf("OPEN_FAIL:%v\n", err)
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

func TestRestrictedTokenStripsPrivilegesAndAdminSID(t *testing.T) {
	box := New(Config{Profile: ProfileStrict})
	defer box.Close()

	var out bytes.Buffer
	cmd := helperCmd(t, "inspect-token")
	cmd.Stdout = &out
	if err := box.Start(cmd); err != nil {
		t.Fatalf("box.Start: %v", err)
	}
	if err := box.Wait(); err != nil {
		t.Fatalf("box.Wait: %v", err)
	}

	var rep tokenReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal tokenReport (%q): %v", out.String(), err)
	}
	if restrictedTokenDisabled.Load() {
		t.Skip("host denied CreateProcessAsUser with restricted token")
	}
	if !rep.Restricted {
		t.Fatalf("expected restricted token, got %+v", rep)
	}
	if rep.AdminMember {
		t.Fatalf("admin SID must not be enabled in restricted token: %+v", rep)
	}
	if rep.HasDangerousPriv {
		t.Fatalf("dangerous privileges must be stripped: %+v", rep)
	}
}

func TestJobObjectKillsGrandchildTree(t *testing.T) {
	box := New(Config{Profile: ProfileStrict})
	defer box.Close()

	pidFile := filepath.Join(t.TempDir(), "gc.pid")
	var out bytes.Buffer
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

func TestUILimitBlocksClipboardInStrictProfile(t *testing.T) {
	// 先检查 ProfileCLI（不限制剪贴板）在当前测试会话中是否能打开剪贴板。
	cliBox := New(Config{Profile: ProfileCLI})
	defer cliBox.Close()
	var cliOut bytes.Buffer
	cliCmd := helperCmd(t, "clipboard")
	cliCmd.Stdout = &cliOut
	if err := cliBox.Start(cliCmd); err != nil {
		t.Fatalf("cliBox.Start: %v", err)
	}
	_ = cliBox.Wait()
	if !strings.Contains(cliOut.String(), "OPEN_OK") {
		t.Skipf("interactive clipboard unavailable in this session (%s)", strings.TrimSpace(cliOut.String()))
	}

	strictBox := New(Config{Profile: ProfileStrict})
	defer strictBox.Close()
	var strictOut bytes.Buffer
	strictCmd := helperCmd(t, "clipboard")
	strictCmd.Stdout = &strictOut
	if err := strictBox.Start(strictCmd); err != nil {
		t.Fatalf("strictBox.Start: %v", err)
	}
	_ = strictBox.Wait()
	if strings.Contains(strictOut.String(), "OPEN_OK") {
		t.Fatalf("ProfileStrict must block clipboard access, got %q", strictOut.String())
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
