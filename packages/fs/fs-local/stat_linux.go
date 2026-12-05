//go:build linux

package fslocal

import "syscall"

func devOf(stat *syscall.Stat_t) uint64    { return uint64(stat.Dev) }
func mtimeNsOf(stat *syscall.Stat_t) int64 { return stat.Mtim.Sec*1e9 + stat.Mtim.Nsec }
func ctimeNsOf(stat *syscall.Stat_t) int64 { return stat.Ctim.Sec*1e9 + stat.Ctim.Nsec }
