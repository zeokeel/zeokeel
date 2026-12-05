//go:build darwin || freebsd || netbsd || openbsd || dragonfly

// Go-only: ctime nanoseconds for the bigint stat identity (identity_unix.go).

package sessionpersistencejsonl

import "syscall"

func ctimeNs(st *syscall.Stat_t) int64 { return st.Ctimespec.Sec*1e9 + st.Ctimespec.Nsec }
