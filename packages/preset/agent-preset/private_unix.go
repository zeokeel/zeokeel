//go:build !windows

// POSIX half of the materialized package directory's trust check.

package agentpreset

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// privateToUser reports whether no other local user can modify this directory
// (or place files inside it). The mode is checked rather than required to be
// exactly 0700 so a copy an earlier build created 0755 is still usable: it is
// owned by this user and nobody else can write to it.
func privateToUser(info fs.FileInfo) bool {
	if info == nil || !info.IsDir() {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return int(st.Uid) == os.Geteuid() && info.Mode().Perm()&0o022 == 0
}

// checkPrivateDir reports whether root is a directory private to this user.
// POSIX modes describe access directly, so this is the same question the mode
// check answers; there is nothing to repair: a directory this user does not own
// must not be written into.
func checkPrivateDir(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !privateToUser(info) {
		return fmt.Errorf("%s is not a directory private to the current user", root)
	}
	return nil
}
