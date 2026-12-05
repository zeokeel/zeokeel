// Port of DSH packages/host/directory-picker/src/types.ts.
//
// Client-safe type surface of the directory-picking seam: what one browse
// level looks like to a caller.

package directorypicker

// DirectoryEntry is one directory row: a listing child or a breadcrumb
// ancestor.
type DirectoryEntry struct {
	// Name is the base name shown in a browser row (a root crumb carries its
	// full path).
	Name string `json:"name"`
	// Path is the absolute host path — clients never join path segments
	// themselves.
	Path string `json:"path"`
	// Hidden reports the host platform's hidden convention (dot-prefixed on
	// POSIX); the client owns whether to show it.
	Hidden bool `json:"hidden"`
}

// DirectoryListing is one directory level plus its ancestry, as a browse
// backend reports it.
type DirectoryListing struct {
	// Path is the absolute path of the listed directory.
	Path string `json:"path"`
	// Home is the host account's home directory (breadcrumb "Home" rooting).
	Home string `json:"home"`
	// Crumbs is the ancestor chain from the filesystem root to the listed
	// directory inclusive; every crumb is a jump target (crumb Hidden is
	// always false).
	Crumbs []DirectoryEntry `json:"crumbs"`
	// Entries are the direct child directories, name-sorted; symlinks to
	// directories included.
	Entries []DirectoryEntry `json:"entries"`
	// Truncated is true when the backend cut Entries at its complete-result
	// bound: the missing rows are the name-sorted tail (hidden rows count
	// toward the bound).
	Truncated bool `json:"truncated"`
}
