//go:build !linux

package sandboxlocal

import "syscall"

// restrictSelf off Linux: there is no Landlock, so the launcher fails
// closed exactly like a kernel without it (the C launcher only ships for
// Linux; its probe reads `unusable` everywhere else).
func (l launcherIO) restrictSelf(launcherCli) (bool, int) {
	return false, l.fail(notEnforcedMessage, nil)
}

func execvp(string, []string) error { return syscall.ENOSYS }
