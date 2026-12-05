// Shared fixtures for the application-access, access and permission-store
// tests (DSH tests/permission-fixture.ts plus the setup() helpers of
// application-access.spec.ts and access.spec.ts).
//
// DSH replaces NativeClient with a vi.mock class; here the real NativeClient
// runs over an in-memory io.Pipe channel whose helper side answers each
// request frame (acChannel), and the DSH spies on the store members are
// the store's unexported test hooks.

package cua

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	"github.com/zeokeel/zeokeel/packages/storage/storage"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	storagejson "github.com/zeokeel/zeokeel/packages/storage/storage-json"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
)

const (
	acExecutablePath = "/Applications/Fixture.app/Contents/MacOS/Fixture"
	acHandle         = CuaAppHandle("fixture-app")
	acAllowSession   = "Allow for this session"
	acAlways         = "Always allow"
	acDeny           = "Deny"
)

var acNativeConfig = NativeClientConfig{HelperPath: "/fixture", Cwd: "/", TimeoutMs: 30_000, ConnectTimeoutMs: 5000,
	ScreenshotTimeoutMs: 5000, AxTimeoutMs: 100, MaxRequestBytes: 4096, MaxResponseBytes: 4096, GraceMs: 100,
	TextEventIntervalMs: 1, MaxClickHoldMs: 5000}

func acID(letter string) CuaApplicationId { return CuaApplicationId(strings.Repeat(letter, 64)) }

// acAuthorization parses an ApplicationAuthorizationResult record.
func acAuthorization(t testing.TB, value map[string]any) ApplicationAuthorization {
	t.Helper()
	parsed, err := parseApplicationAuthorization(fromPlain(value))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func acIdentity(t testing.TB) ApplicationAuthorization {
	return acAuthorization(t, map[string]any{"id": string(acID("a")), "name": "Test application",
		"executablePath": acExecutablePath, "persistable": true})
}

// acAlias is DSH `alias(letter, attributes)`.
func acAlias(t testing.TB, letter string, attributes map[string][]string) ApplicationAuthorization {
	record := map[string]any{}
	for key, values := range attributes {
		list := []any{}
		for _, v := range values {
			list = append(list, v)
		}
		record[key] = list
	}
	return acAuthorization(t, map[string]any{"id": string(acID(letter)), "name": "Test application",
		"executablePath": acExecutablePath, "persistable": true, "attributes": record})
}

// acGrantOf drops persistable/attributes (DSH `const { persistable, ...grant } = identity`).
func acGrantOf(identity ApplicationAuthorization) CuaApplicationGrant {
	return identity.CuaApplicationGrant
}

// ---------------------------------------------------------------------------
// Fake native channel

type acRequest struct {
	Method string
	Params map[string]any
}

// acReply is one scripted helper behaviour: a result, a native refusal
// (error frame), or a transport failure (stdout fails with err).
type acReply struct {
	result    any
	code      string
	message   string
	transport error
	// gate delays the reply until closed.
	gate chan struct{}
}

type acChannel struct {
	stdinR  *io.PipeReader
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	done    chan struct{}
	close   sync.Once

	mu         sync.Mutex
	requests   []acRequest
	once       []acReply
	waitErr    []error
	waitGate   chan struct{}
	waitEnter  chan struct{}
	waitCalls  int
	defaultFor func(method string) any
}

func newACChannel() *acChannel {
	c := &acChannel{done: make(chan struct{})}
	c.stdinR, c.stdinW = io.Pipe()
	c.stdoutR, c.stdoutW = io.Pipe()
	go c.serve()
	return c
}

func acDefaultReply(method string) any {
	switch method {
	case "openPermissionSettings":
		return map[string]any{"opened": true}
	case "applicationIcons":
		return map[string]any{}
	}
	return map[string]any{"platform": "darwin", "accessibility": false, "screenRecording": false,
		"helper": map[string]any{"pid": 9}, "parent": map[string]any{"pid": 8}}
}

func (c *acChannel) serve() {
	scanner := bufio.NewScanner(c.stdinR)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		var frame struct {
			ID     string         `json:"id"`
			Type   string         `json:"type"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil || frame.Type != "" {
			continue
		}
		c.mu.Lock()
		c.requests = append(c.requests, acRequest{Method: frame.Method, Params: frame.Params})
		var reply acReply
		if len(c.once) > 0 {
			reply = c.once[0]
			c.once = c.once[1:]
		} else {
			reply = acReply{result: acDefaultReply(frame.Method)}
		}
		c.mu.Unlock()
		if reply.gate != nil {
			select {
			case <-reply.gate:
			case <-c.done:
				return
			}
		}
		if reply.transport != nil {
			_ = c.stdoutW.CloseWithError(reply.transport)
			return
		}
		var line []byte
		if reply.code != "" {
			line, _ = json.Marshal(map[string]any{"id": frame.ID, "error": map[string]any{"code": reply.code, "message": reply.message}})
		} else {
			line, _ = json.Marshal(map[string]any{"id": frame.ID, "result": reply.result})
		}
		if _, err := c.stdoutW.Write(append(line, '\n')); err != nil {
			return
		}
	}
}

func (c *acChannel) Stdin() io.Writer      { return c.stdinW }
func (c *acChannel) Stdout() io.Reader     { return c.stdoutR }
func (c *acChannel) Done() <-chan struct{} { return c.done }
func (c *acChannel) Err() error            { return nil }
func (c *acChannel) Close() {
	c.close.Do(func() {
		close(c.done)
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
	})
}

func (c *acChannel) WaitForClose() error {
	c.mu.Lock()
	c.waitCalls++
	gate, enter := c.waitGate, c.waitEnter
	c.waitGate, c.waitEnter = nil, nil
	var err error
	if len(c.waitErr) > 0 {
		err = c.waitErr[0]
		c.waitErr = c.waitErr[1:]
	}
	c.mu.Unlock()
	if enter != nil {
		close(enter)
	}
	if gate != nil {
		<-gate
	}
	return err
}

// blockDispose holds the next WaitForClose until release (DSH
// `dispose.mockImplementationOnce(async () => { entered(); await released })`).
func (c *acChannel) blockDispose(t testing.TB) (entered <-chan struct{}, release func()) {
	enteredCh, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	c.mu.Lock()
	c.waitEnter, c.waitGate = enteredCh, gate
	c.mu.Unlock()
	return enteredCh, release
}

// exit ends the helper's output stream so the client becomes disposed (DSH
// `instance.disposed = true`); closed reports when the client noticed.
func (c *acChannel) exit() { _ = c.stdoutW.Close() }

func (c *acChannel) closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *acChannel) reply(r acReply) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.once = append(c.once, r)
}

func (c *acChannel) failDisposeOnce(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waitErr = append(c.waitErr, err)
}

func (c *acChannel) snapshot() []acRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]acRequest(nil), c.requests...)
}

func (c *acChannel) disposeCalls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waitCalls
}

// acNative is the channel factory and its instances (DSH `native.instances`).
type acNative struct {
	mu        sync.Mutex
	instances []*acChannel
	clients   map[*NativeClient]*acChannel
}

func (n *acNative) factory(cordis.Context, NativeClientConfig) (NativeChannel, error) {
	channel := newACChannel()
	n.mu.Lock()
	n.instances = append(n.instances, channel)
	n.mu.Unlock()
	return channel, nil
}

func (n *acNative) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.instances)
}

func (n *acNative) at(i int) *acChannel {
	n.mu.Lock()
	defer n.mu.Unlock()
	if i < 0 {
		i += len(n.instances)
	}
	return n.instances[i]
}

// client is `new NativeClient(ctx, nativeConfig, unusedConnector)`.
func (n *acNative) client(t testing.TB, ctx cordis.Context) *NativeClient {
	t.Helper()
	client, err := NewNativeClient(ctx, acNativeConfig, n.factory, nil)
	if err != nil {
		t.Fatal(err)
	}
	channel := n.at(-1)
	n.mu.Lock()
	if n.clients == nil {
		n.clients = map[*NativeClient]*acChannel{}
	}
	n.clients[client] = channel
	n.mu.Unlock()
	t.Cleanup(func() { _ = client.Dispose() })
	return client
}

func (n *acNative) channelOf(client *NativeClient) *acChannel {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.clients[client]
}

// ---------------------------------------------------------------------------
// Human answerer (DSH `ctx.on('user-questions/request', answer)`)

type acAnswerer struct {
	mu       sync.Mutex
	choice   string
	calls    int
	requests []userquestions.AskUserQuestionRequestEvent
	once     []func(req userquestions.AskUserQuestionRequestEvent) (userquestions.AskUserQuestionAnswer, error)
}

func acAnswer(id string, selected ...string) userquestions.AskUserQuestionAnswer {
	if selected == nil {
		selected = []string{}
	}
	return userquestions.AskUserQuestionAnswer{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: id, Selected: selected}}}
}

func (a *acAnswerer) listen(c context.Context, req userquestions.AskUserQuestionRequestEvent, _ func() (userquestions.AskUserQuestionAnswer, error)) (userquestions.AskUserQuestionAnswer, error) {
	a.mu.Lock()
	a.calls++
	a.requests = append(a.requests, req)
	var next func(req userquestions.AskUserQuestionRequestEvent) (userquestions.AskUserQuestionAnswer, error)
	if len(a.once) > 0 {
		next = a.once[0]
		a.once = a.once[1:]
	}
	choice := a.choice
	a.mu.Unlock()
	if next != nil {
		return next(req)
	}
	return acAnswer("cua-app-access", choice), nil
}

// next queues a one-shot answer (DSH `mockImplementationOnce`).
func (a *acAnswerer) next(answer func(req userquestions.AskUserQuestionRequestEvent) (userquestions.AskUserQuestionAnswer, error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.once = append(a.once, answer)
}

func (a *acAnswerer) nextAnswer(answer userquestions.AskUserQuestionAnswer, err error) {
	a.next(func(userquestions.AskUserQuestionRequestEvent) (userquestions.AskUserQuestionAnswer, error) {
		return answer, err
	})
}

// pending queues an answer that blocks until resolve is called; entered is
// closed when the question is asked. Cleanup resolves it with Deny.
func (a *acAnswerer) pending(t testing.TB) (entered <-chan struct{}, resolve func(userquestions.AskUserQuestionAnswer, error)) {
	enteredCh := make(chan struct{})
	type result struct {
		answer userquestions.AskUserQuestionAnswer
		err    error
	}
	results := make(chan result, 1)
	var once sync.Once
	resolve = func(answer userquestions.AskUserQuestionAnswer, err error) {
		once.Do(func() { results <- result{answer, err} })
	}
	t.Cleanup(func() { resolve(acAnswer("cua-app-access", acDeny), nil) })
	a.next(func(userquestions.AskUserQuestionRequestEvent) (userquestions.AskUserQuestionAnswer, error) {
		close(enteredCh)
		r := <-results
		return r.answer, r.err
	})
	return enteredCh, resolve
}

func (a *acAnswerer) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func (a *acAnswerer) request(i int) userquestions.AskUserQuestionRequestEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.requests[i]
}

// ---------------------------------------------------------------------------
// Permission fixture (DSH tests/permission-fixture.ts)

// acRawKey marks the fixture's own external writer, which bypasses the
// spied transaction (DSH `original`).
type acRawKey struct{}

type acPermissions struct {
	store *CuaPermissionStore

	mu         sync.Mutex
	writable   bool
	observed   []CuaApplicationGrant
	saveCalls  int
	saveOnce   []func(grants []CuaApplicationGrant, commit func() error, original func([]CuaApplicationGrant, func() error) error) error
	stateCalls int
	stateOnce  map[int]func()
	appCalls   int
	appHook    func(id CuaApplicationId, signal context.Context) error
}

func acGrantsOf(state PermissionState) []CuaApplicationGrant {
	grants := []CuaApplicationGrant{}
	if state.Applications == nil {
		return grants
	}
	for _, key := range state.Applications.Keys() {
		app, _ := state.Applications.Get(key)
		if app.Always != nil {
			grants = append(grants, *app.Always)
		}
	}
	return grants
}

func acSameGrants(a, b []CuaApplicationGrant) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func newACPermissions(ctx cordis.Context, initial []CuaApplicationGrant, writable bool) *acPermissions {
	p := &acPermissions{store: NewCuaPermissionStore(ctx, initial, 1000), writable: writable,
		observed: append([]CuaApplicationGrant{}, initial...), stateOnce: map[int]func(){}}
	if p.observed == nil {
		p.observed = []CuaApplicationGrant{}
	}
	p.store.hooks = &permissionStoreHooks{
		persistent: func() bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			return p.writable
		},
		transaction: p.transaction,
		application: func(id CuaApplicationId, signal context.Context) error {
			p.mu.Lock()
			p.appCalls++
			hook := p.appHook
			p.mu.Unlock()
			if hook != nil {
				return hook(id, signal)
			}
			return nil
		},
	}
	return p
}

func (p *acPermissions) transaction(signal context.Context, tx *PermissionTransaction) error {
	if signal.Value(acRawKey{}) != nil {
		return nil
	}
	p.mu.Lock()
	p.stateCalls++
	before := p.stateOnce[p.stateCalls]
	p.observed = acGrantsOf(tx.State)
	p.mu.Unlock()
	if before != nil {
		before()
	}
	inner := tx.Save
	tx.Save = func(next PermissionState) error {
		nextGrants := acGrantsOf(next)
		commit := func() error {
			if err := inner(next); err != nil {
				return err
			}
			p.mu.Lock()
			p.observed = nextGrants
			p.mu.Unlock()
			return nil
		}
		p.mu.Lock()
		same := acSameGrants(p.observed, nextGrants)
		p.mu.Unlock()
		if same {
			return commit()
		}
		return p.save(nextGrants, commit)
	}
	return nil
}

// save is the DSH `save` mock: an external writer when commit is nil.
func (p *acPermissions) save(grants []CuaApplicationGrant, commit func() error) error {
	p.mu.Lock()
	p.saveCalls++
	var override func([]CuaApplicationGrant, func() error, func([]CuaApplicationGrant, func() error) error) error
	if len(p.saveOnce) > 0 {
		override = p.saveOnce[0]
		p.saveOnce = p.saveOnce[1:]
	}
	p.mu.Unlock()
	if override != nil {
		return override(grants, commit, p.saveOriginal)
	}
	return p.saveOriginal(grants, commit)
}

func (p *acPermissions) saveOriginal(grants []CuaApplicationGrant, commit func() error) error {
	if commit != nil {
		return commit()
	}
	raw := context.WithValue(context.Background(), acRawKey{}, true)
	_, err := withState(p.store, raw, func(tx *PermissionTransaction) (struct{}, error) {
		applications := tx.State.Applications.Clone()
		for _, id := range applications.Keys() {
			app, _ := applications.Get(id)
			if app.Always != nil {
				next := app.clone()
				next.Always = nil
				next.Revoked = app.Revoked + 1
				applications.Set(id, next)
			}
		}
		for _, grant := range grants {
			app, ok := applications.Get(string(grant.ID))
			if !ok {
				app = emptyPermission()
			} else {
				app = app.clone()
			}
			always := grant
			app.Always = &always
			applications.Set(string(grant.ID), app)
		}
		state := tx.State
		state.Applications = applications
		if err := tx.Save(state); err != nil {
			return struct{}{}, err
		}
		p.mu.Lock()
		p.observed = append([]CuaApplicationGrant{}, grants...)
		p.mu.Unlock()
		return struct{}{}, nil
	})
	return err
}

// external is `f.save(grants)`.
func (p *acPermissions) external(t testing.TB, grants ...CuaApplicationGrant) {
	t.Helper()
	if err := p.save(grants, nil); err != nil {
		t.Fatal(err)
	}
}

func (p *acPermissions) grants() []CuaApplicationGrant {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]CuaApplicationGrant{}, p.observed...)
}

func (p *acPermissions) saves() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.saveCalls
}

func (p *acPermissions) setWritable(value bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.writable = value
}

func (p *acPermissions) onSave(override func(grants []CuaApplicationGrant, commit func() error, original func([]CuaApplicationGrant, func() error) error) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.saveOnce = append(p.saveOnce, override)
}

// beforeState runs hook inside the nth spied transaction from now.
func (p *acPermissions) beforeState(n int, hook func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stateOnce[p.stateCalls+n] = hook
}

func (p *acPermissions) setApplicationHook(hook func(id CuaApplicationId, signal context.Context) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.appHook = hook
}

func (p *acPermissions) applicationCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.appCalls
}

// state reads the store through the spied transaction (`f.store.withState`).
func (p *acPermissions) state(t testing.TB) PermissionState {
	t.Helper()
	state, err := withState(p.store, context.Background(), func(tx *PermissionTransaction) (PermissionState, error) { return tx.State, nil })
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func (p *acPermissions) replace(t testing.TB, state PermissionState) {
	t.Helper()
	if _, err := withState(p.store, context.Background(), func(tx *PermissionTransaction) (struct{}, error) {
		return struct{}{}, tx.Save(state)
	}); err != nil {
		t.Fatal(err)
	}
}

// ---------------------------------------------------------------------------
// Composition

type acOptions struct {
	readOnly    bool
	noQuestions bool
	initial     []CuaApplicationGrant
	install     bool
}

type acFixture struct {
	t       *testing.T
	ctx     cordis.Context
	agents  *agent.AgentRegistry
	owner   *agent.AgentHandle
	agent   agent.Agent
	answer  *acAnswerer
	access  *ApplicationAccess
	install *cuaAccessInstall
	native  *acNative
	client  *NativeClient
	*acPermissions
}

func acMust(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func acRoot(t *testing.T) cordis.Context {
	t.Helper()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	acMust(t, agentlooptestkit.MountDependencies(ctx, nil))
	_, err := agentlooptestkit.MountHarness(ctx)
	acMust(t, err)
	return ctx
}

func acMountQuestions(t testing.TB, ctx cordis.Context) {
	t.Helper()
	_, err := ctx.Plugin(&userquestions.Plugin{}, nil)
	acMust(t, err)
}

func acSetup(t *testing.T, choice string, options acOptions) *acFixture {
	t.Helper()
	ctx := acRoot(t)
	return acCompose(t, ctx, choice, options, nil)
}

// acCompose builds the DSH setup() on ctx; store replaces the fixture store
// when non-nil (the context-restart scenarios).
func acCompose(t *testing.T, ctx cordis.Context, choice string, options acOptions, store *CuaPermissionStore) *acFixture {
	t.Helper()
	if options.install {
		_, err := ctx.Plugin(gateway.Plugin{}, nil)
		acMust(t, err)
	}
	if !options.noQuestions {
		acMountQuestions(t, ctx)
	}
	agents, ok := cordis.Get(ctx, agent.Key)
	if !ok || agents == nil {
		t.Fatal("agents unavailable")
	}
	f := &acFixture{t: t, ctx: ctx, agents: agents, answer: &acAnswerer{choice: choice}, native: &acNative{}}
	f.owner = f.createAgent("cua-access-test")
	f.agent = f.owner.Agent
	_, err := userquestions.OnRequest(ctx, f.answer.listen)
	acMust(t, err)
	f.acPermissions = newACPermissions(ctx, options.initial, !options.readOnly)
	if store != nil {
		f.acPermissions.store = store
	}
	if options.install {
		f.install, err = installCuaAccess(ctx, accessOptions{store: f.store, native: acNativeConfig, createChannel: f.native.factory,
			permissionParameters: func(method string, permission CuaSystemPermission, locale string) map[string]any {
				return map[string]any{"method": method, "permission": string(permission), "locale": locale}
			}})
		acMust(t, err)
		f.access = f.install.ApplicationAccess
	} else {
		f.access, err = NewApplicationAccess(ctx, f.store)
		acMust(t, err)
	}
	f.client = f.native.client(t, ctx)
	return f
}

func (f *acFixture) createAgent(sessionID string) *agent.AgentHandle {
	f.t.Helper()
	handle, err := f.agents.Create(f.ctx, agent.CreateAgentOptions{SessionID: session.SessionID(sessionID),
		AgentOptions: &agent.AgentOptions{Provider: "mock", Model: "mock"}})
	acMust(f.t, err)
	return handle
}

func (f *acFixture) newClient() *NativeClient { return f.native.client(f.t, f.ctx) }

func (f *acFixture) cuaAccess() *CuaAccess {
	f.t.Helper()
	service, ok := cordis.Get(f.ctx, CuaAccessKey)
	if !ok || service == nil {
		f.t.Fatal("cuaAccess unavailable")
	}
	return service
}

var acSignal = context.Background()

func (f *acFixture) selectApp(owner agent.Agent, client *NativeClient, handle CuaAppHandle, identity ApplicationAuthorization) error {
	return f.access.Select(owner, client, handle, identity, acSignal, "")
}

func (f *acFixture) run(client *NativeClient, handle CuaAppHandle, value string) (string, error) {
	return Run(f.access, client, handle, acSignal, func(context.Context) (string, error) { return value, nil }, nil)
}

// ---------------------------------------------------------------------------
// Assertions

func acNoErr(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// acRejects is `rejects.toThrow(text)`.
func acRejects(t testing.TB, err error, text string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error containing %q", text)
	}
	if text != "" && !strings.Contains(acErrorText(err), text) {
		t.Fatalf("error %q does not contain %q", acErrorText(err), text)
	}
}

// acErrorText includes the NativeError code (DSH messages carry it via the
// error name/code in toThrow matching).
func acErrorText(err error) string {
	text := err.Error()
	if native, ok := AsNativeError(err); ok {
		text = native.Code + ": " + text
	}
	return text
}

func acResolves(t testing.TB, got string, err error, want string) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func acEqual[T any](t testing.TB, got, want T) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Fatalf("got %s\nwant %s", g, w)
	}
}

// acSubset is toMatchObject over a string map.
func acSubset(t testing.TB, got, want map[string]string) {
	t.Helper()
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("[%s] = %q, want %q", key, got[key], value)
		}
	}
}

func acJSON(t testing.TB, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	acMust(t, err)
	return string(encoded)
}

func acCount(t testing.TB, name string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %d, want %d", name, got, want)
	}
}

func acWaitFor(t testing.TB, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func acRecv[T any](t testing.TB, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}

// acAsync runs fn in a goroutine and returns its eventual error.
func acAsync(fn func() error) <-chan error {
	out := make(chan error, 1)
	go func() { out <- fn() }()
	return out
}

func acIDs(apps []CuaApplicationGrant) []CuaApplicationId {
	ids := []CuaApplicationId{}
	for _, app := range apps {
		ids = append(ids, app.ID)
	}
	return ids
}

// ---------------------------------------------------------------------------
// Storage composition (DSH Storage + JsonStorage + Domains plugins)

type acStorageRoot struct {
	root      string
	storages  string
	directory string
}

func newACStorageRoot(t *testing.T) *acStorageRoot {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	acMust(t, err)
	r := &acStorageRoot{root: root, storages: filepath.Join(root, "storages"), directory: filepath.Join(root, "profile")}
	acMust(t, os.Mkdir(r.directory, 0o755))
	return r
}

// mount provides the profile and the json-backed domain storage on ctx; it
// returns the domain storage fiber.
func (r *acStorageRoot) mount(t testing.TB, ctx cordis.Context, profile string) *cordis.Fiber {
	t.Helper()
	_, err := ctx.Provide(appboot.ProfileContextKey, &appboot.ProfileContext{Dir: profile})
	acMust(t, err)
	_, err = ctx.Plugin(storage.Plugin{}, nil)
	acMust(t, err)
	_, err = ctx.Plugin(storagejson.Plugin{}, map[string]any{"root": r.storages})
	acMust(t, err)
	fiber, err := ctx.Plugin(storagedomain.Plugin{}, map[string]any{"backend": "json"})
	acMust(t, err)
	if fiber.State() != cordis.Active {
		t.Fatalf("storage domain: %v", fiber.Error())
	}
	return fiber
}

// ---------------------------------------------------------------------------
// Gateway (real `cuaAccess/*` Remote dispatch)

type acGateway struct {
	service *gateway.TypertGatewayService
	peer    *connection.Peer
}

func newACGateway(t testing.TB, ctx cordis.Context) *acGateway {
	t.Helper()
	service, err := cordis.Require(ctx, gateway.Key)
	acMust(t, err)
	peer, err := connection.NewPeer(ctx, connection.PeerOptions{Principal: connection.Principal{Kind: "owner"}})
	acMust(t, err)
	return &acGateway{service: service, peer: peer}
}

func (g *acGateway) invoke(method string, args map[string]any) (string, error) {
	raw := map[string]json.RawMessage{}
	for key, value := range args {
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		raw[key] = encoded
	}
	result, err := g.service.Invoke(gateway.InvokeRemoteRequest{Namespace: CuaAccessServiceName, Method: method, Args: raw, Peer: g.peer})
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(result)
	return string(encoded), err
}
