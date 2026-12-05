// Port of DSH packages/skill/tool-workspace-dependencies/src/index.ts:
// model-facing query for a bundled Python, Node.js, and pnpm payload, in
// place or installed under the Harness home.

package toolworkspacedependencies

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/util/fsmode"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin identity.
const Name = "tool-workspace-dependencies"

// Inject is the registry the tool registers into.
var Inject = []string{tools.ServiceName}

// ToolName is the registered tool name.
const ToolName = "load_workspace_dependencies"

// Config is the payload location and optional installation directory.
type Config struct {
	// Source is the payload directory carrying `runtime.json` and `dependencies/`.
	Source string `json:"source"`
	// Root is the installation directory under the Harness home. When set,
	// the payload is copied there on the first call (the Desktop behavior);
	// when nil, the payload is used in place without copying.
	Root *string `json:"root,omitempty"`
}

// ConfigSchema requires a named payload source before the Loader activates the tool.
var ConfigSchema = schemastery.Object(
	schemastery.Field("source", schemastery.String().Min(1).Required()),
	schemastery.Field("root", schemastery.String().Min(1)),
)

// Distribution is one recorded Python distribution name and version.
type Distribution struct {
	Name    string
	Version string
}

// Distributions is a JSON object of distribution names to versions in
// JavaScript property order (array-index keys ascending, then insertion
// order), so it re-serializes like DSH's plain object.
type Distributions []Distribution

// Get returns the version recorded for name.
func (d Distributions) Get(name string) (string, bool) {
	for _, entry := range d {
		if entry.Name == name {
			return entry.Version, true
		}
	}
	return "", false
}

// MarshalJSON writes the object in order.
func (d Distributions) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for index, entry := range d {
		if index > 0 {
			b.WriteByte(',')
		}
		b.Write(jsString(entry.Name))
		b.WriteByte(':')
		b.Write(jsString(entry.Version))
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// UnmarshalJSON reads a string-valued object with JS property ordering.
func (d *Distributions) UnmarshalJSON(data []byte) error {
	pairs, ok, err := orderedObject(data)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("distributions: not an object")
	}
	out := Distributions{}
	for _, pair := range pairs {
		var version string
		if err := json.Unmarshal(pair.value, &version); err != nil {
			return err
		}
		out = append(out, Distribution{Name: pair.key, Version: version})
	}
	*d = out
	return nil
}

type rawPair struct {
	key   string
	value json.RawMessage
}

// orderedObject decodes one JSON object into its members in JS property
// order: duplicate keys keep their first position and last value, and
// canonical array-index keys sort ascending before all other keys. ok is
// false when the value is not an object.
func orderedObject(data []byte) ([]rawPair, bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return nil, false, err
	}
	if delim, isDelim := token.(json.Delim); !isDelim || delim != '{' {
		return nil, false, nil
	}
	var pairs []rawPair
	index := map[string]int{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false, err
		}
		key := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false, err
		}
		if at, seen := index[key]; seen {
			pairs[at].value = value
			continue
		}
		index[key] = len(pairs)
		pairs = append(pairs, rawPair{key: key, value: value})
	}
	var indices, names []rawPair
	for _, pair := range pairs {
		if isArrayIndex(pair.key) {
			indices = append(indices, pair)
		} else {
			names = append(names, pair)
		}
	}
	slices.SortStableFunc(indices, func(a, b rawPair) int {
		x, _ := strconv.ParseUint(a.key, 10, 64)
		y, _ := strconv.ParseUint(b.key, 10, 64)
		return cmp.Compare(x, y)
	})
	return append(indices, names...), true, nil
}

// isArrayIndex reports a canonical ECMAScript array index (0 .. 2^32-2).
func isArrayIndex(key string) bool {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < '0' || key[i] > '9' {
			return false
		}
	}
	value, err := strconv.ParseUint(key, 10, 64)
	return err == nil && value < 1<<32-1
}

// PrimaryRuntimeManifest is canonical build metadata, independent of
// user-installed packages; legacy files are normalized on read. Field order
// is DSH's literal order.
type PrimaryRuntimeManifest struct {
	DesktopVersion string `json:"desktopVersion"`
	Platform       string `json:"platform"`
	Arch           string `json:"arch"`
	// PayloadDigest is the locked payload identity; "" only in installations
	// made before payload hashing.
	PayloadDigest string `json:"payloadDigest,omitempty"`
	// Python is the bundled Python interpreter version.
	Python string `json:"python"`
	// Node is "" when the payload ships no Node.js.
	Node string `json:"node,omitempty"`
	// Pnpm is the bundled pnpm version; requires a bundled Node.js executable.
	Pnpm string `json:"pnpm,omitempty"`
	// PythonPackages are all recorded Python distribution versions; empty for
	// legacy files without a distribution map.
	PythonPackages Distributions `json:"pythonPackages"`
}

// WorkspaceDependencies are absolute entry points and bundled versions; pnpm
// runs through the returned Node executable.
type WorkspaceDependencies struct {
	Python         string `json:"python"`
	Node           string `json:"node,omitempty"`
	Pnpm           string `json:"pnpm,omitempty"`
	PythonPackages string `json:"pythonPackages"`
	NodePackages   string `json:"nodePackages,omitempty"`
	// PythonDistributions are locked distribution versions; excludes packages
	// users add to the installed environment.
	PythonDistributions Distributions `json:"pythonDistributions"`
}

// fsOps are the filesystem calls DSH reaches through `node:fs/promises`;
// tests substitute them to model failures (DSH vi.mock).
type fsOps struct {
	lstat    func(string) (fs.FileInfo, error)
	stat     func(string) (fs.FileInfo, error)
	readlink func(string) (string, error)
	symlink  func(target, path string) error
	readFile func(string) ([]byte, error)
	rename   func(from, to string) error
	cp       func(source, destination string, filter func(string) bool) error
}

var osfs = fsOps{
	lstat:    os.Lstat,
	stat:     os.Stat,
	readlink: os.Readlink,
	symlink:  os.Symlink,
	readFile: os.ReadFile,
	rename:   os.Rename,
	cp:       copyTree,
}

func invalidPayload(message string, cause error) *WorkspaceDependencyError {
	return NewWorkspaceDependencyError(message, WORKSPACE_DEPENDENCY_INVALID_PAYLOAD, cause)
}

var (
	versionPattern             = regexp.MustCompile(`^\d+\.\d+\.\d+(?:[-+][\w.-]+)?$`)
	distributionNamePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	distributionVersionPattern = regexp.MustCompile(`^\d[\w.!+-]*$`)
	payloadDigestPattern       = regexp.MustCompile(`^[a-f0-9]{64}$`)
	separatorRun               = regexp.MustCompile(`[-_.]+`)
)

var platforms = []string{"win32", "darwin", "linux"}

// jsonStringValue decodes raw as a JSON string; ok is false for any other kind.
func jsonStringValue(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var value string
	return value, json.Unmarshal(raw, &value) == nil
}

func isVersion(raw json.RawMessage) (string, bool) {
	value, ok := jsonStringValue(raw)
	return value, ok && versionPattern.MatchString(value)
}

// isDistributionMap validates and decodes a plain object of names to versions.
func isDistributionMap(raw json.RawMessage) (Distributions, bool) {
	if raw == nil {
		return nil, false
	}
	pairs, ok, err := orderedObject(raw)
	if err != nil || !ok {
		return nil, false
	}
	out := Distributions{}
	for _, pair := range pairs {
		version, isString := jsonStringValue(pair.value)
		if !distributionNamePattern.MatchString(pair.key) || !isString || !distributionVersionPattern.MatchString(version) {
			return nil, false
		}
		out = append(out, Distribution{Name: pair.key, Version: version})
	}
	return out, true
}

// ParsePrimaryRuntime validates payload JSON and normalizes legacy component
// fields to top-level versions. It fails with
// WORKSPACE_DEPENDENCY_INVALID_PAYLOAD for malformed or mixed formats,
// duplicate distribution names, or inconsistent legacy metadata.
func ParsePrimaryRuntime(data []byte) (PrimaryRuntimeManifest, error) {
	invalid := func() (PrimaryRuntimeManifest, error) {
		return PrimaryRuntimeManifest{}, invalidPayload("primary runtime: invalid metadata", nil)
	}
	pairs, isObject, err := orderedObject(data)
	if err != nil || !isObject {
		return invalid()
	}
	value := map[string]json.RawMessage{}
	for _, pair := range pairs {
		value[pair.key] = pair.value
	}
	components, legacy := value["components"]
	versions := value
	if legacy {
		componentPairs, ok, err := orderedObject(components)
		if err != nil || !ok {
			return invalid()
		}
		versions = map[string]json.RawMessage{}
		for _, pair := range componentPairs {
			versions[pair.key] = pair.value
		}
		for _, key := range []string{"python", "node", "pnpm"} {
			if _, present := value[key]; present {
				return invalid()
			}
		}
	}
	desktopVersion, desktopOK := jsonStringValue(value["desktopVersion"])
	platform, platformOK := jsonStringValue(value["platform"])
	arch, archOK := jsonStringValue(value["arch"])
	python, pythonOK := isVersion(versions["python"])
	nodeRaw, hasNode := versions["node"]
	node, nodeOK := isVersion(nodeRaw)
	pnpmRaw, hasPnpm := versions["pnpm"]
	pnpm, pnpmOK := isVersion(pnpmRaw)
	digestRaw, hasDigest := value["payloadDigest"]
	digest, digestOK := jsonStringValue(digestRaw)
	packagesRaw, hasPackages := value["pythonPackages"]
	var pythonPackages Distributions
	packagesOK := false
	if !hasPackages && legacy {
		pythonPackages, packagesOK = Distributions{}, true
	} else if hasPackages {
		pythonPackages, packagesOK = isDistributionMap(packagesRaw)
	}
	if !desktopOK || desktopVersion == "" ||
		!platformOK || !slices.Contains(platforms, platform) ||
		!archOK || (arch != "x64" && arch != "arm64") ||
		!pythonOK ||
		(hasNode && !nodeOK) ||
		(hasPnpm && (!pnpmOK || !hasNode)) ||
		(hasDigest && (!digestOK || !payloadDigestPattern.MatchString(digest))) ||
		!packagesOK {
		return invalid()
	}
	distributions := map[string]string{}
	for _, entry := range pythonPackages {
		distributions[separatorRun.ReplaceAllString(strings.ToLower(entry.Name), "-")] = entry.Version
	}
	if len(distributions) != len(pythonPackages) {
		return invalid()
	}
	// Only the old on-disk format duplicates these versions. New manifests
	// use the distribution map alone.
	if legacy {
		for _, name := range []string{"numpy", "pandas"} {
			component, ok := isVersion(versions[name])
			if !ok {
				return invalid()
			}
			if version, recorded := distributions[name]; recorded && version != component {
				return PrimaryRuntimeManifest{}, invalidPayload(fmt.Sprintf("primary runtime: conflicting %s distribution version", name), nil)
			}
		}
	}
	return PrimaryRuntimeManifest{
		DesktopVersion: desktopVersion, Platform: platform, Arch: arch,
		PayloadDigest: digest, Python: python, Node: node, Pnpm: pnpm,
		PythonPackages: pythonPackages,
	}, nil
}

// ReadPrimaryRuntime reads and normalizes build metadata without rewriting
// the source file. A missing or invalid `runtime.json` fails with
// WORKSPACE_DEPENDENCY_INVALID_PAYLOAD; other read failures, such as
// EACCES, propagate unchanged.
func ReadPrimaryRuntime(root string) (PrimaryRuntimeManifest, error) {
	text, err := osfs.readFile(filepath.Join(root, "runtime.json"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return PrimaryRuntimeManifest{}, err
		}
		return PrimaryRuntimeManifest{}, invalidPayload("primary runtime: runtime.json is missing", err)
	}
	if !json.Valid(text) {
		var syntax any
		cause := json.Unmarshal(text, &syntax)
		return PrimaryRuntimeManifest{}, invalidPayload("primary runtime: runtime.json is not valid JSON: "+cause.Error(), cause)
	}
	return ParsePrimaryRuntime(text)
}

func pythonMinor(manifest PrimaryRuntimeManifest) string {
	parts := strings.Split(manifest.Python, ".")
	return strings.Join(parts[:min(2, len(parts))], ".")
}

// PythonAlias is one relative alias path and its sibling interpreter filename.
type PythonAlias struct {
	Path   string
	Target string
}

// PrimaryRuntimePythonAliases identifies POSIX interpreter aliases that can
// survive payload relocation: relative alias paths mapped to their sibling
// interpreter filename; regular command files are omitted. An alias that
// does not point directly to the versioned regular file fails with
// WORKSPACE_DEPENDENCY_INVALID_PAYLOAD.
func PrimaryRuntimePythonAliases(root string, manifest PrimaryRuntimeManifest) ([]PythonAlias, error) {
	aliases := []PythonAlias{}
	if manifest.Platform == "win32" {
		return aliases, nil
	}
	interpreter := "python" + pythonMinor(manifest)
	for _, name := range []string{"python", "python3"} {
		path := "dependencies/python/bin/" + name
		entry, err := osfs.lstat(filepath.Join(root, path))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if entry.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		target, err := osfs.readlink(filepath.Join(root, path))
		if err != nil {
			return nil, err
		}
		if target != interpreter {
			return nil, invalidPayload("primary runtime: invalid Python alias "+path, nil)
		}
		resolved, err := osfs.lstat(filepath.Join(root, "dependencies/python/bin", interpreter))
		if err != nil {
			return nil, err
		}
		if !resolved.Mode().IsRegular() {
			return nil, invalidPayload("primary runtime: invalid Python alias "+path, nil)
		}
		aliases = append(aliases, PythonAlias{Path: path, Target: interpreter})
	}
	return aliases, nil
}

// CopyPrimaryRuntime copies a payload into an empty destination owned by the
// caller, retaining only validated Python interpreter aliases as relative
// links; all other links are materialized.
func CopyPrimaryRuntime(source, destination string, manifest PrimaryRuntimeManifest) error {
	aliases, err := PrimaryRuntimePythonAliases(source, manifest)
	if err != nil {
		return err
	}
	excluded := map[string]bool{}
	for _, alias := range aliases {
		excluded[filepath.Join(source, alias.Path)] = true
	}
	if err := osfs.cp(source, destination, func(path string) bool { return !excluded[path] }); err != nil {
		return err
	}
	for _, alias := range aliases {
		if err := osfs.symlink(alias.Target, filepath.Join(destination, alias.Path)); err != nil {
			return err
		}
	}
	return nil
}

// copyTree is Node `cp(source, destination, { recursive: true, dereference:
// true, filter })`: links are followed, file modes kept, and paths the filter
// rejects (with their subtrees) skipped.
func copyTree(source, destination string, filter func(string) bool) error {
	if !filter(source) {
		return nil
	}
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.MkdirAll(destination, info.Mode().Perm()|0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(source)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyTree(filepath.Join(source, entry.Name()), filepath.Join(destination, entry.Name()), filter); err != nil {
				return err
			}
		}
		// POSIX-mode call: Windows has no equivalent (see packages/util/fsmode),
		// and the copy itself is complete either way.
		return fsmode.Restrict(destination, info.Mode().Perm())
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	// The mode argument is advisory on Windows (it only toggles the read-only
	// attribute); the POSIX half is applied below where the platform has one.
	mode := info.Mode().Perm()
	if runtime.GOOS == "windows" {
		mode = 0o644
	}
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		return err
	}
	if err := output.Close(); err != nil {
		return err
	}
	return fsmode.Restrict(destination, info.Mode().Perm())
}

// WorkspaceDependencyPaths resolves platform-specific interpreter and
// library locations without changing the environment.
func WorkspaceDependencyPaths(root string, manifest PrimaryRuntimeManifest) WorkspaceDependencies {
	dependencies := filepath.Join(root, "dependencies")
	windows := manifest.Platform == "win32"
	paths := WorkspaceDependencies{PythonDistributions: manifest.PythonPackages}
	if paths.PythonDistributions == nil {
		paths.PythonDistributions = Distributions{}
	}
	if windows {
		paths.Python = filepath.Join(dependencies, "python", "python.exe")
		paths.PythonPackages = filepath.Join(dependencies, "python", "Lib", "site-packages")
	} else {
		paths.Python = filepath.Join(dependencies, "python", "bin", "python3")
		paths.PythonPackages = filepath.Join(dependencies, "python", "lib", "python"+pythonMinor(manifest), "site-packages")
	}
	if manifest.Node != "" {
		executable := "node"
		if windows {
			executable = "node.exe"
		}
		paths.Node = filepath.Join(dependencies, "node", "bin", executable)
		paths.NodePackages = filepath.Join(dependencies, "node", "node_modules")
	}
	if manifest.Pnpm != "" {
		paths.Pnpm = filepath.Join(dependencies, "pnpm", "bin", "pnpm.mjs")
	}
	return paths
}

func validatePayloadEntries(paths WorkspaceDependencies) error {
	for _, entry := range []struct {
		path string
		kind string
	}{
		{paths.Python, "file"}, {paths.Node, "file"}, {paths.Pnpm, "file"},
		{paths.PythonPackages, "directory"}, {paths.NodePackages, "directory"},
	} {
		if entry.path == "" {
			continue
		}
		info, err := osfs.stat(entry.path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return invalidPayload(fmt.Sprintf("primary runtime: expected %s at %s", entry.kind, entry.path), err)
		}
		if (entry.kind == "file" && !info.Mode().IsRegular()) || (entry.kind == "directory" && !info.IsDir()) {
			return invalidPayload(fmt.Sprintf("primary runtime: expected %s at %s", entry.kind, entry.path), nil)
		}
	}
	return nil
}

func exists(path string) (bool, error) {
	info, err := osfs.lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if info.Mode()&fs.ModeSymlink != 0 || isJunction(info) {
		return false, errors.New("primary runtime: installation path is a filesystem link: " + path)
	}
	return true, nil
}

// isJunction reports a Windows mount point (junction), which Node's
// `isSymbolicLink()` also reports; Go reports it as an irregular file.
func isJunction(info fs.FileInfo) bool {
	return runtime.GOOS == "windows" && info.Mode()&fs.ModeIrregular != 0
}

// processPlatform is Node `process.platform`.
func processPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// processArch is Node `process.arch`.
func processArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return runtime.GOARCH
}

func compatibleManifest(source string) (PrimaryRuntimeManifest, error) {
	manifest, err := ReadPrimaryRuntime(source)
	if err != nil {
		return manifest, err
	}
	if manifest.Platform != processPlatform() || manifest.Arch != processArch() {
		return manifest, NewWorkspaceDependencyError("primary runtime: incompatible platform or architecture", WORKSPACE_DEPENDENCY_UNSUPPORTED_PLATFORM, nil)
	}
	return manifest, nil
}

// ResolvePrimaryRuntime uses a payload where it lies: validates its metadata
// and entries, copying nothing, and returns paths into the payload itself.
func ResolvePrimaryRuntime(source string) (WorkspaceDependencies, error) {
	manifest, err := compatibleManifest(source)
	if err != nil {
		return WorkspaceDependencies{}, err
	}
	if _, err := PrimaryRuntimePythonAliases(source, manifest); err != nil {
		return WorkspaceDependencies{}, err
	}
	paths := WorkspaceDependencyPaths(source, manifest)
	if err := validatePayloadEntries(paths); err != nil {
		return WorkspaceDependencies{}, err
	}
	return paths, nil
}

func sameManifest(a, b PrimaryRuntimeManifest) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// InstallPrimaryRuntime installs the application-owned payload locally,
// retaining a complete previous tree on copy failure, and returns paths into
// the installed payload; no PATH or package-manager configuration changes.
func InstallPrimaryRuntime(source, root string) (WorkspaceDependencies, error) {
	manifest, err := compatibleManifest(source)
	if err != nil {
		return WorkspaceDependencies{}, err
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o777); err != nil {
		return WorkspaceDependencies{}, err
	}
	previous := root + ".previous"
	previousExists, err := exists(previous)
	if err != nil {
		return WorkspaceDependencies{}, err
	}
	rootExists, err := exists(root)
	if err != nil {
		return WorkspaceDependencies{}, err
	}
	if !rootExists && previousExists {
		if err := osfs.rename(previous, root); err != nil {
			return WorkspaceDependencies{}, err
		}
	}
	installedManifest, err := exists(filepath.Join(root, "runtime.json"))
	if err != nil {
		return WorkspaceDependencies{}, err
	}
	if installedManifest {
		installed, err := ReadPrimaryRuntime(root)
		if err != nil {
			return WorkspaceDependencies{}, err
		}
		if sameManifest(installed, manifest) {
			if _, err := PrimaryRuntimePythonAliases(root, manifest); err != nil {
				return WorkspaceDependencies{}, err
			}
			paths := WorkspaceDependencyPaths(root, manifest)
			if err := validatePayloadEntries(paths); err != nil {
				return WorkspaceDependencies{}, err
			}
			return paths, nil
		}
	}
	staging, err := os.MkdirTemp(filepath.Dir(root), ".primary-runtime-")
	if err != nil {
		return WorkspaceDependencies{}, err
	}
	defer os.RemoveAll(staging)
	if err := CopyPrimaryRuntime(source, staging, manifest); err != nil {
		return WorkspaceDependencies{}, err
	}
	if err := validatePayloadEntries(WorkspaceDependencyPaths(staging, manifest)); err != nil {
		return WorkspaceDependencies{}, err
	}
	if err := os.RemoveAll(previous); err != nil {
		return WorkspaceDependencies{}, err
	}
	replacing, err := exists(root)
	if err != nil {
		return WorkspaceDependencies{}, err
	}
	if replacing {
		if err := osfs.rename(root, previous); err != nil {
			return WorkspaceDependencies{}, err
		}
	}
	if err := osfs.rename(staging, root); err != nil {
		if replacing {
			if restore := osfs.rename(previous, root); restore != nil {
				return WorkspaceDependencies{}, restore
			}
		}
		return WorkspaceDependencies{}, err
	}
	if err := os.RemoveAll(previous); err != nil {
		return WorkspaceDependencies{}, err
	}
	return WorkspaceDependencyPaths(root, manifest), nil
}

// isAbsolute is Node `path.isAbsolute`: on Windows a rooted path without a
// drive (`\x`, `/x`) also counts.
func isAbsolute(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	return runtime.GOOS == "windows" && (strings.HasPrefix(path, `\`) || strings.HasPrefix(path, "/"))
}

// Plugin registers the `load_workspace_dependencies` tool.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (*Plugin) Inject() []string { return Inject }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	return Apply(ctx, config)
}

type preparationCall struct {
	done  chan struct{}
	value WorkspaceDependencies
	err   error
}

type noArgs struct{}

// Apply registers the read-only path query; the first invocation prepares
// (or merely validates) the payload.
func Apply(ctx cordis.Context, config Config) error {
	if !isAbsolute(config.Source) || (config.Root != nil && !isAbsolute(*config.Root)) {
		return errors.New("workspace dependencies: source and root must be absolute paths")
	}
	toolsService, ok := cordis.Get(ctx, tools.Key)
	if !ok {
		return errors.New("workspace dependencies: tools service is unavailable")
	}
	var mu sync.Mutex
	var preparation, latest *preparationCall
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			// Tool execution reports preparation failures; disposal only
			// waits for filesystem work to settle.
			mu.Lock()
			pending := latest
			mu.Unlock()
			if pending != nil {
				<-pending.done
			}
		}}
	}); err != nil {
		return err
	}
	prepare := func() (WorkspaceDependencies, error) {
		mu.Lock()
		call := preparation
		if call != nil {
			mu.Unlock()
			<-call.done
			return call.value, call.err
		}
		call = &preparationCall{done: make(chan struct{})}
		preparation, latest = call, call
		mu.Unlock()
		if config.Root == nil {
			call.value, call.err = ResolvePrimaryRuntime(config.Source)
		} else {
			call.value, call.err = InstallPrimaryRuntime(config.Source, *config.Root)
		}
		if call.err != nil {
			mu.Lock()
			if preparation == call {
				preparation = nil
			}
			mu.Unlock()
			var typed *WorkspaceDependencyError
			if !errors.As(call.err, &typed) || typed == nil {
				// Preparation runs only filesystem calls and local checks.
				call.err = NewWorkspaceDependencyError("primary runtime: preparation failed: "+call.err.Error(), WORKSPACE_DEPENDENCY_PREPARATION_FAILED, call.err)
			} else {
				call.err = typed
			}
		}
		close(call.done)
		return call.value, call.err
	}
	tool, err := tools.DefineTool(tools.DefineToolOptions[noArgs, WorkspaceDependencies]{
		Name:        ToolName,
		Description: "Get absolute paths to bundled Python and library directories, plus bundled Python distribution versions. Node.js and pnpm paths are included when the payload provides them. Python includes numpy, pandas, python-docx, python-pptx, openpyxl, Pillow, lxml, and XlsxWriter. Use these libraries for Office files unless the user or workspace instructions select another environment. When Node.js and pnpm paths are returned, run pnpm with that Node executable and pnpm script path. This does not change PATH or package-manager settings.",
		Parameters:  tools.ParameterSchemaSpec{},
		Output: tools.DefineToolOutput[noArgs, WorkspaceDependencies]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("python", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("node", tools.ValueSchemaSpec{Type: "string", Description: "Absent when the payload ships no Node.js."}),
					tools.Prop("pnpm", tools.ValueSchemaSpec{Type: "string", Description: "Absent when the payload ships no pnpm."}),
					tools.Prop("pythonPackages", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("nodePackages", tools.ValueSchemaSpec{Type: "string", Description: "Absent when the payload ships no Node.js."}),
					tools.Prop("pythonDistributions", tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Bool(true), Required: true, Description: "Bundled distribution names and versions recorded in runtime.json; excludes user-installed additions."}),
				},
			},
			Render: func(_ noArgs, value WorkspaceDependencies) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(stringifyIndent(value))}
			},
		},
		Execute: func(noArgs, *tools.ToolExecution) (WorkspaceDependencies, error) { return prepare() },
		PresentCall: func(noArgs) tools.ToolCallView {
			return tools.GenericCallView{Title: "Load workspace dependencies", Kind: tools.KindRead}
		},
	})
	if err != nil {
		return err
	}
	_, err = toolsService.Register(ctx, tool)
	return err
}

// jsString is JSON.stringify for a string (no HTML escaping, U+2028/U+2029
// literal).
func jsString(value string) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return jsLineSeparators(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}

func jsLineSeparators(data []byte) []byte {
	data = bytes.ReplaceAll(data, []byte(` `), []byte(" "))
	return bytes.ReplaceAll(data, []byte(` `), []byte(" "))
}

// stringifyIndent is `JSON.stringify(value, undefined, 2)`.
func stringifyIndent(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(value)
	return string(jsLineSeparators(bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))))
}
