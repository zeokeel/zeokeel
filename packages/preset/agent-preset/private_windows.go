//go:build windows

// Windows half of the materialized package directory's trust check.

package agentpreset

import "io/fs"

// privateToUser reports whether no other local user can modify this directory.
// The Go file mode on Windows reflects the read-only attribute only; the
// per-user location (os.UserCacheDir) is the ownership boundary, as the
// credentials and spill ports describe in their PARITY notes.
func privateToUser(info fs.FileInfo) bool {
	if info == nil || !info.IsDir() {
		return false
	}
	return info.Mode().Perm()&0o022 == 0
}
