//go:build unix && !linux && !darwin

package fswatch

import "syscall"

func ctimeOf(*syscall.Stat_t) int64 { return 0 }
