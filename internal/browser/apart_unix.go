//go:build !windows

package browser

import "syscall"

// apartFromTerminal keeps Ctrl+C in the terminal of knoten from closing the browser too.
func apartFromTerminal() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
