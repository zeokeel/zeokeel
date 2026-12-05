//go:build linux

package subprocesslocal

import "golang.org/x/sys/unix"

// ioctlPendingInput is FIONREAD on Linux (TIOCINQ).
const ioctlPendingInput = unix.TIOCINQ
