// Port of DSH packages/settings/settings/src/index.ts.
//
// Config-schema projection and form edits over Cordis profile patches.

package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.settings`).
const ServiceName = "settings"

// Key resolves the settings forms service.
var Key = cordis.NewServiceKey[*SettingsForms](ServiceName)

// eventConfigReload is app-boot's `app-boot/config-reload` event.
const eventConfigReload = "app-boot/config-reload"

// AppliesLive is the only `applies` value.
const AppliesLive = "live"

// SettingsDescriptor is one Loader entry's live Config fields.
type SettingsDescriptor struct {
	NS string `json:"ns"`
	// AutoGenerate reports whether the UI may generate a page when no custom
	// page exists.
	AutoGenerate bool            `json:"autoGenerate"`
	Schema       json.RawMessage `json:"schema"`
	Value        any             `json:"value"`
	Base         any             `json:"base,omitempty"`
	User         any             `json:"user,omitempty"`
	Applies      string          `json:"applies"`
	// Secrets is non-nil only when read with RedactSecrets.
	Secrets  []RedactedSecret `json:"secrets,omitempty"`
	Revision int              `json:"revision"`
}

// SettingsDescribeOptions are describe's options; wire readers always
// request secret redaction.
type SettingsDescribeOptions struct {
	RedactSecrets bool
}

// Presentation is one plugin instance's automatic-page policy; a nil Auto
// defaults to true.
type Presentation struct {
	Auto *bool `json:"auto,omitempty"`
}

// SettingsConflictError refuses to overwrite configuration changed since the
// form was read.
type SettingsConflictError struct {
	NS       string
	Expected int
	Actual   int
}

// Code is the stable machine code wire layers map to their own taxonomy.
func (*SettingsConflictError) Code() string { return "SETTINGS_CONFLICT" }

// ErrorName is the JavaScript error name.
func (*SettingsConflictError) ErrorName() string { return "SettingsConflictError" }

func (e *SettingsConflictError) Error() string {
	return fmt.Sprintf("settings namespace %q changed since it was read (expected revision %d, now %d)", e.NS, e.Expected, e.Actual)
}

// SettingsPathOp is one path-addressed edit to a namespace's user section: Op
// is `set` or `unset`. Path mutation lets a caller holding a redacted view
// name the field it means without restating (and so deleting) secrets.
type SettingsPathOp struct {
	Op    string
	Path  []string
	Value any
}

// legacySectionEntries maps removed `settings.yaml` sections to the entry
// that owns them now.
var legacySectionEntries = map[string]string{
	"ui-developer-tools": "ui-settings",
	"ui-onboarding":      "ui-settings-general",
	"shell":              shellEntry(),
}

func shellEntry() string {
	if runtime.GOOS == "windows" {
		return "pwsh-sandbox"
	}
	return "bash-sandbox"
}

// Plugin mounts the SettingsForms service.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "SettingsForms" }

// Inject implements cordis.PluginInjector (DSH `static inject`).
func (*Plugin) Inject() []string {
	return []string{configeditor.ServiceName, appboot.ProfileContextKey.Name()}
}

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	forms := New(ctx)
	// idleReleased unblocks the legacy-import goroutine when this plugin
	// unloads, so a Loader that never reaches idle cannot leak it (audit
	// 2026-12-03 #15).
	idleReleased := make(chan struct{})
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			forms.mu.Lock()
			forms.closed = true
			forms.mu.Unlock()
			close(idleReleased)
		}}
	}); err != nil {
		return err
	}
	if _, err := ctx.On(eventConfigReload, func([]cordis.Value) cordis.EventResult {
		forms.invalidate()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, forms); err != nil {
		return err
	}
	go func() {
		if l, ok := ctx.Get(loader.ServiceKey); ok {
			// DSH awaits ctx[Context.root].loader.await(); the Go loader waits
			// through WhenIdleContext so unloading this plugin releases the
			// waiter instead of leaving it blocked forever.
			waiter, cancel := context.WithCancel(context.Background())
			go func() {
				select {
				case <-idleReleased:
					cancel()
				case <-waiter.Done():
				}
			}()
			_ = l.Context().WhenIdleContext(waiter)
			cancel()
		}
		if forms.isClosed() {
			return
		}
		if err := forms.importLegacyDocument(); err != nil {
			ctx.Logger().Error(err.Error(), nil)
		}
	}()
	return nil
}

type revisionState struct {
	raw          string
	hasRaw       bool
	revision     int
	autoGenerate bool
}

type policy struct{ presentation Presentation }

// SettingsForms projects Config schemas into forms and owns optional
// instance-level UI policy.
type SettingsForms struct {
	ctx cordis.Context

	mu            sync.Mutex
	revisions     map[string]*revisionState
	revisionOrder []string
	closed        bool
	scheduled     bool
	presentations map[uint64]*policy
	schemas       map[string]*schemastery.Schema

	// describeMu serializes describe's revision bookkeeping.
	describeMu sync.Mutex
}

// New creates the service state for ctx without registering listeners
// (Plugin.Activate does that); tests of presentation consumers provide it
// under Key directly.
func New(ctx cordis.Context) *SettingsForms {
	return &SettingsForms{
		ctx:           ctx,
		revisions:     map[string]*revisionState{},
		presentations: map[uint64]*policy{},
		schemas:       map[string]*schemastery.Schema{},
	}
}

func (s *SettingsForms) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *SettingsForms) editor() (*configeditor.ConfigEditor, error) {
	editor, ok := s.ctx.Get(configeditor.Key)
	if _, hasLoader := s.ctx.Get(loader.ServiceKey); !hasLoader || !ok || editor == nil {
		return nil, errors.New("settings: configEditor is unavailable")
	}
	return editor, nil
}

// importLegacyDocument moves the sections of the removed `settings.yaml`
// into the active profile once. The document is renamed before the first
// write, so a partial import never repeats; a section the running composition
// rejects is logged and remains only in the renamed file.
func (s *SettingsForms) importLegacyDocument() error {
	profile, ok := s.ctx.Get(appboot.ProfileContextKey)
	if !ok || profile == nil {
		// DSH reads ownerContext.profileContext.home and throws here; the
		// service injects profileContext, so this is a broken composition.
		return errors.New("settings: profileContext is unavailable")
	}
	path := filepath.Join(profile.Home, "settings.yaml")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	imported := path + ".imported"
	if err := os.Rename(path, imported); err != nil {
		return err
	}
	data, err := os.ReadFile(imported)
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return err
	}
	logger := s.ctx.Logger()
	if len(document.Content) > 0 && document.Content[0].Kind == yaml.MappingNode {
		mapping := document.Content[0]
		for i := 0; i+1 < len(mapping.Content); i += 2 {
			if s.isClosed() {
				return nil
			}
			section := mapping.Content[i].Value
			var values any
			if err := mapping.Content[i+1].Decode(&values); err != nil {
				return err
			}
			ns := section
			if mapped, ok := legacySectionEntries[section]; ok {
				ns = mapped
			}
			if err := s.Update(ns, values, nil); err != nil {
				logger.Warn(fmt.Sprintf("settings: section %s of %s was not imported into entry %s", section, imported, ns), nil)
				logger.Warn(err.Error(), nil)
			}
		}
	} else if len(document.Content) > 0 && !(document.Content[0].Kind == yaml.ScalarNode && document.Content[0].Tag == "!!null") {
		return fmt.Errorf("settings: %s is not a mapping", imported)
	}
	logger.Info(fmt.Sprintf("settings: imported %s into profile %s", imported, profile.Name), nil)
	return nil
}

// Configure registers owner's page policy without changing its Config and
// returns the disposer to register with the calling plugin's effects. It
// fails if owner already has a registered policy.
func (s *SettingsForms) Configure(presentation Presentation, owner *cordis.Fiber) (func(), error) {
	if owner == nil {
		owner = s.ctx.Fiber()
	}
	id := owner.ID()
	s.mu.Lock()
	if _, exists := s.presentations[id]; exists {
		s.mu.Unlock()
		return nil, errors.New("Settings presentation is already configured for this plugin instance")
	}
	p := &policy{presentation: presentation}
	s.presentations[id] = p
	s.mu.Unlock()
	s.invalidate()
	return func() {
		s.mu.Lock()
		if s.presentations[id] != p {
			s.mu.Unlock()
			return
		}
		delete(s.presentations, id)
		s.mu.Unlock()
		s.invalidate()
	}, nil
}

// PresentationOf reports the policy registered for owner.
func (s *SettingsForms) PresentationOf(owner *cordis.Fiber) (Presentation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.presentations[owner.ID()]
	if !ok {
		return Presentation{}, false
	}
	return p.presentation, true
}

func (s *SettingsForms) autoGenerate(fiber *cordis.Fiber) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.presentations[fiber.ID()]; ok && p.presentation.Auto != nil {
		return *p.presentation.Auto
	}
	return true
}

// invalidate schedules one describe pass (DSH queueMicrotask).
func (s *SettingsForms) invalidate() {
	s.mu.Lock()
	if s.scheduled || s.closed {
		s.mu.Unlock()
		return
	}
	s.scheduled = true
	s.mu.Unlock()
	go func() {
		defer func() {
			// A refresh racing the composition's teardown is reported, not fatal.
			if r := recover(); r != nil {
				s.ctx.Logger().Error(fmt.Sprint(r), nil)
			}
		}()
		s.mu.Lock()
		s.scheduled = false
		closed := s.closed
		s.mu.Unlock()
		// The owner fiber can be gone (the plugin was unloaded) or never have
		// been active (a describe scheduled during activation): reading its
		// state through a nil fiber is the nil dereference this guard exists
		// for. A refresh for a stopped owner has nothing to report.
		owner := s.ctx.Fiber()
		if closed || owner == nil || owner.State() != cordis.Active {
			return
		}
		if _, err := s.Describe(SettingsDescribeOptions{}); err != nil {
			s.ctx.Logger().Error(err.Error(), nil)
		}
	}()
}

// Writable reports whether the active profile accepts form edits.
func (s *SettingsForms) Writable() bool { return true }

// DocumentPath is the profile patch shown by the native configuration editor.
func (s *SettingsForms) DocumentPath() string {
	editor, err := s.editor()
	if err != nil {
		return ""
	}
	return editor.DocumentPath()
}

// PrepareDocument locates the profile patch for native editing.
func (s *SettingsForms) PrepareDocument() (string, error) { return s.DocumentPath(), nil }

// schema is the entry's running plugin Config schema, when it is a
// Schemastery schema; it is read once per module name.
func (s *SettingsForms) schema(entry *loader.Entry) *schemastery.Schema {
	if entry == nil || entry.Fiber() == nil {
		return nil
	}
	name := entry.Name()
	s.mu.Lock()
	cached, ok := s.schemas[name]
	s.mu.Unlock()
	if ok {
		return cached
	}
	var factory registry.Factory
	if rest, builtin := strings.CutPrefix(name, "cordis:"); builtin {
		if l, ok := s.ctx.Get(loader.ServiceKey); ok {
			factory, ok = l.Builtins[rest]
			_ = ok
		}
	} else {
		factory, _ = registry.Lookup(name)
	}
	var schema *schemastery.Schema
	if factory != nil {
		if schemaful, ok := factory().(cordis.PluginConfigSchema); ok {
			schema, _ = schemaful.ConfigSchema().(*schemastery.Schema)
		}
	}
	s.mu.Lock()
	s.schemas[name] = schema
	s.mu.Unlock()
	return schema
}

// interpolate resolves `!!js` expressions of an inherited layer against the
// entry's fiber context.
func (s *SettingsForms) interpolate(fiber *cordis.Fiber, value any) (any, error) {
	env, ok := s.env(fiber)
	if !ok {
		return value, nil
	}
	return loader.Interpolate(&env, toLoaderValue(value))
}

// env is the Loader evaluation environment of the entry's fiber.
func (s *SettingsForms) env(fiber *cordis.Fiber) (loader.Env, bool) {
	l, ok := s.ctx.Get(loader.ServiceKey)
	if !ok {
		return loader.Env{}, false
	}
	env := l.Env()
	if fiberCtx, ok := fiber.Context(); ok {
		env.Service = func(name string) (any, bool) { return fiberCtx.GetNamed(name) }
	}
	if env.HomePath == nil {
		if profile, ok := s.ctx.Get(appboot.ProfileContextKey); ok {
			env.HomePath = func(segments ...string) (string, error) {
				return filepath.Join(append([]string{profile.Home}, segments...)...), nil
			}
		}
	}
	return env, true
}

// toLoaderValue turns DSH's `{ __jsExpr }` objects into the Loader's JsExpr.
func toLoaderValue(value any) any {
	switch v := value.(type) {
	case *sf.Object:
		// The interpolation and schema walks read Go maps; an ordered config
		// object is handed over as the equivalent plain object (D12).
		if v == nil {
			return nil
		}
		if expression, ok := v.Get("__jsExpr"); ok && v.Len() == 1 {
			if text, ok := expression.(string); ok {
				return loader.JsExpr{Expr: text}
			}
		}
		out := make(map[string]any, v.Len())
		v.Range(func(key string, item sf.Value) bool {
			out[key] = toLoaderValue(item)
			return true
		})
		return out
	case map[string]any:
		if isExpression(v) {
			return loader.JsExpr{Expr: v["__jsExpr"].(string)}
		}
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = toLoaderValue(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = toLoaderValue(item)
		}
		return out
	}
	return value
}

// effectiveConfig is DSH `fiber.effectiveConfig`: the entry's raw config
// interpolated and resolved by the plugin schema, as the Loader activated it
// (the Go fiber retains only the raw value).
func (s *SettingsForms) effectiveConfig(fiber *cordis.Fiber, schema *schemastery.Schema, raw any) any {
	env, ok := s.env(fiber)
	if !ok {
		return fiber.Config()
	}
	resolved, err := loader.Interpolate(&env, raw)
	if err != nil {
		return fiber.Config()
	}
	validated, err := schema.Validate(resolved)
	if err != nil {
		return fiber.Config()
	}
	// The schema walk reads Go maps; put the row's own member order back so the
	// settings view carries the order the config was written with (D12).
	return loader.RestoreConfigOrder(resolved, validated)
}

// inheritedConfig resolves the inherited layers alone, or keeps their raw
// values when required fields arrive only through the profile.
func inheritedConfig(schema *schemastery.Schema, inherited any) any {
	resolved, err := schema.Validate(inherited)
	if err != nil {
		return inherited
	}
	return resolved
}

type emission struct {
	ns       string
	revision int
}

// Describe reads active plugin schemas and their live values: one form per
// unique profile entry id.
func (s *SettingsForms) Describe(options SettingsDescribeOptions) ([]SettingsDescriptor, error) {
	editor, err := s.editor()
	if err != nil {
		return nil, err
	}
	rows, err := editor.Configuration()
	if err != nil {
		return nil, err
	}
	s.describeMu.Lock()
	var emissions []emission
	active := map[string]bool{}
	descriptors := []SettingsDescriptor{}
	for _, row := range rows {
		entry := row.Entry
		if entry == nil {
			continue
		}
		schema := s.schema(entry)
		fiber := entry.Fiber()
		if schema == nil || fiber == nil {
			continue
		}
		if state := fiber.State(); state != cordis.Active {
			continue
		}
		form := VolatileForm(schema)
		if form == nil {
			continue
		}
		id := entry.LocalID()
		active[id] = true
		config := entry.Config()
		if config == nil {
			config = map[string]any{}
		}
		rawJSON, _ := json.Marshal([]any{fiber.ID(), schema.ToJSON(), toJSONShape(config)})
		raw := string(rawJSON)
		autoGenerate := s.autoGenerate(fiber)
		previous := s.revisions[id]
		revision := 0
		if previous != nil {
			revision = previous.revision
			if !previous.hasRaw || previous.raw != raw {
				revision++
			}
		} else {
			s.revisionOrder = append(s.revisionOrder, id)
		}
		s.revisions[id] = &revisionState{raw: raw, hasRaw: true, revision: revision, autoGenerate: autoGenerate}
		if previous == nil || !previous.hasRaw || previous.raw != raw || previous.autoGenerate != autoGenerate {
			emissions = append(emissions, emission{id, revision})
		}
		value := ProjectForm(form, PlainConfigOrdered(s.effectiveConfig(fiber, schema, entry.Config())))
		// Inherited layers omit profile fields, so only interpolate and
		// validate them, without the running fiber's config hooks.
		var base any
		if resolved, err := s.interpolate(fiber, row.Inherited); err == nil {
			// The validated map carries the schema defaults; the ordered
			// inherited layer carries the member order the layers were written
			// with, so the base keeps both (D12).
			validated := inheritedConfig(schema, resolved)
			base = ProjectForm(form, PlainConfigOrdered(loader.RestoreConfigOrder(row.Inherited, validated)))
		} else {
			base = ProjectForm(form, PlainConfigOrdered(row.Inherited))
		}
		user := ProjectForm(form, PlainConfigOrdered(row.Override))
		descriptor := SettingsDescriptor{
			NS: id, AutoGenerate: autoGenerate, Schema: form.ToJSON(), Revision: revision, Applies: AppliesLive,
			Value: value, Base: base, User: user,
		}
		if options.RedactSecrets {
			redacted := RedactSecrets(form, value, true)
			descriptor.Value = redacted.Value
			descriptor.Base = RedactSecrets(form, base, true).Value
			descriptor.User = RedactSecrets(form, user, true).Value
			descriptor.Secrets = redacted.Secrets
		}
		descriptors = append(descriptors, descriptor)
	}
	for _, id := range s.revisionOrder {
		previous := s.revisions[id]
		if active[id] || !previous.hasRaw {
			continue
		}
		revision := previous.revision + 1
		s.revisions[id] = &revisionState{revision: revision, autoGenerate: previous.autoGenerate}
		emissions = append(emissions, emission{id, revision})
	}
	s.describeMu.Unlock()
	for _, e := range emissions {
		s.ctx.Emit(EventDocumentUpdated, e.ns, e.revision)
	}
	return descriptors, nil
}

// toJSONShape makes Loader values JSON-encodable for revision stamps.
func toJSONShape(value any) any {
	switch v := value.(type) {
	case loader.JsExpr:
		return map[string]any{"__jsExpr": v.Expr}
	case *loader.JsExpr:
		return map[string]any{"__jsExpr": v.Expr}
	case loader.EntryOptions:
		return toJSONShape(map[string]any(v))
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = toJSONShape(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = toJSONShape(item)
		}
		return out
	}
	return value
}

// Update merges editable fields into an entry's config. patch must be a
// plain object; expectedRevision, when non-nil, is the revision Describe
// returned.
func (s *SettingsForms) Update(ns string, patch any, expectedRevision *int) error {
	input, err := cloneJSONShaped(patch)
	if err != nil {
		return err
	}
	return s.write(ns, func(current, _ map[string]any, _ *schemastery.Schema) (map[string]any, error) {
		return mergeLayers(current, input).(map[string]any), nil
	}, expectedRevision, nil)
}

// Replace resets all live fields, then sets the supplied fields; ordinary
// config is preserved.
func (s *SettingsForms) Replace(ns string, section any, expectedRevision *int) error {
	input, err := cloneJSONShaped(section)
	if err != nil {
		return err
	}
	return s.write(ns, func(_, base map[string]any, _ *schemastery.Schema) (map[string]any, error) {
		return mergeLayers(base, input).(map[string]any), nil
	}, expectedRevision, nil)
}

// Mutate applies field edits without restating redacted secrets; unsetting
// an array index removes its element.
func (s *SettingsForms) Mutate(ns string, ops []SettingsPathOp, expectedRevision *int) error {
	paths := make([][]string, len(ops))
	for i, op := range ops {
		paths[i] = op.Path
	}
	return s.write(ns, func(current, base map[string]any, schema *schemastery.Schema) (map[string]any, error) {
		value := current
		for _, op := range ops {
			var err error
			if op.Op == "set" {
				value, err = applyPathOp(value, op, schema)
				if err != nil {
					return nil, err
				}
				continue
			}
			var parent any = value
			parentDefined := true
			for _, key := range op.Path[:max(len(op.Path)-1, 0)] {
				parent, parentDefined = member(parent, key, false)
			}
			if _, isArray := parent.([]any); parentDefined && isArray {
				if value, err = applyPathOp(value, op, schema); err != nil {
					return nil, err
				}
				continue
			}
			var inherited any = base
			inheritedDefined := true
			for _, key := range op.Path {
				inherited, inheritedDefined = member(inherited, key, true)
			}
			next := op
			if inheritedDefined {
				next = SettingsPathOp{Op: "set", Path: op.Path, Value: inherited}
			}
			if value, err = applyPathOp(value, next, schema); err != nil {
				return nil, err
			}
		}
		return value, nil
	}, expectedRevision, paths)
}

type changeFunc func(current, base map[string]any, schema *schemastery.Schema) (map[string]any, error)

func (s *SettingsForms) write(ns string, change changeFunc, expected *int, paths [][]string) error {
	editor, err := s.editor()
	if err != nil {
		return err
	}
	var entry *loader.Entry
	for _, row := range editor.Entries() {
		if row.LocalID() == ns {
			entry = row
			break
		}
	}
	var schema *schemastery.Schema
	if entry != nil {
		schema = s.schema(entry)
	}
	if entry == nil || schema == nil {
		return fmt.Errorf("No configurable plugin entry %q", ns)
	}
	form := VolatileForm(schema)
	if form == nil {
		return fmt.Errorf("Plugin entry %q has no volatile fields", ns)
	}
	for _, path := range paths {
		if len(path) > 0 && !IsVolatilePath(schema, path) {
			return fmt.Errorf("Config field %q is not volatile", strings.Join(path, "."))
		}
	}
	err = editor.EditChecked(entry, func(raw, inherited map[string]any) (map[string]any, error) {
		descriptors, err := s.Describe(SettingsDescribeOptions{})
		if err != nil {
			return nil, err
		}
		var descriptor *SettingsDescriptor
		for i := range descriptors {
			if descriptors[i].NS == ns {
				descriptor = &descriptors[i]
				break
			}
		}
		if descriptor == nil {
			return nil, fmt.Errorf("Plugin entry %q is no longer configurable", ns)
		}
		if expected != nil && descriptor.Revision != *expected {
			return nil, &SettingsConflictError{NS: ns, Expected: *expected, Actual: descriptor.Revision}
		}
		// The write path diffs plain maps: member order is not part of a
		// settings mutation, so an ordered projection is flattened first.
		current, _ := PlainConfig(ProjectForm(form, raw)).(map[string]any)
		base, _ := PlainConfig(ProjectForm(form, inherited)).(map[string]any)
		changed, err := change(current, base, schema)
		if err != nil {
			return nil, err
		}
		next, err := cloneJSONShaped(changed)
		if err != nil {
			return nil, err
		}
		if err := validatePaths(schema, next, form, nil); err != nil {
			return nil, err
		}
		return mergeLayers(strip(schema, raw, form, nil), next).(map[string]any), nil
	})
	if err != nil {
		return err
	}
	_, err = s.Describe(SettingsDescribeOptions{})
	return err
}

func validatePaths(schema *schemastery.Schema, value map[string]any, node *schemastery.Schema, path []string) error {
	for _, key := range sortedKeys(value) {
		child := value[key]
		target := appendPath(path, key)
		if IsVolatilePath(schema, target) {
			continue
		}
		field := node.Dict[key]
		if m, ok := child.(map[string]any); ok && field != nil {
			if err := validatePaths(schema, m, field, target); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("Config field %q is not volatile", strings.Join(target, "."))
	}
	return nil
}

func strip(schema *schemastery.Schema, value map[string]any, node *schemastery.Schema, path []string) map[string]any {
	if IsVolatilePath(schema, path) {
		return map[string]any{}
	}
	result := make(map[string]any, len(value))
	for key, item := range value {
		result[key] = item
	}
	for _, key := range node.DictKeys {
		target := appendPath(path, key)
		if IsVolatilePath(schema, target) {
			delete(result, key)
		} else if m, ok := result[key].(map[string]any); ok {
			result[key] = strip(schema, m, node.Dict[key], target)
		}
	}
	return result
}

// member reads one member of a plain object or array; own limits the read
// to own properties (array indexes inside the array).
func member(node any, key string, _ bool) (any, bool) {
	switch v := node.(type) {
	case map[string]any:
		value, ok := v[key]
		return value, ok
	case []any:
		index, err := strconv.Atoi(key)
		if err != nil || index < 0 || index >= len(v) || strconv.Itoa(index) != key {
			return nil, false
		}
		return v[index], true
	}
	return nil, false
}

var arrayIndex = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

// applyPathOp applies one path op to a detached section, returning the next
// section.
func applyPathOp(section map[string]any, op SettingsPathOp, schema *schemastery.Schema) (map[string]any, error) {
	var edit func(input any, defined bool, path []string, node *schemastery.Schema) (any, bool, error)
	edit = func(input any, defined bool, path []string, node *schemastery.Schema) (any, bool, error) {
		if len(path) == 0 {
			if op.Op == "set" {
				return op.Value, true, nil
			}
			return nil, false, nil
		}
		head, rest := path[0], path[1:]
		value := input
		if !defined && node != nil {
			value, _ = node.Meta().Get("default")
		}
		if list, ok := value.([]any); ok {
			index, _ := strconv.Atoi(head)
			if !arrayIndex.MatchString(head) || index > len(list) || index == len(list) && (len(rest) > 0 || op.Op == "unset") {
				return nil, false, fmt.Errorf("Config array index %q is out of range", head)
			}
			result := append([]any(nil), list...)
			if len(rest) == 0 && op.Op == "unset" {
				return append(result[:index], result[index+1:]...), true, nil
			}
			var childNode *schemastery.Schema
			if node != nil {
				childNode = node.Inner
			}
			var current any
			currentDefined := index < len(list)
			if currentDefined {
				current = list[index]
			}
			child, _, err := edit(current, currentDefined, rest, childNode)
			if err != nil {
				return nil, false, err
			}
			if index == len(result) {
				result = append(result, child)
			} else {
				result[index] = child
			}
			return result, true, nil
		}
		result := map[string]any{}
		if m, ok := value.(map[string]any); ok {
			for key, item := range m {
				result[key] = item
			}
		}
		var childNode *schemastery.Schema
		if node != nil {
			childNode = node.Dict[head]
			if childNode == nil {
				childNode = node.Inner
			}
		}
		current, present := result[head]
		child, childDefined, err := edit(current, present, rest, childNode)
		if err != nil {
			return nil, false, err
		}
		if childDefined {
			result[head] = child
		} else {
			delete(result, head)
		}
		return result, true, nil
	}
	result, _, err := edit(section, true, op.Path, schema)
	if err != nil {
		return nil, err
	}
	m, ok := result.(map[string]any)
	if !ok {
		return nil, errors.New("Config root must be a plain object")
	}
	return m, nil
}

// mergeLayers layers over onto under: plain objects merge recursively,
// every other value (arrays included) replaces the lower layer wholesale.
func mergeLayers(under, over any) any {
	u, uok := under.(map[string]any)
	o, ook := over.(map[string]any)
	if !uok || !ook {
		return over
	}
	merged := make(map[string]any, len(u)+len(o))
	for key, value := range u {
		merged[key] = value
	}
	for key, value := range o {
		if existing, ok := merged[key]; ok {
			merged[key] = mergeLayers(existing, value)
		} else {
			merged[key] = value
		}
	}
	return merged
}

// cloneJSONShaped detaches and validates one write input before
// persistence: only JSON data may reach a provider document. Go integers are
// normalized to float64.
func cloneJSONShaped(root any) (map[string]any, error) {
	reject := func(label, path string) error { return fmt.Errorf("Config %s contains %s", path, label) }
	m, ok := root.(map[string]any)
	if !ok {
		return nil, reject("a non-plain root", "$")
	}
	visiting := map[uintptr]bool{}
	var clone func(value any, path string) (any, error)
	clone = func(value any, path string) (any, error) {
		switch v := value.(type) {
		case nil, string, bool:
			return v, nil
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, reject("a non-finite number", path)
			}
			return v, nil
		case float32:
			return clone(float64(v), path)
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			return reflect.ValueOf(v).Convert(reflect.TypeFor[float64]()).Interface(), nil
		case []any:
			pointer := reflect.ValueOf(v).Pointer()
			if len(v) > 0 && visiting[pointer] {
				return nil, reject("a circular reference", path)
			}
			visiting[pointer] = true
			out := make([]any, len(v))
			for i, item := range v {
				cloned, err := clone(item, path+"["+strconv.Itoa(i)+"]")
				if err != nil {
					return nil, err
				}
				out[i] = cloned
			}
			delete(visiting, pointer)
			return out, nil
		case map[string]any:
			pointer := reflect.ValueOf(v).Pointer()
			if visiting[pointer] {
				return nil, reject("a circular reference", path)
			}
			visiting[pointer] = true
			out := make(map[string]any, len(v))
			for key, item := range v {
				cloned, err := clone(item, path+"."+key)
				if err != nil {
					return nil, err
				}
				out[key] = cloned
			}
			delete(visiting, pointer)
			return out, nil
		}
		return nil, reject(describeRejected(value), path)
	}
	out, err := clone(m, "$")
	if err != nil {
		return nil, err
	}
	return out.(map[string]any), nil
}

// describeRejected labels a value lossless JSON cannot represent.
func describeRejected(value any) string {
	t := reflect.TypeOf(value)
	switch t.Kind() {
	case reflect.Func:
		return "a function"
	case reflect.Struct, reflect.Pointer, reflect.Map, reflect.Slice, reflect.Array:
		name := t.Name()
		if t.Kind() == reflect.Pointer {
			name = t.Elem().Name()
		}
		if name == "" {
			return "a non-plain object"
		}
		return "a " + name
	}
	return "a " + t.Kind().String()
}
