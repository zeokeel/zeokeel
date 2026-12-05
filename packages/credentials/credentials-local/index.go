// Port of DSH packages/credentials/credentials-local/src/index.ts.
//
// File-backed credentials provider over `<harness home>/.credentials.yaml`,
// layered over the environment in this precedence order:
//
//	<home>/.credentials.yaml           (provider-managed, written by set/unset)
//	> inherited process environment    (fallback; this provider never writes it)
//	> <invocation cwd>/.env            (fallback; this provider never writes it)
//	> <home>/.env                      (fallback; this provider never writes it)
//
// The managed store wins because a credential the user explicitly saved in
// the product must take effect consistently for every provider. The launch
// environment applies only while the file stores no value for the reference.
//
// The file is the provider-managed writable source: every write re-reads the
// document under a cross-process writer lock before patching only its own key
// — comments and the formatting of every untouched entry survive — external
// edits hot-publish through the seam, and each reload replaces the snapshot
// wholesale so a deleted entry never lingers in memory.
//
// The document holds credentials, which is why `refs` is a strict
// CredentialRef-to-string mapping rather than a dotenv file; a foreign
// top-level key another tool wrote is kept but resolves nothing.

package credentialslocal

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// CredentialsFilename is the basename of the credentials document inside the
// harness home.
const CredentialsFilename = ".credentials.yaml"

// DocumentVersion is the document layout this build reads and writes.
const DocumentVersion = 1

const documentVersion = DocumentVersion

// Name is the plugin display name.
const Name = "credentials-local"

// Config is the plugin config: file location and hot-reload behavior.
type Config struct {
	// Path is the credentials document path; defaults to `.credentials.yaml`
	// under the harness home.
	Path string `yaml:"path,omitempty" json:"path,omitempty"`
	// DshHome is the harness home used when Path is empty; defaults to
	// `$ZEOKEEL_HOME` or `~/.zeokeel` (homepaths.ResolveDshHome).
	DshHome string `yaml:"dshHome,omitempty" json:"dshHome,omitempty"`
	// Watch watches the document and hot-publishes external edits; nil
	// defaults to true.
	Watch *bool `yaml:"watch,omitempty" json:"watch,omitempty"`
	// DebounceMs is the watcher write-settle window in milliseconds; nil
	// defaults to 100.
	DebounceMs *float64 `yaml:"debounceMs,omitempty" json:"debounceMs,omitempty"`
}

// ConfigSchema is DSH `LocalCredentialProvider.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("path", schemastery.String()),
	schemastery.Field("dshHome", schemastery.String()),
	schemastery.Field("watch", schemastery.Boolean().Default(true)),
	schemastery.Field("debounceMs", schemastery.Number().Min(0).Default(100)),
)

// ParseConfig accepts nil, a Config / *Config, or a raw mapping (the Loader's
// cordis.Value) and validates it as DSH's Schemastery schema does.
func ParseConfig(value cordis.Value) (Config, error) {
	switch v := value.(type) {
	case nil:
		return Config{}, nil
	case Config:
		return v, validateConfig(v)
	case *Config:
		if v == nil {
			return Config{}, nil
		}
		return *v, validateConfig(*v)
	}
	var config Config
	encoded, err := yaml.Marshal(value)
	if err == nil {
		err = yaml.Unmarshal(encoded, &config)
	}
	if err != nil {
		return Config{}, fmt.Errorf("credentials-local: invalid config: %w", err)
	}
	return config, validateConfig(config)
}

func validateConfig(config Config) error {
	if config.DebounceMs != nil && (*config.DebounceMs < 0 || math.IsNaN(*config.DebounceMs)) {
		return errors.New("credentials-local: debounceMs must be at least 0")
	}
	return nil
}

// ResolvedSpec holds the fully resolved provider parameters; defaulting
// happens here, never inline.
type ResolvedSpec struct {
	Filename   string
	Watch      bool
	DebounceMs float64
}

// ResolveSpec resolves the runtime spec from plugin config: an explicit path
// wins, otherwise the document lives at `<harness home>/.credentials.yaml`.
func ResolveSpec(config Config) ResolvedSpec {
	filename := config.Path
	if filename == "" {
		filename = filepath.Join(homepaths.ResolveDshHome(config.DshHome, nil), CredentialsFilename)
	}
	if abs, err := filepath.Abs(filename); err == nil {
		filename = abs
	}
	spec := ResolvedSpec{Filename: filename, Watch: true, DebounceMs: 100}
	if config.Watch != nil {
		spec.Watch = *config.Watch
	}
	if config.DebounceMs != nil {
		spec.DebounceMs = *config.DebounceMs
	}
	return spec
}

// groupOtherBits are the permission bits outside the owner; a credentials
// document must have none of them.
const groupOtherBits = 0o077

// documentLockWait is how long a write waits for the cross-process writer
// lock. A record mutation runs its caller's decision — possibly a network
// round trip — while holding the lock, and refs and records share one file
// and one lock, so every writer of this document waits this long.
const documentLockWait = 30_000 * time.Millisecond

// Test seams for the file reads and the atomic write (DSH's specs mock
// node:fs/promises and dsh-atomic-write the same way).
var (
	readFileHook        = os.ReadFile
	writeFileAtomicHook = writeFileAtomic
)

// assertOwnerOnly rejects a credentials document other OS users can read,
// before its contents are read at all. POSIX only.
func assertOwnerOnly(filename string) error {
	info, err := os.Stat(filename)
	if err != nil {
		if !isENOENT(err) {
			return err
		}
		_, err := homepaths.CanonicalizeWatchPath(filename)
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	mode := unixMode(info)
	if mode&groupOtherBits == 0 {
		return nil
	}
	return fmt.Errorf("credentials-local: %s is readable beyond its owner (mode %o); run \"chmod 600 %s\" before starting again",
		filename, mode&0o777, filename)
}

func unixMode(info fs.FileInfo) uint32 { return uint32(info.Mode().Perm()) }

// isENOENT reports absence; every other failure must surface.
func isENOENT(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// CredentialsDocument is one parsed credentials document: the two key spaces
// it stores, keyed as written, plus the top-level keys it does not read.
type CredentialsDocument struct {
	// Refs are the reference entries, keyed by CredentialRef.
	Refs map[string]string
	// RefOrder is the order of Refs as written.
	RefOrder []string
	// Records are the stored records, keyed by CredentialKey.
	Records map[string]*credentials.CredentialRecord
	// RecordOrder is the order of Records as written.
	RecordOrder []string
	// IgnoredKeys are top-level keys this build does not read; they stay on
	// disk and resolve nothing.
	IgnoredKeys []string
}

func (d CredentialsDocument) refs() *ordered[string] {
	out := newOrdered[string]()
	for _, key := range d.RefOrder {
		out.set(key, d.Refs[key])
	}
	return out
}

func (d CredentialsDocument) records() *ordered[*credentials.CredentialRecord] {
	out := newOrdered[*credentials.CredentialRecord]()
	for _, key := range d.RecordOrder {
		out.set(key, d.Records[key])
	}
	return out
}

// ParseCredentialsDocument parses one credentials document. Inside `refs`
// and `records` everything is rejected rather than skipped; an unversioned
// root is rejected too. An unknown top-level key is returned in IgnoredKeys.
// Duplicate keys surface as parser errors. An empty document is an empty
// store and needs no version. Diagnostics name keys, never values.
func ParseCredentialsDocument(text, filename string) (CredentialsDocument, error) {
	parsed := eemeliyaml.Parse(text)
	if len(parsed.Errors) > 0 {
		described := make([]string, len(parsed.Errors))
		for i, e := range parsed.Errors {
			described[i] = e.Describe()
		}
		return CredentialsDocument{}, fmt.Errorf("credentials-local: invalid document at %s: %s", filename, strings.Join(described, "; "))
	}
	empty := CredentialsDocument{Refs: map[string]string{}, Records: map[string]*credentials.CredentialRecord{}}
	var root any
	if parsed.Root != nil {
		root = eemeliyaml.ToJS(parsed.Root, map[*yaml.Node]bool{})
	}
	if root == nil {
		return empty, nil
	}
	fields, ok := root.(*eemeliyaml.JSObject)
	if !ok {
		return CredentialsDocument{}, &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s must be a mapping", filename)}
	}
	keys := fields.OwnKeys()
	// An empty (or comment-only) document is the empty store and needs no
	// version.
	if len(keys) == 0 {
		return empty, nil
	}
	if !fields.Has("version") {
		noun := "entries"
		if len(keys) == 1 {
			noun = "entry"
		}
		return CredentialsDocument{}, fmt.Errorf("credentials-local: %s uses the pre-release flat layout. Add `version: %d` and nest the existing %d %s under `refs:`. No values need to change.",
			filename, DocumentVersion, len(keys), noun)
	}
	if version, isNumber := eemeliyaml.JSNumber(fields.Values["version"]); !isNumber || version != DocumentVersion {
		return CredentialsDocument{}, fmt.Errorf("credentials-local: %s declares version %s; this build reads version %d",
			filename, eemeliyaml.JSONValue(fields.Values["version"]), DocumentVersion)
	}
	doc := CredentialsDocument{Refs: map[string]string{}, Records: map[string]*credentials.CredentialRecord{}}
	refs, err := parseRefs(fields.Values["refs"], filename)
	if err != nil {
		return CredentialsDocument{}, err
	}
	for _, key := range refs.keys {
		doc.Refs[key] = refs.values[key]
		doc.RefOrder = append(doc.RefOrder, key)
	}
	records, err := parseRecords(fields.Values["records"], filename)
	if err != nil {
		return CredentialsDocument{}, err
	}
	for _, key := range records.keys {
		doc.Records[key] = records.values[key]
		doc.RecordOrder = append(doc.RecordOrder, key)
	}
	for _, key := range keys {
		if key != "version" && key != "refs" && key != "records" {
			doc.IgnoredKeys = append(doc.IgnoredKeys, key)
		}
	}
	return doc, nil
}

var directiveOrMarker = regexp.MustCompile(`^(%|---|\.\.\.)`)

// RenderFlatLayoutMigration renders the version-1 layout for a pre-release
// flat document; ok is false for anything else. The flat layout is
// recognized exactly — a non-empty top-level mapping of addressable reference
// names to non-empty string scalars, with no `version` key and no document
// directives — and the rewrite nests the original lines verbatim under
// `refs:` at two spaces' indent.
func RenderFlatLayoutMigration(text string) (string, bool) {
	parsed := eemeliyaml.Parse(text)
	if len(parsed.Errors) > 0 || parsed.Root == nil || parsed.Root.Kind != yaml.MappingNode || len(parsed.Root.Content) == 0 {
		return "", false
	}
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		// A directive or document marker would not survive being indented
		// into the `refs:` block.
		if directiveOrMarker.MatchString(line) {
			return "", false
		}
	}
	for i := 0; i+1 < len(parsed.Root.Content); i += 2 {
		key, value := parsed.Root.Content[i], parsed.Root.Content[i+1]
		if key.Kind != yaml.ScalarNode {
			return "", false
		}
		name, isString := eemeliyaml.ResolveScalar(key).(string)
		if !isString || name == "version" || !credentials.IsCredentialRefName(name) {
			return "", false
		}
		if value.Kind != yaml.ScalarNode {
			return "", false
		}
		if text, isString := eemeliyaml.ResolveScalar(value).(string); !isString || text == "" {
			return "", false
		}
	}
	for i, line := range lines {
		if line != "" {
			lines[i] = "  " + line
		}
	}
	body := strings.Join(lines, "\n")
	if !strings.HasSuffix(text, "\n") {
		body += "\n"
	}
	return fmt.Sprintf("version: %d\nrefs:\n%s", DocumentVersion, body), true
}

// ordered is an insertion-ordered map (a JavaScript Map).
type ordered[V any] struct {
	keys   []string
	values map[string]V
}

func newOrdered[V any]() *ordered[V] { return &ordered[V]{values: map[string]V{}} }

func (o *ordered[V]) get(key string) (V, bool) {
	value, ok := o.values[key]
	return value, ok
}

func (o *ordered[V]) set(key string, value V) {
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

func (o *ordered[V]) delete(key string) {
	if _, ok := o.values[key]; !ok {
		return
	}
	delete(o.values, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

// parseRefs admits a `refs` section: POSIX-identifier keys over non-empty
// string values.
func parseRefs(section any, filename string) (*ordered[string], error) {
	entries := newOrdered[string]()
	object, err := asSection(section, "refs", filename)
	if err != nil || object == nil {
		return entries, err
	}
	for _, key := range object.OwnKeys() {
		value := object.Values[key]
		if _, err := credentials.NewCredentialRef(key); err != nil {
			return nil, err
		}
		// The key name is quoted, never the value.
		text, isString := value.(string)
		if !isString {
			return nil, &credentials.TypeError{Message: fmt.Sprintf("credentials-local: the value for \"%s\" in %s must be a string", key, filename)}
		}
		if text == "" {
			return nil, fmt.Errorf("credentials-local: the value for \"%s\" in %s is empty; remove the key instead", key, filename)
		}
		entries.set(key, text)
	}
	return entries, nil
}

// parseRecords admits a `records` section: `<scope>/<id>` keys over tagged
// record mappings.
func parseRecords(section any, filename string) (*ordered[*credentials.CredentialRecord], error) {
	entries := newOrdered[*credentials.CredentialRecord]()
	object, err := asSection(section, "records", filename)
	if err != nil || object == nil {
		return entries, err
	}
	for _, key := range object.OwnKeys() {
		if _, err := credentials.ParseCredentialKey(key); err != nil {
			return nil, err
		}
		record, err := parseRecord(key, object.Values[key], filename)
		if err != nil {
			return nil, err
		}
		entries.set(key, record)
	}
	return entries, nil
}

// assertStorableAPIKey refuses an api-key record the read path could not
// admit, before it is rendered. (An empty Key is absence in Go, so DSH's
// "has an empty key" refusal cannot arise.)
func assertStorableAPIKey(key credentials.CredentialKey, record *credentials.CredentialRecord) error {
	for _, name := range sortedKeys(record.Env) {
		if _, err := credentials.NewCredentialRef(name); err != nil {
			return err
		}
		if record.Env[name] == "" {
			return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: record \"%s\" env \"%s\" must be a non-empty string", key, name)}
		}
	}
	return nil
}

// asSection reads one section as a plain mapping; absent and null both mean
// empty (nil object).
func asSection(section any, name, filename string) (*eemeliyaml.JSObject, error) {
	if section == nil {
		return nil, nil
	}
	object, ok := section.(*eemeliyaml.JSObject)
	if !ok {
		return nil, &credentials.TypeError{Message: fmt.Sprintf("credentials-local: \"%s\" in %s must be a mapping", name, filename)}
	}
	return object, nil
}

// parseRecord admits one record entry, rejecting an unknown tag or field
// rather than dropping it.
func parseRecord(key string, value any, filename string) (*credentials.CredentialRecord, error) {
	fields, ok := value.(*eemeliyaml.JSObject)
	if !ok {
		return nil, &credentials.TypeError{Message: fmt.Sprintf("credentials-local: record \"%s\" in %s must be a mapping", key, filename)}
	}
	kind, hasKind := fields.Values["kind"]
	switch {
	case kind == credentials.KindAPIKey:
		if err := assertFields(key, fields, []string{"kind", "key", "env"}, filename); err != nil {
			return nil, err
		}
		record := &credentials.CredentialRecord{Kind: credentials.KindAPIKey}
		if apiKey, present := fields.Values["key"]; present {
			text, isString := apiKey.(string)
			if !isString || text == "" {
				return nil, &credentials.TypeError{Message: fmt.Sprintf("credentials-local: record \"%s\" in %s has a non-string or empty key", key, filename)}
			}
			record.Key = text
		}
		if env, present := fields.Values["env"]; present {
			parsed, err := parseRecordEnv(key, env, filename)
			if err != nil {
				return nil, err
			}
			record.Env = parsed
		}
		return record, nil
	case kind == credentials.KindGrant:
		if err := assertFields(key, fields, []string{"kind", "payload"}, filename); err != nil {
			return nil, err
		}
		payload, present := fields.Values["payload"]
		if !present {
			return nil, fmt.Errorf("credentials-local: record \"%s\" in %s has no payload", key, filename)
		}
		if err := assertParsedJSONValue(fmt.Sprintf("record \"%s\" payload in %s", key, filename), payload); err != nil {
			return nil, err
		}
		return &credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: eemeliyaml.PlainValue(payload)}, nil
	case !hasKind:
		return nil, fmt.Errorf("credentials-local: record \"%s\" in %s has no kind", key, filename)
	}
	return nil, fmt.Errorf("credentials-local: record \"%s\" in %s has unknown kind %s", key, filename, eemeliyaml.JSONValue(kind))
}

// assertFields rejects a field the tag does not define, so a typo is not
// silently dropped.
func assertFields(key string, fields *eemeliyaml.JSObject, allowed []string, filename string) error {
	for _, field := range fields.OwnKeys() {
		known := false
		for _, a := range allowed {
			known = known || a == field
		}
		if !known {
			return fmt.Errorf("credentials-local: record \"%s\" in %s has unknown field \"%s\"", key, filename, field)
		}
	}
	return nil
}

// parseRecordEnv admits an api-key record's provider environment: POSIX
// names over non-empty strings.
func parseRecordEnv(key string, env any, filename string) (map[string]string, error) {
	object, ok := env.(*eemeliyaml.JSObject)
	if !ok {
		return nil, &credentials.TypeError{Message: fmt.Sprintf("credentials-local: record \"%s\" in %s has a non-mapping env", key, filename)}
	}
	parsed := map[string]string{}
	for _, name := range object.OwnKeys() {
		if _, err := credentials.NewCredentialRef(name); err != nil {
			return nil, err
		}
		text, isString := object.Values[name].(string)
		if !isString || text == "" {
			return nil, &credentials.TypeError{Message: fmt.Sprintf("credentials-local: record \"%s\" env \"%s\" in %s must be a non-empty string", key, name, filename)}
		}
		parsed[name] = text
	}
	return parsed, nil
}

// assertParsedJSONValue is assertJsonValue over a value the parser produced.
func assertParsedJSONValue(where string, value any) error {
	switch v := value.(type) {
	case nil, string, bool, int64:
		return nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s holds a non-finite number", where)}
		}
		return nil
	case eemeliyaml.CyclicValue:
		return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s is cyclic", where)}
	case []any:
		for _, item := range v {
			if err := assertParsedJSONValue(where, item); err != nil {
				return err
			}
		}
		return nil
	case *eemeliyaml.JSObject:
		for _, key := range v.OwnKeys() {
			if err := assertParsedJSONValue(where, v.Values[key]); err != nil {
				return err
			}
		}
		return nil
	}
	return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s holds a value JSON cannot represent", where)}
}

// assertJSONValue rejects a payload that cannot survive a JSON round trip.
// JSON shapes in Go are nil, string, bool, the integer and float kinds,
// json.Number, string-keyed maps, slices and arrays, and
// credentials.OrderedObject; anything else (structs such as time.Time,
// pointers to them, *big.Int, funcs, channels) is refused. Neither the value
// nor any nested value is quoted in a diagnostic.
func assertJSONValue(where string, value any, seen map[[2]uintptr]bool) error {
	cannot := &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s holds a value JSON cannot represent", where)}
	switch v := value.(type) {
	case nil, string, bool:
		return nil
	case float64:
		return finiteNumber(where, v)
	case float32:
		return finiteNumber(where, float64(v))
	case *credentials.OrderedObject:
		if v == nil {
			return nil
		}
		id := [2]uintptr{reflect.ValueOf(v).Pointer(), 1}
		if seen[id] {
			return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s is cyclic", where)}
		}
		seen[id] = true
		defer delete(seen, id)
		for _, field := range v.Fields {
			if err := assertJSONValue(where, field.Value, seen); err != nil {
				return err
			}
		}
		return nil
	case credentials.OrderedObject:
		for _, field := range v.Fields {
			if err := assertJSONValue(where, field.Value, seen); err != nil {
				return err
			}
		}
		return nil
	}
	if _, ok := integerValue(value); ok {
		return nil
	}
	if f, ok := jsonNumberFloat(value); ok {
		if rv := reflect.ValueOf(value); rv.Kind() == reflect.String {
			return finiteNumber(where, f)
		}
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return cannot
		}
		if rv.IsNil() {
			return nil
		}
		id := [2]uintptr{rv.Pointer(), 2}
		if seen[id] {
			return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s is cyclic", where)}
		}
		seen[id] = true
		defer delete(seen, id)
		iter := rv.MapRange()
		for iter.Next() {
			if err := assertJSONValue(where, iter.Value().Interface(), seen); err != nil {
				return err
			}
		}
		return nil
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice {
			if rv.IsNil() {
				return nil
			}
			id := [2]uintptr{rv.Pointer(), uintptr(rv.Len()) + 3}
			if seen[id] {
				return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s is cyclic", where)}
			}
			seen[id] = true
			defer delete(seen, id)
		}
		for i := range rv.Len() {
			if err := assertJSONValue(where, rv.Index(i).Interface(), seen); err != nil {
				return err
			}
		}
		return nil
	case reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		return assertJSONValue(where, rv.Elem().Interface(), seen)
	}
	return cannot
}

func finiteNumber(where string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return &credentials.TypeError{Message: fmt.Sprintf("credentials-local: %s holds a non-finite number", where)}
	}
	return nil
}

// normalizeJSON maps an admitted JSON value to nil, bool, string, float64,
// []any, or map[string]any for structural comparison.
func normalizeJSON(value any) any {
	switch v := value.(type) {
	case nil, bool, string:
		return v
	case float64:
		return v
	case float32:
		return float64(v)
	case *credentials.OrderedObject:
		if v == nil {
			return nil
		}
		return normalizeJSON(*v)
	case credentials.OrderedObject:
		out := map[string]any{}
		for _, field := range v.Fields {
			out[field.Key] = normalizeJSON(field.Value)
		}
		return out
	}
	if n, ok := integerValue(value); ok {
		f, _ := n.Float64()
		return f
	}
	if f, ok := jsonNumberFloat(value); ok {
		return f
	}
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Map:
		out := map[string]any{}
		iter := rv.MapRange()
		for iter.Next() {
			out[iter.Key().String()] = normalizeJSON(iter.Value().Interface())
		}
		return out
	case reflect.Slice, reflect.Array:
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			out[i] = normalizeJSON(rv.Index(i).Interface())
		}
		return out
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		return normalizeJSON(rv.Elem().Interface())
	}
	return value
}

// sameJSONValue is structural equality over two admitted JSON values; key
// order is ignored.
func sameJSONValue(left, right any) bool {
	return reflect.DeepEqual(normalizeJSON(left), normalizeJSON(right))
}

// recordObject is a record as the JSON object DSH compares.
func recordObject(record *credentials.CredentialRecord) any {
	if record == nil {
		return nil
	}
	out := map[string]any{"kind": record.Kind}
	if record.Key != "" {
		out["key"] = record.Key
	}
	if record.Env != nil {
		env := map[string]any{}
		for name, value := range record.Env {
			env[name] = value
		}
		out["env"] = env
	}
	if record.Kind == credentials.KindGrant || record.Payload != nil {
		out["payload"] = normalizeJSON(record.Payload)
	}
	return out
}

// maskCredential keeps the provider identifier and five leading/four
// trailing key code points only when at least eight key code points stay
// hidden; otherwise it masks all.
func maskCredential(value string) string {
	chars := []rune(value)
	providerEnd := 0
	for i, char := range chars {
		if char == '-' || char == '_' {
			providerEnd = i + 1
			break
		}
	}
	hidden := len(chars) - providerEnd - 5 - 4
	if hidden < 8 {
		return strings.Repeat("•", len(chars))
	}
	return string(chars[:providerEnd+5]) + strings.Repeat("•", hidden) + string(chars[len(chars)-4:])
}

// opQueue is the provider's single exclusive operation chain: operations run
// one at a time in FIFO order.
type opQueue struct {
	mu      sync.Mutex
	busy    bool
	waiters []chan struct{}
}

func (q *opQueue) acquire() {
	q.mu.Lock()
	if !q.busy {
		q.busy = true
		q.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	q.waiters = append(q.waiters, ch)
	q.mu.Unlock()
	<-ch
}

func (q *opQueue) release() {
	q.mu.Lock()
	if len(q.waiters) > 0 {
		ch := q.waiters[0]
		q.waiters = q.waiters[1:]
		q.mu.Unlock()
		close(ch)
		return
	}
	q.busy = false
	q.mu.Unlock()
}

// run queues one exclusive document operation behind every earlier one.
func (q *opQueue) run(operation func() error) error {
	q.acquire()
	defer q.release()
	return operation()
}

// runAsync queues operation now and runs it on its own goroutine when its
// turn comes.
func (q *opQueue) runAsync(operation func()) {
	q.mu.Lock()
	if !q.busy {
		q.busy = true
		q.mu.Unlock()
		go func() {
			defer q.release()
			operation()
		}()
		return
	}
	ch := make(chan struct{})
	q.waiters = append(q.waiters, ch)
	q.mu.Unlock()
	go func() {
		<-ch
		defer q.release()
		operation()
	}()
}

// drain waits until every operation queued before it settled.
func (q *opQueue) drain() { _ = q.run(func() error { return nil }) }

// LocalCredentialProvider is the file-backed credentials provider
// (`<harness home>/.credentials.yaml`).
type LocalCredentialProvider struct {
	credentials.Notifier

	config Config
	spec   ResolvedSpec

	// state guards text, values and records. text is the raw text of the
	// last read or persisted document (nil while the file is absent);
	// watcher events whose content equals it are no-ops, which is also the
	// self-write suppression. values and records are replaced wholesale on
	// every reload.
	state   sync.RWMutex
	text    *string
	values  *ordered[string]
	records *ordered[*credentials.CredentialRecord]

	operations opQueue
	// closed is set at dispose: refuse new writes and let in-flight work no-op.
	closed atomic.Bool
}

var _ credentials.CredentialProvider = (*LocalCredentialProvider)(nil)

// NewLocalCredentialProvider constructs the provider; ctx is its plugin
// context. Defaults resolve in one explicit step (ResolveSpec).
func NewLocalCredentialProvider(ctx cordis.Context, config Config) *LocalCredentialProvider {
	return &LocalCredentialProvider{
		Notifier: credentials.Notifier{Ctx: ctx},
		config:   config,
		spec:     ResolveSpec(config),
		values:   newOrdered[string](),
		records:  newOrdered[*credentials.CredentialRecord](),
	}
}

// Spec returns the resolved provider parameters.
func (p *LocalCredentialProvider) Spec() ResolvedSpec { return p.spec }

// inherited is the inherited-environment value for a reference; ok is false
// when it is empty or unset.
func (p *LocalCredentialProvider) inherited(ref credentials.CredentialRef) (string, bool) {
	entry, ok := launchenvironment.LaunchEnvironmentOf(p.Ctx).GetFrom(string(ref), []launchenvironment.LaunchEnvironmentSource{launchenvironment.SourceProcess})
	return entry.Value, ok && entry.Value != ""
}

// dotenvFallback is the `.env` fallback for a reference — below the managed
// store, never above it; the invoking project ranks over the user's home.
func (p *LocalCredentialProvider) dotenvFallback(ref credentials.CredentialRef) (launchenvironment.LaunchEnvironmentEntry, bool) {
	entry, ok := launchenvironment.LaunchEnvironmentOf(p.Ctx).GetFrom(string(ref), []launchenvironment.LaunchEnvironmentSource{launchenvironment.SourceProjectEnv, launchenvironment.SourceUserEnv})
	return entry, ok && entry.Value != ""
}

func (p *LocalCredentialProvider) storedValue(ref credentials.CredentialRef) (string, bool) {
	p.state.RLock()
	defer p.state.RUnlock()
	return p.values.get(string(ref))
}

// Resolve resolves one reference: the file, then the inherited environment,
// then the `.env` layers.
func (p *LocalCredentialProvider) Resolve(ref credentials.CredentialRef) (*credentials.ResolvedCredential, error) {
	if stored, ok := p.storedValue(ref); ok {
		return &credentials.ResolvedCredential{Value: stored, Source: "file"}, nil
	}
	if inherited, ok := p.inherited(ref); ok {
		return &credentials.ResolvedCredential{Value: inherited, Source: "env"}, nil
	}
	if fallback, ok := p.dotenvFallback(ref); ok {
		return &credentials.ResolvedCredential{Value: fallback.Value, Source: string(fallback.Source)}, nil
	}
	return nil, nil
}

// Describe describes one reference with a masked preview of a stored value.
func (p *LocalCredentialProvider) Describe(ref credentials.CredentialRef) (credentials.CredentialInfo, error) {
	if stored, ok := p.storedValue(ref); ok {
		return credentials.CredentialInfo{Configured: true, Source: "file", Writable: true, Masked: maskCredential(stored)}, nil
	}
	// Every reference is writable: a set writes the managed file, which
	// outranks every fallback, and an unset exposes the fallback again.
	if _, ok := p.inherited(ref); ok {
		return credentials.CredentialInfo{Configured: true, Source: "env", Writable: true}, nil
	}
	if fallback, ok := p.dotenvFallback(ref); ok {
		return credentials.CredentialInfo{Configured: true, Source: string(fallback.Source), Writable: true}, nil
	}
	return credentials.CredentialInfo{Configured: false, Writable: true}, nil
}

// Set durably stores one non-empty value.
func (p *LocalCredentialProvider) Set(ref credentials.CredentialRef, value string) error {
	if value == "" {
		return fmt.Errorf("credentials-local: an empty value cannot be stored for \"%s\"; use unset", ref)
	}
	return p.write(ref, &value)
}

// Unset removes one reference; removing an absent one is a no-op.
func (p *LocalCredentialProvider) Unset(ref credentials.CredentialRef) error {
	return p.write(ref, nil)
}

// ReadRecord reads one stored record as its owner wrote it.
func (p *LocalCredentialProvider) ReadRecord(key credentials.CredentialKey) (*credentials.CredentialRecord, error) {
	p.state.RLock()
	defer p.state.RUnlock()
	record, _ := p.records.get(string(key))
	return record, nil
}

// DescribeRecord describes one record: presence is the whole fact.
func (p *LocalCredentialProvider) DescribeRecord(key credentials.CredentialKey) (credentials.CredentialRecordInfo, error) {
	record, _ := p.ReadRecord(key)
	if record == nil {
		return credentials.CredentialRecordInfo{Configured: false, Writable: true}, nil
	}
	return credentials.CredentialRecordInfo{Configured: true, Kind: record.Kind, Writable: true}, nil
}

// ListRecords enumerates every stored record's address and tag.
func (p *LocalCredentialProvider) ListRecords() ([]credentials.CredentialRecordEntry, error) {
	p.state.RLock()
	defer p.state.RUnlock()
	entries := make([]credentials.CredentialRecordEntry, 0, len(p.records.keys))
	for _, key := range p.records.keys {
		// The parser has already proven every stored key addressable.
		entries = append(entries, credentials.CredentialRecordEntry{Key: credentials.CredentialKey(key), Kind: p.records.values[key].Kind})
	}
	return entries, nil
}

func (p *LocalCredentialProvider) currentText() *string {
	p.state.RLock()
	defer p.state.RUnlock()
	return p.text
}

// ModifyRecord is the serialized read-modify-write over one record, under
// the cross-process writer lock. mutate runs while the lock is held; it must
// not call this provider's write methods.
func (p *LocalCredentialProvider) ModifyRecord(key credentials.CredentialKey, mutate credentials.RecordMutation) (*credentials.CredentialRecord, error) {
	if p.closed.Load() {
		return nil, fmt.Errorf("credentials-local is disposed: cannot modify \"%s\"", key)
	}
	var result *credentials.CredentialRecord
	err := p.operations.run(func() error {
		if p.closed.Load() {
			return fmt.Errorf("credentials-local was disposed before the queued \"%s\" modify ran", key)
		}
		if err := os.MkdirAll(filepath.Dir(p.spec.Filename), 0o700); err != nil {
			return err
		}
		record, err := withFileLock(p.spec.Filename, documentLockWait, func() (*credentials.CredentialRecord, error) {
			// Read-modify-write: mutate decides against the record as it
			// stands now — another process may have rotated it since.
			if err := p.reconcileFromDisk(); err != nil {
				return nil, err
			}
			current, _ := p.ReadRecord(key)
			next, err := mutate(current)
			if err != nil {
				return nil, err
			}
			if next == nil {
				return current, nil
			}
			// Admitted before it is rendered: what the read path would
			// refuse is refused here first.
			if next.Kind == credentials.KindGrant {
				if err := assertJSONValue(fmt.Sprintf("record \"%s\" payload", key), next.Payload, map[[2]uintptr]bool{}); err != nil {
					return nil, err
				}
			} else if err := assertStorableAPIKey(key, next); err != nil {
				return nil, err
			}
			nextText, err := editDocument(p.currentText(), "records", string(key), recordToModel(next))
			if err != nil {
				return nil, err
			}
			// 0600: a document holding secrets is never world-readable.
			if err := writeFileAtomicHook(p.spec.Filename, []byte(nextText), 0o600, 0o700); err != nil {
				return nil, err
			}
			p.state.Lock()
			p.text = &nextText
			p.records.set(string(key), next)
			p.state.Unlock()
			// After the commit, on the same terms as a reference write.
			p.NotifyRecordUpdated(key)
			return next, nil
		})
		result = record
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// DeleteRecord removes one record; removing an absent record is a no-op.
func (p *LocalCredentialProvider) DeleteRecord(key credentials.CredentialKey) error {
	if p.closed.Load() {
		return fmt.Errorf("credentials-local is disposed: cannot delete \"%s\"", key)
	}
	return p.operations.run(func() error {
		if p.closed.Load() {
			return fmt.Errorf("credentials-local was disposed before the queued \"%s\" delete ran", key)
		}
		if err := os.MkdirAll(filepath.Dir(p.spec.Filename), 0o700); err != nil {
			return err
		}
		_, err := withFileLock(p.spec.Filename, documentLockWait, func() (struct{}, error) {
			if err := p.reconcileFromDisk(); err != nil {
				return struct{}{}, err
			}
			if record, _ := p.ReadRecord(key); record == nil {
				return struct{}{}, nil
			}
			nextText, err := editDocument(p.currentText(), "records", string(key), nil)
			if err != nil {
				return struct{}{}, err
			}
			if err := writeFileAtomicHook(p.spec.Filename, []byte(nextText), 0o600, 0o700); err != nil {
				return struct{}{}, err
			}
			p.state.Lock()
			p.text = &nextText
			p.records.delete(string(key))
			p.state.Unlock()
			p.NotifyRecordUpdated(key)
			return struct{}{}, nil
		})
		return err
	})
}

// queueRefresh queues a reload; refresh contains its own failures.
func (p *LocalCredentialProvider) queueRefresh() {
	p.operations.runAsync(p.refresh)
}

// write queues one line edit; disposal is checked on entry and again when the
// queued edit runs.
func (p *LocalCredentialProvider) write(ref credentials.CredentialRef, value *string) error {
	verb := "set"
	if value == nil {
		verb = "unset"
	}
	if p.closed.Load() {
		return fmt.Errorf("credentials-local is disposed: cannot %s \"%s\"", verb, ref)
	}
	return p.operations.run(func() error {
		if p.closed.Load() {
			return fmt.Errorf("credentials-local was disposed before the queued \"%s\" %s ran", ref, verb)
		}
		// The writer lock's exclusive create needs the parent to exist; 0700
		// because the harness home holds user-private data.
		if err := os.MkdirAll(filepath.Dir(p.spec.Filename), 0o700); err != nil {
			return err
		}
		_, err := withFileLock(p.spec.Filename, documentLockWait, func() (struct{}, error) {
			// Read-modify-write: fold in any on-disk state this process has
			// not observed yet, so the line edit below can never resurrect a
			// stale document.
			if err := p.reconcileFromDisk(); err != nil {
				return struct{}{}, err
			}
			if _, exists := p.storedValue(ref); value == nil && !exists {
				return struct{}{}, nil
			}
			var node eemeliyaml.Node
			if value != nil {
				node = stringScalar(*value)
			}
			nextText, err := editDocument(p.currentText(), "refs", string(ref), node)
			if err != nil {
				return struct{}{}, err
			}
			// 0600: a document holding secrets is never world-readable.
			if err := writeFileAtomicHook(p.spec.Filename, []byte(nextText), 0o600, 0o700); err != nil {
				return struct{}{}, err
			}
			p.state.Lock()
			p.text = &nextText
			if value == nil {
				p.values.delete(string(ref))
			} else {
				p.values.set(string(ref), *value)
			}
			p.state.Unlock()
			// After the commit: a broken observer must never make the durable
			// write look failed.
			p.NotifyUpdated(ref)
			return struct{}{}, nil
		})
		return err
	})
}

// loadInitial is the boot read: an absent file is an empty store; an invalid
// one fails activation. The recognized pre-release flat layout is upgraded in
// place first.
func (p *LocalCredentialProvider) loadInitial() error {
	if err := assertOwnerOnly(p.spec.Filename); err != nil {
		return err
	}
	data, err := readFileHook(p.spec.Filename)
	if err != nil {
		if isENOENT(err) {
			return nil
		}
		return err
	}
	text := string(data)
	if _, flat := RenderFlatLayoutMigration(text); flat {
		if text, err = p.migrateFlatDocument(); err != nil {
			return err
		}
	}
	doc, err := ParseCredentialsDocument(text, p.spec.Filename)
	if err != nil {
		return err
	}
	p.warnIgnoredKeys(doc)
	p.state.Lock()
	p.values = doc.refs()
	p.records = doc.records()
	p.text = &text
	p.state.Unlock()
	return nil
}

// migrateFlatDocument is the one-shot upgrade of the recognized pre-release
// flat layout, under the document's writer lock; a concurrent boot may have
// migrated already, and whatever the re-read finds that is not the flat
// layout is returned untouched.
func (p *LocalCredentialProvider) migrateFlatDocument() (string, error) {
	return withFileLock(p.spec.Filename, documentLockWait, func() (string, error) {
		data, err := readFileHook(p.spec.Filename)
		if err != nil {
			return "", err
		}
		current := string(data)
		migrated, flat := RenderFlatLayoutMigration(current)
		if !flat {
			return current, nil
		}
		if err := writeFileAtomicHook(p.spec.Filename, []byte(migrated), 0o600, 0o700); err != nil {
			return "", err
		}
		p.Ctx.Logger().Info(fmt.Sprintf("credentials-local: migrated %s to the version %d layout; values are unchanged",
			p.spec.Filename, DocumentVersion), nil)
		return migrated, nil
	})
}

// refresh re-reads the document after a watcher event; an unreadable
// document keeps the last good snapshot and warns.
func (p *LocalCredentialProvider) refresh() {
	if p.closed.Load() {
		return
	}
	if err := p.reconcileFromDisk(); err != nil {
		logger := p.Ctx.Logger()
		logger.Warn(fmt.Sprintf("credentials-local: reload failed at %s; keeping the last good document", p.spec.Filename), nil)
		logger.Warn(err.Error(), nil)
	}
}

// reconcileFromDisk compares the on-disk text against the cache and
// publishes any difference into the seam. Absence publishes the empty store;
// an unreadable or invalid document is returned as an error.
func (p *LocalCredentialProvider) reconcileFromDisk() error {
	// Re-checked on every reload and before every write: an external editor
	// or a restored backup can loosen the mode after boot.
	if err := assertOwnerOnly(p.spec.Filename); err != nil {
		return err
	}
	var text *string
	data, err := readFileHook(p.spec.Filename)
	if err != nil {
		if !isENOENT(err) {
			return err
		}
	} else {
		s := string(data)
		text = &s
	}
	current := p.currentText()
	if sameText(text, current) || p.closed.Load() {
		return nil
	}
	next := CredentialsDocument{Refs: map[string]string{}, Records: map[string]*credentials.CredentialRecord{}}
	if text != nil {
		if next, err = ParseCredentialsDocument(*text, p.spec.Filename); err != nil {
			return err
		}
	}
	p.warnIgnoredKeys(next)
	refs, records := next.refs(), next.records()
	p.state.Lock()
	changedRefs := changedRefs(p.values, refs)
	changedRecords := changedRecords(p.records, records)
	p.text = text
	p.values = refs
	p.records = records
	p.state.Unlock()
	for _, ref := range changedRefs {
		p.NotifyUpdated(ref)
	}
	for _, key := range changedRecords {
		p.NotifyRecordUpdated(key)
	}
	return nil
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// warnIgnoredKeys reports top-level keys that resolve nothing; only key names
// are printed, never values.
func (p *LocalCredentialProvider) warnIgnoredKeys(doc CredentialsDocument) {
	if len(doc.IgnoredKeys) == 0 {
		return
	}
	quoted := make([]string, len(doc.IgnoredKeys))
	for i, key := range doc.IgnoredKeys {
		quoted[i] = eemeliyaml.JSONStringify(key)
	}
	p.Ctx.Logger().Warn(fmt.Sprintf("credentials-local: ignoring unknown top-level keys %s in %s; only `refs` and `records` entries resolve",
		strings.Join(quoted, ", "), p.spec.Filename), nil)
}

// unionKeys is `new Set([...prev.keys(), ...next.keys()])`.
func unionKeys(prev, next []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, key := range append(append([]string(nil), prev...), next...) {
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	return out
}

// changedRefs lists entries whose stored value changed.
func changedRefs(prev, next *ordered[string]) []credentials.CredentialRef {
	var changed []credentials.CredentialRef
	for _, key := range unionKeys(prev.keys, next.keys) {
		a, aok := prev.get(key)
		b, bok := next.get(key)
		if aok == bok && a == b {
			continue
		}
		changed = append(changed, credentials.CredentialRef(key))
	}
	return changed
}

// changedRecords lists records whose stored value changed.
func changedRecords(prev, next *ordered[*credentials.CredentialRecord]) []credentials.CredentialKey {
	var changed []credentials.CredentialKey
	for _, key := range unionKeys(prev.keys, next.keys) {
		a, _ := prev.get(key)
		b, _ := next.get(key)
		if sameJSONValue(recordObject(a), recordObject(b)) {
			continue
		}
		changed = append(changed, credentials.CredentialKey(key))
	}
	return changed
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// pollWatcher stands in for chokidar: it polls the document's metadata and
// queues a reconcile once a change has settled for one interval.
type pollWatcher struct {
	stop chan struct{}
	done chan struct{}
}

// watchPollInterval is the polling period for a write-settle window.
func watchPollInterval(debounceMs float64) time.Duration {
	return time.Duration(max(debounceMs, 10) * float64(time.Millisecond))
}

type fileSignature struct {
	exists  bool
	size    int64
	modTime time.Time
	info    fs.FileInfo
	err     string
}

func (a fileSignature) same(b fileSignature) bool {
	if a.exists != b.exists || a.err != b.err {
		return false
	}
	if !a.exists {
		return true
	}
	return a.size == b.size && a.modTime.Equal(b.modTime) && os.SameFile(a.info, b.info)
}

func signatureOf(filename string) fileSignature {
	info, err := os.Stat(filename)
	if err != nil {
		if isENOENT(err) {
			return fileSignature{}
		}
		return fileSignature{err: err.Error()}
	}
	return fileSignature{exists: true, size: info.Size(), modTime: info.ModTime(), info: info}
}

func (p *LocalCredentialProvider) startWatcher() *pollWatcher {
	w := &pollWatcher{stop: make(chan struct{}), done: make(chan struct{})}
	interval := watchPollInterval(p.spec.DebounceMs)
	go func() {
		defer close(w.done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		last := signatureOf(p.spec.Filename)
		// The initial load raced the watcher's own setup: the first settled
		// observation reconciles once ('ready').
		settled := false
		for {
			select {
			case <-w.stop:
				return
			case <-ticker.C:
			}
			if p.closed.Load() {
				return
			}
			current := signatureOf(p.spec.Filename)
			if !current.same(last) {
				last, settled = current, false
				continue
			}
			if settled {
				continue
			}
			settled = true
			if current.err != "" {
				logger := p.Ctx.Logger()
				logger.Warn(fmt.Sprintf("credentials-local: watcher error on %s", p.spec.Filename), nil)
				logger.Warn(current.err, nil)
			}
			p.queueRefresh()
		}
	}()
	return w
}

func (w *pollWatcher) close() {
	close(w.stop)
	<-w.done
}

// Plugin is the Cordis plugin mounting one LocalCredentialProvider as
// `credentials` (DSH's default export, a Service class).
type Plugin struct{}

// Name is the plugin display name.
func (Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate loads the document (failing activation on an invalid or
// over-permissive one), starts the watcher, and provides `credentials`.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ParseConfig(value)
	if err != nil {
		return err
	}
	_, err = Apply(ctx, config)
	return err
}

// Apply mounts a provider on ctx and returns it.
func Apply(ctx cordis.Context, config Config) (*LocalCredentialProvider, error) {
	p := NewLocalCredentialProvider(ctx, config)
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			// Drain: refuse new operations, then settle the queued ones so
			// disposal completes only once storage is quiescent.
			p.closed.Store(true)
			p.operations.drain()
		})}
	}); err != nil {
		return nil, err
	}
	if err := p.loadInitial(); err != nil {
		return nil, err
	}
	if p.spec.Watch {
		if _, err := homepaths.CanonicalizeWatchPath(p.spec.Filename); err != nil {
			return nil, err
		}
		watcher := p.startWatcher()
		if _, err := ctx.Effect(func() cordis.Effect {
			return cordis.Effect{cordis.CleanupOf(func() {
				// Quiesce: stop accepting events, stop the watcher, then wait
				// out any queued or in-flight operation.
				p.closed.Store(true)
				watcher.close()
				p.operations.drain()
			})}
		}); err != nil {
			watcher.close()
			return nil, err
		}
	}
	if _, err := ctx.Provide(credentials.Key, credentials.CredentialProvider(p)); err != nil {
		return nil, err
	}
	return p, nil
}
