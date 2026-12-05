// Port of DSH packages/deliverables/workspace-changes/src/recorder.ts:
// per-Session turn recorder — snapshots, captures around file-tool edits,
// the turn-end diff, and the records kept until disposal.

package workspacechanges

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
)

// RecorderEnvironment is the facts shared by every recorder of one plugin instance.
type RecorderEnvironment struct {
	// Git resolves to the runner, or nil when git is unavailable and no
	// snapshot is taken. It may block until the runner is resolved.
	Git func() *GitRunner
	// TempRoot is the directory that receives each Session's temporary directory.
	TempRoot string
	// MaxFiles is the maximum files carried by one summary.
	MaxFiles int
	// MaxFileBytes is the inclusive byte cap on a captured copy and on a
	// snapshot blob read for a comparison.
	MaxFileBytes int64
	// DiffTimeoutMs is the milliseconds a line comparison may run before it
	// degrades to whole-file replacement.
	DiffTimeoutMs int
	// Warn is the failure reporter; a failed turn records nothing and the
	// next turn retries.
	Warn func(message string)
}

// recorderPaths are the canonical paths every comparison and display uses,
// resolved when a turn opens.
type recorderPaths struct {
	// cwd is the canonical Session directory for repository discovery and display paths.
	cwd string
	// home is the canonical home directory abbreviated as `~` in display paths.
	home string
	// temporaryRoots are roots whose files outside the workspace never enter a summary.
	temporaryRoots []string
}

// repository is the repository enclosing the working directory and the
// runner that snapshots it.
type repository struct {
	git       *GitRunner
	workspace *GitWorkspace
}

// baseline is the turn-start snapshot of a located repository.
type baseline struct {
	repository
	tree string
}

// Content source kinds beyond the Capture kinds.
const sourceSnapshot = "snapshot"

// contentSource is where one readable side of a listed file's content lives:
// a path in a snapshot tree (absence, size, and text are read from git when
// asked for) or a non-oversized Capture.
type contentSource struct {
	kind       string
	repository repository
	tree       string
	path       string
	capture    Capture
}

// fileSources is what a listed file's comparison is served from: a refusal
// decided when the turn was recorded, or the two sides to read and compare
// when asked for.
type fileSources struct {
	refusal       string
	before, after contentSource
}

// turnRecord is a served summary with the content sources of its listed
// files, index-aligned with summary.Files.
type turnRecord struct {
	summary *WorkspaceChangesSummary
	sources []fileSources
}

// baseline states.
const (
	baselineNone   = iota // no repository or no git: the turn summarizes file-tool captures only
	baselineFailed        // the repository exists but its snapshot failed: the turn records nothing
	baselineTaken
)

// turnState is everything one turn accumulates; a new turn gets a new object
// so queued work for an older turn keeps its own. Fields are guarded by the
// recorder's mutex.
type turnState struct {
	turn int
	// cwd is the Session directory the turn started in, as the directory service spells it.
	cwd string
	// paths are resolved by the turn's baseline; nil until then.
	paths         *recorderPaths
	baselineState int
	baseline      *baseline
	// captures is the content of each file-tool-mutated path before the
	// turn's first mutation of it, by canonical absolute path.
	captures          map[string]Capture
	lastToolResultSeq int64
	// attemptedAfterSeq is the log position when the latest record attempt
	// started; End skips a turn already attempted after its last tool result.
	attemptedAfterSeq int64
	// recordedAfterSeq is the sequence of the latest appended event, or -1.
	recordedAfterSeq int64
}

func freshState(turn int, cwd string) *turnState {
	return &turnState{turn: turn, cwd: cwd, captures: map[string]Capture{}, lastToolResultSeq: -1, attemptedAfterSeq: -1, recordedAfterSeq: -1}
}

// listed is a listed file with the sources of its two sides.
type listed struct {
	file    WorkspaceChangedFile
	sources fileSources
}

// errAborted is the read failure for a cancelled comparison (DSH AbortError).
var errAborted = errors.New("This operation was aborted")

// TurnRecorder serializes one Session's recording work: the turn-start
// snapshot, the whole-file capture before each file-tool mutation, the
// turn-end snapshot with its diff, and the appended `workspace/changes` event
// whose summary and comparisons this recorder keeps. Snapshot objects and
// captured copies live in a temporary directory owned by the recorder;
// disposal removes it together with the summaries. Tool execution waits for
// pending work so a snapshot or capture never races a mutation. A working
// directory outside any repository, or a Host without git, gets no snapshot;
// its summary lists the files the file tools changed. MoveTo tells the
// recorder that the Session works in another directory: turns that start
// afterwards are snapshotted there and list paths relative to it, while the
// open turn keeps the directory it started in.
type TurnRecorder struct {
	session *session.Session
	env     RecorderEnvironment

	mu sync.Mutex
	// tail is closed once every queued task has settled.
	tail chan struct{}
	cwd  string
	// state is the open turn; before the first `turn/start` it is an empty
	// placeholder no event can match.
	state *turnState
	// host facts shared by every turn, resolved by the first.
	host *recorderPaths
	// repositories by canonical Session directory, reused across turns; an
	// absent entry keeps retrying each turn.
	repositories map[string]repository
	// scratch is this Session's temporary directory, created on first use.
	scratch     *string
	scratchErr  error
	scratchMade bool
	// records by the sequence of the event that announced them.
	records map[session.SessionSeq]*turnRecord

	lifetime context.Context
	abort    context.CancelFunc
}

// NewTurnRecorder builds a recorder for one Session working in cwd.
func NewTurnRecorder(s *session.Session, cwd string, env RecorderEnvironment) *TurnRecorder {
	lifetime, abort := context.WithCancel(context.Background())
	tail := make(chan struct{})
	close(tail)
	return &TurnRecorder{
		session: s, env: env, tail: tail, cwd: cwd, state: freshState(0, ""),
		repositories: map[string]repository{}, records: map[session.SessionSeq]*turnRecord{},
		lifetime: lifetime, abort: abort,
	}
}

// MoveTo records that the Session works in another directory from now on.
// Turns that start afterwards use it; the open turn keeps the directory it
// started in, where its baseline snapshot was taken.
func (r *TurnRecorder) MoveTo(cwd string) {
	r.mu.Lock()
	r.cwd = cwd
	r.mu.Unlock()
}

// Start opens a turn with fresh per-turn state and queues its baseline snapshot.
func (r *TurnRecorder) Start(turn int) {
	r.mu.Lock()
	cwd := r.cwd
	state := freshState(turn, cwd)
	r.state = state
	r.mu.Unlock()
	r.enqueue(func(signal context.Context) error {
		err := r.startBaseline(state, cwd, signal)
		if err != nil {
			// A repository whose snapshot failed must not be summarized as if it had none.
			r.mu.Lock()
			state.baselineState = baselineFailed
			r.mu.Unlock()
		}
		return err
	})
}

func (r *TurnRecorder) startBaseline(state *turnState, cwd string, signal context.Context) error {
	r.mu.Lock()
	host := r.host
	r.mu.Unlock()
	if host == nil {
		home, _ := os.UserHomeDir()
		host = &recorderPaths{home: CanonicalPath(home), temporaryRoots: TemporaryRoots(nil)}
		r.mu.Lock()
		r.host = host
		r.mu.Unlock()
	}
	real, err := realpath(cwd)
	if err != nil {
		return err
	}
	paths := &recorderPaths{cwd: real, home: host.home, temporaryRoots: host.temporaryRoots}
	r.mu.Lock()
	state.paths = paths
	r.mu.Unlock()
	repo, err := r.locate(paths.cwd, signal)
	if err != nil || repo == nil {
		return err
	}
	tree, err := SnapshotTree(repo.git, repo.workspace, signal)
	if err != nil {
		return err
	}
	r.mu.Lock()
	state.baseline = &baseline{repository: *repo, tree: tree}
	state.baselineState = baselineTaken
	r.mu.Unlock()
	return nil
}

// realpath is Node `fs.realpath`: an absolute, symlink-resolved path, or an
// ENOENT-style failure.
func realpath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

// Capture queues the capture of the path a file tool is about to mutate,
// before the tool runs; only the turn's first mutation of a path captures
// it. Await Settled afterwards so the tool cannot overtake the capture. path
// is the absolute process path of the provider's resolved mutation target.
func (r *TurnRecorder) Capture(path string) {
	r.mu.Lock()
	state := r.state
	r.mu.Unlock()
	r.enqueue(func(context.Context) error {
		r.mu.Lock()
		ready := state.paths != nil
		r.mu.Unlock()
		if !ready {
			return nil
		}
		absolute := CanonicalPath(path)
		r.mu.Lock()
		_, seen := state.captures[absolute]
		r.mu.Unlock()
		if seen {
			return nil
		}
		directory, err := r.scratchDir()
		if err != nil {
			return err
		}
		capture, err := captureFileFunc(absolute, filepath.Join(directory, "captures"), r.env.MaxFileBytes)
		if err != nil {
			return err
		}
		if capture != nil {
			r.mu.Lock()
			state.captures[absolute] = *capture
			r.mu.Unlock()
		}
		return nil
	})
}

// Observe remembers a settled tool result, so a record after `turn/end`
// covers it.
func (r *TurnRecorder) Observe(turn int, seq session.SessionSeq) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if turn == r.state.turn {
		r.state.lastToolResultSeq = int64(seq)
	}
}

// Stopping records the turn's changes inside the turn, before `turn/end`
// commits; it returns after the event is appended or the attempt failed.
func (r *TurnRecorder) Stopping(c context.Context, turn int) error {
	r.mu.Lock()
	state := r.state
	r.mu.Unlock()
	if turn != state.turn {
		return nil
	}
	return wait(c, r.enqueue(func(signal context.Context) error { return r.record(state, signal) }))
}

// End records after `turn/end` unless a record was already attempted after
// the turn's last tool result.
func (r *TurnRecorder) End(turn int) {
	r.mu.Lock()
	state := r.state
	skip := turn != state.turn || state.attemptedAfterSeq >= state.lastToolResultSeq
	r.mu.Unlock()
	if skip {
		return
	}
	r.enqueue(func(signal context.Context) error { return r.record(state, signal) })
}

// Settled is closed once every queued snapshot, capture, and record has settled.
func (r *TurnRecorder) Settled() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tail
}

func wait(c context.Context, done <-chan struct{}) error {
	if c == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-c.Done():
		return context.Cause(c)
	}
}

// Summary is the summary announced by one `workspace/changes` event of this
// Session, or nil for a sequence this recorder did not announce.
func (r *TurnRecorder) Summary(seq session.SessionSeq) *WorkspaceChangesSummary {
	r.mu.Lock()
	defer r.mu.Unlock()
	if record := r.records[seq]; record != nil {
		return record.summary
	}
	return nil
}

// Diff compares one listed file's contents at turn start and turn end. It
// returns nil for an unknown sequence or index, or once disposed, and fails
// when a read fails while the recorder lives.
func (r *TurnRecorder) Diff(signal context.Context, seq session.SessionSeq, index int) (*WorkspaceFileDiff, error) {
	r.mu.Lock()
	record := r.records[seq]
	r.mu.Unlock()
	if record == nil || index < 0 || index >= len(record.summary.Files) || index >= len(record.sources) {
		return nil, nil
	}
	file := record.summary.Files[index]
	sources := record.sources[index]
	if sources.refusal != "" {
		return &WorkspaceFileDiff{Kind: sources.refusal, Path: file.Path, Display: file.Display}, nil
	}
	if signal == nil {
		signal = context.Background()
	}
	combined, cancel := context.WithCancelCause(signal)
	defer cancel(nil)
	stop := context.AfterFunc(r.lifetime, func() { cancel(context.Canceled) })
	defer stop()
	type side struct {
		text      *string
		oversized bool
		err       error
	}
	var before, after side
	var group sync.WaitGroup
	group.Add(2)
	go func() {
		defer group.Done()
		before.text, before.oversized, before.err = r.readSide(sources.before, combined)
	}()
	go func() {
		defer group.Done()
		after.text, after.oversized, after.err = r.readSide(sources.after, combined)
	}()
	group.Wait()
	err := before.err
	if err == nil {
		err = after.err
	}
	if err != nil {
		// Disposal removes the temporary directory under a running read; the Session is gone either way.
		if r.lifetime.Err() != nil {
			return nil, nil
		}
		return nil, err
	}
	if before.oversized || after.oversized {
		return &WorkspaceFileDiff{Kind: DiffOversized, Path: file.Path, Display: file.Display}, nil
	}
	comparison := CompareText(before.text, after.text, r.env.DiffTimeoutMs)
	return &WorkspaceFileDiff{
		Kind: DiffText, Path: file.Path, Display: file.Display,
		Before: before.text != nil, After: after.text != nil, Hunks: comparison.Hunks, Coarse: comparison.Coarse,
	}, nil
}

// Dispose aborts queued work, forgets every record, and removes the
// temporary directory; it returns once the directory is gone.
func (r *TurnRecorder) Dispose() {
	r.beginDispose()
	<-r.Settled()
	r.mu.Lock()
	scratch := r.scratch
	r.mu.Unlock()
	if scratch != nil {
		_ = os.RemoveAll(*scratch)
	}
}

// beginDispose is Dispose's synchronous part: abort queued work and forget
// every record.
func (r *TurnRecorder) beginDispose() {
	r.abort()
	r.mu.Lock()
	r.records = map[session.SessionSeq]*turnRecord{}
	r.mu.Unlock()
}

func (r *TurnRecorder) enqueue(task func(signal context.Context) error) <-chan struct{} {
	r.mu.Lock()
	previous := r.tail
	done := make(chan struct{})
	r.tail = done
	r.mu.Unlock()
	go func() {
		defer close(done)
		<-previous
		if r.lifetime.Err() != nil {
			return
		}
		err := func() (err error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					err = fmt.Errorf("%v", recovered)
				}
			}()
			return task(r.lifetime)
		}()
		if err != nil {
			r.warnUnlessDisposed(err)
		}
	}()
	return done
}

// warnUnlessDisposed stays silent for a failure after disposal, which is
// expected cancellation.
func (r *TurnRecorder) warnUnlessDisposed(err error) {
	if r.lifetime.Err() == nil {
		r.env.Warn("workspace-changes: " + errorString(err))
	}
}

// errorString is JavaScript `String(error)`: `Error: message`.
func errorString(err error) string {
	return "Error: " + err.Error()
}

// scratchDir is this Session's temporary directory, created on first use.
func (r *TurnRecorder) scratchDir() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.scratchMade {
		r.scratchMade = true
		directory, err := os.MkdirTemp(r.env.TempRoot, "dsh-workspace-changes-")
		if err != nil {
			r.scratchErr = err
		} else {
			r.scratch = &directory
		}
	}
	if r.scratchErr != nil {
		return "", r.scratchErr
	}
	return *r.scratch, nil
}

// locate returns the repository enclosing one Session directory, located
// once per directory; nil keeps retrying each turn.
func (r *TurnRecorder) locate(cwd string, signal context.Context) (*repository, error) {
	r.mu.Lock()
	located, found := r.repositories[cwd]
	r.mu.Unlock()
	if found {
		return &located, nil
	}
	git := r.env.Git()
	if git == nil {
		return nil, nil
	}
	workspace, err := LocateGitWorkspace(git, cwd, r.scratchDir, signal)
	if err != nil || workspace == nil {
		return nil, err
	}
	repo := repository{git: git, workspace: workspace}
	r.mu.Lock()
	r.repositories[cwd] = repo
	r.mu.Unlock()
	return &repo, nil
}

// readSide reads one side's text: nil for an absent file, or oversized for
// a snapshot side beyond the byte cap.
func (r *TurnRecorder) readSide(source contentSource, signal context.Context) (*string, bool, error) {
	switch source.kind {
	case CaptureKindAbsent:
		return nil, false, nil
	case CaptureKindFile:
		if signal.Err() != nil {
			return nil, false, errAborted
		}
		data, err := os.ReadFile(source.capture.File)
		if err != nil {
			return nil, false, err
		}
		text := string(data)
		return &text, false, nil
	default:
		blob, err := TreeBlobAt(source.repository.git, source.repository.workspace, source.tree, source.path, signal)
		if err != nil || blob == nil {
			return nil, false, err
		}
		if blob.Size > r.env.MaxFileBytes {
			return nil, true, nil
		}
		text, err := BlobText(source.repository.git, source.repository.workspace, blob.OID, r.env.MaxFileBytes, signal)
		if err != nil {
			return nil, false, err
		}
		return &text, false, nil
	}
}

func captureSource(capture Capture) contentSource {
	return contentSource{kind: capture.Kind, capture: capture}
}

func (r *TurnRecorder) record(state *turnState, signal context.Context) error {
	r.mu.Lock()
	paths := state.paths
	baselineState := state.baselineState
	base := state.baseline
	lastToolResultSeq := state.lastToolResultSeq
	if paths == nil || baselineState == baselineFailed || lastToolResultSeq < 0 {
		r.mu.Unlock()
		return nil
	}
	state.attemptedAfterSeq = lastToolResultSeq
	captures := make(map[string]Capture, len(state.captures))
	var capturedOrder []string
	for absolute, capture := range state.captures {
		captures[absolute] = capture
		capturedOrder = append(capturedOrder, absolute)
	}
	r.mu.Unlock()
	// Without a snapshot the working directory itself bounds the workspace.
	root := paths.cwd
	if base != nil {
		root = base.workspace.Root
	}
	listedFiles := map[string]listed{}
	var snapshot *SnapshotTrees
	if base != nil {
		after, err := SnapshotTree(base.git, base.workspace, signal)
		if err != nil {
			return err
		}
		snapshot = &SnapshotTrees{Before: base.tree, After: after}
		entries, err := DiffTrees(base.git, base.workspace, base.tree, after, signal)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			absolute := resolveFrom(root, filepath.FromSlash(entry.Path))
			sources := fileSources{refusal: DiffBinary}
			if !entry.Binary {
				beforePath := entry.Path
				if entry.OldPath != "" {
					beforePath = entry.OldPath
				}
				sources = fileSources{
					before: contentSource{kind: sourceSnapshot, repository: base.repository, tree: base.tree, path: beforePath},
					after:  contentSource{kind: sourceSnapshot, repository: base.repository, tree: after, path: entry.Path},
				}
			}
			listedFiles[absolute] = listed{file: changedFile(paths, root, absolute, counts{added: entry.Added, deleted: entry.Deleted, binary: entry.Binary}), sources: sources}
		}
	}
	// Captured paths the snapshots do not cover are compared from their copies.
	slices.Sort(capturedOrder)
	var captured []string
	for _, absolute := range capturedOrder {
		if _, ok := listedFiles[absolute]; !ok {
			captured = append(captured, absolute)
		}
	}
	workTreePath := func(absolute string) string { return ToPosix(relative(root, absolute)) }
	var inWorkspace []string
	for _, absolute := range captured {
		if IsInside(root, absolute) {
			inWorkspace = append(inWorkspace, absolute)
		}
	}
	if base != nil && len(inWorkspace) > 0 {
		// Nested repositories and submodules are gitlinks: their contents never enter the summary.
		gitlinks, err := GitlinkPaths(base.git, base.workspace, signal)
		if err != nil {
			return err
		}
		inWorkspace = slices.DeleteFunc(inWorkspace, func(absolute string) bool {
			for link := range gitlinks {
				if IsInside(resolveFrom(root, filepath.FromSlash(link)), absolute) {
					return true
				}
			}
			return false
		})
	}
	// A snapshot covers every workspace file except the ignored ones; without one, every file-tool edit counts.
	workTreePaths := make([]string, len(inWorkspace))
	for i, absolute := range inWorkspace {
		workTreePaths[i] = workTreePath(absolute)
	}
	uncoveredInWorkspace := map[string]bool{}
	if base == nil {
		for _, path := range workTreePaths {
			uncoveredInWorkspace[path] = true
		}
	} else {
		ignored, err := IgnoredPaths(base.git, base.workspace, workTreePaths, signal)
		if err != nil {
			return err
		}
		uncoveredInWorkspace = ignored
	}
	for _, absolute := range captured {
		// Outside the workspace, scratch files under a temporary root stay out.
		var uncovered bool
		if IsInside(root, absolute) {
			uncovered = uncoveredInWorkspace[workTreePath(absolute)]
		} else {
			uncovered = !IsTemporaryPath(absolute, paths.temporaryRoots)
		}
		if !uncovered {
			continue
		}
		before := captures[absolute]
		directory, err := r.scratchDir()
		if err != nil {
			return err
		}
		after, err := captureFileFunc(absolute, filepath.Join(directory, "captures"), r.env.MaxFileBytes)
		if err != nil {
			return err
		}
		if after == nil || SameCapture(before, *after) {
			continue
		}
		entry, err := r.compared(paths, root, absolute, before, *after)
		if err != nil {
			return err
		}
		listedFiles[absolute] = entry
	}
	sorted := make([]listed, 0, len(listedFiles))
	for _, entry := range listedFiles {
		sorted = append(sorted, entry)
	}
	slices.SortStableFunc(sorted, func(a, b listed) int {
		if order := CompareDisplay(a.file, b.file); order != 0 {
			return order
		}
		return compareStrings(a.file.Path, b.file.Path)
	})
	r.mu.Lock()
	recordedAfterSeq := state.recordedAfterSeq
	r.mu.Unlock()
	// An empty list after an earlier in-turn record supersedes that record.
	if len(sorted) == 0 && recordedAfterSeq < 0 {
		return nil
	}
	event, err := r.session.Append(EventWorkspaceChanges, WorkspaceChangesEventData{Turn: state.turn}, nil)
	if err != nil {
		return err
	}
	kept := sorted[:min(len(sorted), r.env.MaxFiles)]
	summary := &WorkspaceChangesSummary{Turn: state.turn, Cwd: state.cwd, Files: make([]WorkspaceChangedFile, len(kept)), Total: len(sorted), Snapshot: snapshot}
	sources := make([]fileSources, len(kept))
	for i, entry := range kept {
		summary.Files[i] = entry.file
		sources[i] = entry.sources
	}
	for _, entry := range sorted {
		summary.Added += entry.file.Added
		summary.Deleted += entry.file.Deleted
	}
	r.mu.Lock()
	if r.lifetime.Err() == nil {
		r.records[event.Seq] = &turnRecord{summary: summary, sources: sources}
	}
	state.recordedAfterSeq = int64(event.Seq)
	r.mu.Unlock()
	return nil
}

// compared is the listing of a captured pair: an oversized side lists the
// file without counts and refuses its comparison, a binary side likewise,
// and two text sides carry the counts of their line comparison.
func (r *TurnRecorder) compared(paths *recorderPaths, root, absolute string, before, after Capture) (listed, error) {
	list := func(c counts, sources fileSources) listed {
		return listed{file: changedFile(paths, root, absolute, c), sources: sources}
	}
	if before.Kind == CaptureKindOversized || after.Kind == CaptureKindOversized {
		return list(counts{oversized: true}, fileSources{refusal: DiffOversized}), nil
	}
	if isBinary(before) || isBinary(after) {
		return list(counts{binary: true}, fileSources{refusal: DiffBinary}), nil
	}
	text := func(side Capture) (*string, error) {
		if side.Kind != CaptureKindFile {
			return nil, nil
		}
		data, err := os.ReadFile(side.File)
		if err != nil {
			return nil, err
		}
		value := string(data)
		return &value, nil
	}
	beforeText, err := text(before)
	if err != nil {
		return listed{}, err
	}
	afterText, err := text(after)
	if err != nil {
		return listed{}, err
	}
	comparison := CompareText(beforeText, afterText, r.env.DiffTimeoutMs)
	return list(counts{added: comparison.Added, deleted: comparison.Deleted}, fileSources{before: captureSource(before), after: captureSource(after)}), nil
}

// isBinary reports whether a captured side holds binary content.
func isBinary(capture Capture) bool {
	return capture.Kind == CaptureKindFile && capture.Binary
}

type counts struct {
	added, deleted    int
	binary, oversized bool
}

func changedFile(paths *recorderPaths, root, absolute string, c counts) WorkspaceChangedFile {
	return WorkspaceChangedFile{
		Path:      DurablePathOf(absolute, paths.cwd),
		Display:   DisplayPathOf(absolute, paths.cwd, root, paths.home),
		Added:     c.added,
		Deleted:   c.deleted,
		Binary:    c.binary,
		Oversized: c.oversized,
	}
}
