// Port of DSH packages/experimental/client-ui-forge/src/restore.ts: which
// unstaged changes a restore of the changes view can act on.

package clientuiforge

// Restorable reports whether restoring a file of the `unstaged` scope has
// content to return to or an untracked file to delete. A file the index tracks
// without content, as `git add --intent-to-add` leaves it, shows as added or
// renamed and has neither; a submodule is left out as well.
func Restorable(file ForgeDiffFile) bool {
	return !file.Submodule && (file.Untracked || file.Status == DiffModified || file.Status == DiffDeleted)
}
