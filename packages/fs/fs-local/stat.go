// Go-only (no DSH file): the host metadata Node's `fs.stat(path, { bigint:
// true })` reports, in the shape fsio.go derives versions, modes and types
// from. Per-OS readers live in stat_<os>.go.

package fslocal

type statKind uint8

const (
	kindOther statKind = iota
	kindFile
	kindDirectory
	kindSymlink
)

// rawStat is the subset of Node's BigIntStats fs-local reads: `dev`, `ino`,
// `size`, `mtimeNs`, `ctimeNs` (the version token), the permission bits and
// the entry kind.
type rawStat struct {
	dev     uint64
	ino     uint64
	size    int64
	mtimeNs int64
	ctimeNs int64
	mode    uint32
	kind    statKind
}
