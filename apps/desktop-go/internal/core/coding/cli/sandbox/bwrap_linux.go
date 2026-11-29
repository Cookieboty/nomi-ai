//go:build linux

package sandbox

import (
	"os/exec"
	"strings"
	"sync"
)

var permsOnce sync.Once
var permsOK bool

func init() {
	bwrapHasPerms = func() bool {
		permsOnce.Do(func() {
			p := bwrapPath()
			if p == "" {
				return
			}
			out, _ := exec.Command(p, "--help").CombinedOutput()
			permsOK = strings.Contains(string(out), "--perms")
		})
		return permsOK
	}
}

func bwrapPath() string {
	p, err := exec.LookPath("bwrap")
	if err != nil {
		return ""
	}
	return p
}

func platformSupported() bool {
	return bwrapPath() != ""
}

// WrapSpec 在 Linux 下当存在 bwrap 时将命令包装进 bubblewrap 命名空间沙箱。
func WrapSpec(file string, args []string, s Spec) (string, []string) {
	bw := bwrapPath()
	if bw == "" {
		return file, args
	}
	return bw, BuildBwrapArgs(s, file, args)
}
