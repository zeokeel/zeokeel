//go:build !windows

package speechtotextsensevoice

import "syscall"

// platformErrnoCode names errno values outside the portable table.
func platformErrnoCode(syscall.Errno) string { return "" }
