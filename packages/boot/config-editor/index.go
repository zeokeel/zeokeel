// Port of DSH packages/boot/config-editor/src/index.ts.
//
// Profile-owned configuration edits, serialized with Loader hot reload.

package configeditor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/eemeliyaml"
	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ServiceName is the Cordis service key (`ctx.configEditor`).
const ServiceName = "configEditor"

// Key resolves the config editor.
var Key = cordis.NewServiceKey[*ConfigEditor](ServiceName)

// binName is the diagnostic prefix DSH passes to app-boot.
const binName = "dsh"

// Exclusive is the host HMR service's serialization (DSH `ctx.Get('hmr')
// .runExclusive`); the `hmr` service is optional.
type Exclusive interface {
	RunExclusive(run func() error) error
}

// Plugin mounts the ConfigEditor service.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "ConfigEditor" }

// Inject implements cordis.PluginInjector (DSH `static inject`).
func (*Plugin) Inject() []string { return []string{"loader", "profileContext"} }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	editor := &ConfigEditor{ctx: ctx}
	_, err := ctx.Provide(Key, editor)
	return err
}

// ConfigEditor persists complete raw configs and profile rows, and applies
// them through the normal Loader path.
type ConfigEditor struct {
	ctx cordis.Context
}

func (e *ConfigEditor) loader() *loader.Loader {
	l, _ := e.ctx.Get(loader.ServiceKey)
	return l
}

func (e *ConfigEditor) profile() *appboot.ProfileContext {
	p, _ := e.ctx.Get(appboot.ProfileContextKey)
	return p
}

// DocumentPath is the profile patch edited by this service.
func (e *ConfigEditor) DocumentPath() string { return e.profile().PatchPath }

// Entries are the addressable profile rows: entries of the root Include's
// tree with unique profile patch ids (nested Includes own their configuration).
func (e *ConfigEditor) Entries() []*loader.Entry {
	l := e.loader()
	if l == nil {
		// A describe pass can run while the composition is still half-mounted:
		// the settings forms schedule one from activation, before this service
		// is guaranteed. No Loader means no addressable rows.
		return nil
	}
	var candidates []*loader.Entry
	counts := map[string]int{}
	for _, entry := range l.Entries() {
		parent := entry.Parent()
		if parent == nil || parent.Tree == nil || parent.Tree.Owner() == nil || parent.Tree.Owner().LocalID() != appboot.RootIncludeID {
			continue
		}
		candidates = append(candidates, entry)
		counts[entry.LocalID()]++
	}
	out := make([]*loader.Entry, 0, len(candidates))
	for _, entry := range candidates {
		if counts[entry.LocalID()] == 1 {
			out = append(out, entry)
		}
	}
	return out
}

func (e *ConfigEditor) includes(entry *loader.Entry) bool {
	for _, candidate := range e.Entries() {
		if candidate == entry {
			return true
		}
	}
	return false
}

// Row is one active entry with its detached layer values.
type Row struct {
	Entry *loader.Entry
	// Inherited is the config the layers below the profile patch compose. It is
	// an `any` so an ordered config object keeps the member order the layers
	// were written with (D12); a plain Go map stays a map.
	Inherited any
	// Override is the profile patch's own config for the row (same shape rule).
	Override any
	// Inserted marks a row an `insert` item of the profile patch lists
	// directly; Remove accepts only such a row.
	Inserted bool
}

func flatten(rows []loader.EntryOptions) []loader.EntryOptions {
	var out []loader.EntryOptions
	for _, row := range rows {
		out = append(out, row)
		if row.IsGroup() {
			if list, ok := loader.AsSlice(row.Config()); ok {
				var children []loader.EntryOptions
				for _, child := range list {
					if m, ok := loader.AsMap(child); ok {
						children = append(children, loader.EntryOptions(m))
					}
				}
				out = append(out, flatten(children)...)
			}
		}
	}
	return out
}

// configValue keeps the config as the layers wrote it: an ordered object stays
// ordered (a `!!js` member keeps its marker), a plain map stays a map.
func configValue(value any) any {
	if expr, ok := jsExpr(value); ok {
		return map[string]any{"__jsExpr": expr}
	}
	switch v := value.(type) {
	case nil:
		return map[string]any{}
	case *sf.Object:
		if v == nil {
			return map[string]any{}
		}
		out := sf.NewObject()
		v.Range(func(key string, item sf.Value) bool {
			if converted, ok := sf.FromPlain(configValue(item)); ok {
				out.Set(key, converted)
			}
			return true
		})
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = configValue(item)
		}
		return out
	case loader.EntryOptions:
		return configValue(map[string]any(v))
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = configValue(item)
		}
		return out
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return value
}

func configMap(value any) map[string]any {
	if m, ok := plainJS(value).(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func layerPatches(loaded *appboot.Profile, own []include.PatchOptions) [][]include.PatchOptions {
	var layers [][]include.PatchOptions
	for _, layer := range loaded.Layers {
		layers = append(layers, layer.Patches)
	}
	return append(layers, own)
}

func (e *ConfigEditor) loadProfile() (*appboot.Profile, error) {
	profile := e.profile()
	return appboot.LoadProfileDirectory(binName, profile.Dir, profile.Options)
}

func insertRows(patch include.PatchOptions) ([]any, bool) {
	value, ok := patch["insert"]
	if !ok || value == nil {
		return nil, false
	}
	list, _ := loader.AsSlice(value)
	return list, true
}

// rootTree is the Include tree the profile rows are addressed in (nil when the
// root Include is not mounted).
func (e *ConfigEditor) rootTree() *loader.EntryTree {
	l := e.loader()
	if l == nil {
		return nil
	}
	for _, entry := range l.Entries() {
		if entry.LocalID() == appboot.RootIncludeID {
			return entry.Subtree()
		}
	}
	return nil
}

// Configuration reads inherited and explicit profile values for the active
// entries.
//
// The rows come from the live Include tree, which a file-driven reconcile
// replaces entry by entry (`root.Update` removes then creates). DSH reconciles
// in the microtask queue, so no reader can observe a half-applied tree; a Go
// reconcile runs on a worker goroutine, so this snapshot takes the tree's
// mutation lock. Without it, a describe pass that falls inside the reconcile
// sees the profile entries vanish and treats them as removed (a settings
// revision bump, see settings.Describe), which realigns this port with DSH's
// atomic observation.
func (e *ConfigEditor) Configuration() ([]Row, error) {
	if tree := e.rootTree(); tree != nil {
		tree.Mutation().Lock()
		defer tree.Mutation().Unlock()
	}
	loaded, err := e.loadProfile()
	if err != nil {
		return nil, err
	}
	entries := e.Entries()
	// An own config key can replace inherited config even when its value is undefined.
	overridden := map[string]bool{}
	inserted := map[string]bool{}
	for _, patch := range loaded.Patches {
		rows, isInsert := insertRows(patch)
		if !isInsert {
			if _, has := patch["config"]; has {
				overridden[loader.EntryOptions(patch).ID()] = true
			}
			continue
		}
		for _, row := range rows {
			if m, ok := loader.AsMap(row); ok {
				inserted[loader.EntryOptions(m).ID()] = true
			}
		}
	}
	composed := map[string]loader.EntryOptions{}
	for _, entry := range entries {
		if !overridden[entry.LocalID()] {
			for _, row := range flatten(appboot.ComposeEntries(layerPatches(loaded, loaded.Patches), nil)) {
				if _, ok := composed[row.ID()]; !ok {
					composed[row.ID()] = row
				}
			}
			break
		}
	}
	out := make([]Row, 0, len(entries))
	for _, entry := range entries {
		id := entry.LocalID()
		row := Row{Entry: entry, Inserted: inserted[id], Override: map[string]any{}}
		if overridden[id] {
			row.Inherited = inherited(id, loaded)
		} else {
			row.Inherited = configValue(composed[id].Config())
		}
		for i := len(loaded.Patches) - 1; i >= 0; i-- {
			patch := loader.EntryOptions(loaded.Patches[i])
			if patch.ID() == id && patch["config"] != nil {
				row.Override = configValue(patch["config"])
				break
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// inherited is the row's config composed without the profile patch's own
// config for it.
func inherited(id string, loaded *appboot.Profile) any {
	patches := make([]include.PatchOptions, len(loaded.Patches))
	for i, patch := range loaded.Patches {
		if _, isInsert := insertRows(patch); loader.EntryOptions(patch).ID() != id || isInsert {
			patches[i] = patch
			continue
		}
		rest := include.PatchOptions{}
		for key, value := range patch {
			if key != "config" {
				rest[key] = value
			}
		}
		patches[i] = rest
	}
	for _, row := range flatten(appboot.ComposeEntries(layerPatches(loaded, patches), nil)) {
		if row.ID() == id {
			return configValue(row.Config())
		}
	}
	return map[string]any{}
}

// Change derives a raw config from the current entry config and its
// inherited layer.
type Change func(current, inherited map[string]any) map[string]any

// Edit validates, persists, and reconciles a plugin's next config; ordinary
// fields keep normal lifecycle rules.
func (e *ConfigEditor) Edit(entry *loader.Entry, change Change) error {
	return e.replaceConfig(entry, unchecked(change), true)
}

// CheckedChange is a Change that may refuse the edit (DSH's `edit` callback
// may throw); its error is returned before anything is written.
type CheckedChange func(current, inherited map[string]any) (map[string]any, error)

// EditChecked is Edit with a change that may refuse the edit.
func (e *ConfigEditor) EditChecked(entry *loader.Entry, change CheckedChange) error {
	return e.replaceConfig(entry, change, true)
}

func unchecked(change Change) CheckedChange {
	return func(current, inherited map[string]any) (map[string]any, error) {
		return change(current, inherited), nil
	}
}

// EditRow persists and reconciles a row's next config whether or not its
// plugin runs. An active plugin validates the config as Edit requires; a row
// that is switched off or failed stores the config as given; a row that is
// switched on must be active after the reconciliation.
func (e *ConfigEditor) EditRow(entry *loader.Entry, change Change) error {
	return e.replaceConfig(entry, unchecked(change), false)
}

// EditRowChecked is EditRow with a change that may refuse the edit; its error
// is returned before anything is written (DSH `editRow`'s callback may throw).
func (e *ConfigEditor) EditRowChecked(entry *loader.Entry, change CheckedChange) error {
	return e.replaceConfig(entry, change, false)
}

// InsertRow is a row Insert adds: its id, plugin module name, and complete
// raw config.
type InsertRow struct {
	ID     string
	Name   string
	Config map[string]any
}

// Insert adds a row at the end of the profile patch, where no existing
// profile patch item applies to it, and starts it.
func (e *ConfigEditor) Insert(row InsertRow) error {
	return e.exclusive(func() error {
		beforePatches, err := appboot.ReadProfilePatches(binName, e.profile(), nil)
		if err != nil {
			return err
		}
		if _, err := e.reconcile(beforePatches, nil); err != nil {
			return err
		}
		for _, existing := range flatten(appboot.ComposeEntries([][]include.PatchOptions{beforePatches}, nil)) {
			if existing.ID() == row.ID {
				return fmt.Errorf("Configuration entry %q already exists", row.ID)
			}
		}
		config := row.Config
		if config == nil {
			config = map[string]any{}
		}
		return e.commit(beforePatches, map[string]map[string]any{row.ID: config}, func(document *patchDocument) error {
			node := createNode(orderedMap{{"id", row.ID}, {"name", row.Name}, {"config", config}})
			if n := len(document.items); n > 0 {
				last := document.items[n-1]
				if m, ok := mapOf(last.model); ok && !m.Has("id") {
					if list, ok := m.Get("insert").(*eemeliyaml.Seq); ok {
						list.Items = append(list.Items, node)
						last.dirty = true
						return nil
					}
				}
			}
			document.add(&eemeliyaml.Map{Items: []*eemeliyaml.Pair{{Key: &eemeliyaml.Scalar{Value: "insert"}, Value: &eemeliyaml.Seq{Items: []eemeliyaml.Node{node}}}}})
			return nil
		})
	})
}

// Remove removes a row that an `insert` item of the profile patch lists
// directly, together with the profile patch's override items for that row.
func (e *ConfigEditor) Remove(entry *loader.Entry) error {
	return e.exclusive(func() error {
		beforePatches, err := e.synchronize(entry)
		if err != nil {
			return err
		}
		id := entry.LocalID()
		return e.commit(beforePatches, nil, func(document *patchDocument) error {
			inserted := false
			for index := len(document.items) - 1; index >= 0; index-- {
				item := document.items[index]
				m, isMap := mapOf(item.model)
				if !isMap {
					continue
				}
				if list, ok := m.Get("insert").(*eemeliyaml.Seq); ok {
					position := -1
					for i, row := range list.Items {
						if rm, ok := mapOf(row); ok {
							if value, ok := stringValue(rm.Get("id")); ok && value == id {
								position = i
								break
							}
						}
					}
					if position < 0 {
						continue
					}
					inserted = true
					list.Items = append(list.Items[:position:position], list.Items[position+1:]...)
					item.dirty = true
					if len(list.Items) == 0 {
						document.deleteItem(index)
					}
				} else if value, ok := stringValue(m.Get("id")); ok && value == id {
					document.deleteItem(index)
				}
			}
			if !inserted {
				return fmt.Errorf("Configuration entry %q is not a row this profile adds", id)
			}
			return nil
		})
	})
}

func (e *ConfigEditor) replaceConfig(entry *loader.Entry, change CheckedChange, requireActive bool) error {
	return e.exclusive(func() error {
		if requireActive && entry.Fiber() == nil {
			return errors.New("Configuration entry is no longer available")
		}
		beforePatches, err := e.synchronize(entry)
		if err != nil {
			return err
		}
		id := entry.LocalID()
		current := configMap(entry.Config())
		loaded, err := e.loadProfile()
		if err != nil {
			return err
		}
		// The change callback diffs plain maps: member order is not part of a
		// config edit, so an ordered inherited layer is flattened here.
		base, _ := plainJS(inherited(id, loaded)).(map[string]any)
		if base == nil {
			base = map[string]any{}
		}
		next, err := change(current, base)
		if err != nil {
			return err
		}
		if next == nil {
			next = map[string]any{}
		}
		fiber := entry.Fiber()
		if fiber != nil && fiber.State() == cordis.Active {
			if err := e.resolveConfig(entry, fiber, next); err != nil {
				return err
			}
		} else if requireActive {
			return errors.New("Configuration plugin is no longer active")
		}
		name := entry.Name()
		// The document keeps the member order the layers were written with: the
		// change callback works on plain maps, so the ordered inherited layer
		// supplies the order and schema-added members follow it (D12).
		orderTemplate := entry.Config()
		if orderTemplate == nil {
			orderTemplate = inherited(id, loaded)
		}
		orderedNext := loader.RestoreConfigOrder(orderTemplate, next)
		return e.commit(beforePatches, map[string]map[string]any{id: next}, func(document *patchDocument) error {
			matches := func(m *eemeliyaml.Map) bool {
				value, ok := stringValue(m.Get("id"))
				return ok && value == id && !m.Has("insert")
			}
			index := -1
			for i := len(document.items) - 1; i >= 0; i-- {
				m, ok := mapOf(document.items[i].model)
				if !ok || !matches(m) {
					continue
				}
				if m.Has("name") {
					if value, ok := stringValue(m.Get("name")); !ok || value != name {
						continue
					}
				}
				index = i
				break
			}
			if loader.DeepEqual(plainJS(next), plainJS(base)) {
				for i := len(document.items) - 1; i >= 0; i-- {
					item := document.items[i]
					m, ok := mapOf(item.model)
					if !ok || !matches(m) {
						continue
					}
					m.Delete("config")
					item.dirty = true
					kept := 0
					if m.Has("id") {
						kept++
					}
					if m.Has("name") {
						kept++
					}
					if len(m.Items) == kept {
						document.deleteItem(i)
					}
				}
			} else if index < 0 {
				document.add(createNode(orderedMap{{"id", id}, {"name", name}, {"config", orderedNext}}))
			} else {
				item := document.items[index]
				item.model.(*eemeliyaml.Map).Set("config", createNode(orderedNext))
				item.dirty = true
			}
			return nil
		})
	})
}

// resolveConfig is DSH `fiber.resolveConfig(next)`: the running plugin's
// schema validates the interpolated config without applying it.
func (e *ConfigEditor) resolveConfig(entry *loader.Entry, fiber *cordis.Fiber, next map[string]any) error {
	l := e.loader()
	name := entry.Name()
	var factory registry.Factory
	var ok bool
	if rest, builtin := cutPrefix(name, "cordis:"); builtin {
		factory, ok = l.Builtins[rest]
	} else {
		factory, ok = registry.Lookup(name)
	}
	if !ok {
		return nil
	}
	plugin := factory()
	env := l.Env()
	if fiberCtx, ok := fiber.Context(); ok {
		env.Service = func(name string) (any, bool) { return fiberCtx.GetNamed(name) }
	}
	if env.HomePath == nil {
		env.HomePath = func(segments ...string) (string, error) {
			return filepath.Join(append([]string{e.profile().Home}, segments...)...), nil
		}
	}
	resolved, err := loader.Interpolate(&env, toLoaderValue(next))
	if err != nil {
		return err
	}
	if schemaful, ok := plugin.(cordis.PluginConfigSchema); ok && schemaful.ConfigSchema() != nil {
		if _, err := schemaful.ConfigSchema().Validate(resolved); err != nil {
			return err
		}
	}
	// DSH's `fiber.resolveConfig` runs the plugin's `internal/config` hooks last;
	// a hook rejection fails the write before the profile is committed.
	return entry.CheckConfigCandidate(resolved)
}

func cutPrefix(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):], true
	}
	return s, false
}

// toLoaderValue turns DSH's `{ __jsExpr }` objects into the Loader's JsExpr.
func toLoaderValue(value any) any {
	if expr, ok := jsExpr(value); ok {
		return loader.JsExpr{Expr: expr}
	}
	switch v := value.(type) {
	case map[string]any:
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

// exclusive runs one profile write under the profile lock, alone with
// respect to hot reloads.
func (e *ConfigEditor) exclusive(run func() error) error {
	locked := func() error {
		_, err := atomicwrite.WithFileLock(context.Background(), filepath.Join(e.profile().Dir, "package.json"), func() (struct{}, error) {
			return struct{}{}, run()
		}, atomicwrite.FileLockOptions{})
		return err
	}
	if service, ok := e.ctx.GetNamed("hmr"); ok {
		if hmr, ok := any(service).(Exclusive); ok {
			return hmr.RunExclusive(locked)
		}
	}
	return locked()
}

// synchronize reconciles the Loader with the patch files as they are; entry
// must exist before and after. It returns the composed patches a rejected
// write restores.
func (e *ConfigEditor) synchronize(entry *loader.Entry) ([]include.PatchOptions, error) {
	if !e.includes(entry) {
		return nil, errors.New("Configuration entry is no longer available")
	}
	patches, err := appboot.ReadProfilePatches(binName, e.profile(), nil)
	if err != nil {
		return nil, err
	}
	if _, err := e.reconcile(patches, nil); err != nil {
		return nil, err
	}
	if !e.includes(entry) {
		return nil, errors.New("Configuration entry changed during reload")
	}
	return patches, nil
}

// reconcile applies a complete patch list to the running Loader tree; a row
// in requiredIDs that is switched on must be active afterwards.
func (e *ConfigEditor) reconcile(patches []include.PatchOptions, requiredIDs []string) ([]string, error) {
	return appboot.ReconcileProfilePatches(e.loader(), patches, binName, requiredIDs)
}

// commit rewrites the profile patch, refuses a config that a higher layer
// overrides, and reconciles the Loader. After a rejected reconciliation the
// file has its prior content, the Loader is reconciled with the prior
// patches, and the caller receives the rejection of its own write; a second
// rejection is logged as a warning.
func (e *ConfigEditor) commit(beforePatches []include.PatchOptions, expected map[string]map[string]any, rewrite func(*patchDocument) error) error {
	path := e.DocumentPath()
	data, err := os.ReadFile(path)
	before := string(data)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		before = "[]\n"
	}
	document, err := parsePatchDocument(before)
	if err != nil {
		return err
	}
	if err := rewrite(document); err != nil {
		return err
	}
	text := document.String()
	own, err := include.ParsePatchList(path, text)
	if err != nil {
		return err
	}
	profile := e.profile()
	loaded, err := e.loadProfile()
	if err != nil {
		return err
	}
	next := *loaded
	next.Patches = own
	patches, err := appboot.ReadProfilePatches(binName, profile, &next)
	if err != nil {
		return err
	}
	effective := flatten(appboot.ComposeEntries([][]include.PatchOptions{patches}, nil))
	requiredIDs := make([]string, 0, len(expected))
	for id, config := range expected {
		requiredIDs = append(requiredIDs, id)
		var got any = map[string]any{}
		for _, row := range effective {
			if row.ID() == id {
				if row.Config() != nil {
					got = row.Config()
				}
				break
			}
		}
		if !loader.DeepEqual(plainJS(got), plainJS(config)) {
			return fmt.Errorf("Configuration for %q is overridden by a home patch or command-line overlay", id)
		}
	}
	if err := atomicwrite.WriteFileAtomic(path, []byte(text), atomicwrite.WriteFileAtomicOptions{Mode: 0o600}); err != nil {
		return err
	}
	if _, err := e.reconcile(patches, requiredIDs); err != nil {
		if writeErr := atomicwrite.WriteFileAtomic(path, []byte(before), atomicwrite.WriteFileAtomicOptions{Mode: 0o600}); writeErr != nil {
			return writeErr
		}
		// A row that already failed before the write fails again under the
		// prior patches; the caller needs the rejection of its own write.
		if _, restoreErr := e.reconcile(beforePatches, nil); restoreErr != nil {
			e.ctx.Logger().Warn("Prior profile patches did not reconcile after a rejected write", map[string]any{"error": restoreErr.Error()})
		}
		return err
	}
	return nil
}
