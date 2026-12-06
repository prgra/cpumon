//go:build darwin

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// startKeys opens the terminal in raw mode (no echo, no line buffering)
// and feeds '+'/'-' keys into a channel. Returns the channel and a
// restore function that puts the terminal back and closes the handle.
// If /dev/tty is unavailable, falls back to stdin; if raw mode fails,
// keys simply never arrive (monitor still works on a timer).
// On macOS the termios ioctls are TIOCGETA/TIOCSETA.
func startKeys() (<-chan rune, func()) {
	f, err := os.Open("/dev/tty")
	if err != nil {
		f = os.Stdin
	}
	var old syscall.Termios
	rawOK := false
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL,
		uintptr(f.Fd()), uintptr(syscall.TIOCGETA), uintptr(unsafe.Pointer(&old))); errno == 0 {
		raw := old
		// ISIG stays enabled so Ctrl+C still raises SIGINT
		raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.IEXTEN
		raw.Cc[syscall.VMIN] = 1
		raw.Cc[syscall.VTIME] = 0
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL,
			uintptr(f.Fd()), uintptr(syscall.TIOCSETA), uintptr(unsafe.Pointer(&raw))); errno == 0 {
			rawOK = true
		}
	}
	keys := make(chan rune, 8)
	go func() {
		buf := make([]byte, 16)
		for {
			n, rerr := f.Read(buf)
			if rerr != nil {
				return // keys channel closed by main via restore
			}
			for _, b := range buf[:n] {
				switch b {
				case '+', '=', '-':
					keys <- rune(b)
				}
			}
		}
	}()
	restore := func() {
		if rawOK {
			f2, _ := os.Open("/dev/tty")
			if f2 == nil {
				f2 = os.Stdin
			}
			syscall.Syscall(syscall.SYS_IOCTL,
				uintptr(f2.Fd()), uintptr(syscall.TIOCSETA),
				uintptr(unsafe.Pointer(&old)))
			if f2 != os.Stdin {
				f2.Close()
			}
		}
		f.Close()
	}
	return keys, restore
}
