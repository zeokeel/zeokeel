//go:build windows

package speechtotextsensevoice

import "syscall"

// windowsCodes are the Winsock and Win32 errors whose Node codes the
// classification table names.
var windowsCodes = map[syscall.Errno]string{
	10060: "ETIMEDOUT", 10061: "ECONNREFUSED", 10054: "ECONNRESET", 10051: "ENETUNREACH", 10065: "EHOSTUNREACH",
	112: "ENOSPC", 5: "EACCES", 19: "EROFS", 109: "EPIPE",
}

// platformErrnoCode names Windows errors outside the portable table.
func platformErrnoCode(errno syscall.Errno) string { return windowsCodes[errno] }
