// Port of DSH packages/spill/spill-local/src/cleanup.ts.
//
// Startup cleanup mechanics for local spill roots.

package spilllocal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

// defaultRootRE is a backend-generated default root name: `dsh-spill-` plus
// the 6-character suffix `mkdtemp` appends.
var defaultRootRE = regexp.MustCompile(`^` + DefaultRootPrefix + `[A-Za-z0-9]{6}$`)

// sessionDirRE is a backend-generated session directory name.
var sessionDirRE = regexp.MustCompile(`^session-[0-9a-f]{12}$`)

// resolvedRoot is an existing root resolved to one stable filesystem identity.
type resolvedRoot struct {
	path     string
	identity string
}

// WarnFn is the sweep's only side effect on failure (never throws).
type WarnFn func(message string)

// warnSafely reports a best-effort sweep failure without letting the sink
// break cleanup.
func warnSafely(warn WarnFn, message string) {
	defer func() { _ = recover() }()
	warn(message)
}

// errString is DSH `String(error)`; Go errors render their own text (see
// PARITY.md).
func errString(err error) string { return err.Error() }

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

func isNotEmpty(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, fs.ErrExist)
}

// resolveRoot resolves one existing root without admitting a directory
// another local user can replace during the path-based sweep. A configured
// root may be a symlink; discovery passes false.
func resolveRoot(path string, allowSymlink bool, warn WarnFn) *resolvedRoot {
	initial, err := os.Lstat(path)
	if err != nil {
		if !isNotExist(err) {
			warnSafely(warn, fmt.Sprintf("spill-local: failed to inspect root %s: %s", path, errString(err)))
		}
		return nil
	}
	if initial.Mode()&fs.ModeSymlink != 0 {
		if !allowSymlink {
			return nil
		}
	} else if !isTrustedDirectory(initial) {
		warnSafely(warn, fmt.Sprintf("spill-local: skipped unsafe root %s: expected a directory owned by the current user and not writable by group or others", path))
		return nil
	}
	canonical, err := filepath.EvalSymlinks(path)
	var stats fs.FileInfo
	if err == nil {
		canonical, err = filepath.Abs(canonical)
	}
	if err == nil {
		stats, err = os.Lstat(canonical)
	}
	if err != nil {
		if !isNotExist(err) {
			warnSafely(warn, fmt.Sprintf("spill-local: failed to resolve root %s: %s", path, errString(err)))
		}
		return nil
	}
	protected, err := hasProtectedAncestors(canonical)
	if err != nil {
		if !isNotExist(err) {
			warnSafely(warn, fmt.Sprintf("spill-local: failed to inspect ancestors of root %s: %s", canonical, errString(err)))
		}
		return nil
	}
	if !isTrustedDirectory(stats) || !protected {
		warnSafely(warn, fmt.Sprintf("spill-local: skipped unsafe root %s: expected a current-user-owned directory with protected write and ancestor permissions", canonical))
		return nil
	}
	return &resolvedRoot{path: canonical, identity: rootIdentity(canonical, stats)}
}

// SweepRoot is one root to sweep, plus whether the root itself may be pruned
// once empty (discovered prior-default roots only).
type SweepRoot struct {
	Path           string
	PruneWhenEmpty bool
}

// SweepOptions are the roots to scan, the age cutoff, and the failure sink.
type SweepOptions struct {
	Roots []SweepRoot
	// CutoffMs is the epoch-millis cutoff: a regular file whose mtime is
	// strictly older is deleted.
	CutoffMs int64
	Warn     WarnFn
}

// unlinkIdempotent deletes one path, treating a racing disappearance as success.
func unlinkIdempotent(path string, warn WarnFn) {
	if err := os.Remove(path); err != nil && !isNotExist(err) {
		warnSafely(warn, fmt.Sprintf("spill-local: failed to delete %s: %s", path, errString(err)))
	}
}

// sweepSessionDir deletes expired regular files of one real session
// directory and reports whether it is empty afterwards.
func sweepSessionDir(dir string, cutoffMs int64, warn WarnFn) bool {
	names, err := readNames(dir)
	if err != nil {
		warnSafely(warn, fmt.Sprintf("spill-local: failed to read %s: %s", dir, errString(err)))
		return false
	}
	remaining := len(names)
	for _, name := range names {
		path := filepath.Join(dir, name)
		stats, err := os.Lstat(path)
		if err != nil {
			if isNotExist(err) {
				remaining--
				continue
			}
			warnSafely(warn, fmt.Sprintf("spill-local: failed to stat %s: %s", path, errString(err)))
			continue
		}
		// Only regular files expire; symlinks and special entries are skipped.
		if !stats.Mode().IsRegular() {
			continue
		}
		if mtimeMs(stats) >= cutoffMs {
			continue
		}
		unlinkIdempotent(path, warn)
		remaining--
	}
	return remaining == 0
}

// mtimeMs is Node `Stats.mtimeMs` (fractional milliseconds, compared as such).
func mtimeMs(stats fs.FileInfo) int64 {
	return stats.ModTime().UnixMilli()
}

func readNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names, nil
}

// SweepSpillRoots is the best-effort one-shot cleanup: across each root,
// delete expired regular files under its `session-*` directories and prune
// every empty session directory; only a discovered prior-default root is
// itself removed. It never fails.
func SweepSpillRoots(options SweepOptions) {
	warn := options.Warn
	roots := map[string]*SweepRoot{}
	var order []string
	for _, candidate := range options.Roots {
		resolved := resolveRoot(candidate.Path, false, warn)
		if resolved == nil {
			continue
		}
		prune := candidate.PruneWhenEmpty
		if existing, ok := roots[resolved.identity]; ok {
			prune = existing.PruneWhenEmpty && prune
		} else {
			order = append(order, resolved.identity)
		}
		roots[resolved.identity] = &SweepRoot{Path: resolved.path, PruneWhenEmpty: prune}
	}
	for _, identity := range order {
		root := roots[identity]
		names, err := readNames(root.Path)
		if err != nil {
			if !isNotExist(err) {
				warnSafely(warn, fmt.Sprintf("spill-local: failed to read root %s: %s", root.Path, errString(err)))
			}
			continue
		}
		emptiable := true
		for _, name := range names {
			if !sessionDirRE.MatchString(name) {
				emptiable = false
				continue
			}
			dir := filepath.Join(root.Path, name)
			stats, err := os.Lstat(dir)
			if err != nil {
				if !isNotExist(err) {
					warnSafely(warn, fmt.Sprintf("spill-local: failed to stat %s: %s", dir, errString(err)))
				}
				continue
			}
			if !isTrustedDirectory(stats) {
				warnSafely(warn, fmt.Sprintf("spill-local: skipped unsafe session directory %s", dir))
				emptiable = false
				continue
			}
			if !sweepSessionDir(dir, options.CutoffMs, warn) {
				emptiable = false
				continue
			}
			if err := syscall.Rmdir(dir); err != nil {
				emptiable = false
				if !isNotExist(err) && !isNotEmpty(err) {
					warnSafely(warn, fmt.Sprintf("spill-local: failed to prune %s: %s", dir, errString(err)))
				}
			}
		}
		if root.PruneWhenEmpty && emptiable {
			if err := syscall.Rmdir(root.Path); err != nil && !isNotExist(err) && !isNotEmpty(err) {
				warnSafely(warn, fmt.Sprintf("spill-local: failed to prune root %s: %s", root.Path, errString(err)))
			}
		}
	}
}

// discoverDefaultRootRecords finds the trusted `dsh-spill-<6 chars>` real
// directories directly under base.
func discoverDefaultRootRecords(warn WarnFn, base string) []resolvedRoot {
	names, err := readNames(base)
	if err != nil {
		warnSafely(warn, fmt.Sprintf("spill-local: failed to scan %s for default roots: %s", base, errString(err)))
		return nil
	}
	var roots []resolvedRoot
	for _, name := range names {
		if !defaultRootRE.MatchString(name) {
			continue
		}
		if resolved := resolveRoot(filepath.Join(base, name), false, warn); resolved != nil {
			roots = append(roots, *resolved)
		}
	}
	return roots
}

// DiscoverDefaultRoots returns the canonical paths of trusted prior default
// roots under base ("" = the OS temp dir).
func DiscoverDefaultRoots(warn WarnFn, base string) []string {
	if base == "" {
		base = os.TempDir()
	}
	records := discoverDefaultRootRecords(warn, base)
	out := make([]string, len(records))
	for i, record := range records {
		out[i] = record.path
	}
	return out
}

// GatherSweepRoots gathers and de-duplicates the trusted roots of one startup
// sweep; the active root's identity overrides a discovered match as
// non-prunable. base "" is the OS temp dir.
func GatherSweepRoots(activeRoot string, warn WarnFn, base string) []SweepRoot {
	if base == "" {
		base = os.TempDir()
	}
	discovered := discoverDefaultRootRecords(warn, base)
	active := resolveRoot(activeRoot, true, warn)
	roots := map[string]*SweepRoot{}
	var order []string
	set := func(identity string, root SweepRoot) {
		if _, ok := roots[identity]; !ok {
			order = append(order, identity)
		}
		roots[identity] = &root
	}
	for _, root := range discovered {
		set(root.identity, SweepRoot{Path: root.path, PruneWhenEmpty: true})
	}
	if active != nil {
		set(active.identity, SweepRoot{Path: active.path, PruneWhenEmpty: false})
	}
	out := make([]SweepRoot, 0, len(order))
	for _, identity := range order {
		out = append(out, *roots[identity])
	}
	return out
}
