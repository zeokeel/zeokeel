//go:build unix && !linux

package subprocesslocal

// ioctlPendingInput is FIONREAD on BSD-derived systems (_IOR('f', 127, int)).
const ioctlPendingInput = 0x4004667f
