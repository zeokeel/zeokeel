//go:build !unix && !windows

// Platform half of host_environment.go for hosts without a kernel release.

package nativecommand

func osRelease() string { return "" }
