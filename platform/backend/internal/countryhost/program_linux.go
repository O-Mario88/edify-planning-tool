package countryhost

import "syscall"

// A program whose place dies is stopped with it, so a restarted place finds
// its ports free.
func attributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}
