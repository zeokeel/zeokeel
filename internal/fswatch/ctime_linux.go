//go:build linux

package fswatch

import "syscall"

func ctimeOf(stat *syscall.Stat_t) int64 { return stat.Ctim.Nano() }
