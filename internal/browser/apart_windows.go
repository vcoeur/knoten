package browser

import "syscall"

// apartFromTerminal keeps Ctrl+C in the console of knoten, or closing that console, from closing the browser too.
func apartFromTerminal() *syscall.SysProcAttr {
	const detachedProcess = 0x00000008
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess}
}
