// Port of DSH packages/experimental/cua-windows/tests/loader-composition.spec.ts:
// Windows provider registration through the Loader without an interactive
// desktop. DSH runs it on win32 with NativeClient mocked; Go runs it on every
// Host by resolving the Host as native Windows and serving the shared native
// client from a scripted channel (the runtime seam), so the real CUA
// installation, tool, prompt and access pipeline is exercised.

package cuawindows

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	computeruse "github.com/zeokeel/zeokeel/packages/computer-use/computer-use"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	subprocesslocal "github.com/zeokeel/zeokeel/packages/subprocess/subprocess-local"
	agentlooptestkit "github.com/zeokeel/zeokeel/packages/test-support/agent-loop-testkit"
	"github.com/zeokeel/zeokeel/third_party/include"
	cordisloader "github.com/zeokeel/zeokeel/third_party/loader"
)

// nativeRequest is one request the scripted channel received.
type nativeRequest struct {
	ID     string         `json:"id"`
	Type   string         `json:"type"`
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

// fakeChannel is a scripted cua.NativeChannel (DSH's mocked NativeClient):
// queued results answer requests in order; other requests resolve null.
type fakeChannel struct {
	mu       sync.Mutex
	stdout   *bufferPipe
	pending  []byte
	requests []nativeRequest
	results  []any
	done     chan struct{}
	once     sync.Once
}

func (c *fakeChannel) init() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stdout == nil {
		c.stdout = newBufferPipe()
		c.done = make(chan struct{})
	}
}

// reply queues the next request's result.
func (c *fakeChannel) reply(result any) {
	c.init()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.results = append(c.results, result)
}

func (c *fakeChannel) recorded() []nativeRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]nativeRequest(nil), c.requests...)
}

func (c *fakeChannel) Stdin() io.Writer      { c.init(); return fakeChannelWriter{c} }
func (c *fakeChannel) Stdout() io.Reader     { c.init(); return c.stdout }
func (c *fakeChannel) Done() <-chan struct{} { c.init(); return c.done }
func (c *fakeChannel) Err() error            { return nil }
func (c *fakeChannel) WaitForClose() error   { return nil }

func (c *fakeChannel) Close() {
	c.init()
	c.once.Do(func() {
		c.stdout.CloseWithError(nil)
		close(c.done)
	})
}

type fakeChannelWriter struct{ channel *fakeChannel }

func (w fakeChannelWriter) Write(chunk []byte) (int, error) {
	c := w.channel
	c.mu.Lock()
	c.pending = append(c.pending, chunk...)
	var replies [][]byte
	for {
		newline := strings.IndexByte(string(c.pending), '\n')
		if newline < 0 {
			break
		}
		line := c.pending[:newline]
		c.pending = c.pending[newline+1:]
		var request nativeRequest
		if json.Unmarshal(line, &request) != nil || request.Type != "" {
			continue
		}
		c.requests = append(c.requests, request)
		var result any
		if len(c.results) > 0 {
			result, c.results = c.results[0], c.results[1:]
		}
		encoded, _ := json.Marshal(map[string]any{"id": request.ID, "result": result})
		replies = append(replies, append(encoded, '\n'))
	}
	c.mu.Unlock()
	for _, reply := range replies {
		_, _ = c.stdout.Write(reply)
	}
	return len(chunk), nil
}

// findEntry searches the Loader tree for an entry id.
func findEntry(entries []*cordisloader.Entry, id string) *cordisloader.Entry {
	for _, entry := range entries {
		if entry.ID() == id || entry.LocalID() == id {
			return entry
		}
		if subtree := entry.Subtree(); subtree != nil {
			if found := findEntry(subtree.Entries(), id); found != nil {
				return found
			}
		}
	}
	return nil
}

// blockText concatenates a result's content (DSH `JSON.stringify(content)`).
func blockText(blocks []llm.ContentBlock) string {
	encoded, _ := json.Marshal(blocks)
	return string(encoded)
}

func TestLoadsTheWindowsProviderRejectsInvalidInputAndForwardsApplicationSearches(t *testing.T) {
	m := mockLifecycle(t)
	channel := &fakeChannel{}
	channel.init()
	m.runtime.channel = channel
	// The real installation runs; only the Host and the native runtime are
	// replaced.
	installCua = cua.InstallCua
	directory := t.TempDir()
	ctx := cordis.Root()
	t.Cleanup(func() { _ = ctx.DisposeAll() })
	configPath := filepath.Join(directory, "provider.yml")
	fixture, err := os.ReadFile(filepath.Join("testdata", "provider.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := agentlooptestkit.MountDependencies(ctx, &agentlooptestkit.DependenciesOptions{WorkingDirectory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := ctx.Plugin(&sandboxpolicy.Plugin{}, map[string]any{"mode": "danger-full-access"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentlooptestkit.MountHarness(ctx); err != nil {
		t.Fatal(err)
	}
	for _, plugin := range []cordis.Plugin{computeruse.Plugin{}, subprocesslocal.Plugin{}} {
		if _, err := ctx.Plugin(plugin, nil); err != nil {
			t.Fatalf("%s: %v", plugin.Name(), err)
		}
	}
	executable := filepath.Join(directory, "node.exe")
	env := cordisloader.DefaultEnv()
	env.ExecPath = func() (string, error) { return executable, nil }
	loader, _, err := cordisloader.Start(ctx, cordisloader.Options{BaseDir: directory, Env: &env,
		Lookup: func(string) (registry.Factory, bool) { return nil, false },
		Builtins: map[string]registry.Factory{
			"include":          include.New,
			"windows-provider": func() cordis.Plugin { return &Plugin{} },
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Mount([]cordisloader.EntryOptions{{"name": "cordis:include", "config": map[string]any{"path": configPath}}}); err != nil {
		t.Fatal(err)
	}
	ctx.WhenIdle()
	entry := findEntry(loader.Entries(), "windows-provider")
	if entry == nil || entry.Fiber() == nil {
		t.Fatal("Loader did not activate the Windows provider")
	}
	if err := entry.Fiber().AwaitSettled(); err != nil || !entry.Active() {
		t.Fatalf("provider = %v (%v)", err, entry.ActivationError())
	}
	agents, _ := cordis.Get(ctx, agent.Key)
	toolsService, _ := cordis.Get(ctx, tools.Key)
	prompt, _ := cordis.Get(ctx, systemprompt.Key)
	handle, err := agents.Create(ctx, agent.CreateAgentOptions{SessionID: session.SessionID("cua-windows-loader")})
	if err != nil {
		t.Fatal(err)
	}
	owner := handle.Agent
	definition, err := toolsService.Get("cua", owner)
	if err != nil || definition == nil {
		t.Fatalf("cua tool = %v, %v", definition, err)
	}
	assembly, err := prompt.Assemble(context.Background(), agent.AssembleContextFor(owner))
	if err != nil {
		t.Fatal(err)
	}
	promptText := ""
	found := false
	for _, section := range assembly.Sections {
		if section.Name == "computer-use:dsh-cua" {
			promptText, found = section.Text, true
		}
	}
	if !found {
		t.Fatal("Windows CUA prompt section is missing")
	}
	for _, part := range []string{"Windows:", "a system reminder lists any remaining keys and mouse buttons"} {
		if !strings.Contains(promptText, part) {
			t.Fatalf("prompt lacks %q", part)
		}
	}
	if strings.Contains(promptText, "useSystemInput") {
		t.Fatal("prompt mentions useSystemInput")
	}
	var toggleMouse string
	for _, line := range strings.Split(promptText, "\n") {
		if strings.HasPrefix(line, "- toggleMouse(") {
			toggleMouse = line
		}
	}
	for _, part := range []string{"toggleMouse(mouseButton: 'left' | 'right' | 'middle', direction: 'down' | 'up') -> ActionResult",
		"Send 'up' to release a held button immediately.",
		"press or release the specified mouse button at the current pointer position without moving it."} {
		if !strings.Contains(toggleMouse, part) {
			t.Fatalf("toggleMouse line %q lacks %q", toggleMouse, part)
		}
	}
	if strings.Contains(toggleMouse, "Not implemented") {
		t.Fatal("toggleMouse is marked unimplemented")
	}
	expected, err := os.ReadFile(filepath.Join("testdata", "provider-prompt.expected.md"))
	if err != nil {
		t.Fatal(err)
	}
	if promptText+"\n" != string(expected) {
		got, want := promptText+"\n", string(expected)
		index := 0
		for index < len(got) && index < len(want) && got[index] == want[index] {
			index++
		}
		t.Fatalf("prompt differs at byte %d:\n got %.200q\nwant %.200q", index, got[index:], want[index:])
	}
	parameters, _ := json.Marshal(definition.Parameters)
	if strings.Contains(string(parameters), "useSystemInput") {
		t.Fatal("tool parameters mention useSystemInput")
	}
	execute := func(calls ...llm.ContentBlock) tools.ToolBatchResult {
		t.Helper()
		batch, err := toolsService.Execute(tools.ToolBatchInput{Agent: owner, Signal: context.Background(), Calls: calls})
		if err != nil {
			t.Fatal(err)
		}
		if len(batch.Results) != len(calls) {
			t.Fatalf("results = %d", len(batch.Results))
		}
		return batch
	}
	call := func(id, arguments string) llm.ContentBlock {
		return llm.ToolCallBlock(llm.ToolCallID(id), "cua", arguments)
	}
	batch := execute(
		call("invalid-window", `{"method":"screenshot","params":{"appHandle":"app","windowId":7}}`),
		call("unsupported-pointer", `{"method":"drag","params":{"appHandle":"app","windowId":"7","fromX":1,"fromY":1,"toX":2,"toY":2,"useSystemInput":true}}`),
	)
	if !batch.Results[1].Result.IsError || !strings.Contains(blockText(batch.Results[1].Result.Content), "useSystemInput") {
		t.Fatalf("drag = %+v", batch.Results[1].Result)
	}
	if !batch.Results[0].Result.IsError || !strings.Contains(blockText(batch.Results[0].Result.Content), "string") {
		t.Fatalf("screenshot = %+v", batch.Results[0].Result)
	}
	apps := []any{
		map[string]any{"id": "Fixture.Editor!App", "displayName": "Editor One", "identity": nil, "isRunning": false},
		map[string]any{"id": `C:\Tools\Editor.exe`, "displayName": "Editor Two", "identity": nil, "isRunning": true},
	}
	withPid := map[string]any{"id": `C:\Tools\Editor.exe`, "displayName": "Editor Two", "identity": nil, "isRunning": true, "pid": 4120}
	channel.reply([]any{apps[0], withPid})
	found2 := execute(call("find-apps", `{"method":"findApps","params":{"query":"Editor"}}`))
	if found2.Results[0].Result.IsError {
		t.Fatalf("findApps = %s", blockText(found2.Results[0].Result.Content))
	}
	assertValue := func(raw json.RawMessage) {
		t.Helper()
		var value any
		if err := json.Unmarshal(raw, &value); err != nil || !reflect.DeepEqual(value, apps) {
			t.Fatalf("value = %s", raw)
		}
	}
	assertValue(found2.Results[0].Result.Value)
	requests := channel.recorded()
	if len(requests) != 1 || requests[0].Method != "findApps" || requests[0].ID != "find-apps" ||
		!reflect.DeepEqual(requests[0].Params, map[string]any{"query": "Editor", "maxAppMatches": 20.0}) {
		t.Fatalf("requests = %+v", requests)
	}
	for _, query := range []string{`""`, "null"} {
		channel.reply(apps)
		callID := "all-apps-empty"
		if query == "null" {
			callID = "all-apps-null"
		}
		all := execute(call(callID, `{"method":"findApps","params":{"query":`+query+`}}`))
		if all.Results[0].Result.IsError {
			t.Fatalf("findApps(%s) = %s", query, blockText(all.Results[0].Result.Content))
		}
		assertValue(all.Results[0].Result.Value)
		requests := channel.recorded()
		last := requests[len(requests)-1]
		var want any
		_ = json.Unmarshal([]byte(query), &want)
		if last.ID != callID || last.Method != "findApps" || !reflect.DeepEqual(last.Params, map[string]any{"query": want, "maxAppMatches": 20.0}) {
			t.Fatalf("request = %+v", last)
		}
	}
	before := len(channel.recorded())
	denied := execute(call("launch-without-consent", `{"method":"launchApp","params":{"appHandle":"unselected-app"}}`))
	if !denied.Results[0].Result.IsError || !strings.Contains(blockText(denied.Results[0].Result.Content), "APP_ACCESS_REQUIRED") {
		t.Fatalf("launchApp = %+v", denied.Results[0].Result)
	}
	if len(channel.recorded()) != before {
		t.Fatal("launchApp reached the native helper without consent")
	}
	if err := entry.Fiber().Dispose(); err != nil {
		t.Fatal(err)
	}
	if definition, _ := toolsService.Get("cua", owner); definition != nil {
		t.Fatal("the cua tool survived provider unload")
	}
}
