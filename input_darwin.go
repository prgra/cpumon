//go:build darwin

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// startKeys opens the terminal in raw mode (no echo, no line buffering)
// and feeds '+'/'-' keys plus arrow keys (mapped to 'k'/'j') into a
// channel. Returns the channel and a restore function that puts the
// terminal back and closes the handle.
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
		esc := 0 // 0 plain, 1 after ESC, 2 in CSI (ESC [ ...)
		csiParam := false // CSI had parameter/intermediate bytes
		for {
			n, rerr := f.Read(buf)
			if rerr != nil {
				return // keys channel closed by main via restore
			}
			for _, b := range buf[:n] {
				switch esc {
				case 1: // ESC seen: only '[' starts a sequence
					esc = 0
					if b == '[' {
						esc = 2
						csiParam = false
					}
					continue
				case 2: // CSI: consume until the final byte (0x40-0x7e);
					// only a bare A/B/C/D (no parameters) is an arrow key.
					// Everything else — mouse wheel / SGR mouse events
					// (ESC [ < ... M), ESC [ 5 ~ / 6 ~, etc. — is swallowed,
					// so its digits never leak into the keys channel.
					if b >= 0x40 && b <= 0x7e {
						esc = 0
						if !csiParam {
							switch b {
							case 'A':
								keys <- 'k' // up
							case 'B':
								keys <- 'j' // down
							case 'C':
								keys <- '>' // right: history forward
							case 'D':
								keys <- '<' // left: history back
							}
						}
						continue
					}
					if b == 0x1b {
						esc = 1 // aborted: restart as a fresh ESC
						continue
					}
					csiParam = true // parameter/intermediate byte
					continue
				}
				if b == 0x1b {
					esc = 1
					continue
				}
				switch b {
				case 'h':
					keys <- '<'
				case 'l':
					keys <- '>'
				case '\r', '\n':
					keys <- '\r' // Enter: return to realtime
				case 'z', 'x', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9', '+', '=', '-', 'k', 'j':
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
