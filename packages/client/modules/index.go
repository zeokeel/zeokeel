// Port of DSH packages/client/modules/src/index.ts (@deepseek-ai/dsh-client-modules).
//
// Node half of the client module system (`dsh.client` dual-face package):
// scans the host Loader's entries for packages declaring `dsh.client`,
// composes the `window.__DSH_BOOT__` entry graph (wire single source:
// WebBootEntry in manifest.go) in module-graph order, serves
// one-or-more-plugin combo scripts plus their source maps, package-local
// chunks, and the content-revisioned `./assets/*` exports of active client
// packages, contributes the registration facade, application preloads,
// bootstrap scripts, and graph to the webserver's index injection table, and
// provides the `clientModules` service (the HMR node half's
// registration/notification face).
//
// Go deviations (PARITY.md):
//   - Package manifests and client bundles come from an fs.FS (the embedded
//     frontend.FS under dist/packages/<name>) instead of Node resolution.
//   - A Loader row counts as an active client source when it is enabled and
//     either started a Go host half (DSH: `entry.fiber !== undefined`) or is
//     unresolved — a browser-only package has no host half in Go.
//   - Artifact revisions hash the bundle content (embedded files carry no
//     mtime/ctime).
//   - Reconciliation rescans every Loader entry name on each change signal
//     (the kernel's fiber hooks carry no entry); a scheduled flush runs on its
//     own goroutine (DSH: a microtask) and every read settles pending work
//     synchronously first.

package modules

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/internal/buildinfo"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ServiceName is the `clientModules` service (DSH `ctx.clientModules`).
const ServiceName = "clientModules"

// Key is the typed service key of the registry.
var Key = cordis.NewServiceKey[*ClientModuleRegistry](ServiceName)

// DefaultPackagesDir is where the embedded frontend FS keeps one directory
// per client package (package.json, lib/client*.js, lib/assets/**, locale/).
const DefaultPackagesDir = "dist/packages"

// fallbackVersion is this package's version when the embedded manifest is absent.
const fallbackVersion = "0.2.3-alpha.3"

// ReleaseCommit overrides the source commit fixed into the build (DSH: the
// client build fixes `process.env.DSH_CLIENT_COMMIT_HASH`). Empty uses the
// commit the embedded published frontend baked at its own build (see
// internal/buildinfo); set it with
// `-ldflags "-X github.com/zeokeel/zeokeel/packages/client/modules.ReleaseCommit=<sha>"`.
var ReleaseCommit string

// artifactMetadataFile is the collected DSH artifact identity of one client
// bundle (tools/dshfrontend writes it next to the package's own manifest):
// [seconds, nanoseconds] pairs and the size, the exact inputs DSH hashes into an
// entry rev.
const artifactMetadataFile = "artifact.json"

// artifactMetadata is one collected bundle identity.
type artifactMetadata struct {
	Path  string   `json:"path"`
	MTime [2]int64 `json:"mtime"`
	CTime [2]int64 `json:"ctime"`
	Size  int64    `json:"size"`
}

// ClientArtifactBaseline is the baseline captured when a client artifact
// snapshot is read (DSH: path, mtimeMs, ctimeMs, size). DSH hashes the
// filesystem identity; the embedded FS has none, so a bundle whose released
// identity was recorded at collection time carries MTime/CTime here, and one
// without falls back to a content digest (PARITY.md).
type ClientArtifactBaseline struct {
	// Path is the bundle path inside the registry FS.
	Path string
	// Digest is the hex SHA-256 of the bundle bytes (content fallback only).
	Digest string
	// Size is the bundle size in bytes.
	Size int64
	// MTime and CTime are the released bundle's filesystem timestamps in
	// [seconds, nanoseconds] (zero when not recorded).
	MTime [2]int64
	CTime [2]int64
	// Recorded reports whether MTime/CTime carry the released identity.
	Recorded bool
}

// LoaderEntry is the slice of one Loader entry the registry reads.
type LoaderEntry struct {
	ID   string
	Name string
	// Started: the entry has a fiber (a Go host half was resolved and plugged).
	Started bool
	// Unresolved: the enabled entry's name has no Go implementation.
	Unresolved bool
	Disabled   bool
	// BaseURL is the resolution base of the config tree that owns the row ("" when none).
	BaseURL string
	// Options are the entry's raw options (read: `__unstable_enable_client_isolation`).
	Options map[string]any
}

// EntrySource enumerates the Loader entries (DSH `ctx.loader.entries()`).
type EntrySource func() ([]LoaderEntry, error)

// Options configures a registry.
type Options struct {
	// Entries enumerates Loader entries. Required.
	Entries EntrySource
	// FS holds the client packages; nil uses frontend.FS.
	FS fs.FS
	// PackagesDir is the directory of `<package name>/package.json` inside FS;
	// "" uses DefaultPackagesDir.
	PackagesDir string
	// Release overrides the published release identity.
	Release *WebBootRelease
	// SyncedConfig supplies volatile Config facts (nil: no row carries values).
	SyncedConfig SyncedConfigSource
}

// clientBundleBuildInstruction is the recovery instruction shared by grouped
// startup and steady-state bundle diagnostics.
const clientBundleBuildInstruction = "run `pnpm run build` before launch"

// MissingClientBundleError is a missing built client export.
type MissingClientBundleError struct {
	PackageName string
	ClientPath  string
	Cause       error
}

func (e *MissingClientBundleError) Error() string {
	return strings.Join([]string{
		"client-modules: client bundle not found; " + clientBundleBuildInstruction + ":",
		"  package: " + e.PackageName,
		"  path: " + e.ClientPath,
	}, "\n")
}

func (e *MissingClientBundleError) Unwrap() error { return e.Cause }

// ClientPackageCompositionError groups activation failures by actionable
// package-build errors and unrelated failures.
type ClientPackageCompositionError struct {
	Errors  []error
	message string
}

func newClientPackageCompositionError(failures []error) *ClientPackageCompositionError {
	var missing []*MissingClientBundleError
	var other []error
	for _, err := range failures {
		var m *MissingClientBundleError
		if errors.As(err, &m) && m == err {
			missing = append(missing, m)
		} else {
			other = append(other, err)
		}
	}
	noun := "packages"
	if len(failures) == 1 {
		noun = "package"
	}
	lines := []string{fmt.Sprintf("client-modules: %d client %s failed to compose:", len(failures), noun)}
	if len(missing) > 0 {
		lines = append(lines, "  client bundles not found; "+clientBundleBuildInstruction+":")
		for _, err := range missing {
			lines = append(lines, "    - package: "+err.PackageName, "      path: "+err.ClientPath)
		}
	}
	if len(other) > 0 {
		lines = append(lines, "  other failures:")
		for _, err := range other {
			lines = append(lines, "    - "+err.Error())
		}
	}
	return &ClientPackageCompositionError{Errors: failures, message: strings.Join(lines, "\n")}
}

func (e *ClientPackageCompositionError) Error() string   { return e.message }
func (e *ClientPackageCompositionError) Unwrap() []error { return e.Errors }

// pkgMeta is the package metadata read from the manifest of one active Loader source.
type pkgMeta struct {
	clientPath   string
	manifestPath string
	inject       []string // nil: absent
	external     []string
	immediately  bool
}

type clientPackageSource struct {
	packageName   string
	meta          pkgMeta
	loaderName    string
	isolationMode ClientIsolation
	isolation     ClientIsolationFlags
	baseURL       string
	sourceKey     string
}

// webPluginRecord is one composed table row: the wire entry plus the
// resolved package metadata behind it.
type webPluginRecord struct {
	entry      WebBootEntry
	isolation  ClientIsolationFlags
	loaderName string
	sourceKey  string
	meta       pkgMeta
	bundle     []byte
	baseline   ClientArtifactBaseline
}

// comboResource is the immutable input captured for one resource in a generated combo.
type comboResource struct {
	id         string
	rev        string
	clientPath string
	fileName   string
	bundle     []byte
}

// lazyResponse is one lazily materialized immutable response body.
type lazyResponse struct {
	contentType string
	body        func() ([]byte, error)
}

type comboArtifact struct {
	url           string
	rev           string
	entries       []string
	sourceMapURL  string
	scriptBody    func() ([]byte, error)
	sourceMapBody func() ([]byte, error)
}

type batchArtifact struct {
	comboArtifact
	descriptor WebBootBatch
}

// immutableCache: versioned code is immutable; mismatched revisions are rejected instead of serving newer bytes.
const immutableCache = "public, max-age=31536000, immutable"

// maxComboURLBytes keeps generated request URLs below conservative browser
// and intermediary request-target limits.
const maxComboURLBytes = 3 * 1024

const hashRevisionLength = 12

var comboRevisionPlaceholder = strings.Repeat("0", hashRevisionLength)

// sourceMapTrailer is the source-map trailer emitted by tsdown at the end of every client bundle.
var sourceMapTrailer = regexp.MustCompile(`(?:\r?\n)?//# sourceMappingURL=[^\r\n]*(?:\r?\n)?$`)

// sourceURLTrailer is the debugger source name appended to page bundles in the WebWorker image.
var sourceURLTrailer = regexp.MustCompile(`(?:\r?\n)?//# sourceURL=([^\r\n]+)(?:\r?\n)?$`)

// clientExportOf resolves `exports["./client"]` to a relative path,
// accepting the string and one-level conditional forms.
func clientExportOf(pkgName string, exportsField any) (string, bool, error) {
	exports, ok := exportsField.(map[string]any)
	if !ok {
		return "", false, nil
	}
	client, present := exports["./client"]
	if !present {
		return "", false, nil
	}
	if s, ok := client.(string); ok {
		return s, true, nil
	}
	if m, ok := client.(map[string]any); ok {
		if fallback, ok := m["default"].(string); ok {
			return fallback, true, nil
		}
	}
	return "", false, fmt.Errorf("client-modules: %s exports[\"./client\"] must be a string or an object with a string default", pkgName)
}

// shortHash is the sha1 metadata hash shortened to 12 hex chars.
func shortHash(input string) string {
	sum := sha1.Sum([]byte(input))
	return hex.EncodeToString(sum[:])[:hashRevisionLength]
}

// framedHash hashes several response fields without allowing bytes to move
// across field boundaries.
func framedHash(domain string, parts []string) string {
	h := sha1.New()
	h.Write([]byte(domain))
	h.Write([]byte{0})
	for _, part := range parts {
		h.Write([]byte(strconv.Itoa(len(part)) + ":"))
		h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))[:hashRevisionLength]
}

// artifactRevision identifies an entry's build, exactly as DSH does: the sha1 of
// the bundle's filesystem identity (mtimeMs, ctimeMs, size). The identity is the
// one recorded for the released bundle at collection time
// (`artifact.json`, tools/dshfrontend); a bundle without a recorded identity
// falls back to a content digest (PARITY.md).
func artifactRevision(baseline ClientArtifactBaseline) string {
	if baseline.Recorded {
		return framedHash("plugin-artifact", []string{
			jsMillis(baseline.MTime), jsMillis(baseline.CTime), strconv.FormatInt(baseline.Size, 10),
		})
	}
	return framedHash("plugin-artifact", []string{baseline.Digest, strconv.FormatInt(baseline.Size, 10)})
}

// jsMillis renders [seconds, nanoseconds] as JavaScript's `String(mtimeMs)`:
// libuv computes `tv_sec * 1000 + tv_nsec / 1e6` in IEEE-754 double, and
// `String` prints the shortest round-tripping decimal.
func jsMillis(stamp [2]int64) string {
	ms := float64(stamp[0])*1000 + float64(stamp[1])/1e6
	return strconv.FormatFloat(ms, 'f', -1, 64)
}

// pluginRoute is the absolute route prefix serving every plugin resource.
const pluginRoute = "/plugins"

// packageAssetPath matches `/plugins/<package>/assets/<path>`. A scoped
// package name spans two segments; an unscoped name never starts with `@`, so
// `@scope/assets/…` stays a chunk request of the package `@scope/assets`.
var packageAssetPath = regexp.MustCompile(`^/plugins/(@[^/]+/[^/]+|[^@/][^/]*)/assets/(.*)$`)

// comboSearch is the combo query addressing one ordered plugin-file list.
func comboSearch(ids []string, rev string, sourceMap bool) string {
	suffix := ""
	if sourceMap {
		suffix = ".map"
	}
	resources := make([]string, len(ids))
	for i, id := range ids {
		resources[i] = id + "/client.js" + suffix
	}
	return "??" + strings.Join(resources, ",") + "&rev=" + rev
}

// comboURL is the absolute route URL for one combo resource.
func comboURL(ids []string, rev string, sourceMap bool) string {
	return pluginRoute + "/" + comboSearch(ids, rev, sourceMap)
}

// comboReference is the browser reference to one combo resource:
// app-owned browser routes are document-relative, so the route key's leading
// slash is stripped here.
func comboReference(ids []string, rev string, sourceMap bool) string {
	return comboURL(ids, rev, sourceMap)[1:]
}

// chunkURL is the absolute route URL for one package-local chunk.
func chunkURL(id, fileName, rev string, sourceMap bool) string {
	suffix := ""
	if sourceMap {
		suffix = ".map"
	}
	return pluginRoute + "/" + id + "/" + fileName + suffix + "?rev=" + rev
}

// chunkMapReference is the source-map reference stamped into one chunk
// script: the bare map file name, resolved against the chunk's own directory.
func chunkMapReference(fileName, rev string) string {
	return fileName + ".map?rev=" + rev
}

func recordIDs(records []*webPluginRecord) []string {
	ids := make([]string, len(records))
	for i, r := range records {
		ids[i] = r.entry.ID
	}
	return ids
}

// projectedComboURLBytes measures the longest browser-facing combo URL used
// to partition a startup resource list.
func projectedComboURLBytes(records []*webPluginRecord) int {
	return len(comboReference(recordIDs(records), comboRevisionPlaceholder, true))
}

// partitionComboRecords partitions one phase in graph order without allowing
// a generated URL above the protocol limit.
func partitionComboRecords(records []*webPluginRecord) ([][]*webPluginRecord, error) {
	var chunks [][]*webPluginRecord
	var current []*webPluginRecord
	limitError := func(record *webPluginRecord) error {
		return fmt.Errorf("client-modules: %s exceeds the %d-byte combo URL limit", record.entry.ID, maxComboURLBytes)
	}
	for _, record := range records {
		candidate := append(append([]*webPluginRecord(nil), current...), record)
		if projectedComboURLBytes(candidate) <= maxComboURLBytes {
			current = candidate
			continue
		}
		if len(current) == 0 {
			return nil, limitError(record)
		}
		chunks = append(chunks, current)
		current = []*webPluginRecord{record}
		if projectedComboURLBytes(current) > maxComboURLBytes {
			return nil, limitError(record)
		}
	}
	if len(current) > 0 {
		chunks = append(chunks, current)
	}
	return chunks, nil
}

// preparedSource is executable source plus the generated-file name used when no authored map exists.
type preparedSource struct {
	source         string
	fallbackSource string
}

var schemeOrAbsolute = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z\d+.-]*:|/)`)

// prepareSource removes bundle-local debug directives and retains their stable generated-file name.
func prepareSource(resource comboResource) preparedSource {
	source := toUTF8String(resource.bundle)
	sourceURL := ""
	hasSourceURL := false
	if m := sourceURLTrailer.FindStringSubmatch(source); m != nil {
		sourceURL, hasSourceURL = m[1], true
	}
	source = replaceFirst(sourceURLTrailer, source)
	source = replaceFirst(sourceMapTrailer, source)
	if !strings.HasSuffix(source, "\n") {
		source += "\n"
	}
	fallback := "/plugins/" + resource.id + "/" + resource.fileName
	if hasSourceURL {
		if schemeOrAbsolute.MatchString(sourceURL) {
			fallback = sourceURL
		} else {
			fallback = "/" + sourceURL
		}
	}
	return preparedSource{source: source, fallbackSource: fallback}
}

func replaceFirst(re *regexp.Regexp, s string) string {
	loc := re.FindStringIndex(s)
	if loc == nil {
		return s
	}
	return s[:loc[0]] + s[loc[1]:]
}

// toUTF8String decodes bytes as Buffer#toString('utf8') does (invalid sequences → U+FFFD).
func toUTF8String(b []byte) string { return strings.ToValidUTF8(string(b), "�") }

// comboScript stamps a combo script's source-map reference onto its executable bytes.
func comboScript(input, sourceMapURL string) []byte {
	if sourceMapURL == "" {
		return []byte(input)
	}
	return []byte(input + "//# sourceMappingURL=" + sourceMapURL + "\n")
}

// errNoSourceMap is "the optional source map does not exist".
var errNoSourceMap = errors.New("no source map")

// readSourceMap reads and parses an optional source map; (nil, errNoSourceMap) when absent.
func readSourceMap(fsys fs.FS, clientPath string) (jsObject, error) {
	body, err := fs.ReadFile(fsys, clientPath+".map")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoSourceMap
	}
	if err != nil {
		return nil, err
	}
	value, err := parseOrderedJSON(body)
	invalid := fmt.Errorf("client-modules: %s.map is not a regular Source Map v3 object", clientPath)
	if err != nil {
		return nil, err
	}
	parsed, ok := value.(jsObject)
	if !ok {
		return nil, invalid
	}
	version, _ := parsed.get("version")
	if n, ok := version.(interface{ String() string }); !ok || n.String() != "3" {
		return nil, invalid
	}
	for _, key := range []string{"sources", "names"} {
		list, _ := parsed.get(key)
		items, ok := list.([]any)
		if !ok {
			return nil, invalid
		}
		for _, item := range items {
			if _, ok := item.(string); !ok {
				return nil, invalid
			}
		}
	}
	if mappings, _ := parsed.get("mappings"); func() bool { _, ok := mappings.(string); return !ok }() {
		return nil, invalid
	}
	return parsed, nil
}

// newlineCount counts generated lines while assembling indexed-map section offsets.
func newlineCount(value string) int { return strings.Count(value, "\n") }

// comboSectionMap resolves section sources against their original per-plugin
// map URL before combo relocation.
func comboSectionMap(resource comboResource, original jsObject) (jsObject, error) {
	rawSources, _ := original.get("sources")
	sourcePaths := rawSources.([]any)
	sourceRoot := ""
	if v, ok := original.get("sourceRoot"); ok {
		if s, ok := v.(string); ok {
			sourceRoot = s
		}
	}
	base, _ := url.Parse("http://dsh.invalid/plugins/" + resource.id + "/client.js.map")
	relocated := make([]any, len(sourcePaths))
	for i, raw := range sourcePaths {
		source := raw.(string)
		separator := ""
		if sourceRoot != "" && !strings.HasSuffix(sourceRoot, "/") && !strings.HasPrefix(source, "/") {
			separator = "/"
		}
		ref, err := url.Parse(sourceRoot + separator + source)
		if err != nil {
			return nil, err
		}
		resolved := base.ResolveReference(ref)
		if resolved.Scheme == base.Scheme && resolved.Host == base.Host {
			out := resolved.EscapedPath()
			if resolved.RawQuery != "" || resolved.ForceQuery {
				out += "?" + resolved.RawQuery
			}
			if resolved.Fragment != "" {
				out += "#" + resolved.EscapedFragment()
			}
			relocated[i] = out
		} else {
			relocated[i] = resolved.String()
		}
	}
	section := jsObject{}
	for _, f := range original {
		switch f.Key {
		case "sourceRoot":
			continue
		case "sources":
			section = append(section, jsField{"sources", relocated})
		default:
			section = append(section, f)
		}
	}
	return section, nil
}

// identitySectionMap maps each generated line to the same line in a bundled JavaScript source.
func identitySectionMap(source, sourceURL string) jsObject {
	n := newlineCount(source)
	parts := make([]string, n)
	for i := range parts {
		if i == 0 {
			parts[i] = "AAAA"
		} else {
			parts[i] = "AACA"
		}
	}
	return jsObject{
		{"version", 3},
		{"names", []any{}},
		{"sources", []any{sourceURL}},
		{"sourcesContent", []any{source}},
		{"mappings", strings.Join(parts, ";")},
	}
}

// lazyBody runs one producer for the first requester and shares its
// settlement; a failed run is dropped, so the next request produces again.
func lazyBody(produce func() ([]byte, error)) func() ([]byte, error) {
	var mu sync.Mutex
	var result []byte
	done := false
	return func() ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return result, nil
		}
		body, err := produce()
		if err != nil {
			return nil, err
		}
		result, done = body, true
		return result, nil
	}
}

// comboRevision derives one combo revision from the ordered immutable row revisions.
func comboRevision(resources []comboResource) string {
	parts := make([]string, 0, 2*len(resources))
	for _, r := range resources {
		parts = append(parts, r.id, r.rev)
	}
	return framedHash("combo", parts)
}

// buildComboScript concatenates one or more factory registrations without
// reading or composing source maps.
func buildComboScript(resources []comboResource, sourceMapURL string) []byte {
	var b strings.Builder
	for _, r := range resources {
		b.WriteString(prepareSource(r).source)
		b.WriteString(";\n")
	}
	return comboScript(b.String(), sourceMapURL)
}

type sourceMapReader func(clientPath string) jsObject

// buildComboSourceMap composes one indexed map from source-map files read only for this request.
func buildComboSourceMap(resources []comboResource, sourceMapOf sourceMapReader, fileName string) []byte {
	sections := []any{}
	line := 0
	for _, r := range resources {
		prepared := prepareSource(r)
		section := identitySectionMap(prepared.source, prepared.fallbackSource)
		if sourceMap := sourceMapOf(r.clientPath); sourceMap != nil {
			// An invalid authored source URL is a malformed map, so the generated
			// bundle remains debuggable through the same identity fallback.
			if relocated, err := comboSectionMap(r, sourceMap); err == nil {
				section = relocated
			}
		}
		sections = append(sections, jsObject{{"offset", jsObject{{"line", line}, {"column", 0}}}, {"map", section}})
		line += newlineCount(prepared.source + ";\n")
	}
	return []byte(jsonStringify(jsObject{{"version", 3}, {"file", fileName}, {"sections", sections}}) + "\n")
}

// buildCombo describes one combo and defers its executable and debug payloads independently.
func buildCombo(records []*webPluginRecord, sourceMapOf sourceMapReader, revision string) comboArtifact {
	resources := make([]comboResource, len(records))
	for i, r := range records {
		resources[i] = comboResource{id: r.entry.ID, rev: r.entry.Rev, clientPath: r.meta.clientPath, fileName: "client.js", bundle: r.bundle}
	}
	rev := revision
	if rev == "" {
		rev = comboRevision(resources)
	}
	entries := make([]string, len(resources))
	for i, r := range resources {
		entries[i] = r.id
	}
	// Trailer only: it resolves against this script's own directory, not the document.
	return comboArtifact{
		url:          comboURL(entries, rev, false),
		rev:          rev,
		entries:      entries,
		sourceMapURL: comboURL(entries, rev, true),
		scriptBody: lazyBody(func() ([]byte, error) {
			return buildComboScript(resources, comboSearch(entries, rev, true)), nil
		}),
		sourceMapBody: lazyBody(func() ([]byte, error) {
			return buildComboSourceMap(resources, sourceMapOf, "client.js"), nil
		}),
	}
}

// buildBatch adds initial-load scheduling metadata to a combo artifact.
func buildBatch(phase WebBootBatchPhase, records []*webPluginRecord, sourceMapOf sourceMapReader) batchArtifact {
	artifact := buildCombo(records, sourceMapOf, "")
	return batchArtifact{comboArtifact: artifact, descriptor: WebBootBatch{
		Phase: phase, URL: artifact.url[1:], Rev: artifact.rev, Entries: artifact.entries,
	}}
}

// graphRow is the graph row for one bundle rev (the reference carries the rev
// as its cache-busting query).
func graphRow(id, rev string, meta pkgMeta, isolation ClientIsolation) WebBootEntry {
	return WebBootEntry{
		ID:          id,
		URL:         comboReference([]string{id}, rev, false),
		Rev:         rev,
		Inject:      meta.inject,
		Immediately: meta.immediately,
		External:    meta.external,
		Isolation:   isolation,
	}
}

// OrderByModuleGraph orders composed rows so every requested dynamic package
// precedes its consumers. An `external` specifier is either the package row
// it names (`<pkg>/client` aliases the bare package) or a static-table name
// that adds no graph edge. Scan order breaks every tie. A row requesting
// itself, or a cycle, is an error naming the packages on it.
func OrderByModuleGraph(entries []WebBootEntry) ([]WebBootEntry, error) {
	rowsByID := map[string]int{}
	for i, entry := range entries {
		rowsByID[entry.ID] = i
	}
	ordered := make([]WebBootEntry, 0, len(entries))
	placed := map[string]bool{}
	var open []string
	var visit func(index int) error
	visit = func(index int) error {
		entry := entries[index]
		if placed[entry.ID] {
			return nil
		}
		for start, id := range open {
			if id == entry.ID {
				cycle := append(append([]string(nil), open[start:]...), entry.ID)
				return fmt.Errorf("client-modules: module graph cycle %s — a requested package row must precede its consumers, and factory-form CJS cannot deliver partial exports", strings.Join(cycle, " -> "))
			}
		}
		open = append(open, entry.ID)
		for _, name := range entry.External {
			dependency, ok := rowsByID[name]
			if !ok {
				dependency, ok = rowsByID[StripClientSuffix(name)]
			}
			if ok && entries[dependency].ID == entry.ID {
				return fmt.Errorf("client-modules: \"%s\" requests module \"%s\" that it answers itself — a row must not declare its own package in dsh.client.external", entry.ID, name)
			}
			if ok {
				if err := visit(dependency); err != nil {
					return err
				}
			}
		}
		open = open[:len(open)-1]
		placed[entry.ID] = true
		ordered = append(ordered, entry)
		return nil
	}
	for i := range entries {
		if err := visit(rowsByID[entries[i].ID]); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

// ClientModulesID is the bootstrap package whose ordinary client bundle
// supplies the module-system implementation.
const ClientModulesID = "@deepseek-ai/dsh-client-modules"

// parserPreloadIDs are the dynamic bundles grouped into the parser bootstrap
// batch before the Vite shell.
var parserPreloadIDs = []string{ClientModulesID}

// moduleLoaderQueueScript is the inline registration queue (byte-for-byte DSH).
func moduleLoaderQueueScript() string {
	bootstrapID := jsonStringify(ClientModulesID)
	return `(()=>{
const pendingQueue=[]
window.__ModuleLoader__={
  mode:"queue",
  pendingQueue,
  load(registration){pendingQueue.push(registration)},
  create(options){
    if(this.mode!=="queue")throw new Error("client-modules: window.__ModuleLoader__.create called after module-system boot")
    const index=pendingQueue.findIndex(registration=>registration.id===` + bootstrapID + `)
    const registration=pendingQueue[index]
    if(registration===undefined)throw new Error("client-modules: HTML did not preload ` + ClientModulesID + `/client.js")
    pendingQueue.splice(index,1)
    const exports=registration.factory(specifier=>{
      throw new Error('client-modules: ` + ClientModulesID + `/client.js requested external "'+specifier+'" before the module system existed')
    })
    if(typeof exports!=="object"||exports===null||typeof exports.createClientModuleSystem!=="function"||typeof exports.apply!=="function"){
      throw new Error("client-modules: ` + ClientModulesID + `/client.js did not export the bootstrap module face")
    }
    return exports.createClientModuleSystem(this,{id:registration.id,exports},options)
  }
}
})()`
}

// BootInjections is the boot protocol as index injection rows, in execution
// order: the inline registration queue, application preloads, blocking
// bootstrap scripts, and the graph global.
func BootInjections(graph WebBootGraph) []webserver.IndexInjection {
	rows := []webserver.IndexInjection{webserver.ScriptRow(webserver.PlacementHead, moduleLoaderQueueScript())}
	for _, batch := range graph.Batches {
		if batch.Phase == PhaseApplication {
			rows = append(rows, webserver.ScriptPreloadRow(batch.URL))
		}
	}
	for _, batch := range graph.Batches {
		if batch.Phase == PhaseBootstrap {
			rows = append(rows, webserver.ScriptSrcRow(webserver.PlacementHead, batch.URL))
		}
	}
	return append(rows, webserver.GlobalRow("__DSH_BOOT__", graph))
}

// orderedMap is a JavaScript Map: iteration follows first insertion.
type orderedMap[K comparable, V any] struct {
	keys   []K
	values map[K]V
}

func newOrderedMap[K comparable, V any]() *orderedMap[K, V] {
	return &orderedMap[K, V]{values: map[K]V{}}
}

func (m *orderedMap[K, V]) get(k K) (V, bool) { v, ok := m.values[k]; return v, ok }

func (m *orderedMap[K, V]) set(k K, v V) {
	if _, ok := m.values[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.values[k] = v
}

func (m *orderedMap[K, V]) delete(k K) bool {
	if _, ok := m.values[k]; !ok {
		return false
	}
	delete(m.values, k)
	for i, key := range m.keys {
		if key == k {
			m.keys = append(m.keys[:i:i], m.keys[i+1:]...)
			break
		}
	}
	return true
}

func (m *orderedMap[K, V]) len() int { return len(m.keys) }

func (m *orderedMap[K, V]) each(fn func(K, V)) {
	for _, k := range append([]K(nil), m.keys...) {
		if v, ok := m.values[k]; ok {
			fn(k, v)
		}
	}
}

type digestEntry struct {
	size   int64
	mod    int64
	digest string
}

// ClientModuleRegistry is the web plugin table service: incremental
// `dsh.client` scan + wire composition + bundle and package-asset route +
// index injection rows.
type ClientModuleRegistry struct {
	ctx         cordis.Context
	entries     EntrySource
	fsys        fs.FS
	packagesDir string
	release     WebBootRelease

	// flushMu serializes flushes; mu guards the state below.
	flushMu sync.Mutex
	mu      sync.Mutex

	table                  *orderedMap[string, *webPluginRecord]
	sources                *orderedMap[string, *clientPackageSource]
	rebuildListeners       *orderedMap[int, func(id, rev string)]
	graphListeners         *orderedMap[int, func()]
	listenerSeq            int
	dirty                  *orderedMap[string, struct{}]
	dirtyAll               bool
	responses              map[string]*lazyResponse
	batchResponses         map[string]*lazyResponse
	previousBatchResponses map[string]*lazyResponse
	flushQueued            bool
	composed               WebBootGraph
	synced                 *SyncedConfigPublisher
	digestMu               sync.Mutex
	digests                map[string]digestEntry
	disposed               bool
}

// New builds the registry and runs the activation flush synchronously: a
// malformed declaration or missing bundle among the already-loaded entries
// aggregates into one ClientPackageCompositionError.
func New(ctx cordis.Context, options Options) (*ClientModuleRegistry, error) {
	if options.Entries == nil {
		return nil, errors.New("client-modules: no Loader entry source")
	}
	fsys := options.FS
	if fsys == nil {
		fsys = frontend.FS
	}
	dir := options.PackagesDir
	if dir == "" {
		dir = DefaultPackagesDir
	}
	r := &ClientModuleRegistry{
		ctx: ctx, entries: options.Entries, fsys: fsys, packagesDir: dir,
		table:                  newOrderedMap[string, *webPluginRecord](),
		sources:                newOrderedMap[string, *clientPackageSource](),
		rebuildListeners:       newOrderedMap[int, func(string, string)](),
		graphListeners:         newOrderedMap[int, func()](),
		dirty:                  newOrderedMap[string, struct{}](),
		responses:              map[string]*lazyResponse{},
		batchResponses:         map[string]*lazyResponse{},
		previousBatchResponses: map[string]*lazyResponse{},
		digests:                map[string]digestEntry{},
	}
	if options.Release != nil {
		r.release = *options.Release
	} else {
		// DSH: this package's version plus the commit the published client build
		// fixed into the Host artifact (internal/buildinfo reads the collected
		// release identity; a `-ldflags` override wins).
		release := buildinfo.FromFrontend(frontend.FS, buildinfo.FrontendDir)
		if release.Version == "" {
			release.Version = r.packageVersion()
		}
		if ReleaseCommit != "" {
			release.Commit = ReleaseCommit
		}
		r.release = WebBootRelease{Version: release.Version, Commit: release.Commit}
	}
	r.synced = NewSyncedConfigPublisher(ctx.LoggerNamed("client-modules"), options.SyncedConfig, func() {
		// Only rows and rev change: the batch artifacts and the prior batch generation stay.
		r.mu.Lock()
		rows := r.synced.Apply(r.composed.Entries, r.recordLoaderNames())
		r.composed.Entries = rows
		r.composed.Rev = graphRevision(rows, r.composed.Batches)
		r.mu.Unlock()
		r.notifyGraphChanged()
	})
	// Activation pass: the initial scan IS the incremental path over the
	// current entries, flushed synchronously.
	current, err := r.entries()
	if err != nil {
		return nil, newClientPackageCompositionError([]error{err})
	}
	for _, entry := range current {
		r.dirty.set(entry.Name, struct{}{})
	}
	composed, err := r.compose()
	if err != nil {
		return nil, newClientPackageCompositionError([]error{err})
	}
	r.composed = composed
	var failures []error
	r.flush(func(err error) { failures = append(failures, err) })
	if len(failures) > 0 {
		return nil, newClientPackageCompositionError(failures)
	}
	return r, nil
}

func (r *ClientModuleRegistry) logger() *cordis.Logger { return r.ctx.LoggerNamed("client-modules") }

func (r *ClientModuleRegistry) packageVersion() string {
	data, err := fs.ReadFile(r.fsys, path.Join(r.packagesDir, ClientModulesID, "package.json"))
	if err == nil {
		if value, err := decodeJSON(data); err == nil {
			if m, ok := value.(map[string]any); ok {
				if v, ok := m["version"].(string); ok {
					return v
				}
			}
		}
	}
	return fallbackVersion
}

func (r *ClientModuleRegistry) recordLoaderNames() map[string]string {
	out := map[string]string{}
	r.table.each(func(id string, record *webPluginRecord) { out[id] = record.loaderName })
	return out
}

func graphRevision(entries []WebBootEntry, batches []WebBootBatch) string {
	rows := make([]any, len(entries))
	for i, e := range entries {
		rows[i] = e.jsValue()
	}
	list := make([]any, len(batches))
	for i, b := range batches {
		list[i] = b.jsValue()
	}
	return shortHash(jsonStringify(jsObject{{"entries", rows}, {"batches", list}}))
}

// MarkDirty records Loader entry names whose rows changed and schedules a
// flush (DSH: the `internal/plugin` listener). No names marks every entry.
func (r *ClientModuleRegistry) MarkDirty(names ...string) {
	r.mu.Lock()
	if len(names) == 0 {
		r.dirtyAll = true
	}
	for _, name := range names {
		r.dirty.set(name, struct{}{})
	}
	if r.flushQueued || r.disposed {
		r.mu.Unlock()
		return
	}
	r.flushQueued = true
	r.mu.Unlock()
	go func() {
		r.mu.Lock()
		r.flushQueued = false
		r.mu.Unlock()
		r.Flush()
	}()
}

// Flush reconciles pending entry names now, warning about failures (the
// scheduled flush; reads call it before answering).
func (r *ClientModuleRegistry) Flush() {
	r.flush(func(err error) { r.logger().Warn(err.Error(), nil) })
}

// settle flushes pending work before a read, waiting for a flush already
// in flight (which has taken its marks) to publish.
func (r *ClientModuleRegistry) settle() {
	r.Flush()
}

// Graph is the current composed entry graph (stable between changes),
// carrying the configured synced values.
func (r *ClientModuleRegistry) Graph() WebBootGraph {
	r.settle()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.composed
}

// GraphFor is the current graph as one Peer may see it: the owner (nil
// principal or kind owner) receives the configured synced values, and every
// other Peer each row's schema defaults.
func (r *ClientModuleRegistry) GraphFor(principal *webserver.Principal) WebBootGraph {
	return r.synced.GraphFor(r.Graph(), principal)
}

// ClientPath is the FS path of an entry's client bundle ("", false for an unknown id).
func (r *ClientModuleRegistry) ClientPath(id string) (string, bool) {
	r.settle()
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.table.get(id)
	if !ok {
		return "", false
	}
	return record.meta.clientPath, true
}

// ArtifactBaseline is the content baseline captured before an entry's current bytes were read.
func (r *ClientModuleRegistry) ArtifactBaseline(id string) (ClientArtifactBaseline, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.table.get(id)
	if !ok {
		return ClientArtifactBaseline{}, false
	}
	return record.baseline, true
}

// Rebuilt publishes one completed bundle generation (the HMR watch's
// registration hook). An unchanged digest preserves the graph. It returns
// the current artifact rev, or ok=false for an unknown id.
func (r *ClientModuleRegistry) Rebuilt(id string) (string, bool, error) {
	r.mu.Lock()
	record, ok := r.table.get(id)
	if !ok {
		r.mu.Unlock()
		return "", false, nil
	}
	clientPath := record.meta.clientPath
	r.mu.Unlock()
	baseline, bundle, err := r.readArtifact(id, clientPath)
	if err != nil {
		return "", true, err
	}
	rev := artifactRevision(baseline)
	r.mu.Lock()
	if rev == record.entry.Rev {
		r.mu.Unlock()
		return rev, true, nil
	}
	record.baseline = baseline
	entry := record.entry
	entry.Rev, entry.URL = rev, comboReference([]string{id}, rev, false)
	record.entry = entry
	record.bundle = bundle
	composed, err := r.compose()
	if err == nil {
		r.composed = composed
	}
	var listeners []func(string, string)
	r.rebuildListeners.each(func(_ int, l func(string, string)) { listeners = append(listeners, l) })
	r.mu.Unlock()
	if err != nil {
		return "", true, err
	}
	for _, notify := range listeners {
		// Containment: a throwing subscriber must not skip later subscribers.
		func() {
			defer func() {
				if p := recover(); p != nil {
					r.logger().Error(fmt.Sprint(p), nil)
				}
			}()
			notify(id, rev)
		}()
	}
	r.notifyGraphChanged()
	return rev, true, nil
}

// OnRebuilt subscribes to bundle rebuilds; fires when Rebuilt changes a rev.
func (r *ClientModuleRegistry) OnRebuilt(listener func(id, rev string)) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listenerSeq++
	key := r.listenerSeq
	r.rebuildListeners.set(key, listener)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.rebuildListeners.delete(key)
	}
}

// OnGraphChanged fires after the graph's rows or rev change: a flush that
// recomposed the graph (row added/removed, or a rebuilt rev change), or a
// republication of synced configuration alone. Pull model: listeners re-read Graph.
func (r *ClientModuleRegistry) OnGraphChanged(listener func()) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listenerSeq++
	key := r.listenerSeq
	r.graphListeners.set(key, listener)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.graphListeners.delete(key)
	}
}

// RepublishSyncedConfig recomputes the synced values of one Loader entry name.
func (r *ClientModuleRegistry) RepublishSyncedConfig(loaderName string) {
	r.synced.Republish(loaderName)
}

// compose builds the graph from the table; callers hold mu.
func (r *ClientModuleRegistry) compose() (WebBootGraph, error) {
	var rowEntries []WebBootEntry
	r.table.each(func(_ string, record *webPluginRecord) { rowEntries = append(rowEntries, record.entry) })
	entries, err := OrderByModuleGraph(rowEntries)
	if err != nil {
		return WebBootGraph{}, err
	}
	var bootstrap []*webPluginRecord
	bootstrapIDs := map[string]bool{}
	for _, id := range parserPreloadIDs {
		if record, ok := r.table.get(id); ok {
			bootstrap = append(bootstrap, record)
			bootstrapIDs[id] = true
		}
	}
	// A script-isolated row executes in its own Realm, never inside a Main Realm batch.
	var application []*webPluginRecord
	for _, entry := range entries {
		record, ok := r.table.get(entry.ID)
		if ok && !bootstrapIDs[entry.ID] && !record.isolation.Script {
			application = append(application, record)
		}
	}
	var artifacts []batchArtifact
	bootstrapChunks, err := partitionComboRecords(bootstrap)
	if err != nil {
		return WebBootGraph{}, err
	}
	for _, records := range bootstrapChunks {
		artifacts = append(artifacts, buildBatch(PhaseBootstrap, records, r.readSourceMapLogged))
	}
	applicationChunks, err := partitionComboRecords(application)
	if err != nil {
		return WebBootGraph{}, err
	}
	for _, records := range applicationChunks {
		artifacts = append(artifacts, buildBatch(PhaseApplication, records, r.readSourceMapLogged))
	}

	pick := func(maps []map[string]*lazyResponse, key string, fallback *lazyResponse) *lazyResponse {
		for _, m := range maps {
			if v, ok := m[key]; ok {
				return v
			}
		}
		return fallback
	}
	batchResponses := map[string]*lazyResponse{}
	for _, a := range artifacts {
		// The table is keyed by the absolute route the request arrives on, not by
		// the document-relative reference the graph and descriptors carry.
		batchResponses[a.url] = pick([]map[string]*lazyResponse{r.responses}, a.url, &lazyResponse{body: a.scriptBody, contentType: "text/javascript; charset=utf-8"})
		batchResponses[a.sourceMapURL] = pick([]map[string]*lazyResponse{r.responses}, a.sourceMapURL, &lazyResponse{body: a.sourceMapBody, contentType: "application/json; charset=utf-8"})
	}
	responses := map[string]*lazyResponse{}
	for k, v := range batchResponses {
		responses[k] = v
	}
	r.table.each(func(_ string, record *webPluginRecord) {
		a := buildCombo([]*webPluginRecord{record}, r.readSourceMapLogged, record.entry.Rev)
		responses[a.url] = pick([]map[string]*lazyResponse{responses, r.responses}, a.url, &lazyResponse{body: a.scriptBody, contentType: "text/javascript; charset=utf-8"})
		responses[a.sourceMapURL] = pick([]map[string]*lazyResponse{responses, r.responses}, a.sourceMapURL, &lazyResponse{body: a.sourceMapBody, contentType: "application/json; charset=utf-8"})
	})
	for resourceURL, response := range r.responses {
		if u, err := url.Parse("http://x" + resourceURL); err == nil {
			if _, ok := r.chunkRequest(u); ok {
				responses[resourceURL] = response
			}
		}
	}
	r.previousBatchResponses = r.batchResponses
	r.batchResponses = batchResponses
	r.responses = responses
	batches := make([]WebBootBatch, len(artifacts))
	for i, a := range artifacts {
		batches[i] = a.descriptor
	}
	rows := r.synced.Apply(entries, r.recordLoaderNames())
	release := r.release
	return WebBootGraph{Rev: graphRevision(rows, batches), Release: &release, Entries: rows, Batches: batches}, nil
}

func (r *ClientModuleRegistry) notifyGraphChanged() {
	r.mu.Lock()
	var listeners []func()
	r.graphListeners.each(func(_ int, l func()) { listeners = append(listeners, l) })
	r.mu.Unlock()
	for _, listener := range listeners {
		// A throwing subscriber must not skip later subscribers.
		func() {
			defer func() {
				if p := recover(); p != nil {
					r.logger().Error(fmt.Sprint(p), nil)
				}
			}()
			listener()
		}()
	}
}

// manifestPath is the FS path of a package's manifest.
func (r *ClientModuleRegistry) manifestPath(packageName string) string {
	return path.Join(r.packagesDir, packageName, "package.json")
}

// resolveMeta reads a row's package manifest; nil when the row is not a client row.
func (r *ClientModuleRegistry) resolveMeta(loaderName string) (string, *pkgMeta, error) {
	packageName, pkgPath, ok := r.locatePkgJSON(loaderName)
	if !ok {
		// Not a resolvable package root: loader builtins (cordis:include),
		// subpath entries (…/gateway), and host-only packages land here.
		return "", nil, nil
	}
	data, err := fs.ReadFile(r.fsys, pkgPath)
	if err != nil {
		return "", nil, err
	}
	value, err := decodeJSON(data)
	if err != nil {
		return "", nil, err
	}
	pkg, _ := value.(map[string]any)
	var clientValue any
	clientPresent := false
	if dsh, ok := pkg["dsh"].(map[string]any); ok {
		clientValue, clientPresent = dsh["client"]
	}
	decl, err := ParseDshClient(packageName, clientValue, clientPresent)
	if err != nil {
		return "", nil, err
	}
	if decl == nil || decl.Platform != "web" {
		return "", nil, nil
	}
	clientRel, ok, err := clientExportOf(packageName, pkg["exports"])
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", nil, fmt.Errorf("client-modules: %s declares dsh.client but exports no \"./client\" bundle", packageName)
	}
	external := decl.External
	if external == nil {
		external = []string{}
	}
	return packageName, &pkgMeta{
		clientPath:   path.Join(path.Dir(pkgPath), clientRel),
		manifestPath: pkgPath,
		inject:       decl.Inject,
		external:     external,
		immediately:  decl.Immediately != nil && *decl.Immediately,
	}, nil
}

// locatePkgJSON locates the manifest of the package a row names: a bare
// package-root specifier with a manifest in the registry FS. `cordis:`
// builtins, subpaths, paths and file URLs name no client package here.
func (r *ClientModuleRegistry) locatePkgJSON(loaderName string) (string, string, bool) {
	if strings.HasPrefix(loaderName, "cordis:") {
		return "", "", false
	}
	packageName := ExactPackageSpecifier(loaderName)
	if packageName == "" {
		return "", "", false
	}
	pkgPath := r.manifestPath(packageName)
	if !fs.ValidPath(pkgPath) {
		return "", "", false
	}
	info, err := fs.Stat(r.fsys, pkgPath)
	if err != nil || info.IsDir() {
		return "", "", false
	}
	return packageName, pkgPath, true
}

func sourceKey(loaderName, baseURL string) string { return baseURL + "\x00" + loaderName }

// readArtifact captures the bundle baseline and bytes.
func (r *ClientModuleRegistry) readArtifact(pkgName, clientPath string) (ClientArtifactBaseline, []byte, error) {
	bundle, err := fs.ReadFile(r.fsys, clientPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ClientArtifactBaseline{}, nil, &MissingClientBundleError{PackageName: pkgName, ClientPath: clientPath, Cause: err}
		}
		return ClientArtifactBaseline{}, nil, err
	}
	baseline := ClientArtifactBaseline{Path: clientPath, Size: int64(len(bundle))}
	if identity, ok := r.recordedIdentity(pkgName, clientPath, baseline.Size); ok {
		baseline.MTime, baseline.CTime, baseline.Recorded = identity.MTime, identity.CTime, true
		return baseline, bundle, nil
	}
	baseline.Digest = r.digest(clientPath, bundle)
	return baseline, bundle, nil
}

// recordedIdentity reads the released bundle identity the frontend collector
// recorded next to the package's manifest, when it names this bundle and its
// size still matches the bytes served here.
func (r *ClientModuleRegistry) recordedIdentity(pkgName, clientPath string, size int64) (artifactMetadata, bool) {
	data, err := fs.ReadFile(r.fsys, path.Join(r.packagesDir, pkgName, artifactMetadataFile))
	if err != nil {
		return artifactMetadata{}, false
	}
	var identity artifactMetadata
	if err := json.Unmarshal(data, &identity); err != nil {
		return artifactMetadata{}, false
	}
	if identity.Size != size || identity.Size <= 0 {
		return artifactMetadata{}, false
	}
	if identity.Path != "" && path.Clean(path.Join(r.packagesDir, pkgName, identity.Path)) != path.Clean(clientPath) {
		return artifactMetadata{}, false
	}
	if identity.MTime == [2]int64{} || identity.CTime == [2]int64{} {
		return artifactMetadata{}, false
	}
	return identity, true
}

// digest hashes bundle bytes, memoized per path while size and mtime are unchanged.
func (r *ClientModuleRegistry) digest(clientPath string, bundle []byte) string {
	var mod int64
	if info, err := fs.Stat(r.fsys, clientPath); err == nil {
		mod = info.ModTime().UnixNano()
	}
	r.digestMu.Lock()
	defer r.digestMu.Unlock()
	if cached, ok := r.digests[clientPath]; ok && cached.size == int64(len(bundle)) && cached.mod == mod && mod != 0 {
		return cached.digest
	}
	sum := sha256Hex(bundle)
	r.digests[clientPath] = digestEntry{size: int64(len(bundle)), mod: mod, digest: sum}
	return sum
}

// readSourceMapLogged treats a missing, torn, or malformed development map as an identity section.
func (r *ClientModuleRegistry) readSourceMapLogged(clientPath string) jsObject {
	m, err := readSourceMap(r.fsys, clientPath)
	if err != nil {
		if !errors.Is(err, errNoSourceMap) {
			r.logger().Warn(err.Error(), nil)
		}
		return nil
	}
	return m
}

// isActiveSource is DSH's `entry.fiber !== undefined && !entry.disabled`,
// widened to enabled unresolved (browser-only) rows.
func isActiveSource(entry LoaderEntry) bool {
	return (entry.Started || entry.Unresolved) && !entry.Disabled
}

// processOne reconciles one entry name against its sources at flush start;
// callers hold mu.
func (r *ClientModuleRegistry) processOne(entryName string, entries []LoaderEntry, onError func(error)) (bool, error) {
	nextSources := newOrderedMap[string, *clientPackageSource]()
	for _, entry := range entries {
		if !isActiveSource(entry) {
			continue
		}
		source, err := r.resolveSource(entry)
		if err != nil {
			return false, err
		}
		if source != nil {
			nextSources.set(source.sourceKey, source)
		}
	}
	affected := newOrderedMap[string, struct{}]()
	r.sources.each(func(key string, source *clientPackageSource) {
		if source.loaderName != entryName {
			return
		}
		affected.set(source.packageName, struct{}{})
		if _, ok := nextSources.get(key); !ok {
			r.sources.delete(key)
		}
	})
	nextSources.each(func(key string, source *clientPackageSource) {
		affected.set(source.packageName, struct{}{})
		r.sources.set(key, source)
	})
	changed := false
	affected.each(func(packageName string, _ struct{}) {
		ok, err := r.reconcilePackage(packageName)
		if err != nil {
			onError(err)
			return
		}
		if ok {
			changed = true
		}
	})
	return changed, nil
}

func (r *ClientModuleRegistry) resolveSource(entry LoaderEntry) (*clientPackageSource, error) {
	loaderName := entry.Name
	if entry.BaseURL == "" {
		return nil, fmt.Errorf("client-modules: loader entry %s has no resolution base URL", loaderName)
	}
	packageName, meta, err := r.resolveMeta(loaderName)
	if err != nil || meta == nil {
		return nil, err
	}
	var mode ClientIsolation
	raw := entry.Options["__unstable_enable_client_isolation"]
	isolation, err := ParseClientIsolation(fmt.Sprintf("loader entry %s (%s)", jsonStringify(entry.ID), packageName), "__unstable_enable_client_isolation", raw)
	if err != nil {
		return nil, err
	}
	if s, ok := raw.(string); ok {
		mode = ClientIsolation(s)
	}
	if isolation.Script && meta.immediately {
		return nil, fmt.Errorf("client-modules: %s is a stage-one (immediately) row and cannot isolate its scripts", packageName)
	}
	return &clientPackageSource{
		packageName: packageName, meta: *meta, loaderName: loaderName, isolationMode: mode, isolation: isolation,
		baseURL: entry.BaseURL, sourceKey: sourceKey(loaderName, entry.BaseURL),
	}, nil
}

func (r *ClientModuleRegistry) reconcilePackage(packageName string) (bool, error) {
	var sources []*clientPackageSource
	r.sources.each(func(_ string, source *clientPackageSource) {
		if source.packageName == packageName {
			sources = append(sources, source)
		}
	})
	if len(sources) > 1 {
		locations := make([]string, len(sources))
		for i, s := range sources {
			locations[i] = jsonStringify(s.loaderName) + " from " + s.baseURL
		}
		return false, fmt.Errorf("client-modules: package %s resolves from multiple active Loader sources: %s; remove one entry", packageName, strings.Join(locations, ", "))
	}
	if len(sources) == 0 {
		return r.table.delete(packageName), nil
	}
	source := sources[0]
	// Startup and HMR share revisions so unchanged artifacts survive a server restart.
	baseline, bundle, err := r.readArtifact(packageName, source.meta.clientPath)
	if err != nil {
		return false, err
	}
	entry := graphRow(packageName, artifactRevision(baseline), source.meta, source.isolationMode)
	current, ok := r.table.get(packageName)
	// A restart that finds the same manifest and bundle leaves the published graph as it is.
	if ok && current.sourceKey == source.sourceKey && reflect.DeepEqual(current.meta, source.meta) && reflect.DeepEqual(current.entry.withoutConfig(), entry) {
		return false, nil
	}
	r.table.set(packageName, &webPluginRecord{
		entry: entry, isolation: source.isolation, loaderName: source.loaderName, sourceKey: source.sourceKey,
		meta: source.meta, bundle: bundle, baseline: baseline,
	})
	return true, nil
}

func (e WebBootEntry) withoutConfig() WebBootEntry {
	e.Config = nil
	return e
}

func (r *ClientModuleRegistry) flush(onError func(error)) {
	// Listeners run after flushMu is released, so they may read the graph.
	if r.flushLocked(onError) {
		r.notifyGraphChanged()
	}
}

// flushLocked reconciles the pending names; true when the graph changed.
// The pending marks are taken before the Loader is enumerated, so a mark made
// while this flush runs stays pending for the next one.
func (r *ClientModuleRegistry) flushLocked(onError func(error)) bool {
	r.flushMu.Lock()
	defer r.flushMu.Unlock()
	r.mu.Lock()
	if !r.dirtyAll && r.dirty.len() == 0 {
		r.mu.Unlock()
		return false
	}
	all := r.dirtyAll
	work := r.dirty
	r.dirtyAll = false
	r.dirty = newOrderedMap[string, struct{}]()
	r.mu.Unlock()
	// Enumerate outside mu: the source may evaluate `disabled` expressions.
	current, err := r.entries()
	if err != nil {
		// No package state changed; this failed batch is consumed and the
		// published graph retained.
		onError(err)
		return false
	}
	r.mu.Lock()
	entriesByName := newOrderedMap[string, []LoaderEntry]()
	for _, entry := range current {
		list, _ := entriesByName.get(entry.Name)
		entriesByName.set(entry.Name, append(list, entry))
	}
	if all {
		entriesByName.each(func(name string, _ []LoaderEntry) { work.set(name, struct{}{}) })
		r.sources.each(func(_ string, source *clientPackageSource) { work.set(source.loaderName, struct{}{}) })
	}
	changed := false
	for work.len() > 0 {
		entryName := work.keys[0]
		work.delete(entryName)
		list, _ := entriesByName.get(entryName)
		ok, err := r.processOne(entryName, list, onError)
		if err != nil {
			// Steady state: one broken package must not poison the others.
			onError(err)
			continue
		}
		if ok {
			changed = true
		}
	}
	if !changed {
		r.mu.Unlock()
		return false
	}
	composed, err := r.compose()
	if err != nil {
		// An unorderable module graph is a property of the whole table: the
		// last orderable graph stays served.
		r.mu.Unlock()
		onError(err)
		return false
	}
	r.composed = composed
	r.mu.Unlock()
	return true
}

type chunkMatch struct {
	record      *webPluginRecord
	fileName    string
	sourceMap   bool
	resourceURL string
}

// resourceKey is DSH's `${pathname}${search}`.
func resourceKey(u *url.URL) string {
	key := u.EscapedPath()
	if u.RawQuery != "" || u.ForceQuery {
		key += "?" + u.RawQuery
	}
	return key
}

// chunkRequest matches an exact current-revision package-local chunk URL
// without reading its file; callers hold mu.
func (r *ClientModuleRegistry) chunkRequest(u *url.URL) (chunkMatch, bool) {
	resourceURL := resourceKey(u)
	pathname := u.EscapedPath()
	var found chunkMatch
	matched, decided := false, false
	r.table.each(func(_ string, record *webPluginRecord) {
		if decided {
			return
		}
		prefix := "/plugins/" + record.entry.ID + "/"
		if !strings.HasPrefix(pathname, prefix) {
			return
		}
		decided = true
		requested := pathname[len(prefix):]
		sourceMap := strings.HasSuffix(requested, ".map")
		fileName := requested
		if sourceMap {
			fileName = requested[:len(requested)-len(".map")]
		}
		// The Node Client entry and its split chunks share this directory but
		// must never be served as browser factory scripts.
		if !ClientChunkFile.MatchString(fileName) || fileName == "client.node.js" || strings.HasPrefix(fileName, "client.node.") {
			return
		}
		if resourceURL != chunkURL(record.entry.ID, fileName, record.entry.Rev, sourceMap) {
			return
		}
		found, matched = chunkMatch{record: record, fileName: fileName, sourceMap: sourceMap, resourceURL: resourceURL}, true
	})
	return found, matched
}

// chunkResponse builds a package-local chunk response only when its URL is
// requested; callers hold mu.
func (r *ClientModuleRegistry) chunkResponse(u *url.URL) *lazyResponse {
	match, ok := r.chunkRequest(u)
	if !ok {
		return nil
	}
	clientPath := path.Join(path.Dir(match.record.meta.clientPath), match.fileName)
	if info, err := fs.Stat(r.fsys, clientPath); err != nil || info.IsDir() {
		return nil
	}
	record := match.record
	resource := func() (comboResource, error) {
		bundle, err := fs.ReadFile(r.fsys, clientPath)
		if err != nil {
			return comboResource{}, err
		}
		return comboResource{id: record.entry.ID, rev: record.entry.Rev, clientPath: clientPath, fileName: match.fileName, bundle: bundle}, nil
	}
	var response *lazyResponse
	if match.sourceMap {
		response = &lazyResponse{contentType: "application/json; charset=utf-8", body: lazyBody(func() ([]byte, error) {
			res, err := resource()
			if err != nil {
				return nil, err
			}
			return buildComboSourceMap([]comboResource{res}, r.readSourceMapLogged, match.fileName), nil
		})}
	} else {
		sourceMapURL := chunkMapReference(match.fileName, record.entry.Rev)
		response = &lazyResponse{contentType: "text/javascript; charset=utf-8", body: lazyBody(func() ([]byte, error) {
			res, err := resource()
			if err != nil {
				return nil, err
			}
			return buildComboScript([]comboResource{res}, sourceMapURL), nil
		})}
	}
	r.responses[match.resourceURL] = response
	return response
}

// BundleResponse is one `/plugins` answer.
type BundleResponse struct {
	Status int
	Header http.Header
	// Body is nil for HEAD, 304, and errors.
	Body []byte
	// File streams a package asset (closed by the reader).
	File io.ReadCloser
}

// assetResponse answers one package-asset request: the package's
// `./assets/*` export as a self-reference; unexported, `.`/`..`, missing, and
// directory paths answer 404; the path is the entity tag.
func (r *ClientModuleRegistry) assetResponse(method string, record *webPluginRecord, assetPath, ifNoneMatch string) BundleResponse {
	if record == nil || assetPath == "" {
		return BundleResponse{Status: http.StatusNotFound}
	}
	decoded, err := decodeURIComponent(assetPath)
	if err != nil {
		// Unresolvable or malformed paths name no asset.
		return BundleResponse{Status: http.StatusNotFound}
	}
	file, ok := resolvePackageExport(r.fsys, record.meta.manifestPath, "./"+PackageAssetSegment+"/"+decoded)
	if !ok {
		return BundleResponse{Status: http.StatusNotFound}
	}
	// The resolved file decides the type.
	mediaType := PackageAssetMediaType(file)
	if mediaType == "" {
		return BundleResponse{Status: http.StatusNotFound}
	}
	header := http.Header{}
	header.Set("Content-Type", mediaType)
	header.Set("Cache-Control", immutableCache)
	header.Set("Etag", `"`+assetPath+`"`)
	header.Set("X-Content-Type-Options", "nosniff")
	if mediaType == "image/svg+xml" {
		// A directly opened SVG document runs no script.
		header.Set("Content-Security-Policy", "script-src 'none'")
	}
	if ifNoneMatch == header.Get("Etag") {
		return BundleResponse{Status: http.StatusNotModified, Header: header}
	}
	if method == http.MethodHead {
		return BundleResponse{Status: http.StatusOK, Header: header}
	}
	handle, err := r.fsys.Open(file)
	if err != nil {
		return BundleResponse{Status: http.StatusNotFound}
	}
	return BundleResponse{Status: http.StatusOK, Header: header, File: handle}
}

// FetchBundle answers one `/plugins` request without a Web server: a
// `/plugins/<package>/assets/` path is answered by the package-asset route
// alone; any other path is an advertised combo or its map, a prior startup
// generation, or a current-revision package-local chunk, in that order, and
// otherwise 404. Unsupported methods return 405; HEAD returns the same
// headers without a body. target is the request target (path and query).
func (r *ClientModuleRegistry) FetchBundle(method, target, ifNoneMatch string) BundleResponse {
	if method != http.MethodGet && method != http.MethodHead {
		return BundleResponse{Status: http.StatusMethodNotAllowed}
	}
	u, err := url.Parse("http://x" + target)
	if err != nil {
		return BundleResponse{Status: http.StatusNotFound}
	}
	u.RawPath = webserverRemoveDotSegments(u.EscapedPath())
	if unescaped, err := url.PathUnescape(u.RawPath); err == nil {
		u.Path = unescaped
	}
	r.settle()
	r.mu.Lock()
	if m := packageAssetPath.FindStringSubmatch(u.EscapedPath()); m != nil {
		record, _ := r.table.get(m[1])
		r.mu.Unlock()
		return r.assetResponse(method, record, m[2], ifNoneMatch)
	}
	key := resourceKey(u)
	response, ok := r.responses[key]
	if !ok {
		response, ok = r.previousBatchResponses[key]
	}
	if !ok {
		response = r.chunkResponse(u)
		ok = response != nil
	}
	r.mu.Unlock()
	if !ok {
		// Anything else under /plugins (including unadvertised combinations and
		// an unknown path) is an unknown resource.
		return BundleResponse{Status: http.StatusNotFound}
	}
	header := http.Header{}
	header.Set("Content-Type", response.contentType)
	header.Set("Cache-Control", immutableCache)
	if method == http.MethodHead {
		return BundleResponse{Status: http.StatusOK, Header: header}
	}
	body, err := response.body()
	if err != nil {
		r.logger().Error(err.Error(), nil)
		return BundleResponse{Status: http.StatusInternalServerError}
	}
	return BundleResponse{Status: http.StatusOK, Header: header, Body: body}
}

// Resource is the webserver resource for the `/plugins` prefix route.
func (r *ClientModuleRegistry) Resource(request *http.Request, _ webserver.PeerScope) (*webserver.Response, error) {
	answer := r.FetchBundle(request.Method, resourceKey(request.URL), request.Header.Get("If-None-Match"))
	response := &webserver.Response{Status: answer.Status, Header: answer.Header}
	if response.Header == nil {
		response.Header = http.Header{}
	}
	switch {
	case answer.File != nil:
		response.Body = answer.File
	case answer.Body != nil:
		response.Body = bytes.NewReader(answer.Body)
	}
	return response, nil
}

// webserverRemoveDotSegments removes dot segments the way the WHATWG URL parser does.
func webserverRemoveDotSegments(p string) string {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	segments := strings.Split(p[1:], "/")
	out := make([]string, 0, len(segments))
	for i, segment := range segments {
		last := i == len(segments)-1
		lower := strings.ToLower(segment)
		switch {
		case lower == ".." || lower == ".%2e" || lower == "%2e." || lower == "%2e%2e":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		case lower == "." || lower == "%2e":
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, segment)
		}
	}
	return "/" + strings.Join(out, "/")
}

// decodeURIComponent is JavaScript's decodeURIComponent (malformed escapes
// and invalid UTF-8 are errors).
func decodeURIComponent(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '%' {
			b.WriteByte(c)
			continue
		}
		if i+2 >= len(s) {
			return "", errors.New("URIError: URI malformed")
		}
		v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
		if err != nil {
			return "", errors.New("URIError: URI malformed")
		}
		b.WriteByte(byte(v))
		i += 2
	}
	out := b.String()
	if !utf8Valid(out) {
		return "", errors.New("URIError: URI malformed")
	}
	return out, nil
}

// Dispose stops scheduling flushes.
func (r *ClientModuleRegistry) Dispose() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disposed = true
}

// LoaderEntries adapts the ported Loader to an EntrySource. An entry is
// Started when it has a fiber, Unresolved when its enabled name has no Go
// implementation (a browser-only row, see PARITY.md).
func LoaderEntries(l *loader.Loader) EntrySource {
	return func() ([]LoaderEntry, error) {
		var out []LoaderEntry
		for _, entry := range l.Entries() {
			options := entry.Options()
			baseURL := ""
			if parent := entry.Parent(); parent != nil && parent.Tree != nil {
				baseURL = parent.Tree.BaseURL()
			} else {
				baseURL = l.BaseURL()
			}
			out = append(out, LoaderEntry{
				ID:         entry.ID(),
				Name:       options.Name(),
				Started:    entry.Fiber() != nil,
				Unresolved: entry.Unresolved(),
				Disabled:   entry.Disabled(),
				BaseURL:    baseURL,
				Options:    options,
			})
		}
		return out, nil
	}
}

// Name is the stable Cordis plugin name.
const Name = "client-modules"

// Plugin is the Loader row `@deepseek-ai/dsh-client-modules`: it constructs
// the registry over the `loader` service, provides `clientModules`, mounts
// the `/plugins` route on the optional Web carrier, and contributes the boot
// rows to every index render.
type Plugin struct {
	// Options override the registry options; Entries defaults to the Loader.
	Options Options
}

// Inject implements cordis.PluginInjector (DSH `static inject = ['loader']`).
func (Plugin) Inject() []string { return []string{"loader"} }

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Activate implements cordis.Plugin.
func (p Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	options := p.Options
	if options.Entries == nil || options.SyncedConfig == nil {
		l, ok := ctx.Get(loader.ServiceKey)
		if !ok || l == nil {
			return errors.New("client-modules: the loader service is not available")
		}
		if options.Entries == nil {
			options.Entries = LoaderEntries(l)
		}
		if options.SyncedConfig == nil {
			options.SyncedConfig = LoaderSyncedConfig(l)
		}
	}
	registry, err := New(ctx, options)
	if err != nil {
		return err
	}
	if _, err := ctx.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(registry.Dispose)} }); err != nil {
		return err
	}
	// Change signals: fiber construction/disposal (DSH `internal/plugin`),
	// entry creation/removal and patch reconciliation. The kernel hooks carry
	// no entry, so every signal rescans all names.
	mark := func() { registry.MarkDirty() }
	if _, err := ctx.OnInternalPlugin(func(*cordis.Fiber) { mark() }); err != nil {
		return err
	}
	if _, err := ctx.OnInternalStatus(func(*cordis.Fiber, cordis.FiberState) { mark() }); err != nil {
		return err
	}
	for _, event := range []string{"loader/entry-init", "loader/partial-dispose", "loader/entry-unresolved", "app-boot/config-reload"} {
		if _, err := ctx.On(event, func([]cordis.Value) cordis.EventResult { mark(); return cordis.Continue() }); err != nil {
			return err
		}
	}
	if _, err := ctx.Provide(Key, registry); err != nil {
		return err
	}
	if _, err := ctx.Inject([]string{webserver.ServiceName}, func(webCtx cordis.Context) error {
		server, ok := webCtx.Get(webserver.Key)
		if !ok || server == nil {
			return errors.New("client-modules: the webServer service is not available")
		}
		_, err := webCtx.Effect(func() cordis.Effect {
			unregister, err := server.Register(webserver.WebRoute{
				Kind: webserver.RoutePrefix, Path: pluginRoute, Auth: webserver.AuthAnonymous, Resource: registry.Resource,
			})
			if err != nil {
				webCtx.LoggerNamed(Name).Error("client-modules: bundle route: "+err.Error(), nil)
				return nil
			}
			return cordis.Effect{cordis.CleanupOf(unregister)}
		})
		return err
	}); err != nil {
		return err
	}
	_, err = webserver.OnIndexInject(ctx, func(table *webserver.IndexInjectionTable, peer webserver.PeerScope) {
		var principal *webserver.Principal
		if peer != nil {
			p := peer.Principal()
			principal = &p
		}
		table.Push(BootInjections(registry.GraphFor(principal))...)
	})
	return err
}
