//go:build !windows

package dingtalk

import "os"

// linkDirectory links link to the directory target (DSH
// `symlinkSync(target, link, 'junction')`; the type is ignored off Windows).
func linkDirectory(target, link string) error { return os.Symlink(target, link) }
