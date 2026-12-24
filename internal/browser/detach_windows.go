//go:build windows

package browser

import "syscall"

// detachProcAttr detaches the child into a new process group so it survives
// the parent process exiting.
func detachProcAttr() *syscall.SysProcAttr {
	// DETACHED_PROCESS (0x00000008): the child does not inherit the parent's
	// console and keeps running after the parent exits.
	return &syscall.SysProcAttr{CreationFlags: 0x00000008}
}
