//go:build !windows

package browser

import "syscall"

// detachProcAttr detaches the child into a new session so it survives the
// parent process exiting.
func detachProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
