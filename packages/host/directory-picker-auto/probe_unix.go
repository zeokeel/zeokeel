//go:build unix

package directorypickerauto

import "golang.org/x/sys/unix"

func canExecute(candidate string) bool { return unix.Access(candidate, unix.X_OK) == nil }
