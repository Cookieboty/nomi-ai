package sandbox

import (
	"os"
	"path/filepath"
)

// BuildBwrapArgs 生成 Linux bubblewrap (bwrap) 的命令行参数：
// 1. 只读根挂载（--ro-bind / / --dev /dev --proc /proc --die-with-parent）
// 2. 按需读写 --bind（非 plan 的 Cwd、真实存在的可写家目录、Writable/WritableFiles）
// 3. 在可写家目录之上用 --ro-bind 锁定高危执行配置（hooks / settings / PATH bin）
// 4. 对真实存在的未授权敏感目录（Categories.Dirs / NomiData / Protected）施以 --tmpfs 遮盖
func BuildBwrapArgs(s Spec, file string, args []string) []string {
	out := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--die-with-parent"}

	boundRW := map[string]bool{}
	addBind := func(p string) {
		if p == "" || p == "/" || boundRW[p] {
			return
		}
		boundRW[p] = true
		out = append(out, "--bind", p, p)
	}
	addROBind := func(p string) {
		if p == "" || p == "/" {
			return
		}
		out = append(out, "--ro-bind", p, p)
	}

	// 临时目录：CLI、编译器与脚本运行常需写 /tmp 或 TMPDIR。
	if p, isDir, ok := statExisting("/tmp"); ok && isDir {
		addBind(p)
	}
	if t := os.TempDir(); t != "" {
		if p, isDir, ok := statExisting(t); ok && isDir && !isInside(p, "/tmp") {
			addBind(p)
		}
	}

	// 项目工作目录：非 plan 模式可写；plan 模式保持只读。
	if s.CwdWritable && s.Cwd != "" {
		if p, isDir, ok := statExisting(s.Cwd); ok && isDir {
			addBind(p)
		}
	}

	homeResolved := ""
	if s.Home != "" {
		if h, isDir, ok := statExisting(s.Home); ok && isDir {
			homeResolved = h
		} else {
			homeResolved = filepath.Clean(s.Home)
		}
	}

	// 可写家目录：CLI 自有目录、包管理器缓存、工具状态目录。
	if homeResolved != "" {
		for _, list := range [][]string{writableHome, toolStateHome} {
			for _, d := range list {
				if p, _, ok := statExisting(filepath.Join(homeResolved, d)); ok {
					addBind(p)
				}
			}
		}
		if matches, err := filepath.Glob(filepath.Join(homeResolved, ".claude.json*")); err == nil {
			for _, m := range matches {
				if p, _, ok := statExisting(m); ok {
					addBind(p)
				}
			}
		}
		// 已授权类别的目录允许读写。
		for _, c := range Categories {
			if !s.Granted[c.ID] {
				continue
			}
			for _, d := range c.Dirs {
				if p, _, ok := statExisting(filepath.Join(homeResolved, d)); ok {
					addBind(p)
				}
			}
		}
		// 高危可执行配置与启动脚本保持只读，防止在可写家目录下被篡改。
		for _, list := range [][]string{execConfigHome, homeExecConfig, neverGrantHome} {
			for _, d := range list {
				if p, _, ok := statExisting(filepath.Join(homeResolved, d)); ok {
					addROBind(p)
				}
			}
		}
		for _, f := range neverGrantFiles {
			if p, _, ok := statExisting(filepath.Join(homeResolved, f)); ok {
				addROBind(p)
			}
		}
	}

	nomiResolved := ""
	if s.NomiData != "" {
		if nd, isDir, ok := statExisting(s.NomiData); ok && isDir {
			nomiResolved = nd
		}
	}

	// 额外可写目录/文件（先挂载 NomiData 外部的；NomiData 内部待 --tmpfs 遮盖后再单独放回）。
	for _, w := range s.Writable {
		if p, _, ok := statExisting(w); ok {
			if nomiResolved != "" && isInside(p, nomiResolved) {
				continue
			}
			addBind(p)
		}
	}
	for _, wf := range s.WritableFiles {
		if p, _, ok := statExisting(wf); ok {
			if nomiResolved != "" && isInside(p, nomiResolved) {
				continue
			}
			addBind(p)
		}
	}

	// 遮盖未授权的敏感目录（仅对真实存在的目录/文件生效）。
	// deny：可授权的位置（类别、受保护文件夹）用权限 0000 的空 tmpfs：沙箱里访问得到 EACCES（Permission denied），
	// 而不是「不存在」——CLI 知道是被挡下了，Nomi 也能从工具输出里认出这次拒绝（DetectBwrapDenials）。
	// NomiData 不可授权且要在里面重新挂回子目录（需要可进入），仍用普通 tmpfs
	// 单个文件：可授权的挂权限 0000 的空占位文件（EACCES，能认出拒绝）；没有占位文件时退回 /dev/null（只藏内容）
	placeholder := ""
	placeholderTried := false
	maskFile := func(p string, deny bool) {
		if deny && !placeholderTried {
			placeholderTried = true
			placeholder = denyPlaceholder(s)
		}
		if deny && placeholder != "" {
			out = append(out, "--ro-bind", placeholder, p)
			return
		}
		if _, err := os.Stat("/dev/null"); err == nil {
			out = append(out, "--ro-bind", "/dev/null", p)
		}
	}
	maskPath := func(raw string, deny bool) {
		p, isDir, ok := statExisting(raw)
		if !ok || p == "/" {
			return
		}
		if isDir {
			if deny && bwrapHasPerms() {
				out = append(out, "--perms", "0000")
			}
			out = append(out, "--tmpfs", p)
			return
		}
		maskFile(p, deny)
	}

	if homeResolved != "" {
		for _, c := range Categories {
			if s.Granted[c.ID] {
				continue
			}
			for _, d := range c.Dirs {
				maskPath(filepath.Join(homeResolved, d), true)
			}
		}
	}

	// 按文件名的拒读规则（Categories.Files）：扫出主目录（及主目录外的工作目录）里命中的文件逐个遮盖，见 bwrap_files.go
	for _, f := range secretFileMasks(s) {
		maskFile(f.Path, true)
	}

	// 遮盖 NomiData，再放回明确允许的 ReadAllow / Writable 子路径（如 prompt-images、gateway 私有目录）。
	if nomiResolved != "" {
		out = append(out, "--tmpfs", nomiResolved)
		for _, ra := range s.ReadAllow {
			if p, _, ok := statExisting(ra); ok && isInside(p, nomiResolved) {
				out = append(out, "--ro-bind", p, p)
			}
		}
		for _, w := range s.Writable {
			if p, _, ok := statExisting(w); ok && isInside(p, nomiResolved) {
				out = append(out, "--bind", p, p)
			}
		}
		for _, wf := range s.WritableFiles {
			if p, _, ok := statExisting(wf); ok && isInside(p, nomiResolved) {
				out = append(out, "--bind", p, p)
			}
		}
	}

	// 受保护目录最后再遮盖一次，优先级最高。
	for _, p := range s.Protected {
		maskPath(p, true)
	}

	if s.Cwd != "" {
		if p, isDir, ok := statExisting(s.Cwd); ok && isDir {
			out = append(out, "--chdir", p)
		}
	}

	out = append(out, "--", file)
	return append(out, args...)
}

// bwrapHasPerms：bwrap 认不认 --perms（0.5+）；Linux 上按 bwrap --help 判断，其它平台（只生成参数做测试）为 false
var bwrapHasPerms = func() bool { return false }

func statExisting(raw string) (resolved string, isDir bool, ok bool) {
	if raw == "" {
		return "", false, false
	}
	clean := filepath.Clean(raw)
	st, err := os.Stat(clean)
	if err != nil {
		return "", false, false
	}
	r, err := filepath.EvalSymlinks(clean)
	if err != nil {
		r = clean
	}
	return r, st.IsDir(), true
}
