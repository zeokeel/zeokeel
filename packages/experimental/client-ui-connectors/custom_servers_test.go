// Port of DSH packages/experimental/client-ui-connectors/tests/custom-servers.spec.ts:
// the `connectors` service streams the MCP server rows of the profile's
// composition, changes one as a single Host operation that stops at the first
// refused step, and shows the account of each OAuth server row that is on.
//
// As in DSH, the configuration editor, plugin manager, credentials, MCP
// manager, and MCP account service are doubles provided under their service
// names; the real services satisfy the same interfaces (composition_test.go).

package clientuiconnectors

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	mcpaccount "github.com/zeokeel/zeokeel/packages/mcp/mcp-account"
	mcpmanager "github.com/zeokeel/zeokeel/packages/mcp/mcp-manager"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const docsURL = "https://docs.example/mcp"

func docs() map[string]any {
	return map[string]any{"serverName": "docs", "transport": "streamable-http", "url": docsURL, "headers": map[string]any{"X-Old": "${credential:MCP_DOCS_HEADER_X_OLD}"}}
}

func oauthConfig() map[string]any {
	return map[string]any{"serverName": "docs", "transport": "streamable-http", "url": docsURL, "headers": map[string]any{}, "oauth": map[string]any{"credentialKey": "mcp-client/docs"}}
}

func with(base map[string]any, fields ...any) map[string]any {
	out := loader.Clone(base).(map[string]any)
	for i := 0; i < len(fields); i += 2 {
		out[fields[i].(string)] = fields[i+1]
	}
	return out
}

func wikiOAuth() map[string]any {
	return with(oauthConfig(), "serverName", "wiki", "oauth", map[string]any{"credentialKey": "mcp-client/wiki"})
}

func plainDraft() ServerDraft {
	draft := EmptyDraft()
	draft.Name, draft.URL = "docs", docsURL
	return draft
}

func tokenDraft() ServerDraft {
	draft := plainDraft()
	draft.Auth, draft.Token = "token", "t0ken"
	return draft
}

// seed is one row of the composition the configuration editor double lists.
type seed struct {
	config any
	module string
	bundle bool
	off    bool
	// stalled is why a row that is switched on does not run: `switch` (its
	// `disabled` expression throws), `start` (its plugin did not start),
	// `waiting` (it waits for a service), or `unloaded` (no fiber).
	stalled  string
	starting chan struct{}
}

// fakeRow is the Loader entry of one row.
type fakeRow struct {
	bench *bench
	id    string
	name  string
	seed  *seed
}

func (r *fakeRow) ID() string      { return "include:" + r.id }
func (r *fakeRow) LocalID() string { return r.id }
func (r *fakeRow) Name() string {
	if r.seed.module != "" {
		return r.seed.module
	}
	return serverRow
}
func (r *fakeRow) Config() any {
	r.bench.mu.Lock()
	defer r.bench.mu.Unlock()
	return loader.Clone(r.seed.config)
}
func (r *fakeRow) DisabledState() (bool, error) {
	r.bench.mu.Lock()
	defer r.bench.mu.Unlock()
	if r.seed.stalled == "switch" {
		return false, errors.New("MCP_DOCS_ON is not defined")
	}
	return r.seed.off, nil
}
func (r *fakeRow) Await() error {
	if r.seed.starting != nil {
		<-r.seed.starting
	}
	if r.seed.stalled == "start" {
		return errors.New("connection refused")
	}
	return nil
}
func (r *fakeRow) Running() bool {
	return r.seed.stalled != "start" && r.seed.stalled != "waiting" && r.seed.stalled != "unloaded"
}

// bench is the doubled composition and the recorded calls.
type bench struct {
	t       *testing.T
	ctx     cordis.Context
	fiber   *cordis.Fiber
	service *Connectors

	mu    sync.Mutex
	order []string
	rows  map[string]*fakeRow
	calls []string
	// once hooks replace the next call of a method.
	once        map[string][]func(args ...any) error
	counts      map[string]int
	switchOnce  []pluginmanager.ChangeResult
	managed     []mcpmanager.McpManagedServerView
	registered  []mcpaccount.McpAccountRegistration
	withdrawn   []string
	rowsReading chan struct{}
}

func (b *bench) put(name string, s *seed) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.putLocked("mcp-server-"+name, s)
}

func (b *bench) putLocked(id string, s *seed) {
	if _, ok := b.rows[id]; !ok {
		b.order = append(b.order, id)
	}
	b.rows[id] = &fakeRow{bench: b, id: id, seed: s}
}

func (b *bench) drop(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := "mcp-server-" + name
	delete(b.rows, id)
	b.order = slices.DeleteFunc(b.order, func(other string) bool { return other == id })
}

func (b *bench) options(name string) (any, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	row, ok := b.rows["mcp-server-"+name]
	if !ok {
		return nil, false
	}
	return row.seed.config, true
}

// hook runs and records one call; a queued once-hook replaces its body.
func (b *bench) hook(method string, body func() error, args ...any) error {
	b.mu.Lock()
	b.counts[method]++
	queue := b.once[method]
	var replace func(args ...any) error
	if len(queue) > 0 {
		replace, b.once[method] = queue[0], queue[1:]
	}
	b.mu.Unlock()
	if replace != nil {
		return replace(args...)
	}
	return body()
}

func (b *bench) mockOnce(method string, body func(args ...any) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.once[method] = append(b.once[method], body)
}

func (b *bench) record(call string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, call)
}

func (b *bench) recorded() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.calls...)
}

func (b *bench) count(method string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.counts[method]
}

// The doubles; each records its calls into the bench.
type (
	fakeEditor      struct{ b *bench }
	fakePlugins     struct{ b *bench }
	fakeCredentials struct{ b *bench }
	fakeManager     struct{ b *bench }
	fakeAccounts    struct{ b *bench }
)

func (e fakeEditor) Rows() ([]EditorRow, error) {
	var rows []EditorRow
	err := e.b.hook("configuration", func() error {
		e.b.mu.Lock()
		defer e.b.mu.Unlock()
		for _, id := range e.b.order {
			row := e.b.rows[id]
			rows = append(rows, EditorRow{Entry: row, Inserted: !row.seed.bundle})
		}
		return nil
	})
	if e.b.rowsReading != nil {
		select {
		case e.b.rowsReading <- struct{}{}:
		default:
		}
	}
	return rows, err
}

func (e fakeEditor) EditRow(entry RowEntry, change func(map[string]any) (map[string]any, error)) error {
	row := entry.(*fakeRow)
	return e.b.hook("editRow", func() error {
		current := recordOf(row.Config())
		if current == nil {
			current = map[string]any{}
		}
		next, err := change(current)
		if err != nil {
			return err
		}
		e.b.mu.Lock()
		row.seed.config = next
		e.b.mu.Unlock()
		e.b.record("editRow " + row.id)
		return nil
	}, change)
}

func (e fakeEditor) Insert(insert configeditor.InsertRow) error {
	return e.b.hook("insert", func() error {
		e.b.mu.Lock()
		e.b.putLocked(insert.ID, &seed{config: insert.Config, module: insert.Name})
		e.b.mu.Unlock()
		e.b.record("insert " + insert.ID)
		return nil
	})
}

func (e fakeEditor) Remove(entry RowEntry) error {
	row := entry.(*fakeRow)
	return e.b.hook("remove", func() error {
		e.b.mu.Lock()
		delete(e.b.rows, row.id)
		e.b.order = slices.DeleteFunc(e.b.order, func(other string) bool { return other == row.id })
		e.b.mu.Unlock()
		e.b.record("remove " + row.id)
		return nil
	})
}

func (p fakePlugins) SetPluginEnabled(id string, enabled bool) (pluginmanager.ChangeResult, error) {
	var result pluginmanager.ChangeResult
	err := p.b.hook("setPluginEnabled", func() error {
		p.b.mu.Lock()
		for _, row := range p.b.rows {
			if row.ID() == id {
				row.seed.off = !enabled
			}
		}
		state := "off"
		if enabled {
			state = "on"
		}
		p.b.calls = append(p.b.calls, "switch "+id+" "+state)
		result = pluginmanager.ChangeResult{Changed: true, Application: "applied", Stage: "enable", Target: id}
		if len(p.b.switchOnce) > 0 {
			result, p.b.switchOnce = p.b.switchOnce[0], p.b.switchOnce[1:]
		}
		p.b.mu.Unlock()
		return nil
	})
	return result, err
}

func (c fakeCredentials) Set(ref credentials.CredentialRef, value string) error {
	return c.b.hook("set", func() error { c.b.record("set " + string(ref)); return nil }, string(ref), value)
}

func (c fakeCredentials) Unset(ref credentials.CredentialRef) error {
	return c.b.hook("unset", func() error { c.b.record("unset " + string(ref)); return nil })
}

func (c fakeCredentials) DeleteRecord(key credentials.CredentialKey) error {
	return c.b.hook("deleteRecord", func() error { c.b.record("deleteRecord " + string(key)); return nil })
}

func (m fakeManager) SignOut(name string) error {
	return m.b.hook("signOut", func() error { m.b.record("signOut " + name); return nil })
}

func (m fakeManager) List() []mcpmanager.McpManagedServerView {
	m.b.mu.Lock()
	defer m.b.mu.Unlock()
	return append([]mcpmanager.McpManagedServerView{}, m.b.managed...)
}

func (a fakeAccounts) Register(registration mcpaccount.McpAccountRegistration) (func(), error) {
	var withdraw func()
	err := a.b.hook("register", func() error {
		a.b.mu.Lock()
		a.b.registered = append(a.b.registered, registration)
		a.b.mu.Unlock()
		withdraw = func() {
			a.b.mu.Lock()
			a.b.withdrawn = append(a.b.withdrawn, registration.Server)
			a.b.mu.Unlock()
		}
		return nil
	}, registration)
	return withdraw, err
}

// setup selects the service the profile lacks and whether the MCP account service runs.
type setup struct {
	without  string
	accounts bool
}

type namedSeed struct {
	name string
	seed *seed
}

func newBench(t *testing.T, seeds []namedSeed, options setup) *bench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	b := &bench{t: t, ctx: root, rows: map[string]*fakeRow{}, once: map[string][]func(args ...any) error{}, counts: map[string]int{}}
	for _, s := range seeds {
		b.put(s.name, s.seed)
	}
	provide := func(name string, provide func() error) {
		if name == options.without {
			return
		}
		if err := provide(); err != nil {
			t.Fatal(err)
		}
	}
	provide("configEditor", func() error {
		_, err := root.Provide(cordis.NewServiceKey[Editor]("configEditor"), Editor(fakeEditor{b}))
		return err
	})
	provide("pluginManager", func() error {
		_, err := root.Provide(cordis.NewServiceKey[PluginSwitch]("pluginManager"), PluginSwitch(fakePlugins{b}))
		return err
	})
	provide("credentials", func() error {
		_, err := root.Provide(cordis.NewServiceKey[CredentialStore]("credentials"), CredentialStore(fakeCredentials{b}))
		return err
	})
	provide("mcpManager", func() error {
		_, err := root.Provide(cordis.NewServiceKey[ServerManager]("mcpManager"), ServerManager(fakeManager{b}))
		return err
	})
	if options.accounts {
		if _, err := root.Provide(cordis.NewServiceKey[AccountRegistry]("mcpAccounts"), AccountRegistry(fakeAccounts{b})); err != nil {
			t.Fatal(err)
		}
	}
	fiber, err := root.Plugin(&Plugin{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatal(err)
	}
	service, ok := root.Get(Key)
	if !ok {
		t.Fatal("the connectors service did not start")
	}
	b.fiber, b.service = fiber, service
	return b
}

func one(name string, s *seed) []namedSeed { return []namedSeed{{name, s}} }

// read is the list a new subscription starts with.
func read(t *testing.T, service *Connectors) CustomServersList {
	t.Helper()
	signal, stop := context.WithCancel(context.Background())
	defer stop()
	var first CustomServersList
	err := service.WatchServers(signal, func(list CustomServersList) error {
		first = list
		stop()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return first
}

func (b *bench) revision() string {
	b.t.Helper()
	list := read(b.t, b.service)
	if !list.Available {
		b.t.Fatal("the profile holds no custom servers")
	}
	return list.Revision
}

// stream is one subscription read item by item.
type stream struct {
	lists chan CustomServersList
	ack   chan struct{}
	done  chan error
	stop  context.CancelFunc
}

func subscribe(service *Connectors) *stream {
	signal, stop := context.WithCancel(context.Background())
	s := &stream{lists: make(chan CustomServersList), ack: make(chan struct{}), done: make(chan error, 1), stop: stop}
	go func() {
		s.done <- service.WatchServers(signal, func(list CustomServersList) error {
			select {
			case s.lists <- list:
			case <-signal.Done():
			}
			return nil
		})
	}()
	return s
}

func (s *stream) next(t *testing.T) CustomServersList {
	t.Helper()
	select {
	case list := <-s.lists:
		return list
	case err := <-s.done:
		t.Fatalf("the stream ended: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no list arrived")
	}
	return CustomServersList{}
}

func (s *stream) ended(t *testing.T) {
	t.Helper()
	select {
	case err := <-s.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end")
	}
}

func names(list CustomServersList) []string {
	out := []string{}
	for _, server := range list.Servers {
		out = append(out, server.Name+":"+server.State)
	}
	return out
}

func expectRemote(t *testing.T, err error, code, message, server string) {
	t.Helper()
	remote := gateway.RemoteErrorOf(err)
	if remote == nil {
		t.Fatalf("error = %v, want a RemoteError", err)
	}
	if remote.Code != code || (message != "" && remote.Message != message) || (server != "" && remote.Details["server"] != server) {
		t.Fatalf("error = %s %q %v, want %s %q %s", remote.Code, remote.Message, remote.Details, code, message, server)
	}
}

func expectCalls(t *testing.T, b *bench, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if got := b.recorded(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestListsEveryServerRowWithItsState(t *testing.T) {
	files := map[string]any{"serverName": "files", "transport": "stdio", "command": "npx"}
	b := newBench(t, []namedSeed{
		{"docs", &seed{config: docs(), bundle: true}},
		{"files", &seed{config: files, off: true}},
		{"odd", &seed{config: map[string]any{"serverName": "odd", "transport": "ws"}}},
		{"code", &seed{config: map[string]any{"serverName": "code", "transport": "stdio", "command": map[string]any{"__jsExpr": "process.env.SHELL"}}}},
		{"nameless", &seed{config: map[string]any{"transport": "stdio", "command": "npx"}}},
		{"number", &seed{config: 5.0}},
		{"list", &seed{config: []any{}}},
		{"nothing", &seed{config: nil}},
		{"model", &seed{config: docs(), module: "@deepseek-ai/dsh-llm-deepseek"}},
	}, setup{})
	list := read(t, b.service)
	if !list.Available || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(list.Revision) {
		t.Fatalf("list = %#v", list)
	}
	expectEqual(t, list.Servers, []CustomServerView{
		{ID: "mcp-server-docs", Name: "docs", State: "on", Raw: docs(), Inherited: true},
		{ID: "mcp-server-files", Name: "files", State: "off", Raw: files},
		{ID: "mcp-server-odd", Name: "odd", State: "on"},
		{ID: "mcp-server-code", Name: "code", State: "on"},
		{ID: "mcp-server-nameless", Name: "mcp-server-nameless", State: "on"},
		{ID: "mcp-server-number", Name: "mcp-server-number", State: "on"},
		{ID: "mcp-server-list", Name: "mcp-server-list", State: "on"},
		{ID: "mcp-server-nothing", Name: "mcp-server-nothing", State: "on"},
	})
}

func TestListsARowThatDoesNotRunAsFailedWithTheReason(t *testing.T) {
	b := newBench(t, []namedSeed{
		{"refused", &seed{config: with(docs(), "serverName", "refused"), stalled: "start"}},
		{"expression", &seed{config: with(docs(), "serverName", "expression"), stalled: "switch"}},
		{"waiting", &seed{config: with(docs(), "serverName", "waiting"), stalled: "waiting"}},
		{"unloaded", &seed{config: with(docs(), "serverName", "unloaded"), stalled: "unloaded"}},
	}, setup{})
	got := []string{}
	for _, server := range read(t, b.service).Servers {
		got = append(got, server.Name+"|"+server.State+"|"+server.Error)
	}
	expectEqual(t, got, []string{
		"refused|failed|connection refused", "expression|failed|MCP_DOCS_ON is not defined",
		"waiting|failed|the server row is not running", "unloaded|failed|the server row is not running",
	})
}

func TestListsNothingAndRefusesAChangeWithoutAService(t *testing.T) {
	for _, without := range []string{"configEditor", "pluginManager", "credentials", "mcpManager"} {
		t.Run(without, func(t *testing.T) {
			b := newBench(t, one("docs", &seed{config: docs()}), setup{without: without})
			if list := read(t, b.service); list.Available {
				t.Fatalf("list = %#v", list)
			}
			expectRemote(t, b.service.SetServerEnabled("mcp-server-docs", false, "any"), CodeRefused, messageUnavailable, "mcp-server-docs")
		})
	}
}

func TestStreamsAListAtSubscriptionAndAfterEachChange(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	s := subscribe(b.service)
	expectEqual(t, names(s.next(t)), []string{"docs:on"})

	b.put("wiki", &seed{config: with(docs(), "serverName", "wiki")})
	b.ctx.Emit("app-boot/config-reload")
	expectEqual(t, names(s.next(t)), []string{"docs:on", "wiki:on"})

	b.put("wiki", &seed{config: with(docs(), "serverName", "wiki"), off: true})
	b.ctx.Emit("plugin-manager/changed", map[string]any{"reason": "plugin"})
	expectEqual(t, names(s.next(t)), []string{"docs:on", "wiki:off"})

	if err := b.service.RemoveServer("mcp-server-wiki", b.revision()); err != nil {
		t.Fatal(err)
	}
	expectEqual(t, names(s.next(t)), []string{"docs:on"})

	s.stop()
	s.ended(t)
}

func TestWakesItsStreamsAfterARefusedChange(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	s := subscribe(b.service)
	s.next(t)
	b.mockOnce("editRow", func(...any) error {
		b.put("docs", &seed{config: docs(), stalled: "start"})
		return errors.New("connection refused")
	})
	revision := b.revision()
	expectRemote(t, b.service.SaveServer(plainDraft(), revision, ref("mcp-server-docs")), CodeRefused, "connection refused", "")
	list := s.next(t)
	expectEqual(t, []string{list.Servers[0].State, list.Servers[0].Error}, []string{"failed", "connection refused"})
	s.stop()
}

func TestEndsItsStreamsAndWithdrawsTheServiceWhenThePluginUnloads(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	s := subscribe(b.service)
	s.next(t)
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	s.ended(t)
	if _, ok := b.ctx.Get(Key); ok {
		t.Fatal("the service is still provided")
	}
}

func TestAddsANewServerAsARowOfTheProfilePatchThenStoresItsSecrets(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	draft := tokenDraft()
	draft.Name, draft.URL = "wiki", "https://wiki.example/mcp"
	if err := b.service.SaveServer(draft, b.revision(), nil); err != nil {
		t.Fatal(err)
	}
	config, _ := b.options("wiki")
	expectEqual(t, config, map[string]any{
		"serverName": "wiki", "transport": "streamable-http", "url": "https://wiki.example/mcp",
		"headers": map[string]any{"Authorization": "Bearer ${credential:MCP_WIKI_TOKEN}"},
	})
	b.mu.Lock()
	module := b.rows["mcp-server-wiki"].Name()
	b.mu.Unlock()
	expectEqual(t, module, serverRow)
	expectCalls(t, b, "insert mcp-server-wiki", "set MCP_WIKI_TOKEN")
	list := read(t, b.service)
	expectEqual(t, names(list), []string{"docs:on", "wiki:on"})
	if list.Servers[1].ID != "mcp-server-wiki" || list.Servers[1].Inherited {
		t.Fatalf("view = %#v", list.Servers[1])
	}
}

func TestWritesTheRowBeforeStoringItsNewSecretsThenDeletesTheUnusedOnes(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	if err := b.service.SaveServer(tokenDraft(), b.revision(), ref("mcp-server-docs")); err != nil {
		t.Fatal(err)
	}
	config, _ := b.options("docs")
	expectEqual(t, config, map[string]any{
		"serverName": "docs", "transport": "streamable-http", "url": docsURL, "headers": map[string]any{"Authorization": "Bearer ${credential:MCP_DOCS_TOKEN}"},
	})
	expectCalls(t, b, "editRow mcp-server-docs", "set MCP_DOCS_TOKEN", "unset MCP_DOCS_HEADER_X_OLD")
}

func TestKeepsTheFieldsOfThePreviousConfigThatTheFormDoesNotShow(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: with(oauthConfig(), "toolLoading", "on-demand")}), setup{})
	draft := plainDraft()
	draft.Auth = "oauth"
	if err := b.service.SaveServer(draft, b.revision(), ref("mcp-server-docs")); err != nil {
		t.Fatal(err)
	}
	config, _ := b.options("docs")
	expectEqual(t, config, with(oauthConfig(), "toolLoading", "on-demand"))
}

func TestKeepsTheGrantAnOAuthRowNamesUnderANameThatCouldNotFormAKey(t *testing.T) {
	oauth := map[string]any{"credentialKey": "mcp-client/team-docs", "requestTimeoutMs": 5000.0}
	b := newBench(t, []namedSeed{
		{"Docs_1", &seed{config: with(oauthConfig(), "serverName", "Docs_1", "oauth", oauth)}},
		{"Wiki_1", &seed{config: with(docs(), "serverName", "Wiki_1")}},
	}, setup{})
	draft := plainDraft()
	draft.Name, draft.Auth, draft.Scope = "Docs_1", "oauth", "read"
	if err := b.service.SaveServer(draft, b.revision(), ref("mcp-server-Docs_1")); err != nil {
		t.Fatal(err)
	}
	config, _ := b.options("Docs_1")
	expectEqual(t, config, with(oauthConfig(), "serverName", "Docs_1", "oauth", with(oauth, "scope", "read")))
	// A row without a grant would name it after the server.
	wiki := plainDraft()
	wiki.Name, wiki.Auth = "Wiki_1", "oauth"
	expectRemote(t, b.service.SaveServer(wiki, b.revision(), ref("mcp-server-Wiki_1")), CodeRefused, "the server cannot be saved: name-oauth", "")
	expectCalls(t, b, "editRow mcp-server-Docs_1")
}

func TestRefusesAnEditOfARowThatIsGoneUnreadableOrRenamed(t *testing.T) {
	b := newBench(t, []namedSeed{{"docs", &seed{config: docs()}}, {"odd", &seed{config: map[string]any{"serverName": "odd", "transport": "ws"}}}}, setup{})
	revision := b.revision()
	expectRemote(t, b.service.SaveServer(plainDraft(), revision, ref("mcp-server-gone")), CodeRefused, messageNotEditable, "docs")
	odd := plainDraft()
	odd.Name = "odd"
	expectRemote(t, b.service.SaveServer(odd, revision, ref("mcp-server-odd")), CodeRefused, messageNotEditable, "")
	wiki := plainDraft()
	wiki.Name = "wiki"
	expectRemote(t, b.service.SaveServer(wiki, revision, ref("mcp-server-docs")), CodeRefused, messageNotEditable, "")
	expectCalls(t, b)
}

func TestRefusesAnInvalidDraftAndAnOlderRevisionBeforeAnyStep(t *testing.T) {
	b := newBench(t, []namedSeed{{"docs", &seed{config: docs()}}, {"Docs2", &seed{config: with(docs(), "serverName", "Docs2")}}}, setup{})
	revision := b.revision()
	bad := tokenDraft()
	bad.Name = "bad name"
	expectRemote(t, b.service.SaveServer(bad, revision, nil), CodeRefused, "the server cannot be saved: name-invalid", "bad name")
	taken := tokenDraft()
	taken.Name = "docs2"
	expectRemote(t, b.service.SaveServer(taken, revision, nil), CodeRefused, "the server cannot be saved: name-taken", "")
	expectRemote(t, b.service.RemoveServer("mcp-server-docs", "older"), CodeConflict, "the server rows changed; read the servers again", "mcp-server-docs")
	expectCalls(t, b)
}

func TestRefusesADraftThatKeepsAStoredSecretItsRowDoesNotUse(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	revision := b.revision()
	borrowed := plainDraft()
	borrowed.Headers = []DraftRow{row("X-Key", "", true, ref("DEEPSEEK_API_KEY"))}
	expectRemote(t, b.service.SaveServer(borrowed, revision, ref("mcp-server-docs")), CodeRefused, "the server names a credential reference its entry does not use", "")
	token := tokenDraft()
	token.Token, token.TokenRef = "", ref("DEEPSEEK_API_KEY")
	expectRemote(t, b.service.SaveServer(token, revision, ref("mcp-server-docs")), CodeRefused, "", "")
	borrowed.Name = "wiki"
	expectRemote(t, b.service.SaveServer(borrowed, revision, nil), CodeRefused, "", "")
	kept := plainDraft()
	kept.Headers = []DraftRow{row("X-Old", "", true, ref("MCP_DOCS_HEADER_X_OLD"))}
	if err := b.service.SaveServer(kept, revision, ref("mcp-server-docs")); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "editRow mcp-server-docs")
}

func TestRefusesAConfigTheServerRowPluginWouldReject(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: with(docs(), "startupTimeoutMs", 0.0), off: true}), setup{})
	err := b.service.SaveServer(plainDraft(), b.revision(), ref("mcp-server-docs"))
	expectRemote(t, err, CodeRefused, "", "docs")
	if !strings.Contains(err.Error(), "startupTimeoutMs") {
		t.Fatalf("message = %q", err.Error())
	}
	expectCalls(t, b)
}

func TestStoresNoSecretAfterARefusedOrConflictingWrite(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	revision := b.revision()
	b.mockOnce("editRow", func(...any) error { return errors.New("read-only profile") })
	expectRemote(t, b.service.SaveServer(tokenDraft(), revision, ref("mcp-server-docs")), CodeRefused, "read-only profile", "docs")
	b.mockOnce("editRow", func(...any) error { return errors.New("storage failed") })
	expectRemote(t, b.service.SaveServer(tokenDraft(), revision, ref("mcp-server-docs")), CodeRefused, "storage failed", "")
	// Another writer changed the row between the revision check and the profile lock.
	b.mockOnce("editRow", func(args ...any) error {
		_, err := args[0].(func(map[string]any) (map[string]any, error))(with(docs(), "url", "https://moved.example/mcp"))
		return err
	})
	expectRemote(t, b.service.SaveServer(tokenDraft(), revision, ref("mcp-server-docs")), CodeConflict, "", "docs")
	b.mockOnce("insert", func(...any) error { return errors.New(`Configuration entry "mcp-server-wiki" already exists`) })
	wiki := tokenDraft()
	wiki.Name = "wiki"
	expectRemote(t, b.service.SaveServer(wiki, revision, nil), CodeRefused, `Configuration entry "mcp-server-wiki" already exists`, "wiki")
	if b.count("set") != 0 {
		t.Fatal("a secret was stored")
	}

	b.mockOnce("set", func(...any) error { return errors.New("vault locked") })
	expectRemote(t, b.service.SaveServer(tokenDraft(), revision, ref("mcp-server-docs")), CodeRefused, "vault locked", "")
	config, _ := b.options("docs")
	expectEqual(t, recordOf(config)["headers"], map[string]any{"Authorization": "Bearer ${credential:MCP_DOCS_TOKEN}"})
	if b.count("unset") != 0 {
		t.Fatal("a secret was deleted")
	}
}

func TestRefusesASaveWhoseOwnReferenceAnotherRowUsesAndKeepsItOnRemoval(t *testing.T) {
	token := map[string]any{"Authorization": "Bearer ${credential:MCP_A_ENV_TOKEN}"}
	b := newBench(t, one("a-env", &seed{config: with(docs(), "serverName", "a-env", "headers", token), off: true}), setup{})
	local := EmptyDraft()
	local.Name, local.Transport, local.Command, local.Env = "a", "stdio", "npx", []DraftRow{row("TOKEN", "s3cret", true, nil)}
	expectRemote(t, b.service.SaveServer(local, b.revision(), nil), CodeRefused,
		"the server would share the credential reference MCP_A_ENV_TOKEN with another server", "a")
	expectCalls(t, b)

	own := map[string]any{"X-Own": "${credential:MCP_A_ENV_HEADER_X_OWN}", "X-Odd": "${credential:MCP_A_ENV_HEADER_X_ODD}"}
	headers := with(token, "X-Own", own["X-Own"], "X-Odd", own["X-Odd"])
	c := newBench(t, []namedSeed{
		{"a", &seed{config: map[string]any{"serverName": "a", "transport": "stdio", "command": "npx", "env": map[string]any{"TOKEN": "${credential:MCP_A_ENV_TOKEN}"}}, off: true}},
		{"a-env", &seed{config: with(docs(), "serverName", "a-env", "headers", headers)}},
		// The form cannot read these rows; a reference in a config that is a map still counts.
		{"odd", &seed{config: map[string]any{"serverName": "odd", "transport": "ws", "headers": map[string]any{"X-Odd": "${credential:MCP_A_ENV_HEADER_X_ODD}"}}}},
		{"number", &seed{config: 5.0}},
	}, setup{})
	if err := c.service.RemoveServer("mcp-server-a-env", c.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, c, "remove mcp-server-a-env", "unset MCP_A_ENV_HEADER_X_OWN")
}

func TestCountsAReferenceWhereverTheManagerExpandsIt(t *testing.T) {
	b := newBench(t, one("files", &seed{config: map[string]any{"serverName": "files", "transport": "stdio", "command": "npx", "args": []any{"--token=${credential:MCP_WIKI_TOKEN}"}}}), setup{})
	wiki := tokenDraft()
	wiki.Name = "wiki"
	expectRemote(t, b.service.SaveServer(wiki, b.revision(), nil), CodeRefused,
		"the server would share the credential reference MCP_WIKI_TOKEN with another server", "wiki")
	expectCalls(t, b)

	header := func(key string) string { return "${credential:MCP_DOCS_HEADER_" + key + "}" }
	c := newBench(t, []namedSeed{
		{"docs", &seed{config: with(docs(), "headers", map[string]any{"A": header("A"), "B": header("B"), "C": header("C"), "D": header("D"), "E": header("E"), "F": header("F")})}},
		{"files", &seed{config: map[string]any{
			"serverName": "files", "transport": "stdio", "command": header("A"), "args": []any{"--token", header("B")},
			"env": map[string]any{"PAIR": "${credential:TEAM_ID}:" + header("C")}, "cwd": header("D"),
		}}},
		{"wiki", &seed{config: map[string]any{"serverName": "wiki", "transport": "streamable-http", "url": "https://wiki.example/" + header("E") + "/mcp", "headers": map[string]any{}}}},
	}, setup{})
	if err := c.service.RemoveServer("mcp-server-docs", c.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, c, "remove mcp-server-docs", "unset MCP_DOCS_HEADER_F")
}

func TestKeepsASecretTheSavedRowStillUsesInAnArgument(t *testing.T) {
	args := []any{"--key=${credential:MCP_LOCAL_ENV_KEY}"}
	env := map[string]any{"KEY": "${credential:MCP_LOCAL_ENV_KEY}", "OLD": "${credential:MCP_LOCAL_ENV_OLD}"}
	b := newBench(t, one("local", &seed{config: map[string]any{"serverName": "local", "transport": "stdio", "command": "npx", "args": args, "env": env}}), setup{})
	draft := EmptyDraft()
	draft.Name, draft.Transport, draft.Command, draft.Args = "local", "stdio", "npx", []string{"--key=${credential:MCP_LOCAL_ENV_KEY}"}
	if err := b.service.SaveServer(draft, b.revision(), ref("mcp-server-local")); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "editRow mcp-server-local", "unset MCP_LOCAL_ENV_OLD")
}

func TestSignsARunningServerOutBeforeAnEditDropsOAuth(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: oauthConfig()}), setup{})
	b.mockOnce("signOut", func(...any) error { return errors.New("connection busy") })
	expectRemote(t, b.service.SaveServer(plainDraft(), b.revision(), ref("mcp-server-docs")), CodeRefused, "connection busy", "")
	if b.count("editRow") != 0 {
		t.Fatal("the row was written")
	}
	// An edit that keeps OAuth keeps the grant.
	keep := plainDraft()
	keep.Auth, keep.Scope = "oauth", "read"
	if err := b.service.SaveServer(keep, b.revision(), ref("mcp-server-docs")); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "editRow mcp-server-docs")
	if err := b.service.SaveServer(plainDraft(), b.revision(), ref("mcp-server-docs")); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "editRow mcp-server-docs", "signOut docs", "editRow mcp-server-docs")
	if b.count("deleteRecord") != 0 {
		t.Fatal("a grant record was deleted")
	}
}

func TestDeletesTheGrantRecordOfAServerThatDoesNotRun(t *testing.T) {
	b := newBench(t, []namedSeed{{"docs", &seed{config: oauthConfig(), off: true}}, {"number", &seed{config: 5.0}}}, setup{})
	b.managed = []mcpmanager.McpManagedServerView{{Name: "docs", Configured: false}, {Name: "wiki", Configured: true}}
	if err := b.service.SaveServer(plainDraft(), b.revision(), ref("mcp-server-docs")); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "deleteRecord mcp-client/docs", "editRow mcp-server-docs")

	c := newBench(t, one("docs", &seed{config: oauthConfig(), stalled: "start"}), setup{})
	if err := c.service.RemoveServer("mcp-server-docs", c.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, c, "deleteRecord mcp-client/docs", "remove mcp-server-docs")
	if c.count("signOut") != 0 {
		t.Fatal("a server was signed out")
	}

	// A registered server of the same name keeps its grant under the record its own name forms.
	d := newBench(t, one("docs", &seed{config: with(oauthConfig(), "oauth", map[string]any{"credentialKey": "mcp-client/team-docs"}), stalled: "start"}), setup{})
	d.managed = []mcpmanager.McpManagedServerView{{Name: "docs", Configured: true}}
	if err := d.service.RemoveServer("mcp-server-docs", d.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, d, "deleteRecord mcp-client/team-docs", "remove mcp-server-docs")
}

func TestKeepsAGrantRecordAnotherRowNamesOrARegisteredServerForms(t *testing.T) {
	b := newBench(t, []namedSeed{{"docs", &seed{config: oauthConfig(), off: true}}, {"mirror", &seed{config: with(oauthConfig(), "serverName", "mirror")}}}, setup{})
	if err := b.service.RemoveServer("mcp-server-docs", b.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "remove mcp-server-docs")

	// A connector registers its server without a row and keeps its grant under `mcp-client/<server name>`.
	linear := with(oauthConfig(), "serverName", "alias", "oauth", map[string]any{"credentialKey": "mcp-client/linear"})
	c := newBench(t, []namedSeed{{"docs", &seed{config: oauthConfig(), off: true}}, {"alias", &seed{config: linear, stalled: "start"}}}, setup{})
	c.managed = []mcpmanager.McpManagedServerView{{Name: "docs", Configured: true}, {Name: "linear", Configured: true}}
	if err := c.service.RemoveServer("mcp-server-docs", c.revision()); err != nil {
		t.Fatal(err)
	}
	if err := c.service.RemoveServer("mcp-server-alias", c.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, c, "remove mcp-server-docs", "remove mcp-server-alias")
}

func TestDeletesNoGrantRecordForAnUnusableKey(t *testing.T) {
	cases := map[string]any{
		"no record":                                    map[string]any{},
		"a record key that is no string":               map[string]any{"credentialKey": 5.0},
		"a record key without a scope":                 map[string]any{"credentialKey": "mcp-client"},
		"a record key the credentials service rejects": map[string]any{"credentialKey": "Mcp/Docs"},
	}
	for name, oauth := range cases {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, one("docs", &seed{config: with(oauthConfig(), "oauth", oauth), off: true}), setup{})
			if err := b.service.RemoveServer("mcp-server-docs", b.revision()); err != nil {
				t.Fatal(err)
			}
			expectCalls(t, b, "remove mcp-server-docs")
		})
	}
}

func TestRemovesAServerAfterItsGrantThenDeletesTheSecretsItOwned(t *testing.T) {
	b := newBench(t, []namedSeed{
		{"docs", &seed{config: with(oauthConfig(), "headers", map[string]any{"X-Key": "${credential:MCP_DOCS_HEADER_X_KEY}"})}},
		{"files", &seed{config: map[string]any{"serverName": "files", "transport": "stdio", "command": "npx"}}},
	}, setup{})
	if err := b.service.RemoveServer("mcp-server-docs", b.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "signOut docs", "remove mcp-server-docs", "unset MCP_DOCS_HEADER_X_KEY")
	if err := b.service.RemoveServer("mcp-server-files", b.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "signOut docs", "remove mcp-server-docs", "unset MCP_DOCS_HEADER_X_KEY", "remove mcp-server-files")
	expectEqual(t, names(read(t, b.service)), []string{})
}

func TestRefusesToRemoveABundleRowAndAChangeOfAGoneRow(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: oauthConfig(), bundle: true}), setup{})
	revision := b.revision()
	expectRemote(t, b.service.RemoveServer("mcp-server-docs", revision), CodeRefused,
		"the profile patch does not add this server row; switch it off instead of removing it", "mcp-server-docs")
	expectRemote(t, b.service.RemoveServer("mcp-server-gone", revision), CodeRefused, "the server row is gone", "mcp-server-gone")
	expectRemote(t, b.service.SetServerEnabled("mcp-server-gone", true, revision), CodeRefused, "the server row is gone", "")
	expectCalls(t, b)
}

func TestRemovesARowTheFormCannotReadWithoutItsGrantAndSecrets(t *testing.T) {
	odd := map[string]any{
		"serverName": "odd", "transport": "ws", "headers": map[string]any{"X-Key": "${credential:MCP_ODD_HEADER_X_KEY}"}, "oauth": map[string]any{"credentialKey": "mcp-client/odd"},
	}
	b := newBench(t, one("odd", &seed{config: odd}), setup{})
	if err := b.service.RemoveServer("mcp-server-odd", b.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "remove mcp-server-odd")
}

func TestKeepsAServerWhoseSignOutFailsAndReportsTheFirstUndeletedSecret(t *testing.T) {
	b := newBench(t, []namedSeed{
		{"docs", &seed{config: oauthConfig()}},
		{"keys", &seed{config: with(docs(), "serverName", "keys", "headers", map[string]any{"A": "${credential:MCP_KEYS_HEADER_A}", "B": "${credential:MCP_KEYS_HEADER_B}"})}},
	}, setup{})
	revision := b.revision()
	b.mockOnce("signOut", func(...any) error { return errors.New("connection busy") })
	expectRemote(t, b.service.RemoveServer("mcp-server-docs", revision), CodeRefused, "connection busy", "")
	if b.count("remove") != 0 {
		t.Fatal("the row was removed")
	}
	b.mockOnce("remove", func(...any) error { return errors.New("read-only profile") })
	expectRemote(t, b.service.RemoveServer("mcp-server-keys", revision), CodeRefused, "read-only profile", "")
	if b.count("unset") != 0 {
		t.Fatal("a secret was deleted")
	}
	b.mockOnce("unset", func(...any) error { return errors.New("vault locked") })
	expectRemote(t, b.service.RemoveServer("mcp-server-keys", revision), CodeRefused, "vault locked", "mcp-server-keys")
	if b.count("unset") != 1 {
		t.Fatalf("unset ran %d times", b.count("unset"))
	}
}

func TestSwitchesARowThroughThePluginManagerByItsLoaderEntryID(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	revision := b.revision()
	if err := b.service.SetServerEnabled("mcp-server-docs", false, revision); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "switch include:mcp-server-docs off")
	expectEqual(t, names(read(t, b.service)), []string{"docs:off"})
	expectRemote(t, b.service.SetServerEnabled("mcp-server-docs", true, revision), CodeConflict, "", "")
	if err := b.service.SetServerEnabled("mcp-server-docs", true, b.revision()); err != nil {
		t.Fatal(err)
	}
	expectCalls(t, b, "switch include:mcp-server-docs off", "switch include:mcp-server-docs on")
}

func TestRefusesASwitchThatDidNotTakeEffect(t *testing.T) {
	cases := []struct {
		name    string
		outcome pluginmanager.ChangeResult
		message string
	}{
		{"takes effect after a restart", pluginmanager.ChangeResult{Application: "restart-required"}, "the switch is saved and takes effect after DSH restarts"},
		{"another patch decides", pluginmanager.ChangeResult{Application: "overridden"}, "a home patch or command-line overlay decides whether this server is on"},
		{"left the row failed", pluginmanager.ChangeResult{Application: "failed", Error: &pluginmanager.ManagementError{Code: "operation-error", Diagnostic: "connection refused"}}, "connection refused"},
		{"failed without a diagnostic", pluginmanager.ChangeResult{Application: "failed", Error: &pluginmanager.ManagementError{Code: "operation-error"}}, "operation-error"},
		{"the plugin manager cancelled", pluginmanager.ChangeResult{Application: "cancelled"}, "the plugin manager did not apply the switch"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t, one("docs", &seed{config: docs(), off: true}), setup{})
			outcome := c.outcome
			outcome.Stage, outcome.Target = "enable", "include:mcp-server-docs"
			b.switchOnce = append(b.switchOnce, outcome)
			expectRemote(t, b.service.SetServerEnabled("mcp-server-docs", true, b.revision()), CodeRefused, c.message, "mcp-server-docs")
		})
	}
}

func TestRefusesASwitchThePluginManagerRejects(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	b.mockOnce("setPluginEnabled", func(...any) error { return errors.New("profile is read-only") })
	expectRemote(t, b.service.SetServerEnabled("mcp-server-docs", false, b.revision()), CodeRefused, "profile is read-only", "mcp-server-docs")
}

func TestRunsChangesOneAfterAnother(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: docs()}), setup{})
	revision := b.revision()
	entered, release := make(chan struct{}), make(chan struct{})
	b.mockOnce("insert", func(...any) error {
		close(entered)
		<-release
		b.mu.Lock()
		b.putLocked("mcp-server-wiki", &seed{config: with(docs(), "serverName", "wiki")})
		b.calls = append(b.calls, "insert mcp-server-wiki")
		b.mu.Unlock()
		return nil
	})
	wiki := plainDraft()
	wiki.Name, wiki.URL = "wiki", "https://wiki.example/mcp"
	saved, removed := make(chan error, 1), make(chan error, 1)
	go func() { saved <- b.service.SaveServer(wiki, revision, nil) }()
	<-entered
	go func() { removed <- b.service.RemoveServer("mcp-server-docs", revision) }()
	// The removal waits behind the save; nothing it does can run before the save settles.
	time.Sleep(20 * time.Millisecond)
	close(release)
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	expectRemote(t, <-removed, CodeConflict, "", "")
	expectCalls(t, b, "insert mcp-server-wiki")
}

func registeredServers(b *bench) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []string{}
	for _, registration := range b.registered {
		out = append(out, registration.Server)
	}
	return out
}

func withdrawnServers(b *bench) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string{}, b.withdrawn...)
}

func TestShowsTheAccountOfEachOAuthServerRowThatIsOn(t *testing.T) {
	b := newBench(t, []namedSeed{
		{"docs", &seed{config: oauthConfig()}},
		{"plain", &seed{config: with(docs(), "serverName", "plain")}},
		{"idle", &seed{config: with(oauthConfig(), "serverName", "idle", "oauth", map[string]any{"credentialKey": "mcp-client/idle"}), off: true}},
	}, setup{accounts: true})
	eventually(t, func() bool { return len(registeredServers(b)) == 1 })
	b.mu.Lock()
	first := b.registered[0]
	b.mu.Unlock()
	title := first.Copy.Title
	en, _ := title.Get("en")
	zh, _ := title.Get("zh")
	if first.Server != "docs" || en != "Account" || zh != "账号" || first.PackageName != "" {
		t.Fatalf("registration = %#v", first)
	}

	b.put("wiki", &seed{config: wikiOAuth()})
	b.ctx.Emit("app-boot/config-reload")
	eventually(t, func() bool { return reflect.DeepEqual(registeredServers(b), []string{"docs", "wiki"}) })
	b.put("docs", &seed{config: docs()})
	b.ctx.Emit("app-boot/config-reload")
	eventually(t, func() bool { return reflect.DeepEqual(withdrawnServers(b), []string{"docs"}) })
	if err := b.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	expectEqual(t, withdrawnServers(b), []string{"docs", "wiki"})
}

func warnings(ctx cordis.Context) []string {
	out := []string{}
	for _, record := range ctx.LoggerService().Records() {
		if record.Level == cordis.LogWarn {
			out = append(out, record.Message)
		}
	}
	return out
}

func TestSkipsAServerWhoseAccountIsRegisteredAndKeepsAccountsWhenRowsCannotBeRead(t *testing.T) {
	b := newBench(t, one("wiki", &seed{config: wikiOAuth()}), setup{accounts: true})
	eventually(t, func() bool { return b.count("register") == 1 })
	b.mockOnce("register", func(...any) error { return errors.New("mcp:docs is already registered") })
	b.put("docs", &seed{config: oauthConfig()})
	b.ctx.Emit("app-boot/config-reload")
	eventually(t, func() bool {
		return slices.Contains(warnings(b.ctx), `connectors: server row "docs" shows no account: mcp:docs is already registered`)
	})

	b.mockOnce("configuration", func(...any) error { return errors.New("profile unreadable") })
	b.ctx.Emit("app-boot/config-reload")
	eventually(t, func() bool {
		return slices.Contains(warnings(b.ctx), "connectors: server row accounts were not read: profile unreadable")
	})
	expectEqual(t, withdrawnServers(b), []string{})

	b.drop("wiki")
	b.ctx.Emit("app-boot/config-reload")
	eventually(t, func() bool { return reflect.DeepEqual(withdrawnServers(b), []string{"wiki"}) })
}

func TestRegistersNoAccountWhenThePluginUnloadsWhileTheRowsAreRead(t *testing.T) {
	starting := make(chan struct{})
	b := newBench(t, one("docs", &seed{config: oauthConfig(), starting: starting}), setup{accounts: true})
	eventually(t, func() bool { return b.count("configuration") > 0 })
	unloaded := make(chan error, 1)
	go func() { unloaded <- b.fiber.Dispose() }()
	// The unload waits for the account follower, which waits for the row.
	time.Sleep(20 * time.Millisecond)
	close(starting)
	if err := <-unloaded; err != nil {
		t.Fatal(err)
	}
	if b.count("register") != 0 {
		t.Fatal("an account was registered")
	}
}

func TestShowsNoAccountWithoutAConfigurationEditor(t *testing.T) {
	b := newBench(t, one("docs", &seed{config: oauthConfig()}), setup{accounts: true, without: "configEditor"})
	time.Sleep(20 * time.Millisecond)
	if b.count("register") != 0 {
		t.Fatal("an account was registered")
	}
	expectEqual(t, warnings(b.ctx), []string{})
}

var _ = fmt.Sprint
