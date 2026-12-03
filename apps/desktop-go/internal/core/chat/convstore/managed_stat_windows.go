//go:build windows

package convstore

import "os"

type fileFingerprint struct {
	size    int64
	modNano int64
	ino     uint64
}

func fingerprintFromInfo(info os.FileInfo) fileFingerprint {
	return fileFingerprint{
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
	}
}

func statFingerprint(path string) (fileFingerprint, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return fileFingerprint{}, false
	}
	return fingerprintFromInfo(info), true
}
