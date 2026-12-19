package providers

import (
	"strconv"
	"syscall"
	"unsafe"
)

func agySlavePath(fd int) (string, error) {
	var pty uint32
	for _, op := range []uintptr{syscall.TIOCSPTLCK, syscall.TIOCGPTN} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), op, uintptr(unsafe.Pointer(&pty))); errno != 0 {
			return "", errno
		}
	}
	return "/dev/pts/" + strconv.Itoa(int(pty)), nil
}
