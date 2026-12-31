package hold

import (
	"bytes"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ptyName asks for the name of the other end of a terminal.
func ptyName(fd int, name []byte) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))); e != 0 {
		return e
	}
	if bytes.IndexByte(name, 0) < 0 {
		return unix.EINVAL
	}
	return nil
}
