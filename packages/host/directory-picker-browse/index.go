// Port of DSH packages/host/directory-picker-browse/src/index.ts.
//
// Browse backend of the directory-picker seam: registers
// `ctx.directoryPicker` with the `browse` capability — one-level directory
// listing and child-directory creation over the host filesystem. Nothing
// renders on the host display, so this backend serves remote clients the
// dialog backend cannot. Hidden entries are flagged but returned, symlinks
// are followed, and the scope is the whole filesystem.

package directorypickerbrowse

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	directorypicker "github.com/zeokeel/zeokeel/packages/host/directory-picker"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ancestryCrumbs is the ancestor chain from the filesystem root to target
// inclusive — the breadcrumb rows of a listing, every one a jump target.
func ancestryCrumbs(target string) []directorypicker.DirectoryEntry {
	var crumbs []directorypicker.DirectoryEntry
	current := target
	for {
		parent := filepath.Dir(current)
		name := filepath.Base(current)
		if parent == current {
			// Label the root crumb by its full path ('/', 'C:\').
			name = current
		}
		crumbs = append(crumbs, directorypicker.DirectoryEntry{Name: name, Path: current, Hidden: false})
		if parent == current {
			break
		}
		current = parent
	}
	for i, j := 0, len(crumbs)-1; i < j; i, j = i+1, j-1 {
		crumbs[i], crumbs[j] = crumbs[j], crumbs[i]
	}
	return crumbs
}

var windowsQualified = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|[\\/]{2}[^\\/]+[\\/]+[^\\/]+)`)

// FullyQualified reports whether path names one fixed filesystem location
// regardless of process state: POSIX-absolute on POSIX; on Windows only
// drive-qualified (`C:\…`) or complete UNC (`\\server\share…`) forms. An
// empty platform means the host platform (Node `process.platform` names).
func FullyQualified(path, platform string) bool {
	if platform == "" {
		platform = hostPlatform()
	}
	if platform == "win32" {
		return windowsQualified.MatchString(path)
	}
	return strings.HasPrefix(path, "/")
}

func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// ListingCandidate is one streamed listing candidate: the dirent facts a row
// needs, nothing else retained.
type ListingCandidate struct {
	Name           string
	IsDirectory    bool
	IsSymbolicLink bool
}

// BoundedInsert inserts a streamed candidate into the name-sorted bounded
// window, evicting the name-largest candidate when the window exceeds keep.
// It returns the updated window and true when an eviction happened.
func BoundedInsert(window []ListingCandidate, candidate ListingCandidate, keep int) ([]ListingCandidate, bool) {
	// Full window, name at or beyond the tail: one comparison rejects.
	if len(window) == keep && localeCompare(candidate.Name, window[len(window)-1].Name) >= 0 {
		return window, true
	}
	at := sort.Search(len(window), func(i int) bool { return localeCompare(candidate.Name, window[i].Name) < 0 })
	window = append(window, ListingCandidate{})
	copy(window[at+1:], window[at:])
	window[at] = candidate
	if len(window) <= keep {
		return window, false
	}
	return window[:len(window)-1], true
}

// RaceAbort runs operation and returns its value, but fails with ctx's cause
// the moment ctx is cancelled. Filesystem reads are not retractable, so the
// operation keeps running and its late settlement is dropped.
func RaceAbort[T any](ctx context.Context, operation func() (T, error)) (T, error) {
	if ctx == nil || ctx.Done() == nil {
		return operation()
	}
	var zero T
	if ctx.Err() != nil {
		return zero, context.Cause(ctx)
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := operation()
		done <- result{value, err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		return zero, context.Cause(ctx)
	}
}

// directoryRow is one listing row for a dirent, following symlinks to
// directories; nil for non-directories and broken/cyclic links.
func directoryRow(ctx context.Context, parent string, candidate ListingCandidate) (*directorypicker.DirectoryEntry, error) {
	path := filepath.Join(parent, candidate.Name)
	enterable := candidate.IsDirectory
	if !enterable && candidate.IsSymbolicLink {
		info, err := RaceAbort(ctx, func() (fs.FileInfo, error) { return os.Stat(path) })
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return nil, context.Cause(ctx)
			}
			// Broken or cyclic symlink: not enterable.
			return nil, nil
		}
		enterable = info.IsDir()
	}
	if !enterable {
		return nil, nil
	}
	// POSIX hidden convention; Windows' hidden attribute is not consulted.
	return &directorypicker.DirectoryEntry{Name: candidate.Name, Path: path, Hidden: strings.HasPrefix(candidate.Name, ".")}, nil
}

// Config is the validated plugin configuration.
type Config struct {
	// MaxEntries bounds the complete listing level a single List call may
	// materialize: at most this many child-directory rows (hidden rows
	// included), with Truncated flagging a cut level.
	MaxEntries int `json:"maxEntries"`
}

// ConfigSchema is DSH `z.object({ maxEntries: z.natural().min(1).default(1000) })`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxEntries", schemastery.Natural().Min(1).Default(1000)),
)

// BrowseDirectoryPicker is the `ctx.directoryPicker` browse implementation
// (stable capability object per service life).
type BrowseDirectoryPicker struct {
	config     Config
	capability *browseCapability
	// Home replaces os.UserHomeDir for tests.
	Home func() (string, error)
}

// NewBrowseDirectoryPicker builds the service for config.
func NewBrowseDirectoryPicker(config Config) *BrowseDirectoryPicker {
	picker := &BrowseDirectoryPicker{config: config, Home: os.UserHomeDir}
	picker.capability = &browseCapability{picker: picker}
	return picker
}

// Capability returns the stable `browse` capability object.
func (p *BrowseDirectoryPicker) Capability() directorypicker.Capability { return p.capability }

type browseCapability struct{ picker *BrowseDirectoryPicker }

var _ directorypicker.BrowseCapability = (*browseCapability)(nil)

func (*browseCapability) Kind() string { return directorypicker.KindBrowse }

func (c *browseCapability) List(ctx context.Context, path *string) (directorypicker.DirectoryListing, error) {
	return c.picker.list(ctx, path)
}

func (c *browseCapability) CreateDirectory(path, name string) (string, error) {
	return c.picker.createDirectory(path, name)
}

const readBatch = 64

func (p *BrowseDirectoryPicker) list(ctx context.Context, path *string) (directorypicker.DirectoryListing, error) {
	home, _ := p.Home()
	if path != nil && !FullyQualified(*path, "") {
		return directorypicker.DirectoryListing{}, directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryUnreadable, *path, `cannot list "`+*path+`": not a fully qualified path`)
	}
	target := home
	if path != nil {
		target = *path
	}
	if abs, err := filepath.Abs(target); err == nil {
		target = abs
	}
	aborted := func() bool { return ctx != nil && ctx.Err() != nil }
	// Stream the level into a name-sorted window of maxEntries + 1
	// candidates: memory stays bounded, and the +1 slot lets an in-window
	// extra row prove the cut.
	keep := p.config.MaxEntries + 1
	var window []ListingCandidate
	evicted := false
	scan := func() error {
		dir, err := RaceAbort(ctx, func() (*os.File, error) { return os.Open(target) })
		if err != nil {
			return err
		}
		defer func() {
			if aborted() {
				// Do not chain the departed caller back onto a stalled read.
				go dir.Close()
				return
			}
			_ = dir.Close()
		}()
		for {
			batch, err := RaceAbort(ctx, func() ([]fs.DirEntry, error) { return dir.ReadDir(readBatch) })
			for _, entry := range batch {
				isDir := entry.IsDir()
				isLink := entry.Type()&fs.ModeSymlink != 0
				if !isDir && !isLink {
					continue
				}
				var cut bool
				window, cut = BoundedInsert(window, ListingCandidate{Name: entry.Name(), IsDirectory: isDir, IsSymbolicLink: isLink}, keep)
				evicted = evicted || cut
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
	if err := scan(); err != nil {
		// An abort is the caller's own reason, not an unreadable directory.
		if aborted() {
			return directorypicker.DirectoryListing{}, context.Cause(ctx)
		}
		return directorypicker.DirectoryListing{}, directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryUnreadable, target, "cannot list "+target+": "+err.Error())
	}
	entries := []directorypicker.DirectoryEntry{}
	truncated := evicted
	for _, candidate := range window {
		if aborted() {
			return directorypicker.DirectoryListing{}, context.Cause(ctx)
		}
		row, err := directoryRow(ctx, target, candidate)
		if err != nil {
			return directorypicker.DirectoryListing{}, err
		}
		if row == nil {
			continue
		}
		if len(entries) == p.config.MaxEntries {
			truncated = true
			break
		}
		entries = append(entries, *row)
	}
	return directorypicker.DirectoryListing{Path: target, Home: home, Crumbs: ancestryCrumbs(target), Entries: entries, Truncated: truncated}, nil
}

func (p *BrowseDirectoryPicker) createDirectory(path, name string) (string, error) {
	if !FullyQualified(path, "") {
		return "", directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryCreateFailed, path, `cannot create under "`+path+`": not a fully qualified parent path`)
	}
	parent := filepath.Clean(path)
	if strings.TrimSpace(name) == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryCreateFailed, filepath.Join(parent, name), `"`+name+`" is not a single path segment`)
	}
	target := filepath.Join(parent, name)
	// Non-recursive: a missing parent is a real failure.
	if err := os.Mkdir(target, 0o777); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryExists, target, target+" already exists")
		}
		return "", directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryCreateFailed, target, "cannot create "+target+": "+err.Error())
	}
	return target, nil
}

// Plugin is the Cordis plugin (DSH default export BrowseDirectoryPicker).
type Plugin struct{}

// Name is the plugin display name.
func (Plugin) Name() string { return "BrowseDirectoryPicker" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate validates the config and provides ctx.directoryPicker.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return directorypicker.Provide(ctx, NewBrowseDirectoryPicker(config))
}
