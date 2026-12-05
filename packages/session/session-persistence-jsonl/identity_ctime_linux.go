//go:build linux

// Go-only: ctime nanoseconds for the bigint stat identity (identity_unix.go).

package sessionpersistencejsonl

import "syscall"

func ctimeNs(st *syscall.Stat_t) int64 { return st.Ctim.Sec*1e9 + st.Ctim.Nsec }
