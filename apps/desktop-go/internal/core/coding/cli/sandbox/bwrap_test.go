package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func hasPair(args []string, flag, val string) int {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == val {
			return i
		}
	}
	return -1
}

func hasTriple(args []string, flag, v1, v2 string) int {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == flag && args[i+1] == v1 && args[i+2] == v2 {
			return i
		}
	}
	return -1
}

func TestBuildBwrapArgsPolicy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path assumptions for Linux bwrap")
	}

	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(tmp, "home")
	cwd := filepath.Join(tmp, "proj")
	extraWritable := filepath.Join(tmp, "extra")
	nomi := filepath.Join(tmp, "nomi-data")
	nomiPromptImgs := filepath.Join(nomi, "harness", "prompt-images")
	nomiGateway := filepath.Join(nomi, "gateway", "dsh", "tab1")
	protected := filepath.Join(tmp, "finance")

	dirs := []string{
		filepath.Join(home, ".claude", "hooks"),
		filepath.Join(home, ".config", "gh"),
		filepath.Join(home, ".config", "git"),
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".aws"),
		cwd,
		extraWritable,
		nomiPromptImgs,
		nomiGateway,
		protected,
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// .gnupg 在本用例里故意不创建，用来校验不存在的敏感目录不会误生成 --tmpfs。
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	spec := Spec{
		Token:       "tok",
		Home:        home,
		Cwd:         cwd,
		CwdWritable: true,
		NomiData:    nomi,
		ReadAllow:   []string{nomiPromptImgs},
		Writable:    []string{extraWritable, nomiGateway},
		Protected:   []string{protected},
		Granted:     map[string]bool{},
	}

	args := BuildBwrapArgs(spec, "/usr/bin/claude", []string{"--help"})

	// 基础只读根与隔离标志
	for _, pair := range [][3]string{
		{"--ro-bind", "/", "/"},
		{"--dev", "/dev", ""},
		{"--proc", "/proc", ""},
	} {
		if pair[2] != "" {
			if hasTriple(args, pair[0], pair[1], pair[2]) < 0 {
				t.Fatalf("missing %v in %v", pair, args)
			}
		} else if hasPair(args, pair[0], pair[1]) < 0 {
			t.Fatalf("missing %s %s in %v", pair[0], pair[1], args)
		}
	}
	if !slices.Contains(args, "--die-with-parent") {
		t.Fatalf("missing --die-with-parent in %v", args)
	}

	// 可写 --bind：Cwd、可写家目录、额外 Writable
	if hasTriple(args, "--bind", cwd, cwd) < 0 {
		t.Fatalf("writable cwd missing --bind: %v", args)
	}
	if hasTriple(args, "--bind", extraWritable, extraWritable) < 0 {
		t.Fatalf("Writable missing --bind: %v", args)
	}
	if idxCfg := hasTriple(args, "--bind", filepath.Join(home, ".config"), filepath.Join(home, ".config")); idxCfg < 0 {
		t.Fatalf("toolState ~/.config missing --bind: %v", args)
	} else {
		// ~/.config/gh 的 --tmpfs 遮盖必须排在 --bind ~/.config 之后
		idxGH := hasPair(args, "--tmpfs", filepath.Join(home, ".config", "gh"))
		if idxGH <= idxCfg {
			t.Fatalf("--tmpfs ~/.config/gh (%d) must follow --bind ~/.config (%d): %v", idxGH, idxCfg, args)
		}
		// ~/.config/git 高危配置必须以 --ro-bind 重锁在 --bind ~/.config 之后
		idxGit := hasTriple(args, "--ro-bind", filepath.Join(home, ".config", "git"), filepath.Join(home, ".config", "git"))
		if idxGit <= idxCfg {
			t.Fatalf("--ro-bind ~/.config/git (%d) must follow --bind ~/.config (%d): %v", idxGit, idxCfg, args)
		}
	}

	// 可授权的遮盖处（类别、受保护文件夹）在支持 --perms 时用 0000 的 tmpfs；数据目录仍是普通 tmpfs（里面要挂回子目录）
	if bwrapHasPerms() {
		for _, masked := range []string{filepath.Join(home, ".ssh"), protected} {
			if i := hasPair(args, "--tmpfs", masked); i < 2 || args[i-2] != "--perms" || args[i-1] != "0000" {
				t.Fatalf("--perms 0000 must precede --tmpfs %s: %v", masked, args)
			}
		}
		if i := hasPair(args, "--tmpfs", nomi); i >= 2 && args[i-2] == "--perms" {
			t.Fatalf("NomiData tmpfs must stay traversable: %v", args)
		}
	}
	// 敏感目录遮盖：存在的生成 --tmpfs，不存在的（.gnupg）不生成
	for _, masked := range []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".aws"),
		protected,
		nomi,
	} {
		if hasPair(args, "--tmpfs", masked) < 0 {
			t.Fatalf("missing --tmpfs for %s in %v", masked, args)
		}
	}
	if hasPair(args, "--tmpfs", filepath.Join(home, ".gnupg")) >= 0 {
		t.Fatalf("non-existent ~/.gnupg must not emit --tmpfs: %v", args)
	}

	// NomiData 内部允许的 ReadAllow 与 Writable 必须在 --tmpfs NomiData 之后重新绑定恢复
	idxNomi := hasPair(args, "--tmpfs", nomi)
	if idxRead := hasTriple(args, "--ro-bind", nomiPromptImgs, nomiPromptImgs); idxRead <= idxNomi {
		t.Fatalf("ReadAllow inside NomiData (%d) must follow --tmpfs NomiData (%d): %v", idxRead, idxNomi, args)
	}
	if idxGate := hasTriple(args, "--bind", nomiGateway, nomiGateway); idxGate <= idxNomi {
		t.Fatalf("Writable inside NomiData (%d) must follow --tmpfs NomiData (%d): %v", idxGate, idxNomi, args)
	}

	// 尾部原命令与参数透传
	idxSep := slices.Index(args, "--")
	if idxSep < 0 || idxSep+3 != len(args) || args[idxSep+1] != "/usr/bin/claude" || args[idxSep+2] != "--help" {
		t.Fatalf("unexpected trailing command args: %v", args)
	}

	// Plan 模式（CwdWritable: false）不得将 Cwd --bind 为可写
	planSpec := spec
	planSpec.CwdWritable = false
	planArgs := BuildBwrapArgs(planSpec, "/usr/bin/claude", nil)
	if hasTriple(planArgs, "--bind", cwd, cwd) >= 0 {
		t.Fatalf("plan mode must keep Cwd read-only: %v", planArgs)
	}

	// 授权 ssh 类别后，不再用 --tmpfs 遮盖 ~/.ssh，而是允许 --bind
	grantedSpec := spec
	grantedSpec.Granted = map[string]bool{"ssh": true}
	grantedArgs := BuildBwrapArgs(grantedSpec, "/usr/bin/claude", nil)
	if hasPair(grantedArgs, "--tmpfs", filepath.Join(home, ".ssh")) >= 0 {
		t.Fatalf("granted ssh category must not be masked by --tmpfs: %v", grantedArgs)
	}
	if hasTriple(grantedArgs, "--bind", filepath.Join(home, ".ssh"), filepath.Join(home, ".ssh")) < 0 {
		t.Fatalf("granted ssh category should be bound writable: %v", grantedArgs)
	}
	if !strings.Contains(Profile(spec), "read:ssh") {
		t.Fatal("Profile() Seatbelt output must remain intact")
	}
}

func TestSupportedPlatformSafetyLine(t *testing.T) {
	if runtime.GOOS == "windows" && Supported() {
		t.Fatal("cli/sandbox.Supported() must remain false on Windows")
	}
}
