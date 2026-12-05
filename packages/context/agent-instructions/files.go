// Port of DSH packages/context/agent-instructions/src/files.ts:
// instruction-file discovery and bounded, cancellation-aware provider reads.

package agentinstructions

import (
	"context"
	"errors"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// FsVersion is the provider freshness token (`@deepseek-ai/dsh-fs` FsVersion).
type FsVersion = dshfs.FsVersion

type discoveredInstructionFile struct {
	InstructionFile
	target  *dshfs.FsTarget
	size    *int64
	version FsVersion
}

// ProbedInstructionFile is the provider metadata for a probed scope
// candidate before its content is read.
type ProbedInstructionFile struct {
	InstructionFile
	Target  dshfs.FsTarget
	Version FsVersion
	// Size is the reported byte size (nil = unknown).
	Size *int64
}

// DiscoverOptions are the discovery inputs. Cwd is required; empty homes
// resolve from the process environment; nil candidate lists use the
// defaults; an empty ProjectRoot is discovered from ProjectRootMarkers.
type DiscoverOptions struct {
	Cwd string
	// DshHome is the already-resolved harness home its owner passes so
	// reconciliation and baseline loading cannot disagree.
	DshHome string
	// AgentsHome is the already-resolved shared agents root.
	AgentsHome                     string
	ProjectRootMarkers             []string
	InstructionFileCandidates      []string
	LocalInstructionFileCandidates []string
	ProjectRoot                    string
	// Signal is the cancellation (nil = none).
	Signal context.Context
}

func (o DiscoverOptions) discovery() DiscoveryOptions {
	return DiscoveryOptions{
		DshHome: o.DshHome, AgentsHome: o.AgentsHome, ProjectRootMarkers: o.ProjectRootMarkers,
		InstructionFileCandidates: o.InstructionFileCandidates, LocalInstructionFileCandidates: o.LocalInstructionFileCandidates,
	}
}

// LoadOptions are DiscoverOptions plus the budgets.
type LoadOptions struct {
	DiscoverOptions
	MaxBytes float64
	// MaxSourceBytes is the per-file read cap (nil = DefaultMaxSourceBytes).
	MaxSourceBytes          *float64
	ReplacePreviousBaseline bool
}

type userGlobalRoot struct {
	directory string
	home      string
	display   string
}

// userGlobalRoots are the ordered user-global instruction roots: the
// harness home, then the shared agents root.
func userGlobalRoots(config ResolvedDiscoveryConfig) []userGlobalRoot {
	return []userGlobalRoot{
		{directory: UserGlobalDirectory, home: config.DshHome, display: homepaths.DshHomeDisplay(config.DshHome)},
		{directory: AgentsGlobalDirectory, home: config.AgentsHome, display: homepaths.AgentsHomeDisplay(config.AgentsHome)},
	}
}

// RenderedInstructionSet is a rendered baseline plus the successfully read
// and byte-budget-retained files.
type RenderedInstructionSet struct {
	Rendered RenderedAgentInstructions
	// Observed are successfully read candidates before content
	// deduplication and byte budgeting.
	Observed []LoadedInstructionFile
	// Deduped are candidates dropped as content duplicates of an earlier
	// candidate in their group.
	Deduped []LoadedInstructionFile
	// Included are candidates retained by content deduplication and byte
	// budgeting.
	Included []LoadedInstructionFile
}

// Probe kinds.
const (
	ProbePresent     = "present"
	ProbeAbsent      = "absent"
	ProbeUnavailable = "unavailable"
)

// ScopeInstructionProbe is a tri-state scope probe that distinguishes
// confirmed absence from provider failure. File is set when Kind is
// `present`.
type ScopeInstructionProbe struct {
	Kind string
	File *ProbedInstructionFile
}

type statFileInfo struct {
	target  *dshfs.FsTarget
	size    *int64
	version FsVersion
}

type statFileProbe struct {
	kind string
	info statFileInfo
}

func background(signal context.Context) context.Context {
	if signal == nil {
		return context.Background()
	}
	return signal
}

// abortErr is `signal?.throwIfAborted()`.
func abortErr(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

func isMissingPathError(err error) bool {
	return errors.Is(err, iofs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func isMissingProviderPathError(err error) bool {
	code, ok := dsherror.CodeOf(err)
	return ok && code == "FS_NOT_FOUND"
}

func nodeStatFile(path string, signal context.Context) (statFileProbe, error) {
	if err := abortErr(signal); err != nil {
		return statFileProbe{}, err
	}
	// stat (not lstat) follows a final-component symlink so a link to a
	// regular file loads; a broken link is treated as absent below.
	info, err := os.Stat(path)
	if err := abortErr(signal); err != nil {
		return statFileProbe{}, err
	}
	if err != nil {
		if isMissingPathError(err) {
			return statFileProbe{kind: ProbeAbsent}, nil
		}
		return statFileProbe{kind: ProbeUnavailable}, nil
	}
	if !info.Mode().IsRegular() {
		return statFileProbe{kind: ProbeAbsent}, nil
	}
	size := info.Size()
	return statFileProbe{kind: ProbePresent, info: statFileInfo{size: &size}}, nil
}

func fsStatFile(path string, fileSystem dshfs.FileSystem, signal context.Context) (statFileProbe, error) {
	// Resolve follows a final-component symlink to its target's stable
	// identity; Stat then classifies that target.
	control := background(signal)
	target, err := fileSystem.Resolve(control, path, dshfs.ResolveOptions{})
	var info *dshfs.FsInfo
	if err == nil {
		err = abortErr(signal)
		if err == nil {
			info, err = fileSystem.Stat(control, target)
		}
	}
	if err := abortErr(signal); err != nil {
		return statFileProbe{}, err
	}
	if err != nil {
		return statFileProbe{kind: ProbeUnavailable}, nil
	}
	if info == nil || info.Type != "file" {
		return statFileProbe{kind: ProbeAbsent}, nil
	}
	return statFileProbe{kind: ProbePresent, info: statFileInfo{target: &target, version: info.Version, size: info.Size}}, nil
}

func statFile(path string, fileSystem dshfs.FileSystem, signal context.Context) (statFileProbe, error) {
	if fileSystem == nil {
		return nodeStatFile(path, signal)
	}
	return fsStatFile(path, fileSystem, signal)
}

func existsAsMarker(path string, fileSystem dshfs.FileSystem, signal context.Context) (bool, error) {
	if fileSystem != nil {
		control := background(signal)
		target, err := fileSystem.Resolve(control, path, dshfs.ResolveOptions{})
		var info *dshfs.FsInfo
		if err == nil {
			info, err = fileSystem.Stat(control, target)
		}
		if err == nil {
			return info != nil, nil
		}
		if aborted := abortErr(signal); aborted != nil {
			return false, aborted
		}
		if isMissingProviderPathError(err) {
			return false, nil
		}
		return false, err
	}
	if err := abortErr(signal); err != nil {
		return false, err
	}
	_, err := os.Stat(path)
	if aborted := abortErr(signal); aborted != nil {
		return false, aborted
	}
	if err == nil {
		return true, nil
	}
	if isMissingPathError(err) {
		return false, nil
	}
	return false, err
}

// FindProjectRoot walks upward to the first directory containing a
// configured root marker; it returns cwd when no marker exists. It fails
// with the original marker metadata error or the cancellation cause when a
// probe is unavailable. A nil fileSystem probes the host filesystem.
func FindProjectRoot(cwd string, markers []string, fileSystem dshfs.FileSystem, signal context.Context) (string, error) {
	current := nodeResolve(cwd)
	for {
		for _, marker := range markers {
			exists, err := existsAsMarker(filepath.Join(current, marker), fileSystem, signal)
			if err != nil {
				return "", err
			}
			if exists {
				return current, nil
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nodeResolve(cwd), nil
		}
		current = parent
	}
}

// AncestorChain builds the inclusive root-to-cwd directory chain, ordered
// from broadest to most specific.
func AncestorChain(root, cwd string) []string {
	var chain []string
	current := nodeResolve(cwd)
	resolvedRoot := nodeResolve(root)
	for current != resolvedRoot {
		chain = append(chain, current)
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	chain = append(chain, resolvedRoot)
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// DescendantDirsBetween finds descendant directories crossed between a cwd
// and a touched file (absolute or relative to root), from shallowest
// through the touched file's parent.
func DescendantDirsBetween(root, touchedPath string) []string {
	resolvedRoot := nodeResolve(root)
	targetPath := touchedPath
	if !filepath.IsAbs(touchedPath) {
		targetPath = filepath.Join(resolvedRoot, touchedPath)
	}
	targetDir := filepath.Dir(nodeResolve(targetPath))
	rel := nodeRelative(resolvedRoot, targetDir)
	if rel == "" || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return nil
	}
	return AncestorChain(resolvedRoot, targetDir)[1:]
}

// RelativeDisplay converts an absolute instruction path to its
// collision-free project display path.
func RelativeDisplay(root, path string) string {
	return EscapeProjectDisplayPath(nodeRelative(root, path))
}

func allExistingInstructionFiles(dir, root string, candidates []string, fileSystem dshfs.FileSystem, signal context.Context) ([]discoveredInstructionFile, error) {
	var found []discoveredInstructionFile
	for _, candidate := range candidates {
		path := filepath.Join(dir, candidate)
		probe, err := statFile(path, fileSystem, signal)
		if err != nil {
			return nil, err
		}
		// A missing candidate is skipped; a transient provider failure skips
		// only that candidate so the remaining candidates still load.
		if probe.kind == ProbePresent {
			found = append(found, discoveredInstructionFile{
				InstructionFile: InstructionFile{AbsolutePath: path, DisplayPath: RelativeDisplay(root, path)},
				target:          probe.info.target, size: probe.info.size, version: probe.info.version,
			})
		}
	}
	return found, nil
}

func discoverInstructionFiles(options DiscoverOptions, fileSystem dshfs.FileSystem) ([]discoveredInstructionFile, error) {
	config := ResolveDiscoveryConfig(options.discovery())
	var files []discoveredInstructionFile
	seen := map[string]bool{}
	addFile := func(file discoveredInstructionFile) {
		if seen[file.AbsolutePath] {
			return
		}
		seen[file.AbsolutePath] = true
		files = append(files, file)
	}

	for _, root := range userGlobalRoots(config) {
		absolutePath := filepath.Join(root.home, UserGlobalFile)
		probe, err := statFile(absolutePath, fileSystem, options.Signal)
		if err != nil {
			return nil, err
		}
		if probe.kind == ProbePresent {
			addFile(discoveredInstructionFile{
				InstructionFile: InstructionFile{AbsolutePath: absolutePath, DisplayPath: root.display + "/" + UserGlobalFile},
				target:          probe.info.target, size: probe.info.size, version: probe.info.version,
			})
		}
	}

	cwd := nodeResolve(options.Cwd)
	projectRoot := options.ProjectRoot
	if projectRoot == "" {
		var err error
		if projectRoot, err = FindProjectRoot(cwd, config.ProjectRootMarkers, fileSystem, options.Signal); err != nil {
			return nil, err
		}
	}
	for _, dir := range AncestorChain(projectRoot, cwd) {
		for _, candidates := range [][]string{config.InstructionFileCandidates, config.LocalInstructionFileCandidates} {
			found, err := allExistingInstructionFiles(dir, projectRoot, candidates, fileSystem, options.Signal)
			if err != nil {
				return nil, err
			}
			for _, file := range found {
				addFile(file)
			}
		}
	}
	return files, nil
}

// DiscoverBaselineInstructionFiles discovers host-visible user-global and
// root-to-cwd instruction candidates in model precedence order, deduplicated
// by path. It fails with the original root-marker metadata error or the
// cancellation cause when discovery cannot identify the project root.
func DiscoverBaselineInstructionFiles(options DiscoverOptions) ([]InstructionFile, error) {
	discovered, err := discoverInstructionFiles(options, nil)
	if err != nil {
		return nil, err
	}
	out := make([]InstructionFile, len(discovered))
	for i, file := range discovered {
		out[i] = file.InstructionFile
	}
	return out, nil
}

// decodeUTF8 decodes bytes as WHATWG UTF-8 (Node's `utf8` stream
// encoding): each maximal invalid subpart becomes one U+FFFD.
func decodeUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var builder strings.Builder
	builder.Grow(len(data))
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r != utf8.RuneError || size > 1 {
			builder.WriteString(string(data[i : i+size]))
			i += size
			continue
		}
		builder.WriteRune(utf8.RuneError)
		i += maximalSubpart(data[i:])
	}
	return builder.String()
}

// maximalSubpart is the length (≥ 1) of the maximal prefix of an
// ill-formed sequence that could begin a well-formed one.
func maximalSubpart(data []byte) int {
	lead := data[0]
	var need int
	lo, hi := byte(0x80), byte(0xBF)
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		need = 1
	case lead == 0xE0:
		need, lo = 2, 0xA0
	case lead >= 0xE1 && lead <= 0xEC, lead == 0xEE, lead == 0xEF:
		need = 2
	case lead == 0xED:
		need, hi = 2, 0x9F
	case lead == 0xF0:
		need, lo = 3, 0x90
	case lead >= 0xF1 && lead <= 0xF3:
		need = 3
	case lead == 0xF4:
		need, hi = 3, 0x8F
	default:
		return 1
	}
	n := 1
	for k := 0; k < need && n < len(data); k++ {
		b := data[n]
		if b < lo || b > hi {
			break
		}
		lo, hi = 0x80, 0xBF
		n++
	}
	return n
}

func readHost(path string, maxSourceBytes float64, signal context.Context) (string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", false, nil
	}
	defer file.Close()
	// A decoded UTF-8 string is never shorter than its source bytes, so a
	// source above the cap is rejected without decoding it.
	limit := int64(maxSourceBytes)
	if maxSourceBytes > float64(1<<53) {
		limit = 1 << 53
	}
	var raw []byte
	buf := make([]byte, 64*1024)
	for {
		if err := abortErr(signal); err != nil {
			return "", false, err
		}
		n, readErr := file.Read(buf)
		raw = append(raw, buf[:n]...)
		if int64(len(raw)) > limit {
			return "", false, nil
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return "", false, nil
		}
	}
	content := decodeUTF8(raw)
	if float64(len(content)) > maxSourceBytes {
		return "", false, nil
	}
	return content, true, nil
}

func readBounded(file discoveredInstructionFile, maxSourceBytes float64, fileSystem dshfs.FileSystem, signal context.Context) (string, bool, error) {
	if err := abortErr(signal); err != nil {
		return "", false, err
	}
	if file.size != nil && float64(*file.size) > maxSourceBytes {
		return "", false, nil
	}
	if fileSystem == nil || file.target == nil {
		content, ok, err := readHost(file.AbsolutePath, maxSourceBytes, signal)
		if err == nil {
			err = abortErr(signal)
		}
		return content, ok && err == nil, err
	}
	stream, err := fileSystem.StreamText(background(signal), *file.target)
	if err != nil {
		// A file may disappear or become unreadable after its metadata probe.
		return "", false, abortErr(signal)
	}
	var builder strings.Builder
	bytes := 0
	for chunk, chunkErr := range stream {
		if err := abortErr(signal); err != nil {
			return "", false, err
		}
		if chunkErr != nil {
			return "", false, abortErr(signal)
		}
		bytes += len(chunk)
		if float64(bytes) > maxSourceBytes {
			return "", false, nil
		}
		builder.WriteString(chunk)
	}
	if err := abortErr(signal); err != nil {
		return "", false, err
	}
	return builder.String(), true, nil
}

// DedupInstructionFilesByCandidateGroup drops later candidates whose
// trimmed content duplicates an earlier candidate in the same candidate
// group; within one group the earliest candidate is kept with its original
// bytes.
func DedupInstructionFilesByCandidateGroup(files []LoadedInstructionFile) []LoadedInstructionFile {
	keptDigestsByGroup := map[string]map[string]bool{}
	var kept []LoadedInstructionFile
	for _, file := range files {
		group := InstructionCandidateGroup(ScopeForDisplayPath(file.DisplayPath))
		digests := keptDigestsByGroup[group]
		if digests == nil {
			digests = map[string]bool{}
			keptDigestsByGroup[group] = digests
		}
		digest := TrimmedInstructionDigest(file.Content)
		if digests[digest] {
			continue
		}
		digests[digest] = true
		kept = append(kept, file)
	}
	return kept
}

// LoadBaselineInstructions discovers, reads, and renders the baseline
// instruction chain through the host filesystem; nil when nothing can be
// loaded.
func LoadBaselineInstructions(options LoadOptions) (*RenderedAgentInstructions, error) {
	set, err := LoadBaselineInstructionSet(options, nil)
	if err != nil || set == nil {
		return nil, err
	}
	return &set.Rendered, nil
}

// LoadBaselineInstructionSet loads a baseline together with the files
// retained after rendering. It returns an explicit empty replacement set,
// or nil when empty or disabled. A nil fileSystem reads the host.
func LoadBaselineInstructionSet(options LoadOptions, fileSystem dshfs.FileSystem) (*RenderedInstructionSet, error) {
	config := ResolveConfig(PluginConfig{MaxBytes: options.MaxBytes, MaxSourceBytes: options.MaxSourceBytes})
	if isDisabledBudget(config.MaxBytes) || isDisabledBudget(config.MaxSourceBytes) {
		return nil, nil
	}
	discovered, err := discoverInstructionFiles(options.DiscoverOptions, fileSystem)
	if err != nil {
		return nil, err
	}
	var loaded []LoadedInstructionFile
	for _, file := range discovered {
		content, ok, err := readBounded(file, config.MaxSourceBytes, fileSystem, options.Signal)
		if err != nil {
			return nil, err
		}
		if ok {
			loaded = append(loaded, LoadedInstructionFile{AbsolutePath: file.AbsolutePath, DisplayPath: file.DisplayPath, Content: content, Version: file.version})
		}
	}
	kept := DedupInstructionFilesByCandidateGroup(loaded)
	if len(kept) == 0 {
		if !options.ReplacePreviousBaseline {
			return nil, nil
		}
		rendered, included := RenderAgentInstructionSet(nil, RenderOptions{MaxBytes: config.MaxBytes, ReplacePreviousBaseline: true})
		return &RenderedInstructionSet{Rendered: rendered, Observed: []LoadedInstructionFile{}, Deduped: []LoadedInstructionFile{}, Included: included}, nil
	}
	keptPaths := map[string]bool{}
	for _, file := range kept {
		keptPaths[file.AbsolutePath] = true
	}
	rendered, included := RenderAgentInstructionSet(kept, RenderOptions{MaxBytes: config.MaxBytes, ReplacePreviousBaseline: options.ReplacePreviousBaseline})
	deduped := []LoadedInstructionFile{}
	for _, file := range loaded {
		if !keptPaths[file.AbsolutePath] {
			deduped = append(deduped, file)
		}
	}
	return &RenderedInstructionSet{Rendered: rendered, Observed: loaded, Deduped: deduped, Included: included}, nil
}

// ScopeInstructionFile resolves the file and display paths for one logical
// instruction candidate.
func ScopeInstructionFile(scope, projectRoot string, resolved ResolvedDiscoveryConfig) InstructionFile {
	directory, candidateName := DecodeScopeKey(scope)
	var globalRoot *userGlobalRoot
	for _, root := range userGlobalRoots(resolved) {
		if root.directory == directory {
			globalRoot = &root
			break
		}
	}
	var dir string
	switch {
	case globalRoot != nil:
		dir = globalRoot.home
	case directory == ".":
		dir = projectRoot
	default:
		dir = filepath.Join(projectRoot, directory)
	}
	absolutePath := filepath.Join(dir, candidateName)
	if globalRoot == nil {
		return InstructionFile{AbsolutePath: absolutePath, DisplayPath: RelativeDisplay(projectRoot, absolutePath)}
	}
	return InstructionFile{AbsolutePath: absolutePath, DisplayPath: globalRoot.display + "/" + candidateName}
}

// ProbeScopeInstruction probes the current provider metadata for one
// per-candidate instruction scope.
func ProbeScopeInstruction(scope, projectRoot string, resolved ResolvedConfig, fileSystem dshfs.FileSystem, signal context.Context) (ScopeInstructionProbe, error) {
	candidate := ScopeInstructionFile(scope, projectRoot, resolved.ResolvedDiscoveryConfig)
	// Resolve follows a final-component symlink; Stat classifies the target.
	// A non-file target is a confirmed absence; only a provider failure is
	// reported as unavailable.
	control := background(signal)
	target, err := fileSystem.Resolve(control, candidate.AbsolutePath, dshfs.ResolveOptions{})
	var info *dshfs.FsInfo
	if err == nil {
		info, err = fileSystem.Stat(control, target)
	}
	if err != nil {
		if aborted := abortErr(signal); aborted != nil {
			return ScopeInstructionProbe{}, aborted
		}
		return ScopeInstructionProbe{Kind: ProbeUnavailable}, nil
	}
	if info == nil || info.Type != "file" {
		return ScopeInstructionProbe{Kind: ProbeAbsent}, nil
	}
	return ScopeInstructionProbe{Kind: ProbePresent, File: &ProbedInstructionFile{
		InstructionFile: candidate, Target: target, Version: info.Version, Size: info.Size,
	}}, nil
}

// ReadScopeInstruction reads one already-probed scope candidate under the
// configured source cap; nil when unavailable.
func ReadScopeInstruction(file ProbedInstructionFile, maxSourceBytes float64, fileSystem dshfs.FileSystem, signal context.Context) (*LoadedInstructionFile, error) {
	target := file.Target
	content, ok, err := readBounded(discoveredInstructionFile{InstructionFile: file.InstructionFile, target: &target, size: file.Size, version: file.Version}, maxSourceBytes, fileSystem, signal)
	if err != nil || !ok {
		return nil, err
	}
	return &LoadedInstructionFile{AbsolutePath: file.AbsolutePath, DisplayPath: file.DisplayPath, Content: content, Version: file.Version}, nil
}
