// Port of DSH packages/experimental/client-ui-connectors/src/index.ts.
//
// Host half of Connectors: the `connectors` service, present while the
// Connectors bundle is enabled. Its Remote streams the MCP server rows of the
// profile's composition and saves, removes, or switches one as a single Host
// operation; while the MCP account service runs, it shows the account of each
// OAuth server row that is on.

package clientuiconnectors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	mcpaccount "github.com/zeokeel/zeokeel/packages/mcp/mcp-account"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// ServiceName is the DSH service name: the Connectors tab's custom MCP
// servers, present while the Connectors bundle is enabled.
const ServiceName = "connectors"

// Key is the `connectors` service key.
var Key = cordis.NewServiceKey[*Connectors](ServiceName)

// serverRow is the module name of the MCP manager's server row plugin.
const serverRow = mcpmanager.ServerRowPackageName

// The refusal messages a change names.
const (
	messageUnavailable = "custom MCP servers need the profile configuration editor, the plugin manager, credentials, and the MCP manager"
	messageNotEditable = "the server row cannot be edited: it is gone, the form cannot read it, or the draft renames it"
)

// RowEntry is the Loader entry of one row as the service reads it.
type RowEntry interface {
	// ID is the full Loader entry id, which the plugin manager switches.
	ID() string
	// LocalID is the row id (`options.id`).
	LocalID() string
	// Name is the row's module (`options.name`).
	Name() string
	// Config is the row's raw config.
	Config() any
	// DisabledState is whether the row is switched off; an error is a
	// `disabled` expression that throws.
	DisabledState() (bool, error)
	// Await waits until the row's lifecycle work is over and returns the
	// failure of a row that did not start; nil without a fiber.
	Await() error
	// Running reports whether the row's fiber is active.
	Running() bool
}

// EditorRow is one row of the profile's composition.
type EditorRow struct {
	Entry RowEntry
	// Inserted marks a row an `insert` item of the profile patch lists.
	Inserted bool
}

// Editor is the part of `configEditor` the service uses.
type Editor interface {
	// Rows lists every row of the profile's composition.
	Rows() ([]EditorRow, error)
	// EditRow replaces one row's config whether or not it runs; change may refuse.
	EditRow(entry RowEntry, change func(current map[string]any) (map[string]any, error)) error
	// Insert adds a row to the profile patch.
	Insert(row configeditor.InsertRow) error
	// Remove deletes a row the profile patch adds, with its overrides.
	Remove(entry RowEntry) error
}

// PluginSwitch is the part of `pluginManager` the service uses.
type PluginSwitch interface {
	SetPluginEnabled(id pluginmanager.PluginEntryID, enabled bool) (pluginmanager.ChangeResult, error)
}

// CredentialStore is the part of `credentials` the service uses.
type CredentialStore interface {
	Set(ref credentials.CredentialRef, value string) error
	Unset(ref credentials.CredentialRef) error
	DeleteRecord(key credentials.CredentialKey) error
}

// ServerManager is the part of `mcpManager` the service uses.
type ServerManager interface {
	SignOut(name string) error
	List() []mcpmanager.McpManagedServerView
}

// AccountRegistry is the part of `mcpAccounts` the service uses.
type AccountRegistry interface {
	Register(registration mcpaccount.McpAccountRegistration) (func(), error)
}

// loaderRow is a RowEntry over a real Loader entry.
type loaderRow struct{ entry *loader.Entry }

func (r loaderRow) ID() string                   { return r.entry.ID() }
func (r loaderRow) LocalID() string              { return r.entry.LocalID() }
func (r loaderRow) Name() string                 { return r.entry.Name() }
func (r loaderRow) Config() any                  { return r.entry.Config() }
func (r loaderRow) DisabledState() (bool, error) { return r.entry.DisabledState() }
func (r loaderRow) Running() bool                { return r.entry.Active() }
func (r loaderRow) Await() error {
	fiber := r.entry.Fiber()
	if fiber == nil {
		return nil
	}
	if err := fiber.AwaitSettled(); err != nil {
		if cause := r.entry.ActivationError(); cause != nil {
			return cause
		}
		return err
	}
	return nil
}

// editorAdapter is the Editor over the real configuration editor.
type editorAdapter struct{ editor *configeditor.ConfigEditor }

func (a editorAdapter) Rows() ([]EditorRow, error) {
	rows, err := a.editor.Configuration()
	if err != nil {
		return nil, err
	}
	out := make([]EditorRow, len(rows))
	for i, row := range rows {
		out[i] = EditorRow{Entry: loaderRow{row.Entry}, Inserted: row.Inserted}
	}
	return out, nil
}

func entryOf(entry RowEntry) (*loader.Entry, error) {
	row, ok := entry.(loaderRow)
	if !ok {
		return nil, errors.New("connectors: the row is not a Loader entry")
	}
	return row.entry, nil
}

func (a editorAdapter) EditRow(entry RowEntry, change func(map[string]any) (map[string]any, error)) error {
	target, err := entryOf(entry)
	if err != nil {
		return err
	}
	return a.editor.EditRowChecked(target, func(current, _ map[string]any) (map[string]any, error) { return change(current) })
}

func (a editorAdapter) Insert(row configeditor.InsertRow) error { return a.editor.Insert(row) }

func (a editorAdapter) Remove(entry RowEntry) error {
	target, err := entryOf(entry)
	if err != nil {
		return err
	}
	return a.editor.Remove(target)
}

// editorOf is the Editor a provided `configEditor` value offers.
func editorOf(value any) (Editor, bool) {
	switch editor := value.(type) {
	case *configeditor.ConfigEditor:
		if editor != nil {
			return editorAdapter{editor}, true
		}
	case Editor:
		return editor, editor != nil
	}
	return nil, false
}

// named is the service a context provides under name, asserted to T.
func named[T any](ctx cordis.Context, name string) (T, bool) {
	var zero T
	value, ok := ctx.GetNamed(name)
	if !ok || value == nil {
		return zero, false
	}
	typed, ok := value.(T)
	return typed, ok
}

// serverRowOf is one MCP server row as the list and a change read it.
type serverRowOf struct {
	entry RowEntry
	// config is the row's config when it is a map, whether or not the form can edit it.
	config map[string]any
	view   CustomServerView
}

// services are the services the custom servers need.
type services struct {
	editor      Editor
	plugins     PluginSwitch
	credentials CredentialStore
	manager     ServerManager
}

// change is the services and server rows one change works with, read at the
// revision the caller named.
type change struct {
	services
	rows []*serverRowOf
}

// recordOf reads a config object for key lookups: an ordered session-format
// object (a row config read from a YAML/JSON file, D12) and a plain Go map read
// the same way, and a row's raw options are accepted too.
func recordOf(value any) map[string]any {
	if m, ok := sf.Members(value); ok {
		return m
	}
	if m, ok := value.(loader.EntryOptions); ok && m != nil {
		return m
	}
	return nil
}

func messageOf(err error) string { return err.Error() }

func refused(server, message string, cause error) *gateway.RemoteError {
	failure := gateway.NewRemoteError(CodeRefused, message, map[string]any{"server": server})
	failure.Cause = cause
	return failure
}

func conflict(server string, cause error) *gateway.RemoteError {
	failure := gateway.NewRemoteError(CodeConflict, "the server rows changed; read the servers again", map[string]any{"server": server})
	failure.Cause = cause
	return failure
}

// editable is the row's config when the form can edit it.
func editable(config map[string]any) map[string]any {
	if config == nil {
		return nil
	}
	if _, ok := config["serverName"].(string); !ok {
		return nil
	}
	if transport := config["transport"]; transport != "stdio" && transport != "streamable-http" {
		return nil
	}
	if HoldsExpression(config) {
		return nil
	}
	return config
}

// stateOf is whether a row is switched off, runs, or is switched on without
// running, with the reason it does not run.
func stateOf(entry RowEntry) (state, reason string) {
	// A `disabled` expression that throws leaves the row switched on and not
	// running, as app-boot reports it.
	disabled, err := entry.DisabledState()
	if err != nil {
		return StateFailed, messageOf(err)
	}
	if disabled {
		return StateOff, ""
	}
	if err := entry.Await(); err != nil {
		return StateFailed, messageOf(err)
	}
	if entry.Running() {
		return StateOn, ""
	}
	return StateFailed, "the server row is not running"
}

func readRow(row EditorRow) *serverRowOf {
	config := recordOf(row.Entry.Config())
	id := row.Entry.LocalID()
	name := id
	if serverName, ok := config["serverName"].(string); ok {
		name = serverName
	}
	state, reason := stateOf(row.Entry)
	return &serverRowOf{entry: row.Entry, config: config, view: CustomServerView{
		ID: id, Name: name, State: state, Error: reason, Raw: editable(config), Inherited: !row.Inserted,
	}}
}

// readRows reads every MCP server row of the profile's composition, including
// rows that are off and rows that did not start.
func readRows(editor Editor) ([]*serverRowOf, error) {
	rows, err := editor.Rows()
	if err != nil {
		return nil, err
	}
	matching := []EditorRow{}
	for _, row := range rows {
		if row.Entry.Name() == serverRow {
			matching = append(matching, row)
		}
	}
	// DSH reads the rows with Promise.all: every row's lifecycle work is awaited concurrently.
	out := make([]*serverRowOf, len(matching))
	var wait sync.WaitGroup
	for i, row := range matching {
		wait.Go(func() { out[i] = readRow(row) })
	}
	wait.Wait()
	return out, nil
}

// revisionOf is a digest of the rows' ids, configs, and switches, and of which
// rows the profile patch adds.
func revisionOf(rows []*serverRowOf) string {
	facts := make([]any, len(rows))
	for i, row := range rows {
		var config any
		if row.config != nil {
			config = row.config
		}
		facts[i] = []any{row.view.ID, config, row.view.State == StateOff, row.view.Inherited}
	}
	encoded, err := json.Marshal(facts)
	if err != nil {
		encoded = fmt.Appendf(nil, "%#v", facts)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// Connectors streams and changes the MCP server rows of the profile's
// composition for the Connectors tab, and shows the account of each OAuth
// server row that is on.
type Connectors struct {
	// host is the Host plugin context; the methods reach the other services through it.
	host cordis.Context

	mu       sync.Mutex
	watchers map[chan struct{}]struct{}
	tail     chan struct{}

	lifetime context.Context
	stop     context.CancelFunc
}

// newConnectors builds the service for the Host plugin context.
func newConnectors(ctx cordis.Context) *Connectors {
	lifetime, stop := context.WithCancel(context.Background())
	tail := make(chan struct{})
	close(tail)
	return &Connectors{host: ctx, watchers: map[chan struct{}]struct{}{}, tail: tail, lifetime: lifetime, stop: stop}
}

// Name implements the service's name.
func (*Connectors) Name() string { return ServiceName }

// WatchServers streams the MCP server rows: the rows of the profile's
// composition that load the MCP manager's server row plugin, including rows
// that are switched off and rows that did not start. A list follows every
// successful reload of the composition, every change the plugin manager
// reports, and every change made through this service. Each list carries the
// revision a change names, or says that the profile has no configuration
// editor, plugin manager, credentials, or MCP manager to keep custom servers
// with. The stream ends when signal ends or the plugin unloads.
func (c *Connectors) WatchServers(signal context.Context, yield func(CustomServersList) error) error {
	return c.ticks(signal, func() error {
		list, err := c.list()
		if err != nil {
			return err
		}
		return yield(list)
	})
}

// errStop ends a tick loop without an error.
var errStop = errors.New("connectors: stream ended")

// ticks runs tick once at subscription, then once after each wake, until
// signal or the service ends; wakes that arrive while tick runs make one more
// tick. A yield error from tick ends the loop quietly.
func (c *Connectors) ticks(signal context.Context, tick func() error) error {
	notify := make(chan struct{}, 1)
	c.mu.Lock()
	c.watchers[notify] = struct{}{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.watchers, notify)
		c.mu.Unlock()
	}()
	for {
		if signal.Err() != nil || c.lifetime.Err() != nil {
			return nil
		}
		if err := tick(); err != nil {
			if errors.Is(err, errStop) {
				return nil
			}
			return err
		}
		select {
		case <-notify:
		case <-signal.Done():
			return nil
		case <-c.lifetime.Done():
			return nil
		}
	}
}

// changed wakes every stream of this service.
func (c *Connectors) changed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for notify := range c.watchers {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
}

// serial runs one change after every earlier one, so each reads the rows the
// one before it left, and wakes the streams when it settles: a refused write
// can leave rows inactive, which no event reports.
func (c *Connectors) serial(run func() error) error {
	c.mu.Lock()
	previous := c.tail
	done := make(chan struct{})
	c.tail = done
	c.mu.Unlock()
	<-previous
	defer close(done)
	defer c.changed()
	return run()
}

func (c *Connectors) services() (services, bool) {
	editorValue, ok := c.host.GetNamed(configeditor.ServiceName)
	if !ok {
		return services{}, false
	}
	editor, ok := editorOf(editorValue)
	if !ok {
		return services{}, false
	}
	plugins, ok := named[PluginSwitch](c.host, pluginmanager.ServiceName)
	if !ok {
		return services{}, false
	}
	store, ok := named[CredentialStore](c.host, credentials.ServiceName)
	if !ok {
		return services{}, false
	}
	manager, ok := named[ServerManager](c.host, mcpmanager.ServiceName)
	if !ok {
		return services{}, false
	}
	return services{editor: editor, plugins: plugins, credentials: store, manager: manager}, true
}

func (c *Connectors) list() (CustomServersList, error) {
	services, ok := c.services()
	if !ok {
		return CustomServersList{Available: false}, nil
	}
	rows, err := readRows(services.editor)
	if err != nil {
		return CustomServersList{}, err
	}
	views := make([]CustomServerView, len(rows))
	for i, row := range rows {
		views[i] = row.view
	}
	return CustomServersList{Available: true, Revision: revisionOf(rows), Servers: views}, nil
}

// begin reads the server rows for a change, refusing one whose revision is no
// longer current before any step runs.
func (c *Connectors) begin(server, revision string) (*change, error) {
	services, ok := c.services()
	if !ok {
		return nil, refused(server, messageUnavailable, nil)
	}
	var rows []*serverRowOf
	if err := step(server, func() (err error) { rows, err = readRows(services.editor); return }); err != nil {
		return nil, err
	}
	if revisionOf(rows) != revision {
		return nil, conflict(server, nil)
	}
	return &change{services: services, rows: rows}, nil
}

// SaveServer saves one server from the form. A new server (id nil) becomes
// the row `mcp-server-<name>` of the profile patch, switched on; an edit
// replaces the config of the row id names. The save writes the row, stores the
// secret values entered in the form, then deletes the secrets the row stopped
// using; an edit that drops OAuth removes the grant first. The first refused
// step stops the save, so a refused write stores nothing. A save is refused
// when a reference under the server's own prefix is used by another row, and
// it never deletes a reference another row still uses.
//
// It fails with `connectors/conflict` when the server rows changed after the
// revision, or `connectors/refused` for a draft the form would not save, a
// config the row plugin's schema rejects, or the first refused step.
func (c *Connectors) SaveServer(draft ServerDraft, revision string, id *string) error {
	return c.serial(func() error {
		name := draft.Name
		change, err := c.begin(name, revision)
		if err != nil {
			return err
		}
		var row *serverRowOf
		if id != nil {
			for _, other := range change.rows {
				if other.view.ID == *id {
					row = other
					break
				}
			}
			if row == nil || row.view.Raw == nil || row.view.Name != name {
				return refused(name, messageNotEditable, nil)
			}
		}
		var previous map[string]any
		if row != nil {
			previous = row.view.Raw
		}
		others := withoutRow(change.rows, row)
		takenNames := make([]string, len(others))
		for i, other := range others {
			takenNames[i] = other.view.Name
		}
		if problems := ValidateDraft(draft, takenNames, previous); len(problems) > 0 {
			return refused(name, "the server cannot be saved: "+strings.Join(problems, ", "), nil)
		}
		// A draft keeps a stored secret only by a reference its entry already
		// uses, so it cannot reach another secret.
		used := map[string]bool{}
		if previous != nil {
			for _, ref := range EntryRefs(previous) {
				used[ref] = true
			}
		}
		named := []*string{}
		for _, item := range append(slices.Clone(draft.Headers), draft.Env...) {
			named = append(named, item.Ref)
		}
		named = append(named, draft.TokenRef)
		for _, ref := range named {
			if ref != nil && !used[*ref] {
				return refused(name, "the server names a credential reference its entry does not use", nil)
			}
		}
		drafted := EntryFromDraft(draft, previous)
		entry := drafted.Entry
		foreign := foreignRefs(others)
		for _, ref := range OwnedRefs(name, entry) {
			if foreign[ref] {
				return refused(name, "the server would share the credential reference "+ref+" with another server", nil)
			}
		}
		// A row that is off is written without starting, so the row plugin's schema is checked here.
		if err := step(name, func() error {
			_, err := mcpmanager.RowConfigSchema.Validate(loader.Clone(entry))
			return err
		}); err != nil {
			return err
		}
		if row != nil {
			_, hadOAuth := previous["oauth"]
			_, hasOAuth := entry["oauth"]
			if hadOAuth && !hasOAuth {
				if err := dropGrant(change, row, name); err != nil {
					return err
				}
			}
		}
		if row == nil {
			if err := step(name, func() error {
				return change.editor.Insert(configeditor.InsertRow{ID: "mcp-server-" + name, Name: serverRow, Config: entry})
			}); err != nil {
				return err
			}
		} else if err := replace(change, row, entry); err != nil {
			return err
		}
		for _, secret := range drafted.Secrets {
			if err := step(name, func() error {
				return change.credentials.Set(credentials.CredentialRef(secret.Ref), secret.Value)
			}); err != nil {
				return err
			}
		}
		kept := map[string]bool{}
		for _, ref := range OwnedRefs(name, entry) {
			kept[ref] = true
		}
		dropped := []string{}
		if previous != nil {
			for _, ref := range OwnedRefs(name, previous) {
				if !kept[ref] && !foreign[ref] {
					dropped = append(dropped, ref)
				}
			}
		}
		return release(change, name, dropped)
	})
}

// RemoveServer removes one server row the profile patch adds: it removes an
// OAuth server's grant, deletes the row with its overrides, then deletes the
// secrets it owned that no other row uses. The first refused step stops the
// removal. A row the form cannot read is removed without its grant and secrets.
//
// It fails with `connectors/conflict` when the server rows changed after the
// revision, or `connectors/refused` for a row the profile patch does not add,
// or the first refused step.
func (c *Connectors) RemoveServer(id, revision string) error {
	return c.serial(func() error {
		change, err := c.begin(id, revision)
		if err != nil {
			return err
		}
		row, err := rowOf(change, id)
		if err != nil {
			return err
		}
		name, previous := row.view.Name, row.view.Raw
		// Refused before any step, so a row that cannot be removed keeps its grant.
		if row.view.Inherited {
			return refused(id, "the profile patch does not add this server row; switch it off instead of removing it", nil)
		}
		if previous != nil {
			if _, hasOAuth := previous["oauth"]; hasOAuth {
				if err := dropGrant(change, row, id); err != nil {
					return err
				}
			}
		}
		if err := step(id, func() error { return change.editor.Remove(row.entry) }); err != nil {
			return err
		}
		foreign := foreignRefs(withoutRow(change.rows, row))
		owned := []string{}
		if previous != nil {
			for _, ref := range OwnedRefs(name, previous) {
				if !foreign[ref] {
					owned = append(owned, ref)
				}
			}
		}
		return release(change, id, owned)
	})
}

// SetServerEnabled switches one server row on or off through the plugin
// manager, which writes the switch to the profile patch and reloads the
// composition. A row that does not start after it is switched on stays
// switched on and is listed as failed.
//
// It fails with `connectors/conflict` when the server rows changed after the
// revision, or `connectors/refused` when the switch did not take effect: the
// row did not start, another patch decides the switch, or the composition
// applies it only after a restart.
func (c *Connectors) SetServerEnabled(id string, enabled bool, revision string) error {
	return c.serial(func() error {
		change, err := c.begin(id, revision)
		if err != nil {
			return err
		}
		row, err := rowOf(change, id)
		if err != nil {
			return err
		}
		var result pluginmanager.ChangeResult
		if err := step(id, func() (err error) {
			result, err = change.plugins.SetPluginEnabled(row.entry.ID(), enabled)
			return
		}); err != nil {
			return err
		}
		if refusal, ok := switchRefusal(result); ok {
			return refused(id, refusal, nil)
		}
		return nil
	})
}

// showAccounts registers the account of each OAuth server row that is on with
// the scope's `mcpAccounts`, following the rows the scope's `configEditor`
// lists, until the scope ends. A server whose account a connector already
// registered keeps that account.
func (c *Connectors) showAccounts(scope cordis.Context) error {
	_, err := scope.EffectLabeled("connectors: server row accounts", func() cordis.Effect {
		ending, end := context.WithCancel(context.Background())
		shown := &shownAccounts{withdraw: map[string]func(){}}
		following := make(chan struct{})
		go func() {
			defer close(following)
			c.followAccounts(scope, shown, ending)
		}()
		return cordis.Effect{cordis.CleanupOf(func() {
			end()
			<-following
			for _, name := range shown.order {
				shown.withdraw[name]()
			}
		})}
	})
	return err
}

// shownAccounts are the registered accounts in registration order.
type shownAccounts struct {
	order    []string
	withdraw map[string]func()
}

func (c *Connectors) followAccounts(scope cordis.Context, shown *shownAccounts, signal context.Context) {
	logger := scope.Logger()
	_ = c.ticks(signal, func() error {
		value, _ := scope.GetNamed(configeditor.ServiceName)
		editor, ok := editorOf(value)
		var rows []*serverRowOf
		var err error
		if !ok {
			err = errors.New("the configEditor service is not available")
		} else {
			rows, err = readRows(editor)
		}
		if err != nil {
			logger.Warn(fmt.Sprintf("connectors: server row accounts were not read: %s", messageOf(err)), nil)
			return nil
		}
		// The scope ended during the read, so its account service takes no registration.
		if signal.Err() != nil {
			return errStop
		}
		accounts, ok := named[AccountRegistry](scope, mcpaccount.ServiceName)
		if !ok {
			return nil
		}
		oauth := []string{}
		for _, row := range rows {
			if row.view.State != StateOn || row.view.Raw == nil {
				continue
			}
			if _, has := row.view.Raw["oauth"]; has && !slices.Contains(oauth, row.view.Name) {
				oauth = append(oauth, row.view.Name)
			}
		}
		kept := shown.order[:0:0]
		for _, name := range shown.order {
			if slices.Contains(oauth, name) {
				kept = append(kept, name)
				continue
			}
			shown.withdraw[name]()
			delete(shown.withdraw, name)
		}
		shown.order = kept
		for _, name := range oauth {
			if _, has := shown.withdraw[name]; has {
				continue
			}
			withdraw, err := accounts.Register(mcpaccount.McpAccountRegistration{Server: name, Copy: ServerCopy(name)})
			if err != nil {
				logger.Warn(fmt.Sprintf("connectors: server row \"%s\" shows no account: %s", name, messageOf(err)), nil)
				continue
			}
			shown.order = append(shown.order, name)
			shown.withdraw[name] = withdraw
		}
		return nil
	})
}

// step runs one step of a change; its refusal stops the change.
func step(server string, run func() error) error {
	if err := run(); err != nil {
		return refused(server, messageOf(err), err)
	}
	return nil
}

func withoutRow(rows []*serverRowOf, row *serverRowOf) []*serverRowOf {
	out := make([]*serverRowOf, 0, len(rows))
	for _, other := range rows {
		if other != row {
			out = append(out, other)
		}
	}
	return out
}

// rowOf is the listed row a removal or a switch names.
func rowOf(change *change, id string) (*serverRowOf, error) {
	for _, row := range change.rows {
		if row.view.ID == id {
			return row, nil
		}
	}
	return nil, refused(id, "the server row is gone", nil)
}

// errStale marks a row whose config changed after the revision check.
var errStale = errors.New("the server row changed")

// replace replaces one row's config; a row whose config changed after the
// revision check is a conflict.
func replace(change *change, row *serverRowOf, entry map[string]any) error {
	stale := false
	err := change.editor.EditRow(row.entry, func(current map[string]any) (map[string]any, error) {
		// Another writer can change the row between the revision check and the profile lock.
		stale = !loader.DeepEqual(any(current), any(row.config))
		if stale {
			return nil, errStale
		}
		return entry, nil
	})
	if err == nil {
		return nil
	}
	if stale {
		return conflict(row.view.Name, err)
	}
	return refused(row.view.Name, messageOf(err), err)
}

// grantKey is the OAuth grant record a row's config names, or false when it
// names none the credentials service could hold.
func grantKey(config map[string]any) (credentials.CredentialKey, bool) {
	key, ok := recordOf(config["oauth"])["credentialKey"].(string)
	if !ok {
		return "", false
	}
	slash := strings.IndexByte(key, '/')
	if slash < 0 {
		return "", false
	}
	// The manager refuses a malformed key at registration, so no grant is stored under it.
	parsed, err := credentials.NewCredentialKey(key[:slash], key[slash+1:])
	if err != nil {
		return "", false
	}
	return parsed, true
}

// dropGrant removes the OAuth grant of a row that stops using it. The manager
// signs out a server that is on, which closes its connections first. For a row
// that is off or did not start, the record its config names is deleted from
// the credentials store, unless another server row names the same record or
// the name of a server the manager holds forms its key: a connector registers
// its server without a row and keeps its grant under `mcp-client/<server name>`.
func dropGrant(change *change, row *serverRowOf, server string) error {
	if row.view.State == StateOn {
		return step(server, func() error { return change.manager.SignOut(row.view.Name) })
	}
	key, ok := grantKey(row.config)
	if !ok {
		return nil
	}
	shared := false
	for _, other := range change.rows {
		if other == row {
			continue
		}
		if otherKey, ok := grantKey(other.config); ok && otherKey == key {
			shared = true
		}
	}
	for _, listed := range change.manager.List() {
		if listed.Configured && credentials.CredentialKey("mcp-client/"+listed.Name) == key {
			shared = true
		}
	}
	if shared {
		return nil
	}
	return step(server, func() error { return change.credentials.DeleteRecord(key) })
}

// foreignRefs are the credential references the other rows' configs use,
// whether or not the form can read those rows: a save never takes one over,
// and a removal never deletes one.
func foreignRefs(others []*serverRowOf) map[string]bool {
	out := map[string]bool{}
	for _, other := range others {
		if other.config == nil {
			continue
		}
		for _, ref := range EntryRefs(other.config) {
			out[ref] = true
		}
	}
	return out
}

// release deletes the secrets no row references any more; the first refusal stops.
func release(change *change, server string, refs []string) error {
	for _, ref := range refs {
		if err := step(server, func() error { return change.credentials.Unset(credentials.CredentialRef(ref)) }); err != nil {
			return err
		}
	}
	return nil
}

// switchRefusal is why a switch did not take effect; ok is false when it did.
func switchRefusal(result pluginmanager.ChangeResult) (string, bool) {
	switch result.Application {
	case "applied":
		return "", false
	case "restart-required":
		return "the switch is saved and takes effect after DSH restarts", true
	case "overridden":
		return "a home patch or command-line overlay decides whether this server is on", true
	}
	// `failed` and `cancelled`.
	if result.Error != nil && result.Error.Diagnostic != "" {
		return result.Error.Diagnostic, true
	}
	if result.Error != nil && result.Error.Code != "" {
		return result.Error.Code, true
	}
	return "the plugin manager did not apply the switch", true
}

// Remote arguments, in the descriptor's parameter order.
type (
	saveServerArgs struct {
		Draft    ServerDraft `remote:"draft"`
		Revision string      `remote:"revision"`
		ID       *string     `remote:"id,optional"`
	}
	removeServerArgs struct {
		ID       string `remote:"id"`
		Revision string `remote:"revision"`
	}
	setServerEnabledArgs struct {
		ID       string `remote:"id"`
		Enabled  bool   `remote:"enabled"`
		Revision string `remote:"revision"`
	}
)

// methods are the `connectors` Remote methods.

// Plugin mounts the `connectors` service (DSH default export Connectors).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return PackageName }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service := newConnectors(ctx)
	for _, event := range []string{"app-boot/config-reload", "plugin-manager/changed"} {
		if _, err := ctx.On(event, func([]cordis.Value) cordis.EventResult {
			service.changed()
			return cordis.Continue()
		}); err != nil {
			return err
		}
	}
	if _, err := ctx.EffectLabeled("connectors: server streams", func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(service.stop)}
	}); err != nil {
		return err
	}
	if _, err := ctx.Inject([]string{mcpaccount.ServiceName, configeditor.ServiceName}, service.showAccounts); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, connectorsMethods...); err != nil {
		return err
	}
	_, err := ctx.Provide(Key, service)
	return err
}

// connectorsOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func connectorsOf(inv *gateway.Invocation) *Connectors {
	return gateway.MustReceiver[*Connectors](inv)
}

// connectors// service is the option every method here carries: the Cordis key checked
// (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// connectorsMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var connectorsMethods = []gateway.Method{
	gateway.Unary(ServiceName, "removeServer", func(inv *gateway.Invocation, args removeServerArgs) (gateway.Void, error) {
		return gateway.Void{}, connectorsOf(inv).RemoveServer(args.ID, args.Revision)
	}, gateway.WithService(ServiceName)),
	gateway.Unary(ServiceName, "saveServer", func(inv *gateway.Invocation, args saveServerArgs) (gateway.Void, error) {
		return gateway.Void{}, connectorsOf(inv).SaveServer(args.Draft, args.Revision, args.ID)
	}, gateway.WithService(ServiceName)),
	gateway.Unary(ServiceName, "setServerEnabled", func(inv *gateway.Invocation, args setServerEnabledArgs) (gateway.Void, error) {
		return gateway.Void{}, connectorsOf(inv).SetServerEnabled(args.ID, args.Enabled, args.Revision)
	}, gateway.WithService(ServiceName)),
	gateway.Stream(ServiceName, "watchServers", func(inv *gateway.Invocation, _ struct{}, yield func(CustomServersList) error) error {
		return connectorsOf(inv).WatchServers(inv.Signal, func(list CustomServersList) error {
			if err := yield(list); err != nil {
				return errStop
			}
			return nil
		})
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, connectorsMethods...) }
