//go:build darwin

package sandbox

import "os"

func platformSupported() bool {
	_, err := os.Stat(Exec)
	return err == nil
}

// WrapSpec 在 macOS 下使用 Seatbelt (sandbox-exec) 包装命令。
func WrapSpec(file string, args []string, s Spec) (string, []string) {
	return Wrap(file, args, Profile(s))
}
