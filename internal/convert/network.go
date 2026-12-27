package convert

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// x32 marks a second set of numbers for the same system calls on amd64.
const x32 = 0x40000000

// BlockNetwork takes the right to open sockets away from this program and from all that it
// starts, for good. ffmpeg has dozens of ways to name an address, also inside filters
// and playlists, so looking through its arguments could not do this. Unlike a
// NetworkPolicy, it works with every network of a cluster. A socket that is already
// open still accepts connections, so the progress stays readable.
func BlockNetwork() error {
	var arch uint32
	switch runtime.GOARCH {
	case "amd64":
		arch = unix.AUDIT_ARCH_X86_64
	case "arm64":
		arch = unix.AUDIT_ARCH_AARCH64
	default:
		return fmt.Errorf("cannot block the network on %s", runtime.GOARCH)
	}
	const (
		load  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		equal = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		least = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		give  = unix.BPF_RET | unix.BPF_K
	)
	// Jt and Jf are how many lines to skip if the comparison is true or false.
	filter := []unix.SockFilter{
		{Code: load, K: 4}, // the architecture: 32-bit programs use other numbers
		{Code: equal, K: arch, Jf: 5},
		{Code: load, K: 0}, // the number of the system call
		{Code: least, K: x32, Jt: 3},
		{Code: equal, K: unix.SYS_SOCKET, Jt: 2},
		{Code: equal, K: unix.SYS_IO_URING_SETUP, Jt: 1}, // opens sockets unseen by this filter
		{Code: give, K: unix.SECCOMP_RET_ALLOW},
		{Code: give, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}

	// The first call is for one thread, and the second one needs it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("cannot block the network: %w", err)
	}
	// TSYNC is for all threads that Go has already started.
	thread, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog)))
	if errno != 0 {
		return fmt.Errorf("cannot block the network: %w", errno)
	} else if thread != 0 {
		return fmt.Errorf("cannot block the network for thread %d", thread)
	}
	if fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0); err == nil {
		_ = unix.Close(fd)
		return errors.New("cannot block the network: a socket still opens")
	}
	return nil
}
