// Port of vendor/include/src/index.ts (@deepseek-ai/cordis-plugin-include).
//
// Ported: the YAML dialect reader (`parseEntryYaml`, `!!js` tag, YAML 1.2
// core schema, unknown-tag and alias rejection), `ConfigFileError`, the
// read path (read file → validate → assign ids → apply patches → reconcile the
// tree), the write-back journal (journal.ts, `commit`, `flush`, `_write`,
// `routeJournal`), `stringifyEntryYaml` (stringify.go) and source positions
// (`getLocation` in syntax.go). Not ported: file watching (HMR's watcher owns
// that in DSH too). See PARITY.md.
package include

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"gopkg.in/yaml.v3"
)

// YAMLError is a parse error of Include's YAML dialect.
type YAMLError struct {
	Message string
	// Line is 1-based; 0 when unknown.
	Line   int
	Column int
}

func (e *YAMLError) Error() string { return e.Message }

// EntryYAMLErrorPosition locates a parse error thrown by ParseEntryYAML.
func EntryYAMLErrorPosition(err error) (line, column int, ok bool) {
	var ye *YAMLError
	if !errors.As(err, &ye) || ye.Line == 0 {
		return 0, 0, false
	}
	return ye.Line, ye.Column, true
}

var yamlLine = regexp.MustCompile(`^yaml: line (\d+): `)
var unknownAnchor = regexp.MustCompile(`unknown anchor '([^']*)' referenced`)

// ParseEntryYAML parses text in Include's YAML dialect: YAML 1.2 under the
// core schema, plus `!!js`. A `!!js` scalar becomes a loader.JsExpr that stays
// literal until its owning Loader entry evaluates it. It returns nil for an
// empty document.
//
// Numbers decode as float64 (the JSON/JavaScript number model), mappings as
// ordered session-format objects (JavaScript own-key order, D12), sequences as
// []any.
func ParseEntryYAML(content string) (any, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		msg := err.Error()
		if m := unknownAnchor.FindStringSubmatch(msg); m != nil {
			if strings.Contains(content, "&"+m[1]) {
				return nil, &YAMLError{Message: fmt.Sprintf("Alias *%s must follow its anchor", m[1])}
			}
			return nil, &YAMLError{Message: fmt.Sprintf("Unresolved alias: *%s", m[1])}
		}
		ye := &YAMLError{Message: msg}
		if m := yamlLine.FindStringSubmatch(msg); m != nil {
			ye.Line, _ = strconv.Atoi(m[1])
			ye.Column = 1
		}
		return nil, ye
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, nil
	}
	return convertNode(doc.Content[0])
}

const coreTagPrefix = "tag:yaml.org,2002:"

func nodeError(n *yaml.Node, format string, args ...any) error {
	return &YAMLError{Message: fmt.Sprintf(format, args...), Line: n.Line, Column: n.Column}
}

func convertNode(n *yaml.Node) (any, error) {
	explicit := n.Style&yaml.TaggedStyle != 0
	tag := n.Tag
	if explicit {
		switch tag {
		case "!!str", "!!int", "!!float", "!!bool", "!!null", "!!map", "!!seq", "!!js":
		default:
			full := tag
			if strings.HasPrefix(tag, "!!") {
				full = coreTagPrefix + tag[2:]
			}
			return nil, nodeError(n, "Unresolved tag: %s", full)
		}
	}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return convertNode(n.Content[0])
	case yaml.AliasNode:
		if n.Alias == nil {
			return nil, nodeError(n, "Unresolved alias: *%s", n.Value)
		}
		return convertNode(n.Alias)
	case yaml.SequenceNode:
		if explicit && tag != "!!seq" {
			return nil, nodeError(n, "Unresolved tag: %s", tag)
		}
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := convertNode(c)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		if explicit && tag != "!!map" {
			return nil, nodeError(n, "Unresolved tag: %s", tag)
		}
		// A YAML mapping becomes a JavaScript object: its members keep the
		// document's order (array-index keys ascending first, as JS own-key
		// order requires), which is what DSH's `document.toJS()` hands to the
		// loader (D12).
		out := sf.NewObject()
		for i := 0; i+1 < len(n.Content); i += 2 {
			kn, vn := n.Content[i], n.Content[i+1]
			k, err := convertNode(kn)
			if err != nil {
				return nil, err
			}
			key := keyString(k)
			if out.Has(key) {
				return nil, nodeError(kn, "Map keys must be unique")
			}
			v, err := convertNode(vn)
			if err != nil {
				return nil, err
			}
			out.Set(key, v)
		}
		return out, nil
	case yaml.ScalarNode:
		if explicit {
			return explicitScalar(n)
		}
		if n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
			return n.Value, nil
		}
		return resolveCore(n.Value), nil
	}
	return nil, nodeError(n, "unsupported YAML node")
}

func keyString(k any) string {
	switch x := k.(type) {
	case string:
		return x
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(k)
	return string(b)
}

func explicitScalar(n *yaml.Node) (any, error) {
	switch n.Tag {
	case "!!js":
		return loader.JsExpr{Expr: n.Value}, nil
	case "!!str":
		return n.Value, nil
	case "!!null":
		return nil, nil
	case "!!bool":
		if v, ok := resolveCore(n.Value).(bool); ok {
			return v, nil
		}
	case "!!int", "!!float":
		if v, ok := resolveCore(n.Value).(float64); ok {
			return v, nil
		}
	}
	return nil, nodeError(n, "Invalid %s value %q", n.Tag, n.Value)
}

var (
	coreInt   = regexp.MustCompile(`^[-+]?[0-9]+$`)
	coreOct   = regexp.MustCompile(`^0o[0-7]+$`)
	coreHex   = regexp.MustCompile(`^0x[0-9a-fA-F]+$`)
	coreFloat = regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$`)
	coreInf   = regexp.MustCompile(`^[-+]?\.(inf|Inf|INF)$`)
	coreNaN   = regexp.MustCompile(`^\.(nan|NaN|NAN)$`)
)

// resolveCore resolves a plain scalar under the YAML 1.2 core schema.
func resolveCore(s string) any {
	switch s {
	case "", "~", "null", "Null", "NULL":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	}
	switch {
	case coreInt.MatchString(s):
		f, _ := strconv.ParseFloat(s, 64)
		return f
	case coreOct.MatchString(s):
		u, _ := strconv.ParseUint(s[2:], 8, 64)
		return float64(u)
	case coreHex.MatchString(s):
		u, _ := strconv.ParseUint(s[2:], 16, 64)
		return float64(u)
	case coreFloat.MatchString(s):
		f, _ := strconv.ParseFloat(s, 64)
		return f
	case coreInf.MatchString(s):
		if strings.HasPrefix(s, "-") {
			return math.Inf(-1)
		}
		return math.Inf(1)
	case coreNaN.MatchString(s):
		return math.NaN()
	}
	return s
}

// ConfigFileError is a config file that cannot be read, parsed or validated.
type ConfigFileError struct {
	// Stage is read, parse or validate.
	Stage  string
	Path   string
	Cause  error
	Issues []ConfigIssue
}

// ConfigIssue is one located problem of a config file.
type ConfigIssue struct {
	Message  string
	Location loader.SourceLocation
}

func (e *ConfigFileError) Error() string {
	lines := []string{fmt.Sprintf("failed to %s config file %s", e.Stage, e.Path)}
	for _, issue := range e.Issues {
		l := issue.Location
		lines = append(lines, fmt.Sprintf("  - %s (at %s:%d:%d)", issue.Message, l.Filename, l.Line, l.Column))
	}
	if len(e.Issues) == 0 && e.Cause != nil {
		lines[0] += ": " + e.Cause.Error()
	}
	return strings.Join(lines, "\n")
}

func (e *ConfigFileError) Unwrap() error { return e.Cause }

var types = map[string]string{
	".json": "application/json",
	".yaml": "application/yaml",
	".yml":  "application/yaml",
}

// findInvalidEntries returns the index paths of entries that are not mappings.
func findInvalidEntries(entries []any, prefix []any) [][]any {
	var out [][]any
	for index, item := range entries {
		options, ok := loader.ToEntryOptions(item)
		if !ok {
			out = append(out, append(append([]any{}, prefix...), index))
			continue
		}
		if !options.IsGroup() {
			continue
		}
		if children, ok := loader.AsSlice(options["config"]); ok {
			out = append(out, findInvalidEntries(children, append(append([]any{}, prefix...), index, "config"))...)
		}
	}
	return out
}

// ParseEntryFile parses and validates an entry-list file's text (YAML or
// JSON) without assigning ids. Every non-array shape and every non-mapping
// entry is one ConfigFileError, as DSH's Include reports it, located at the
// value that writes it.
// NormalizeEntryRows turns parsed entry (and patch) rows into the Go map
// carrier the loader mutates in place, while every other value stays as parsed:
// a leaf entry's `config` keeps its ordered object (the YAML member order the
// plugin receives), and a group's `config` - another entry list - is normalized
// in turn, as is a patch row's `insert` list.
func NormalizeEntryRows(rows []any) []any {
	out := make([]any, len(rows))
	for i, row := range rows {
		object, ok := row.(*sf.Object)
		if !ok {
			out[i] = row
			continue
		}
		m := make(map[string]any, object.Len())
		object.Range(func(key string, item sf.Value) bool {
			m[key] = item
			return true
		})
		if group, ok := m["group"].(bool); ok && group {
			if children, ok := m["config"].([]any); ok {
				m["config"] = NormalizeEntryRows(children)
			}
		}
		if insert, ok := m["insert"].([]any); ok {
			m["insert"] = NormalizeEntryRows(insert)
		}
		out[i] = m
	}
	return out
}

func ParseEntryFile(filename, content string) ([]any, error) {
	list, _, err := parseEntryFile(filename, content)
	return list, err
}

// parseEntryFile is ParseEntryFile plus the parse tree its positions come from.
func parseEntryFile(filename, content string) ([]any, *syntax, error) {
	ext := filepath.Ext(filename)
	typ, ok := types[ext]
	if !ok {
		return nil, nil, fmt.Errorf("extension %q not supported", ext)
	}
	syn := parseSyntax(content)
	var data any
	var err error
	if typ == "application/yaml" {
		data, err = ParseEntryYAML(content)
		if err != nil {
			var ye *YAMLError
			if errors.As(err, &ye) {
				return nil, syn, &ConfigFileError{Stage: "parse", Path: filename, Issues: []ConfigIssue{{
					Message:  ye.Message,
					Location: loader.SourceLocation{Filename: filename, Line: ye.Line, Column: ye.Column},
				}}}
			}
			return nil, syn, &ConfigFileError{Stage: "parse", Path: filename, Cause: err}
		}
	} else if err := json.Unmarshal([]byte(content), &data); err != nil {
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) || syntaxErr.Offset <= 0 {
			return nil, syn, &ConfigFileError{Stage: "parse", Path: filename, Cause: err}
		}
		// JSON and YAML agree on offsets, so the YAML tree locates the offset
		line, column := linePos(content, int(syntaxErr.Offset)-1)
		return nil, syn, &ConfigFileError{Stage: "parse", Path: filename, Issues: []ConfigIssue{{
			Message:  jsonMessage(err),
			Location: loader.SourceLocation{Filename: filename, Line: line, Column: column},
		}}}
	}
	if typ == "application/json" {
		// `JSON.parse` keeps the member order of every object; encoding/json
		// (used above for its located syntax errors) sorts map keys.
		if parsed, err := sf.ParseJSON([]byte(content)); err == nil {
			data = parsed
		}
	}
	// An empty or truncated file (routine mid-edit) parses to nothing, so
	// every non-array shape is rejected here as one "invalid file" signal.
	list, ok := data.([]any)
	if !ok {
		message := "config file must be a top-level array"
		if pos, located := syn.seek(nil); located {
			return nil, syn, &ConfigFileError{Stage: "validate", Path: filename,
				Issues: []ConfigIssue{{Message: message, Location: loader.SourceLocation{Filename: filename, Line: pos.line, Column: pos.column}}}}
		}
		return nil, syn, &ConfigFileError{Stage: "validate", Path: filename, Cause: errors.New(message)}
	}
	// ids, patches and the journal all assume an entry is an object
	list = NormalizeEntryRows(list)
	if invalid := findInvalidEntries(list, nil); len(invalid) > 0 {
		issues := make([]ConfigIssue, len(invalid))
		for i, path := range invalid {
			location := loader.SourceLocation{Filename: filename}
			if pos, located := syn.seek(path); located {
				location.Line, location.Column = pos.line, pos.column
			}
			issues[i] = ConfigIssue{Message: "entry must be an object", Location: location}
		}
		return nil, syn, &ConfigFileError{Stage: "validate", Path: filename, Issues: issues}
	}
	return list, syn, nil
}

// linePos converts a byte offset into a one-based line and column (columns in
// bytes; only used for a JSON syntax error, whose position DSH takes from its
// own parser).
func linePos(content string, offset int) (line, column int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	line, column = 1, 1
	for i := 0; i < offset; i++ {
		if content[i] == '\n' {
			line++
			column = 1
			continue
		}
		column++
	}
	return line, column
}

// jsonMessage drops a trailing offset clause some decoders append to a JSON
// syntax error: the position is reported separately, as a located issue.
func jsonMessage(err error) string {
	message := err.Error()
	if index := strings.LastIndex(message, " at offset "); index > 0 {
		message = message[:index]
	}
	return message
}

// ReadEntryFile reads, parses and validates an entry-list file (YAML or
// JSON), assigning ids to anonymous entries.
func ReadEntryFile(filename string, used func(id string) bool) ([]loader.EntryOptions, error) {
	content, err := os.ReadFile(filename)
	if err != nil {
		return nil, &ConfigFileError{Stage: "read", Path: filename, Cause: err}
	}
	list, err := ParseEntryFile(filename, string(content))
	if err != nil {
		return nil, err
	}
	EnsureIDs(list, used)
	return entriesFromAny(list), nil
}

// entriesFromAny views an entry list as EntryOptions (non-mappings dropped).
func entriesFromAny(list []any) []loader.EntryOptions {
	out := make([]loader.EntryOptions, 0, len(list))
	for _, item := range list {
		if options, ok := loader.ToEntryOptions(item); ok {
			out = append(out, options)
		}
	}
	return out
}

// toAnyList views EntryOptions as a list of values (shared, not copied).
func toAnyList(entries []loader.EntryOptions) []any {
	out := make([]any, len(entries))
	for i, entry := range entries {
		out[i] = map[string]any(entry)
	}
	return out
}

// Config is the Include plugin config.
type Config struct {
	// Path is the YAML or JSON file, resolved from the parent tree's BaseDir.
	Path string
	// Initial is the entry list used when the file is missing.
	Initial []loader.EntryOptions
	// Patches are applied after reading the file.
	Patches []PatchOptions
	// EnableLogs enables loader apply, reload, and unload logs.
	EnableLogs *bool
}

// ParseConfig reads an Include config value (`{ path, initial, patches, enableLogs }`).
func ParseConfig(value any) (Config, error) {
	m, ok := loader.AsMap(value)
	if !ok {
		return Config{}, errors.New("include config must be an object")
	}
	var c Config
	c.Path, _ = m["path"].(string)
	if c.Path == "" {
		return Config{}, errors.New("include config requires path")
	}
	if list, ok := entryList(m["initial"]); ok {
		c.Initial = list
	}
	if list, ok := loader.AsSlice(m["patches"]); ok {
		for _, item := range list {
			if p, ok := loader.AsMap(item); ok {
				c.Patches = append(c.Patches, PatchOptions(p))
			}
		}
	}
	if b, ok := m["enableLogs"].(bool); ok {
		c.EnableLogs = &b
	}
	return c, nil
}

// Include is the file-backed loader tree plugin (`cordis:include`). It reads
// its file into an EntryTree, journals every tree-side mutation and writes the
// merged result back, so runtime changes reach the file and file edits reach
// the tree.
type Include struct {
	entry *loader.Entry
	tree  *loader.EntryTree

	// Filename is the resolved file path.
	Filename string

	mu        sync.Mutex
	cond      *sync.Cond
	config    Config
	cache     *snapshot
	journal   Journal
	index     *PatchIndex
	anonymous map[string]anonymousEntry
	// writeSeq is the parent tree's sequence (loader.EntryTree.Seq) right after
	// this Include last wrote patches of its own through the parent entry, see
	// persistPatches and staleConfigLocked.
	writeSeq uint64

	dirtyRead  bool
	dirtyWrite bool
	dirtyApply bool
	running    bool
	disposed   bool
	closed     bool
	// persistErr is the last failed read or write; flush reports it while
	// changes remain unsaved.
	persistErr error
	seq        int64

	workerDone chan struct{}
}

// snapshot is the last file state read or written; syntax is the parse tree the
// source positions of its values come from (DSH `Snapshot`).
type snapshot struct {
	content string
	data    []any
	syntax  *syntax
}

// anonymousEntry is an id Include assigned to a row the file leaves anonymous.
type anonymousEntry struct {
	parent  string
	options loader.EntryOptions
}

// New is the registry factory for Include.
func New() cordis.Plugin { return &Include{} }

// Name implements cordis.Plugin.
func (i *Include) Name() string { return "include" }

// Inject implements cordis.PluginInjector (DSH `static inject = ['loader']`).
func (i *Include) Inject() []string { return []string{"loader"} }

// BindEntry implements loader.EntryAware.
func (i *Include) BindEntry(entry *loader.Entry) { i.entry = entry }

// Tree is the mounted tree.
func (i *Include) Tree() *loader.EntryTree { return i.tree }

// Journal is a copy of the changes that have not reached the file yet.
func (i *Include) Journal() Journal {
	i.mu.Lock()
	defer i.mu.Unlock()
	return cloneJournal(i.journal)
}

// warn reports a loader diagnostic through the tree's `loader` logger.
func (i *Include) warn(format string, args ...any) {
	if i.tree == nil {
		return
	}
	i.tree.Context().LoggerNamed("loader").Warn(FormatWarn(format, args...), nil)
}

func (i *Include) logError(err error) {
	if i.tree == nil || err == nil {
		return
	}
	i.tree.Context().LoggerNamed("loader").Error(err.Error(), nil)
}

// Activate implements cordis.Plugin.
func (i *Include) Activate(ctx cordis.Context, value cordis.Value) error {
	if i.entry == nil {
		return errors.New("include must run as a loader entry")
	}
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	base := ""
	if parent := i.entry.Parent(); parent != nil {
		base = parent.Tree.BaseDir
	}
	filename := config.Path
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(base, filename)
	}
	if _, ok := types[filepath.Ext(filename)]; !ok {
		return fmt.Errorf("extension %q not supported", filepath.Ext(filename))
	}
	i.Filename = filename
	i.config = config
	i.anonymous = map[string]anonymousEntry{}
	i.journal = Journal{}
	i.cond = sync.NewCond(&i.mu)
	i.workerDone = make(chan struct{})
	i.tree = loader.NewSubtree(i.entry, ctx, filepath.Dir(filename))
	if config.EnableLogs != nil {
		i.tree.EnableLogs = *config.EnableLogs
	}
	i.tree.Commit = i.commit
	// source positions of this file's values, and through the parent entry of
	// the file that hosts it (DSH keeps the tree and its positions together)
	i.tree.SetLocation(i.GetLocation)
	EnsureInsertIDs(i.config.Patches, i.used)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(i.stop)}
	}); err != nil {
		return err
	}
	if err := i.initialRead(); err != nil {
		return err
	}
	go i.work()
	return nil
}

func (i *Include) used(id string) bool {
	if i.tree == nil {
		return false
	}
	_, ok := i.tree.Store(id)
	return ok
}

// initialRead reads the file, or materializes `initial` when it is missing.
func (i *Include) initialRead() error {
	if _, err := os.Stat(i.Filename); errors.Is(err, fs.ErrNotExist) {
		// only a missing file falls back to `initial`
		if i.config.Initial == nil {
			return fmt.Errorf("config file not found: %s", i.Filename)
		}
		initial := loader.Clone(i.config.Initial).([]loader.EntryOptions)
		list := toAnyList(initial)
		EnsureIDs(list, i.used)
		if err := i.writeText(i.dump(list)); err != nil {
			return err
		}
		return i.read()
	}
	return i.read()
}

// commit journals one applied tree-side mutation and schedules the write.
func (i *Include) commit(change loader.EntryChange) {
	if i.tree != nil {
		i.tree.Context().Emit("loader/config-update")
	}
	parent := ""
	if change.Group != nil && (i.tree == nil || change.Group != i.tree.Root) && change.Group.Owner() != nil {
		parent = change.Group.Owner().LocalID()
	}
	i.mu.Lock()
	Record(i.journal, change, parent)
	i.dirtyWrite = true
	if i.cond != nil {
		i.cond.Broadcast()
	}
	i.mu.Unlock()
}

// work is the single read/write/apply loop of this tree.
func (i *Include) work() {
	defer close(i.workerDone)
	for {
		i.mu.Lock()
		for !i.closed && !i.dirtyRead && !i.dirtyWrite && !i.dirtyApply {
			i.cond.Wait()
		}
		if i.closed {
			i.mu.Unlock()
			return
		}
		read, write, apply := i.dirtyRead, i.dirtyWrite, i.dirtyApply
		i.dirtyRead, i.dirtyWrite, i.dirtyApply = false, false, false
		i.running = true
		i.mu.Unlock()

		if read {
			err := i.read()
			if err != nil {
				// Half-written files are routine while the user is editing, hence
				// only a warning. With the file in an unknown state there is
				// nothing safe to write: keep the journal for the next trigger.
				i.mu.Lock()
				i.persistErr = err
				i.mu.Unlock()
				i.warn(err.Error())
			} else if write {
				// A write that was pending alongside this read is owed a turn:
				// read() only schedules the merge when the file's text differs
				// from the cache, so an unchanged file would drop the request and
				// leave the journal unwritten (flush would report it as unsaved).
				i.mu.Lock()
				i.dirtyWrite = true
				i.cond.Broadcast()
				i.mu.Unlock()
			}
		} else if write {
			if err := i.write(); err != nil {
				i.mu.Lock()
				i.persistErr = err
				i.mu.Unlock()
				i.logError(err)
			}
		} else if apply {
			if err := i.applyTree(); err != nil {
				i.mu.Lock()
				i.persistErr = err
				i.mu.Unlock()
				i.logError(err)
			}
		}
		i.mu.Lock()
		i.running = false
		i.cond.Broadcast()
		i.mu.Unlock()
	}
}

// Flush resolves once every pending read and write has been processed and the
// tree reflects the outcome. It retries a pending write and reports the last
// failure while changes remain unsaved (DSH `Include.flush`).
func (i *Include) Flush() error {
	i.mu.Lock()
	if len(i.journal) > 0 && !i.running && !i.closed {
		i.dirtyWrite = true
		i.cond.Broadcast()
	}
	for i.running || i.dirtyRead || i.dirtyWrite || i.dirtyApply {
		i.cond.Wait()
	}
	err := i.persistErr
	if len(i.journal) > 0 {
		filename, pending := i.Filename, len(i.journal)
		i.mu.Unlock()
		if err != nil {
			return err
		}
		return fmt.Errorf("config file %s has %d unsaved change(s)", filename, pending)
	}
	i.persistErr = nil
	i.mu.Unlock()
	return nil
}

// Refresh re-reads the file and reconciles the tree with it.
func (i *Include) Refresh() error {
	i.mu.Lock()
	i.dirtyRead = true
	i.cond.Broadcast()
	i.mu.Unlock()
	return i.Flush()
}

// staleConfigLocked reports whether a config computed from the parent tree
// snapshot at seq predates this Include's own last local write: the reconcile
// took its snapshot before this Include routed its patches, so taking the
// config would roll the patches back and the next route would persist the
// rollback. The caller holds i.mu.
//
// The test is structural, never a content comparison. DSH cannot receive such
// a delivery at all: it reconciles in the microtask queue, so a composition
// computed before a route can never be applied after it. The port reconciles on
// a worker goroutine, so every delivery carries the sequence of the snapshot it
// was computed from (loader.TreeCarrier) and every route records the sequence
// it advanced that same tree to (persistPatches). Ordering the two numbers is
// what tells an echo from a genuine value: a config that restores an earlier
// state, as an A -> B -> A re-enable does, comes from a snapshot newer than the
// last write and therefore wins, while a snapshot older than the write loses.
func (i *Include) staleConfigLocked(seq uint64) bool {
	return seq < i.writeSeq
}

// samePatches compares two patch lists. loader.DeepEqual knows the slice and
// map shapes the loader itself produces but not []PatchOptions, so the rows are
// compared as maps.
func samePatches(a, b []PatchOptions) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !loader.DeepEqual(map[string]any(a[i]), map[string]any(b[i])) {
			return false
		}
	}
	return true
}

// sameConfig compares two configs field by field (a Config holds slices, so it
// is not comparable as a whole).
func sameConfig(a, b Config) bool {
	if a.Path != b.Path {
		return false
	}
	if (a.EnableLogs == nil) != (b.EnableLogs == nil) {
		return false
	}
	if a.EnableLogs != nil && *a.EnableLogs != *b.EnableLogs {
		return false
	}
	if !samePatches(a.Patches, b.Patches) {
		return false
	}
	return loader.DeepEqual(a.Initial, b.Initial)
}

// UpdateConfig implements loader.TreeCarrier: a new config re-reads the file
// and reconciles the tree with the new patches. seq is the parent tree
// sequence the config was computed from (see staleConfigLocked).
func (i *Include) UpdateConfig(value any, seq uint64) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	i.mu.Lock()
	if config.Path != i.config.Path {
		i.mu.Unlock()
		// DSH's `internal/update` listener calls `next()` here, so the entry
		// restarts and reads the new file.
		return loader.ErrCarrierDeclined
	}
	if i.staleConfigLocked(seq) {
		// The reconcile took its snapshot before this Include routed its own
		// patches. Taking the config would roll them back and the next route
		// would persist the rollback, so it is dropped; the tree the delivery
		// came from writes its journal in this same round and mounts the
		// merged result again, with a newer sequence (PARITY.md 4e).
		i.mu.Unlock()
		return nil
	}
	i.mu.Unlock()
	// ids go on the patches before the config is published, so no other
	// goroutine can observe the list while it is being rewritten
	EnsureInsertIDs(config.Patches, i.used)
	i.mu.Lock()
	i.config = config
	i.dirtyApply = true
	i.cond.Broadcast()
	i.mu.Unlock()
	return i.Flush()
}

// stop flushes what the user last did before the tree goes away.
func (i *Include) stop() {
	i.mu.Lock()
	i.disposed = true
	i.mu.Unlock()
	_ = i.Flush()
	i.tree.Root.Stop()
	i.mu.Lock()
	i.closed = true
	i.cond.Broadcast()
	i.mu.Unlock()
	<-i.workerDone
}

// read re-reads the file and reconciles the tree with it.
func (i *Include) read() error {
	i.mu.Lock()
	filename := i.Filename
	patches := append([]PatchOptions(nil), i.config.Patches...)
	cache := i.cache
	i.mu.Unlock()

	content, err := os.ReadFile(filename)
	if err != nil {
		return &ConfigFileError{Stage: "read", Path: filename, Cause: err}
	}
	if cache != nil && string(content) == cache.content {
		return nil
	}
	data, syn, err := parseEntryFile(filename, string(content))
	if err != nil {
		return err
	}
	i.assignIDs(data)

	i.mu.Lock()
	if i.cache != nil {
		index := ApplyPatches(entriesFromAny(data), patches, nil).Index
		conflicts := Reconcile(i.journal, Flatten(i.cache.data, "", nil), Flatten(data, "", nil), index.FileOwned)
		for _, conflict := range conflicts {
			i.logError(fmt.Errorf("config conflict in %s: entry %s %s; file wins", filename, conflict.ID, conflict.Reason))
		}
	}
	i.cache = &snapshot{content: string(content), data: data, syntax: syn}
	// the file changed while tree-side changes were pending: write the merge
	if len(i.journal) > 0 {
		i.dirtyWrite = true
	}
	i.mu.Unlock()
	return i.applyTree()
}

// write merges the journal into the file.
func (i *Include) write() error {
	i.mu.Lock()
	cache := i.cache
	if cache == nil || len(i.journal) == 0 {
		i.mu.Unlock()
		return nil
	}
	filename := i.Filename
	i.mu.Unlock()

	current, err := os.ReadFile(filename)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			i.warn("config file %C is missing, %d pending change(s) kept in memory", filename, len(i.journalSnapshot()))
			return nil
		}
		return err
	}
	if string(current) != cache.content {
		// someone else wrote the file: merge first, then come back
		i.mu.Lock()
		i.dirtyRead = true
		i.dirtyWrite = true
		i.mu.Unlock()
		return nil
	}

	// Snapshot and swap: changes reported while we are writing belong to the
	// next round.
	i.mu.Lock()
	batch := i.journal
	i.journal = Journal{}
	patches := clonePatches(i.config.Patches)
	pending := len(batch)
	restore := func() {
		for id, record := range i.journal {
			Merge(batch, id, record)
		}
		i.mu.Lock()
		i.journal = batch
		i.mu.Unlock()
	}
	i.mu.Unlock()

	data := loader.Clone(cache.data).([]any)
	patched, data := RouteJournal(batch, data, patches, i.warn)
	if patched {
		// Persist first, then publish the patches *and* the sequence that orders
		// them in one step: a delivery that arrived while only the patches were
		// published would look newer than the write and could roll them back, and
		// the routed change would then be gone from both the config and the (now
		// drained) journal.
		seq := i.persistPatches(patches)
		i.mu.Lock()
		i.config = Config{Path: i.config.Path, Initial: i.config.Initial, Patches: patches, EnableLogs: i.config.EnableLogs}
		i.writeSeq = seq
		i.mu.Unlock()
	}
	if loader.DeepEqual(data, cache.data) {
		// nothing for the file itself (patch-only changes, or ids we assigned to
		// anonymous entries that are already part of the cache)
		return i.applyTree()
	}
	text := i.dump(data)
	if err := writable(filename); err != nil {
		restore()
		i.warn("config file %C is read-only, %d pending change(s) kept in memory", filename, pending)
		return nil
	}
	if err := i.writeTextExpected(text, cache.content); err != nil {
		restore()
		if errors.Is(err, errStaleWrite) {
			i.mu.Lock()
			i.dirtyRead = true
			i.dirtyWrite = true
			i.mu.Unlock()
			return nil
		}
		i.warn("failed to write config file %C, %d pending change(s) kept in memory", filename, pending)
		return err
	}
	i.mu.Lock()
	i.cache = &snapshot{content: text, data: data, syntax: parseSyntax(text)}
	i.mu.Unlock()
	return i.applyTree()
}

func (i *Include) journalSnapshot() Journal {
	i.mu.Lock()
	defer i.mu.Unlock()
	return cloneJournal(i.journal)
}

func clonePatches(patches []PatchOptions) []PatchOptions {
	out := make([]PatchOptions, len(patches))
	for index, patch := range patches {
		cloned, _ := loader.Clone(map[string]any(patch)).(map[string]any)
		out[index] = PatchOptions(cloned)
	}
	return out
}

// persistPatches stores a routed patch list through the parent entry, which is
// where an Include row's patches are written (DSH: `fiber.update(config)`,
// whose `internal/commit` listener stores the simplified config). It returns
// the parent tree sequence the write advanced to, or 0 when there is nothing to
// persist against.
func (i *Include) persistPatches(patches []PatchOptions) uint64 {
	if i.entry == nil {
		i.warn("patches of %C changed at runtime but cannot be persisted", i.Filename)
		return 0
	}
	// the config is read under the lock: UpdateConfig replaces it from another
	// goroutine while this write is running
	i.mu.Lock()
	path, enableLogs := i.config.Path, i.config.EnableLogs
	i.mu.Unlock()
	config := map[string]any{"path": path}
	if len(patches) > 0 {
		list := make([]any, len(patches))
		for index, patch := range patches {
			list[index] = map[string]any(patch)
		}
		config["patches"] = list
	}
	if enableLogs != nil {
		config["enableLogs"] = *enableLogs
	}
	// The parent tree journals this write; the sequence it advanced to is what a
	// later delivery is ordered against (staleConfigLocked).
	return i.entry.SaveConfig(config)
}

var errStaleWrite = errors.New("config file changed under the write")

// writable reports whether the file's mode allows this process to write it.
// DSH probes `access(path, W_OK)`, which always succeeds for root; the mode
// bits are what the product means by "read-only" (PARITY.md).
func writable(filename string) error {
	info, err := os.Stat(filename)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("config file %s is not writable", filename)
	}
	return nil
}

// writeTextExpected writes text through a temp file and a rename, so no reader
// ever sees a truncated file. With expected set, the rename only goes ahead
// while the file still holds that content.
func (i *Include) writeTextExpected(text, expected string) error {
	dir := filepath.Dir(i.Filename)
	base := filepath.Base(i.Filename)
	i.mu.Lock()
	i.seq++
	seq := i.seq
	i.mu.Unlock()
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%d.%d.tmp", base, os.Getpid(), seq))
	if err := os.WriteFile(tmp, []byte(text), 0o666); err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	for attempt := 0; ; attempt++ {
		if expected != "" {
			current, err := os.ReadFile(i.Filename)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if string(current) != expected {
				return errStaleWrite
			}
		}
		if err := os.Rename(tmp, i.Filename); err != nil {
			if attempt >= renameRetries || !transientRename(err) {
				return err
			}
			time.Sleep(time.Duration(renameBackoff*(attempt+1)) * time.Millisecond)
			continue
		}
		return nil
	}
}

// writeText writes text without a stale check (the initial materialization).
func (i *Include) writeText(text string) error {
	return i.writeTextExpected(text, "")
}

const (
	renameRetries = 10
	renameBackoff = 20
)

// transientRename reports the Windows lock errors a rename over a file another
// process holds open fails with; retrying is cheap enough on every platform.
func transientRename(err error) bool {
	if errors.Is(err, fs.ErrPermission) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "text file busy") || strings.Contains(msg, "being used by another process")
}

// dump serializes an entry list in the file's dialect.
func (i *Include) dump(data []any) string {
	if types[filepath.Ext(i.Filename)] == "application/yaml" {
		return StringifyEntryYAML(data)
	}
	return stringifyJSON(data)
}

// assignIDs gives every entry an id, reusing one it assigned on the previous
// read when an anonymous entry looks identical, so editing a neighbor does not
// restart it (DSH `Include._assignIds`).
func (i *Include) assignIDs(data []any) {
	i.mu.Lock()
	previous := i.anonymous
	i.anonymous = map[string]anonymousEntry{}
	i.mu.Unlock()

	used := map[string]bool{}
	var collect func(entries []any)
	collect = func(entries []any) {
		for _, item := range entries {
			options, ok := loader.ToEntryOptions(item)
			if !ok {
				continue
			}
			if id := options.ID(); id != "" {
				used[id] = true
			}
			if options.IsGroup() {
				if children, ok := loader.AsSlice(options["config"]); ok {
					collect(children)
				}
			}
		}
	}
	collect(data)
	for _, patch := range i.config.Patches {
		if insert, ok := loader.AsSlice(patch["insert"]); ok {
			collect(insert)
		}
	}

	var assign func(entries []any, parent string)
	assign = func(entries []any, parent string) {
		for _, item := range entries {
			options, ok := loader.ToEntryOptions(item)
			if !ok {
				continue
			}
			if options.ID() == "" {
				id := ""
				for candidate, info := range previous {
					if info.parent != parent || used[candidate] || !loader.DeepEqual(info.options, options) {
						continue
					}
					id = candidate
					delete(previous, candidate)
					break
				}
				if id == "" {
					for {
						id = randomID(func(candidate string) bool { return used[candidate] || i.used(candidate) })
						if id != "" {
							break
						}
					}
				}
				used[id] = true
				cloned, _ := loader.Clone(map[string]any(options)).(map[string]any)
				i.mu.Lock()
				i.anonymous[id] = anonymousEntry{parent: parent, options: loader.EntryOptions(cloned)}
				i.mu.Unlock()
				// id first, then the row's own keys
				rest := make(map[string]any, len(options))
				for key, value := range options {
					rest[key] = value
				}
				for key := range options {
					delete(options, key)
				}
				options["id"] = id
				for _, key := range sortedOptionKeys(rest) {
					options[key] = rest[key]
				}
			}
			if options.IsGroup() {
				if children, ok := loader.AsSlice(options["config"]); ok {
					assign(children, options.ID())
				}
			}
		}
	}
	assign(data, "")
}

// reconcileAttempts bounds how often applyTree rebuilds its list after the tree
// moved past the snapshot the list was computed from (loader.ErrStaleMount).
const reconcileAttempts = 4

// applyTree reconciles the tree with the cache, the patches and the journal.
//
// The list is built outside the tree's mutation lock, so a mutation can commit
// between the snapshot read and the mount. Such a mount is refused
// (loader.ErrStaleMount) rather than applied over the newer config: the
// reconcile rebuilds the list from the tree's current sequence — the journal it
// reads is written and drained on this same goroutine, so the newer state it
// reads accounts for every commit that sequence counts.
func (i *Include) applyTree() error {
	for attempt := 0; ; attempt++ {
		if attempt == reconcileAttempts {
			// The tree keeps moving under the rebuild: build the list while
			// holding the mutation lock, which nothing can advance until the
			// list has been mounted.
			i.tree.Mutation().Lock()
			defer i.tree.Mutation().Unlock()
			data, seq, ok := i.reconcileList()
			if !ok {
				return nil
			}
			return i.tree.Mount(data, seq)
		}
		data, seq, ok := i.reconcileList()
		if !ok {
			return nil
		}
		i.tree.Mutation().Lock()
		err := i.tree.Mount(data, seq)
		i.tree.Mutation().Unlock()
		if !errors.Is(err, loader.ErrStaleMount) {
			return err
		}
	}
}

// reconcileList merges the cache, the patches and the journal into the entry
// list the tree should hold, with the sequence of the snapshot it was computed
// from. A false result means there is nothing to apply.
func (i *Include) reconcileList() ([]any, uint64, bool) {
	i.mu.Lock()
	if i.disposed || i.cache == nil || i.tree == nil {
		i.mu.Unlock()
		return nil, 0, false
	}
	cache := i.cache
	patches := i.config.Patches
	// The sequence is read *before* the journal snapshot. A change committed
	// between the two reads is not counted by the sequence, so the delivery that
	// carries it still says "older than that write" and a nested tree drops it —
	// the safe direction. Reading the sequence after the snapshot would let a
	// delivery that predates the write look newer than it.
	seq := i.tree.Seq()
	journal := cloneJournal(i.journal)
	i.mu.Unlock()

	index := ApplyPatches(entriesFromAny(cache.data), patches, nil).Index
	i.mu.Lock()
	i.index = index
	i.mu.Unlock()

	// the mounted list keeps rows that are not mappings, so the group rejects
	// them instead of losing them silently
	data := ApplyJournal(ApplyPatches(entriesFromAny(cache.data), patches, nil).Rows, journal, nil, i.warn)
	return data, seq, true
}

// Index is where the entries and keys of the applied tree come from.
func (i *Include) Index() *PatchIndex {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.index
}

// FormatWarn renders a DSH-format diagnostic: `%C` and `%s` take the next
// argument (`%C` JSON-quoted, as DSH's composeEntries renders it), `%d` an integer.
func FormatWarn(format string, args ...any) string {
	var b strings.Builder
	n := 0
	for k := 0; k < len(format); k++ {
		if format[k] == '%' && k+1 < len(format) && strings.ContainsRune("Csd", rune(format[k+1])) && n < len(args) {
			arg := args[n]
			n++
			if format[k+1] == 'C' {
				j, _ := json.Marshal(arg)
				b.Write(j)
			} else {
				fmt.Fprint(&b, arg)
			}
			k++
			continue
		}
		b.WriteByte(format[k])
	}
	return b.String()
}
