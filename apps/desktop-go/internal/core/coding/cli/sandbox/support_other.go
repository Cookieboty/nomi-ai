//go:build !darwin && !linux

package sandbox

// platformSupported 在 Windows 及其他无系统级 FS 沙箱的平台上必须返回 false，
// 保证 L3 后台任务继续保持命令逐条确认且不误报沙箱隔离。
func platformSupported() bool {
	return false
}

// WrapSpec 在不支持的平台原样透传命令。
func WrapSpec(file string, args []string, _ Spec) (string, []string) {
	return file, args
}
