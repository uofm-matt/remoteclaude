package main

import (
	"bytes"
	"os"
	"syscall"
	"unsafe"
)

// diskPath is the path of the open folder f as the disk spells it, or p when it will not say.
func diskPath(f *os.File, p string) string {
	var buf [1024]byte // MAXPATHLEN, which F_GETPATH requires
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf)))
	if n := bytes.IndexByte(buf[:], 0); errno == 0 && n > 0 {
		return string(buf[:n])
	}
	return p
}
