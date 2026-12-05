// Port of DSH packages/skill/skill-filesystem/src/index.ts (SkillWatchManager
// and its watch helpers).
//
// Owns bounded host watchers while discovery and reads remain on the
// filesystem service.

package skillfilesystem

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/fswatch"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

type resolvedWatchConfig struct {
	enabled            bool
	usePolling         bool
	stabilityThreshold time.Duration
	pollInterval       time.Duration
	maxProjects        int
	followSymlinks     bool
}

func resolveWatchConfig(config Config) (resolvedWatchConfig, error) {
	for _, field := range []struct {
		name  string
		value float64
	}{
		{"watchStabilityThresholdMs", config.WatchStabilityThresholdMs},
		{"watchPollIntervalMs", config.WatchPollIntervalMs},
		{"watchMaxProjects", config.WatchMaxProjects},
	} {
		if field.value != math.Trunc(field.value) || math.IsInf(field.value, 0) || field.value < 1 {
			return resolvedWatchConfig{}, &namedError{name: "TypeError", message: fmt.Sprintf("skill-filesystem: %s must be a positive integer", field.name)}
		}
	}
	return resolvedWatchConfig{
		enabled:            config.Watch,
		usePolling:         config.WatchUsePolling,
		stabilityThreshold: time.Duration(config.WatchStabilityThresholdMs * float64(time.Millisecond)),
		pollInterval:       time.Duration(config.WatchPollIntervalMs * float64(time.Millisecond)),
		maxProjects:        int(config.WatchMaxProjects),
		followSymlinks:     config.WatchFollowSymlinks,
	}, nil
}

// rootWatchMode is `{kind: 'root', anchor}` or `{kind: 'ancestor', anchor, nextPath}`.
type rootWatchMode struct {
	kind     string
	anchor   string
	nextPath string
}

func sameWatchMode(left, right rootWatchMode) bool {
	return left.kind == right.kind && left.anchor == right.anchor && (left.kind == "root" || left.nextPath == right.nextPath)
}

type watchHandle struct {
	mode  rootWatchMode
	close func() error
}

type rootWatchState struct {
	root skillRoot
	// opening serializes watcher startup and replacement (DSH `opening`).
	opening sync.Mutex
	// Guarded by skillWatchManager.mu.
	owners    map[string]bool
	watcher   *watchHandle
	unhealthy bool
}

type projectEntry struct {
	projectRoot string
	paths       []string
}

type skillWatchManager struct {
	ctx        cordis.Context
	invalidate func()
	config     resolvedWatchConfig

	mu       sync.Mutex
	roots    map[string]*rootWatchState
	projects []projectEntry // insertion-ordered (DSH Map)
	closing  bool
	tasks    sync.WaitGroup

	invalidationQueued atomic.Bool
}

func newSkillWatchManager(ctx cordis.Context, invalidate func(), config resolvedWatchConfig) *skillWatchManager {
	return &skillWatchManager{ctx: ctx, invalidate: invalidate, config: config, roots: map[string]*rootWatchState{}}
}

func (m *skillWatchManager) isClosing() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closing
}

func (m *skillWatchManager) observeRoots(roots []skillRoot) error {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil
	}
	var retained []*rootWatchState
	type release struct {
		path, owner string
	}
	var released []release
	retain := func(root skillRoot, owner string) {
		state := m.roots[root.path]
		if state == nil {
			state = &rootWatchState{root: root, owners: map[string]bool{}, unhealthy: true}
			m.roots[root.path] = state
		}
		state.owners[owner] = true
		retained = append(retained, state)
	}
	var order []string
	grouped := map[string][]skillRoot{}
	for _, root := range roots {
		if root.projectRoot == "" {
			retain(root, "shared:"+root.path)
			continue
		}
		if _, ok := grouped[root.projectRoot]; !ok {
			order = append(order, root.projectRoot)
		}
		grouped[root.projectRoot] = append(grouped[root.projectRoot], root)
	}
	for _, projectRoot := range order {
		owner := "project:" + projectRoot
		m.projects = deleteProject(m.projects, projectRoot)
		var paths []string
		for _, root := range grouped[projectRoot] {
			if !containsString(paths, root.path) {
				paths = append(paths, root.path)
			}
		}
		m.projects = append(m.projects, projectEntry{projectRoot: projectRoot, paths: paths})
		for _, root := range grouped[projectRoot] {
			retain(root, owner)
		}
	}
	evictedProject := false
	for len(m.projects) > m.config.maxProjects {
		oldest := m.projects[0]
		m.projects = m.projects[1:]
		for _, path := range oldest.paths {
			released = append(released, release{path: path, owner: "project:" + oldest.projectRoot})
		}
		evictedProject = true
	}
	m.mu.Unlock()

	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	run := func(task func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := task(); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}()
	}
	for _, state := range retained {
		if m.config.enabled {
			run(func() error { return m.ensureWatcher(state) })
		}
	}
	for _, item := range released {
		run(func() error { m.releaseRoot(item.path, item.owner); return nil })
	}
	wg.Wait()
	if evictedProject {
		m.invalidate()
	}
	return firstErr
}

func deleteProject(projects []projectEntry, projectRoot string) []projectEntry {
	for i, entry := range projects {
		if entry.projectRoot == projectRoot {
			return append(projects[:i:i], projects[i+1:]...)
		}
	}
	return projects
}

func containsString(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func (m *skillWatchManager) observeHostMutation(path string) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	normalized := resolvePath(path)
	relevant := false
	for _, state := range m.roots {
		if isPotentialSkillPath(state.root, normalized) {
			relevant = true
			break
		}
	}
	m.mu.Unlock()
	if relevant {
		m.invalidate()
	}
}

func (m *skillWatchManager) dispose() {
	m.mu.Lock()
	m.closing = true
	states := make([]*rootWatchState, 0, len(m.roots))
	for _, state := range m.roots {
		states = append(states, state)
	}
	m.roots = map[string]*rootWatchState{}
	m.projects = nil
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, state := range states {
		wg.Add(1)
		go func() {
			defer wg.Done()
			state.opening.Lock()
			m.mu.Lock()
			watcher := state.watcher
			state.watcher = nil
			m.mu.Unlock()
			state.opening.Unlock()
			if watcher != nil {
				m.closeWatcher(watcher)
			}
		}()
	}
	wg.Wait()
}

// waitDisposed waits for scheduled rewatch and invalidation tasks.
func (m *skillWatchManager) waitDisposed() { m.tasks.Wait() }

func (m *skillWatchManager) releaseRoot(path, owner string) {
	m.mu.Lock()
	state := m.roots[path]
	if state == nil {
		m.mu.Unlock()
		return
	}
	delete(state.owners, owner)
	if len(state.owners) > 0 {
		m.mu.Unlock()
		return
	}
	delete(m.roots, path)
	m.mu.Unlock()
	state.opening.Lock()
	m.mu.Lock()
	watcher := state.watcher
	state.watcher = nil
	m.mu.Unlock()
	state.opening.Unlock()
	if watcher != nil {
		m.closeWatcher(watcher)
	}
}

func (m *skillWatchManager) ownerCount(state *rootWatchState) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(state.owners)
}

func (m *skillWatchManager) ensureWatcher(state *rootWatchState) error {
	if m.isClosing() || !m.config.enabled {
		return nil
	}
	state.opening.Lock()
	defer state.opening.Unlock()
	return m.ensureCurrentWatcher(state)
}

func (m *skillWatchManager) ensureCurrentWatcher(state *rootWatchState) error {
	m.mu.Lock()
	watcher, unhealthy := state.watcher, state.unhealthy
	m.mu.Unlock()
	if watcher != nil && !unhealthy {
		// A child unlink can publish an empty catalog before root unlinkDir
		// arrives; discovery therefore revalidates the retained handle.
		current, err := resolveRootWatchMode(state.root.path, m.config.followSymlinks)
		if err != nil {
			return err
		}
		m.mu.Lock()
		unhealthy = state.unhealthy
		m.mu.Unlock()
		if !unhealthy && sameWatchMode(watcher.mode, current) {
			return nil
		}
	}
	return m.replaceWatcher(state)
}

func (m *skillWatchManager) replaceWatcher(state *rootWatchState) error {
	m.mu.Lock()
	previous := state.watcher
	state.watcher = nil
	m.mu.Unlock()
	if previous != nil {
		m.closeWatcher(previous)
	}
	if m.isClosing() || m.ownerCount(state) == 0 {
		return nil
	}
	watcher, err := m.openStableWatcher(state)
	if err != nil {
		m.mu.Lock()
		closing := m.closing
		if !closing {
			state.unhealthy = true
		}
		m.mu.Unlock()
		if !closing {
			m.ctx.Logger().Warn(fmt.Sprintf("skill-filesystem: failed to watch %s: %s", state.root.path, errorMessage(err)), nil)
		}
		return err
	}
	if watcher == nil {
		return nil
	}
	m.mu.Lock()
	if m.closing || len(state.owners) == 0 {
		m.mu.Unlock()
		m.closeWatcher(watcher)
		return nil
	}
	state.watcher = watcher
	state.unhealthy = false
	m.mu.Unlock()
	return nil
}

func (m *skillWatchManager) openStableWatcher(state *rootWatchState) (*watchHandle, error) {
	for !m.isClosing() && m.ownerCount(state) > 0 {
		mode, err := resolveRootWatchMode(state.root.path, m.config.followSymlinks)
		if err != nil {
			return nil, err
		}
		var watcher *watchHandle
		if mode.kind == "ancestor" {
			watcher = m.openAncestorWatcher(state, mode)
		} else if watcher, err = m.openRootWatcher(state, mode); err != nil {
			return nil, err
		}
		current, err := resolveRootWatchMode(state.root.path, m.config.followSymlinks)
		if err != nil {
			m.closeWatcher(watcher)
			return nil, err
		}
		if sameWatchMode(mode, current) {
			return watcher, nil
		}
		m.closeWatcher(watcher)
	}
	return nil, nil
}

// fileStamp is the subset of fs.Stats Node's watchFile compares.
type fileStamp struct {
	exists  bool
	mode    os.FileMode
	size    int64
	modTime time.Time
}

func statStamp(path string) fileStamp {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{exists: true, mode: info.Mode(), size: info.Size(), modTime: info.ModTime()}
}

// openAncestorWatcher is Node's `watchFile(nextPath, {interval})`: a stat
// poll that reports any change of the next missing path segment.
func (m *skillWatchManager) openAncestorWatcher(state *rootWatchState, mode rootWatchMode) *watchHandle {
	stop := make(chan struct{})
	done := make(chan struct{})
	previous := statStamp(mode.nextPath)
	go func() {
		defer close(done)
		ticker := time.NewTicker(m.config.pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			current := statStamp(mode.nextPath)
			if current == previous {
				continue
			}
			previous = current
			m.handleAncestorWatchEvent(state, mode)
		}
	}()
	var once sync.Once
	return &watchHandle{mode: mode, close: func() error {
		once.Do(func() { close(stop) })
		<-done
		return nil
	}}
}

func (m *skillWatchManager) handleAncestorWatchEvent(state *rootWatchState, mode rootWatchMode) {
	current, err := resolveRootWatchMode(state.root.path, m.config.followSymlinks)
	if err != nil {
		if !m.isClosing() && m.ownerCount(state) > 0 {
			m.handleWatcherError(state, err)
		}
		return
	}
	if m.isClosing() || m.ownerCount(state) == 0 || sameWatchMode(mode, current) {
		return
	}
	m.queueInvalidation()
	m.mu.Lock()
	state.unhealthy = true
	m.mu.Unlock()
	m.scheduleRewatch(state)
}

func (m *skillWatchManager) openRootWatcher(state *rootWatchState, mode rootWatchMode) (*watchHandle, error) {
	if m.isClosing() {
		return nil, errors.New("skill-filesystem watcher disposed")
	}
	watcher, err := fswatch.Watch(mode.anchor, fswatch.Options{
		Depth:              1,
		FollowSymlinks:     m.config.followSymlinks,
		UsePolling:         m.config.usePolling,
		Interval:           m.config.pollInterval,
		StabilityThreshold: m.config.stabilityThreshold,
	}, func(event fswatch.Event, path string) {
		m.handleWatchEvent(state, mode, event, path)
	}, func(err error) {
		m.handleWatcherError(state, err)
	})
	if err != nil {
		return nil, err
	}
	return &watchHandle{mode: mode, close: watcher.Close}, nil
}

func (m *skillWatchManager) handleWatchEvent(state *rootWatchState, mode rootWatchMode, event fswatch.Event, path string) {
	target := resolvePath(path)
	root := state.root
	root.path = mode.anchor
	if m.isClosing() || !isRelevantWatchEvent(root, event, target) {
		return
	}
	m.queueInvalidation()
	if target == mode.anchor && event == fswatch.UnlinkDir {
		m.mu.Lock()
		state.unhealthy = true
		m.mu.Unlock()
		m.scheduleRewatch(state)
	}
}

func (m *skillWatchManager) handleWatcherError(state *rootWatchState, err error) {
	if m.isClosing() {
		return
	}
	m.ctx.Logger().Warn(fmt.Sprintf("skill-filesystem: watcher for %s failed: %s", state.root.path, errorMessage(err)), nil)
	m.mu.Lock()
	state.unhealthy = true
	m.mu.Unlock()
	m.queueInvalidation()
	m.scheduleRewatch(state)
}

// spawn runs a background task unless the manager is closing.
func (m *skillWatchManager) spawn(task func()) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	m.tasks.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.tasks.Done()
		task()
	}()
}

func (m *skillWatchManager) scheduleRewatch(state *rootWatchState) {
	m.spawn(func() {
		if err := m.ensureWatcher(state); err != nil {
			// Watch startup logged the retry failure; the next incomplete discovery retries it again.
			return
		}
		m.queueInvalidation()
	})
}

// queueInvalidation coalesces invalidations raised in one burst (DSH: one
// queued microtask).
func (m *skillWatchManager) queueInvalidation() {
	if m.isClosing() || m.invalidationQueued.Swap(true) {
		return
	}
	m.spawn(func() {
		m.invalidationQueued.Store(false)
		if m.isClosing() {
			return
		}
		m.invalidate()
	})
}

func (m *skillWatchManager) closeWatcher(watcher *watchHandle) {
	if err := watcher.close(); err != nil {
		m.ctx.Logger().Warn(fmt.Sprintf("skill-filesystem: failed to close watcher: %s", errorMessage(err)), nil)
	}
}

func resolveRootWatchMode(root string, followSymlinks bool) (rootWatchMode, error) {
	candidate := root
	for {
		info, err := os.Stat(candidate)
		if err == nil && info.IsDir() {
			preserveRootLink := false
			if candidate == root && !followSymlinks {
				link, err := os.Lstat(candidate)
				if err != nil {
					return rootWatchMode{}, err
				}
				preserveRootLink = link.Mode()&os.ModeSymlink != 0
			}
			anchor := resolvePath(candidate)
			if !preserveRootLink {
				if anchor, err = homepaths.CanonicalizeWatchPath(candidate); err != nil {
					return rootWatchMode{}, err
				}
			}
			if candidate == root {
				return rootWatchMode{kind: "root", anchor: anchor}, nil
			}
			relative, _ := filepath.Rel(candidate, root)
			firstSegment := strings.Split(relative, string(filepath.Separator))[0]
			if firstSegment == "" {
				return rootWatchMode{kind: "root", anchor: anchor}, nil
			}
			return rootWatchMode{kind: "ancestor", anchor: anchor, nextPath: filepath.Join(anchor, firstSegment)}, nil
		}
		if err != nil && !isAbsentPathError(err) {
			return rootWatchMode{}, err
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return rootWatchMode{kind: "ancestor", anchor: candidate, nextPath: root}, nil
		}
		candidate = parent
	}
}

func isRelevantWatchEvent(root skillRoot, event fswatch.Event, path string) bool {
	segments, ok := containedSegments(root.path, path)
	if !ok {
		return false
	}
	directoryEvent := event == fswatch.AddDir || event == fswatch.UnlinkDir
	if len(segments) == 0 {
		return directoryEvent
	}
	if root.skipSystem && segments[0] == ".system" {
		return false
	}
	if len(segments) == 1 {
		return directoryEvent || strings.HasSuffix(segments[0], ".md")
	}
	return len(segments) == 2 && segments[1] == "SKILL.md" && !directoryEvent
}

func isPotentialSkillPath(root skillRoot, path string) bool {
	segments, ok := containedSegments(root.path, path)
	if !ok || len(segments) == 0 || len(segments) > 2 {
		return false
	}
	if root.skipSystem && segments[0] == ".system" {
		return false
	}
	if len(segments) == 1 {
		return strings.HasSuffix(segments[0], ".md")
	}
	return segments[1] == "SKILL.md"
}

func containedSegments(root, path string) ([]string, bool) {
	child, err := filepath.Rel(root, path)
	if err != nil {
		return nil, false
	}
	if child == "." {
		return []string{}, true
	}
	if child == ".." || strings.HasPrefix(child, ".."+string(filepath.Separator)) || filepath.IsAbs(child) {
		return nil, false
	}
	return strings.Split(child, string(filepath.Separator)), true
}
