//go:build darwin

package fslocal

import "syscall"

// devOf widens dev_t (int32) as libuv's uint64_t assignment does.
func devOf(stat *syscall.Stat_t) uint64    { return uint64(int64(stat.Dev)) }
func mtimeNsOf(stat *syscall.Stat_t) int64 { return stat.Mtimespec.Sec*1e9 + stat.Mtimespec.Nsec }
func ctimeNsOf(stat *syscall.Stat_t) int64 { return stat.Ctimespec.Sec*1e9 + stat.Ctimespec.Nsec }
