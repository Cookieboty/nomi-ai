//go:build !windows

package convstore

import (
	"os"
	"syscall"
)

type fileFingerprint struct {
	size    int64
	modNano int64
	ino     uint64
}

func fingerprintFromInfo(info os.FileInfo) fileFingerprint {
	fp := fileFingerprint{
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		fp.ino = st.Ino
	}
	return fp
}

func statFingerprint(path string) (fileFingerprint, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return fileFingerprint{}, false
	}
	return fingerprintFromInfo(info), true
}
