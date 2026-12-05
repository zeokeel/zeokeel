// Port of DSH packages/context/file-reference-local/src/search.ts.
//
// Host-workspace discovery for `@file` completion. The index contains paths
// only: selected values remain ordinary prompt text and file contents stay
// behind the model-facing `read` tool.

package filereferencelocal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	filereference "github.com/zeokeel/zeokeel/packages/context/file-reference"
)

// ActiveAtToken re-exports the shared grammar (DSH `activeAtToken`).
var ActiveAtToken = filereference.ActiveAtTokenAt

// FormatFileMention re-exports the shared grammar (DSH `formatFileMention`).
var FormatFileMention = filereference.FormatFileMention

// DEFAULT_FILE_SEARCH_MAX_RESULTS is the default maximum file and directory
// candidates rendered for one query.
const DEFAULT_FILE_SEARCH_MAX_RESULTS = 20

// DEFAULT_FILE_SEARCH_MAX_ENTRIES is the default maximum entries retained in
// one workspace search index.
const DEFAULT_FILE_SEARCH_MAX_ENTRIES = 50_000

// DEFAULT_FILE_SEARCH_EXCLUDED_DIRECTORIES are the directory basenames
// omitted from traversal unless the deployment overrides them:
// version-control and dependency stores plus build-output names that no
// ecosystem also uses for sources. `lib` is deliberately absent: Ruby gems
// and many npm packages keep their sources there.
var DEFAULT_FILE_SEARCH_EXCLUDED_DIRECTORIES = []string{
	".git",
	"node_modules",
	"dist",
	"build",
	"out",
	"coverage",
	"target",
	".next",
	".nuxt",
	".turbo",
	".venv",
	"__pycache__",
	".pytest_cache",
	".mypy_cache",
	".gradle",
}

// FileSearchConfig is the resolved limits and exclusions for one workspace
// index.
type FileSearchConfig struct {
	// MaxResults is the maximum ranked candidates returned for one query.
	MaxResults int
	// MaxEntries is the maximum indexed files and directories.
	MaxEntries int
	// ExcludedDirectories are directory basenames never traversed or offered.
	ExcludedDirectories []string
}

type rankedPath struct {
	candidate filereference.FileReferenceCandidate
	score     int
}

// indexGeneration is one in-flight traversal (DSH IndexGeneration).
type indexGeneration struct {
	cancel  context.CancelCauseFunc
	done    chan struct{}
	entries []filereference.FileReferenceCandidate
	err     error
}

// settledIndex is a completed traversal and the invalidation counter it
// observed at its start.
type settledIndex struct {
	entries   []filereference.FileReferenceCandidate
	startedAt int
}

// ReadDirFunc lists one directory (os.ReadDir shape).
type ReadDirFunc func(path string) ([]os.DirEntry, error)

// WorkspaceFileSearch is a cancellable, reusable fuzzy index rooted at one
// agent working directory. Directory-scoped queries list live state; bare
// fuzzy queries share one bounded traversal. Only the first query of a
// workspace waits for that traversal — an invalidated index keeps answering
// while its replacement builds behind the caret.
type WorkspaceFileSearch struct {
	root     string
	config   FileSearchConfig
	excluded map[string]bool
	readDir  ReadDirFunc

	mu            sync.Mutex
	settled       *settledIndex
	generation    *indexGeneration
	invalidations int
	disposed      bool
}

// NewWorkspaceFileSearch validates config and builds the index for root.
func NewWorkspaceFileSearch(root string, config FileSearchConfig) (*WorkspaceFileSearch, error) {
	return newWorkspaceFileSearch(root, config, nil)
}

func newWorkspaceFileSearch(root string, config FileSearchConfig, readDir ReadDirFunc) (*WorkspaceFileSearch, error) {
	if config.MaxResults <= 0 || config.MaxResults > maxSafeInteger {
		return nil, errors.New("file search maxResults must be a positive safe integer")
	}
	if config.MaxEntries <= 0 || config.MaxEntries > maxSafeInteger {
		return nil, errors.New("file search maxEntries must be a positive safe integer")
	}
	if invalidExclusion(config.ExcludedDirectories) {
		return nil, errors.New("file search excludedDirectories entries must be non-empty directory basenames")
	}
	excluded := map[string]bool{}
	for _, name := range config.ExcludedDirectories {
		excluded[name] = true
	}
	if readDir == nil {
		readDir = os.ReadDir
	}
	return &WorkspaceFileSearch{root: root, config: config, excluded: excluded, readDir: readDir}, nil
}

func invalidExclusion(names []string) bool {
	for _, name := range names {
		if name == "" || strings.Contains(name, "/") || strings.Contains(name, `\`) {
			return true
		}
	}
	return false
}

// throwIfAborted is DSH `signal.throwIfAborted()`.
func throwIfAborted(signal context.Context) error {
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// List returns ranked path candidates for the current token: rawQuery is the
// path text following `@` or `@"`; signal cancels this caller's wait without
// killing an index shared by a newer query. At most MaxResults
// deterministic candidates are returned.
func (s *WorkspaceFileSearch) List(signal context.Context, rawQuery string) ([]filereference.FileReferenceCandidate, error) {
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	s.mu.Lock()
	disposed := s.disposed
	s.mu.Unlock()
	if disposed {
		return []filereference.FileReferenceCandidate{}, nil
	}
	query := strings.ReplaceAll(rawQuery, `\`, "/")
	slash := strings.LastIndex(query, "/")
	if query == "" || slash >= 0 {
		directory, fragment := "", ""
		if slash >= 0 {
			directory, fragment = query[:slash+1], query[slash+1:]
		}
		return s.listDirectory(directory, fragment, signal)
	}
	indexed, err := s.indexFor(signal)
	if err != nil {
		return nil, err
	}
	visible := make([]filereference.FileReferenceCandidate, 0, len(indexed))
	for _, candidate := range indexed {
		if visibleForGlobalQuery(candidate.Path, query) {
			visible = append(visible, candidate)
		}
	}
	return rankCandidates(visible, query, s.config.MaxResults), nil
}

// Invalidate marks the index stale so a later bare query observes a fresh
// tree. The stale entries are kept and keep answering.
func (s *WorkspaceFileSearch) Invalidate() {
	s.mu.Lock()
	s.invalidations++
	s.mu.Unlock()
}

// Dispose aborts traversal and makes later queries return no candidates.
func (s *WorkspaceFileSearch) Dispose() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disposed {
		return
	}
	s.disposed = true
	if s.generation != nil {
		s.generation.cancel(errors.New("file search index disposed"))
	}
	s.generation = nil
	s.settled = nil
}

// indexFor is the entries a bare fuzzy query ranks. Only the first query of
// a workspace waits for a traversal; afterwards a stale index answers
// immediately and its replacement builds in the background.
func (s *WorkspaceFileSearch) indexFor(signal context.Context) ([]filereference.FileReferenceCandidate, error) {
	s.mu.Lock()
	settled := s.settled
	if settled == nil {
		generation := s.ensureIndexLocked()
		s.mu.Unlock()
		return waitForGeneration(generation, signal)
	}
	if settled.startedAt < s.invalidations {
		// A background refresh failure is not this caller's error: the
		// stale entries still answer and startedAt stays behind, so the
		// next bare query starts a fresh attempt.
		s.ensureIndexLocked()
	}
	s.mu.Unlock()
	return settled.entries, nil
}

func (s *WorkspaceFileSearch) ensureIndexLocked() *indexGeneration {
	if s.generation != nil {
		return s.generation
	}
	signal, cancel := context.WithCancelCause(context.Background())
	startedAt := s.invalidations
	generation := &indexGeneration{cancel: cancel, done: make(chan struct{})}
	s.generation = generation
	go func() {
		entries, err := s.scanWorkspace(signal)
		s.mu.Lock()
		if err == nil {
			if !s.disposed {
				s.generation = nil
				s.settled = &settledIndex{entries: entries, startedAt: startedAt}
			}
		} else if s.generation == generation {
			s.generation = nil
		}
		s.mu.Unlock()
		generation.entries, generation.err = entries, err
		cancel(nil)
		close(generation.done)
	}()
	return generation
}

func (s *WorkspaceFileSearch) scanWorkspace(signal context.Context) ([]filereference.FileReferenceCandidate, error) {
	indexed := []filereference.FileReferenceCandidate{}
	type directory struct{ absolute, relative string }
	directories := []directory{{absolute: s.root}}
	for cursor := 0; cursor < len(directories) && len(indexed) < s.config.MaxEntries; cursor++ {
		if err := throwIfAborted(signal); err != nil {
			return nil, err
		}
		current := directories[cursor]
		// The root is not a subtree: an unreadable branch costs its own
		// candidates, but an unreadable root means the traversal learned
		// nothing.
		var entries []os.DirEntry
		var err error
		if cursor == 0 {
			entries, err = s.readWorkspaceRoot(current.absolute, signal)
		} else {
			entries, err = s.readDirectory(current.absolute, signal)
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if err := throwIfAborted(signal); err != nil {
				return nil, err
			}
			path := entry.Name()
			if current.relative != "" {
				path = current.relative + "/" + entry.Name()
			}
			switch {
			case entry.Type().IsDir():
				if s.excluded[entry.Name()] {
					continue
				}
				indexed = append(indexed, filereference.FileReferenceCandidate{Path: path, Kind: filereference.KindDirectory})
				directories = append(directories, directory{absolute: filepath.Join(current.absolute, entry.Name()), relative: path})
			case entry.Type().IsRegular():
				indexed = append(indexed, filereference.FileReferenceCandidate{Path: path, Kind: filereference.KindFile})
			}
			if len(indexed) >= s.config.MaxEntries {
				break
			}
		}
	}
	return indexed, nil
}

func (s *WorkspaceFileSearch) listDirectory(displayDirectory, fragment string, signal context.Context) ([]filereference.FileReferenceCandidate, error) {
	for _, segment := range strings.Split(displayDirectory, "/") {
		if s.excluded[segment] {
			return []filereference.FileReferenceCandidate{}, nil
		}
	}
	absolute, ok, err := resolveDisplayDirectory(s.root, displayDirectory, signal)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []filereference.FileReferenceCandidate{}, nil
	}
	entries, err := s.readDirectory(absolute, signal)
	if err != nil {
		return nil, err
	}
	candidates := []filereference.FileReferenceCandidate{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") && !strings.HasPrefix(fragment, ".") {
			continue
		}
		switch {
		case entry.Type().IsDir():
			if s.excluded[entry.Name()] {
				continue
			}
			candidates = append(candidates, filereference.FileReferenceCandidate{Path: displayDirectory + entry.Name(), Kind: filereference.KindDirectory})
		case entry.Type().IsRegular():
			candidates = append(candidates, filereference.FileReferenceCandidate{Path: displayDirectory + entry.Name(), Kind: filereference.KindFile})
		}
	}
	return rankCandidates(candidates, fragment, s.config.MaxResults), nil
}

// resolveDisplayDirectory is Node `path.resolve(root, display)` constrained
// to root, refusing symlinked or non-directory segments.
func resolveDisplayDirectory(root, displayDirectory string, signal context.Context) (string, bool, error) {
	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false, nil
	}
	display := displayDirectory
	if display == "" {
		display = "."
	}
	absolute := filepath.FromSlash(display)
	if !filepath.IsAbs(absolute) {
		absolute = filepath.Join(resolvedRoot, absolute)
	}
	absolute = filepath.Clean(absolute)
	fromRoot, err := filepath.Rel(resolvedRoot, absolute)
	if err != nil {
		// Only Windows can produce a cross-volume path.
		return "", false, nil
	}
	if fromRoot == ".." || strings.HasPrefix(fromRoot, ".."+string(filepath.Separator)) || filepath.IsAbs(fromRoot) {
		return "", false, nil
	}
	current := resolvedRoot
	for _, segment := range strings.Split(fromRoot, string(filepath.Separator)) {
		if segment == "" || segment == "." {
			continue
		}
		if err := throwIfAborted(signal); err != nil {
			return "", false, err
		}
		current = filepath.Join(current, segment)
		status, statErr := os.Lstat(current)
		if err := throwIfAborted(signal); err != nil {
			return "", false, err
		}
		if statErr != nil || status.Mode()&os.ModeSymlink != 0 || !status.IsDir() {
			return "", false, nil
		}
	}
	return absolute, true, nil
}

func sortEntries(entries []os.DirEntry) []os.DirEntry {
	sort.SliceStable(entries, func(i, j int) bool { return compareText(entries[i].Name(), entries[j].Name()) < 0 })
	return entries
}

func (s *WorkspaceFileSearch) readWorkspaceRoot(absolute string, signal context.Context) ([]os.DirEntry, error) {
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	entries, err := s.readDir(absolute)
	if err != nil {
		return nil, err
	}
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	return sortEntries(entries), nil
}

func (s *WorkspaceFileSearch) readDirectory(absolute string, signal context.Context) ([]os.DirEntry, error) {
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	entries, err := s.readDir(absolute)
	if err := throwIfAborted(signal); err != nil {
		return nil, err
	}
	if err != nil {
		// An unreadable/missing subtree contributes no candidates; other
		// readable branches remain useful and autocomplete is advisory.
		return []os.DirEntry{}, nil
	}
	return sortEntries(entries), nil
}

func visibleForGlobalQuery(path, query string) bool {
	if strings.HasPrefix(query, ".") || strings.Contains(query, "/.") {
		return true
	}
	for _, segment := range strings.Split(path, "/") {
		if strings.HasPrefix(segment, ".") {
			return false
		}
	}
	return true
}

func rankCandidates(candidates []filereference.FileReferenceCandidate, query string, limit int) []filereference.FileReferenceCandidate {
	ranked := []rankedPath{}
	for _, candidate := range candidates {
		if score, ok := scoreCandidate(candidate, query); ok {
			ranked = append(ranked, rankedPath{candidate: candidate, score: score})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		left, right := ranked[i], ranked[j]
		if left.score != right.score {
			return left.score > right.score
		}
		if lk, rk := kindRank(left.candidate.Kind), kindRank(right.candidate.Kind); lk != rk {
			return lk < rk
		}
		if query != "" {
			if ll, rl := utf16Len(left.candidate.Path), utf16Len(right.candidate.Path); ll != rl {
				return ll < rl
			}
		}
		return compareText(left.candidate.Path, right.candidate.Path) < 0
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]filereference.FileReferenceCandidate, len(ranked))
	for i, entry := range ranked {
		out[i] = entry.candidate
	}
	return out
}

func scoreCandidate(candidate filereference.FileReferenceCandidate, query string) (int, bool) {
	if query == "" {
		return 0, true
	}
	path := strings.ToLower(candidate.Path)
	name := path[strings.LastIndex(path, "/")+1:]
	needle := strings.ToLower(query)
	directoryBonus := 0
	if candidate.Kind == filereference.KindDirectory {
		directoryBonus = 25
	}
	switch {
	case name == needle:
		return 1_000 + directoryBonus, true
	case strings.HasPrefix(name, needle):
		return 900 + directoryBonus, true
	case strings.Contains(name, needle):
		return 700 + directoryBonus, true
	case strings.Contains(path, needle):
		return 500 + directoryBonus, true
	}
	subsequence, ok := subsequenceScore(path, needle)
	if !ok {
		return 0, false
	}
	return 300 + subsequence + directoryBonus, true
}

// subsequenceScore measures gaps in UTF-16 code units (JS indexOf).
func subsequenceScore(target, query string) (int, bool) {
	units := utf16.Encode([]rune(target))
	targetIndex, gap := 0, 0
	for _, character := range query {
		needle := utf16.Encode([]rune{character})
		found := indexUnits(units, needle, targetIndex)
		if found < 0 {
			return 0, false
		}
		gap += found - targetIndex
		targetIndex = found + 1
	}
	return max(0, 100-gap), true
}

func indexUnits(haystack, needle []uint16, from int) int {
	for i := from; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func kindRank(kind string) int {
	if kind == filereference.KindDirectory {
		return 0
	}
	return 1
}

func utf16Len(text string) int { return len(utf16.Encode([]rune(text))) }

// compareText is JS `<` on strings: UTF-16 code-unit order.
func compareText(left, right string) int {
	l, r := utf16.Encode([]rune(left)), utf16.Encode([]rune(right))
	for i := 0; i < len(l) && i < len(r); i++ {
		if l[i] != r[i] {
			if l[i] < r[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(l) < len(r):
		return -1
	case len(l) > len(r):
		return 1
	}
	return 0
}

// waitForGeneration is DSH `waitForPromise`: the caller's signal cancels
// only its own wait.
func waitForGeneration(generation *indexGeneration, signal context.Context) ([]filereference.FileReferenceCandidate, error) {
	if signal.Err() != nil {
		return nil, errorReason(context.Cause(signal), "file search aborted")
	}
	select {
	case <-generation.done:
		if generation.err != nil {
			return nil, errorReason(generation.err, "file search index failed")
		}
		return generation.entries, nil
	case <-signal.Done():
		return nil, errorReason(context.Cause(signal), "file search aborted")
	}
}

// errorReason is DSH `errorReason`: a bare context cancellation (DSH: a
// non-Error abort reason) becomes the fallback message.
func errorReason(reason error, fallback string) error {
	if reason == nil || reason == context.Canceled {
		return errors.New(fallback)
	}
	return reason
}
