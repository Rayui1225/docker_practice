package bootstrap

import (
	"fmt"
	"syscall"
	"unsafe"
)

// enableLoopback runs only after CLONE_NEWNET; it never modifies host links.
func enableLoopback() error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	// Linux amd64 ifreq is 16 bytes of name plus a 24-byte union.
	request := struct {
		Name    [16]byte
		Flags   uint16
		Padding [22]byte
	}{}
	copy(request.Name[:], "lo")
	if _, _, err := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCGIFFLAGS, uintptr(unsafe.Pointer(&request))); err != 0 {
		return fmt.Errorf("read lo flags: %w", err)
	}
	request.Flags |= syscall.IFF_UP
	if _, _, err := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCSIFFLAGS, uintptr(unsafe.Pointer(&request))); err != 0 {
		return fmt.Errorf("enable lo: %w", err)
	}
	return nil
}
