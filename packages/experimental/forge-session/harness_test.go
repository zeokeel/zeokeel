// Harness for the forge-session service specs: live Session store and
// projection registry, the forge registry with a scripted provider, and the
// forgeSession service with command rules.

package forgesession

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// fakeRepository is the repository the fake provider serves.
var fakeRepository = forge.ForgeRepository{Forge: "fake", Host: "fake.test", Owner: "octo", Name: "demo"}

// fakePull builds a pull request reference in fakeRepository.
func fakePull(number int) forge.ChangeRequestRef {
	return forge.ChangeRequestRef{Repository: fakeRepository, Number: number}
}

// fakePullURL is the canonical URL of a fakeRepository pull request.
func fakePullURL(number int) string {
	return "https://fake.test/octo/demo/pull/" + itoa(number)
}

// fakeSnapshot is an open pull request snapshot with settled checks.
func fakeSnapshot(ref forge.ChangeRequestRef) forge.ChangeRequestSnapshot {
	author := "octo"
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	return forge.ChangeRequestSnapshot{
		Ref: ref, URL: fakePullURL(ref.Number), Title: "Change " + itoa(ref.Number), State: forge.StateOpen,
		Author: &author, HeadBranch: "feat", HeadSha: head, BaseBranch: "main", Additions: 12, Deletions: 3,
		Mergeability: forge.Mergeable, MergeReady: true,
		MergeMethods:   []forge.MergeMethod{forge.MergeMethodSquash, forge.MergeMethodMerge, forge.MergeMethodRebase},
		BranchUpdates:  []forge.BranchUpdateMethod{},
		ReviewDecision: forge.DecisionNone, Reviewers: []forge.ChangeRequestReviewer{}, Checks: []forge.ChangeRequestCheck{},
		ChecksRollup: forge.RollupSuccess, ClosingIssues: []forge.ChangeRequestIssue{}, UpdatedAt: "2026-10-09T00:00:00Z",
	}
}

// fakeProvider is the scripted forge provider of the service tests.
type fakeProvider struct {
	forgeName string
	hosts     []string

	mu          sync.Mutex
	heads       map[string][]forge.ChangeRequestRef
	lookups     []lookupCall
	fetches     [][]int
	findImpl    func(branch string, signal context.Context) ([]forge.ChangeRequestRef, error)
	fetchResult func(ref forge.ChangeRequestRef) forge.ChangeRequestSnapshot
}

type lookupCall struct {
	repository forge.ForgeRepository
	branch     string
	signal     context.Context
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{forgeName: "fake", hosts: []string{"fake.test"}, heads: map[string][]forge.ChangeRequestRef{}}
}

func (p *fakeProvider) Forge() string                              { return p.forgeName }
func (p *fakeProvider) Hosts() []string                            { return p.hosts }
func (p *fakeProvider) Label() string                              { return "Fake" }
func (p *fakeProvider) ChangeRequestNoun() forge.ChangeRequestNoun { return forge.NounPullRequest }

func (p *fakeProvider) MapRemote(url string) (forge.ForgeRepository, bool) {
	trimmed := strings.TrimSuffix(url, ".git")
	parts := strings.Split(trimmed, ":")
	if len(parts) != 2 || parts[0] != "fake.test" {
		return forge.ForgeRepository{}, false
	}
	names := strings.Split(parts[1], "/")
	if len(names) != 2 {
		return forge.ForgeRepository{}, false
	}
	return forge.ForgeRepository{Forge: p.forgeName, Host: "fake.test", Owner: names[0], Name: names[1]}, true
}

func (p *fakeProvider) ChangeRequestFromURL(url string) (forge.ChangeRequestRef, bool) {
	trimmed := url
	for _, scheme := range []string{"https://", "http://", "HTTPS://", "HTTP://"} {
		trimmed = strings.TrimPrefix(trimmed, scheme)
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) < 5 || !strings.EqualFold(parts[0], "fake.test") || parts[3] != "pull" {
		return forge.ChangeRequestRef{}, false
	}
	var number int
	if _, err := fmt.Sscanf(parts[4], "%d", &number); err != nil {
		return forge.ChangeRequestRef{}, false
	}
	repository := forge.ForgeRepository{Forge: p.forgeName, Host: "fake.test", Owner: parts[1], Name: parts[2]}
	return forge.ChangeRequestRef{Repository: repository, Number: number}, true
}

func (p *fakeProvider) ChangeRequestURL(ref forge.ChangeRequestRef) string {
	return "https://fake.test/" + ref.Repository.Owner + "/" + ref.Repository.Name + "/pull/" + itoa(ref.Number)
}

func (p *fakeProvider) Fetch(_ context.Context, refs []forge.ChangeRequestRef) (map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot], error) {
	numbers := []int{}
	results := map[forge.ChangeRequestKey]forge.Result[forge.ChangeRequestSnapshot]{}
	for _, ref := range refs {
		numbers = append(numbers, ref.Number)
		if p.fetchResult != nil {
			results[forge.ChangeRequestKeyOf(ref)] = forge.Read(p.fetchResult(ref))
			continue
		}
		results[forge.ChangeRequestKeyOf(ref)] = forge.Read(fakeSnapshot(ref))
	}
	p.mu.Lock()
	p.fetches = append(p.fetches, numbers)
	p.mu.Unlock()
	return results, nil
}

func (p *fakeProvider) FindByHead(signal context.Context, repository forge.ForgeRepository, branch string) ([]forge.ChangeRequestRef, error) {
	p.mu.Lock()
	p.lookups = append(p.lookups, lookupCall{repository: repository, branch: branch, signal: signal})
	implementation := p.findImpl
	p.mu.Unlock()
	if implementation != nil {
		return implementation(branch, signal)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.heads[branch], nil
}

func (p *fakeProvider) Readiness(context.Context, string) (forge.ForgeReadiness, error) {
	return forge.ForgeReadiness{State: forge.ReadinessReady}, nil
}

func (p *fakeProvider) MarkReady(context.Context, forge.ChangeRequestRef) (*forge.ForgeActionFailure, error) {
	return nil, nil
}

func (p *fakeProvider) Merge(context.Context, forge.ChangeRequestRef, forge.MergeRequest) (*forge.ForgeActionFailure, error) {
	return nil, nil
}

func (p *fakeProvider) Diff(context.Context, forge.ChangeRequestRef, string, *string) forge.Result[string] {
	return forge.Read("")
}

func (p *fakeProvider) FileText(context.Context, forge.ChangeRequestRef, string, string) forge.Result[string] {
	return forge.Read("")
}

func (p *fakeProvider) FileURL(ref forge.ChangeRequestRef, commit, path string) string {
	return "https://fake.test/" + ref.Repository.Owner + "/" + ref.Repository.Name + "/blob/" + commit + "/" + path
}

// lookupNumbers lists the branch of every head lookup.
func (p *fakeProvider) lookupNumbers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	branches := []string{}
	for _, entry := range p.lookups {
		branches = append(branches, entry.branch)
	}
	return branches
}

// bench is one live composition.
type bench struct {
	root       cordis.Context
	provider   *fakeProvider
	session    *session.Session
	service    *ForgeSessionService
	rulesFiber *cordis.Fiber
}

// forgeConfig is the forge cadence the service tests use (fast, but real
// timers).
func forgeConfig() forge.Config {
	return forge.Config{ActiveIntervalMs: 20, IdleIntervalMs: 60, MaxBackoffMs: 200, FetchTimeoutMs: 500}
}

// providerPlugin registers the fake provider from its own fiber.
type providerPlugin struct{ provider forge.Provider }

func (providerPlugin) Name() string     { return "forge-session-test-provider" }
func (providerPlugin) Inject() []string { return []string{forge.ServiceName} }

func (p providerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	registry, err := ctx.Require(forge.Key)
	if err != nil {
		return err
	}
	_, err = registry.Register(ctx, p.provider)
	return err
}

// rulesPlugin registers command rules from its own fiber.
type rulesPlugin struct{ rules []*ForgeCommandRule }

func (rulesPlugin) Name() string     { return "forge-session-test-rules" }
func (rulesPlugin) Inject() []string { return []string{ServiceName} }

func (p rulesPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	service, err := ctx.Require(Key)
	if err != nil {
		return err
	}
	for _, rule := range p.rules {
		if _, err := service.RegisterCommands(ctx, rule); err != nil {
			return err
		}
	}
	return nil
}

// openBench mounts the composition; rules == nil registers the GitHub rules.
func openBench(t *testing.T, config Config, rules []*ForgeCommandRule) *bench {
	return openBenchWithForge(t, config, rules, forgeConfig())
}

// openBenchWithForge mounts the composition with an explicit forge cadence.
func openBenchWithForge(t *testing.T, config Config, rules []*ForgeCommandRule, cadence forge.Config) *bench {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	clock := forge.SystemClock{}
	if err := forge.ActivateWith(root, forge.ActivateOptions{Clock: clock, Config: ptrConfig(cadence)}); err != nil {
		t.Fatal(err)
	}
	provider := newFakeProvider()
	mount(t, root, providerPlugin{provider: provider}, nil)
	if config.DiscoveryTimeoutMs == 0 {
		config.DiscoveryTimeoutMs = 30_000
	}
	if err := ActivateWith(root, config); err != nil {
		t.Fatal(err)
	}
	service, err := root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	stores, err := root.Require(session.Key)
	if err != nil {
		t.Fatal(err)
	}
	target, err := stores.Create(root, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{root: root, provider: provider, session: target, service: service}
	if rules == nil {
		rules = []*ForgeCommandRule{ghCommands()}
	}
	if rules != nil {
		b.rulesFiber = mount(t, root, rulesPlugin{rules: rules}, nil)
	}
	settleMicrotasks(t)
	return b
}

func ptrConfig(config forge.Config) *forge.Config { return &config }

// mount loads one plugin, failing the test when it does not activate.
func mount(t *testing.T, root cordis.Context, plugin cordis.Plugin, config cordis.Value) *cordis.Fiber {
	t.Helper()
	fiber, err := root.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return fiber
}

// settleMicrotasks waits for the projection rebuilds and discovery tasks queued
// so far.
func settleMicrotasks(t *testing.T) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
}

// waitFor polls until condition holds, up to two seconds.
func waitFor(t *testing.T, label string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", label)
}

// shellTurn appends one completed turn whose model runs the shell calls.
func shellTurn(t *testing.T, target *session.Session, callID, command, output string) {
	t.Helper()
	shellTurnWith(t, target, callID, command, output, "bash", false, -1)
}

// shellTurnWith appends one completed turn, optionally leaving it open (open >=
// 0 means the turn number to leave open).
func shellTurnWith(t *testing.T, target *session.Session, callID, command, output, tool string, isError bool, _ int) {
	t.Helper()
	turn := int(target.Seq()) + 1000
	appendEvent(t, target, session.EventTurnStart, session.TurnStartData{Turn: turn})
	appendEvent(t, target, session.EventStepStart, session.StepData{Turn: turn, Step: 1})
	appendEvent(t, target, session.EventToolCall, session.ToolCallData{
		Turn: turn, Step: 1, CallID: llm.ToolCallID(callID), Name: tool,
		Arguments: `{"command":` + jsonString(command) + `}`,
	})
	appendEvent(t, target, session.EventToolResult, session.ToolResultData{
		Turn: turn, Step: 1,
		Message: llm.Message{
			Role: "tool", ID: llm.MessageID("msg-" + callID),
			Source:     llm.MessageSource{Kind: "tool", CallID: llm.ToolCallID(callID)},
			ToolCallID: llm.ToolCallID(callID),
			Content:    []llm.ContentBlock{{Type: llm.BlockText, Text: output}},
			IsError:    &isError,
		},
	})
	appendEvent(t, target, session.EventStepEnd, session.StepData{Turn: turn, Step: 1})
	appendEvent(t, target, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}})
}

// startShellTurn appends a turn up to its results and returns the finisher.
func startShellTurn(t *testing.T, target *session.Session, callID, command, output string) func() {
	t.Helper()
	turn := 1
	appendEvent(t, target, session.EventTurnStart, session.TurnStartData{Turn: turn})
	appendEvent(t, target, session.EventStepStart, session.StepData{Turn: turn, Step: 1})
	appendEvent(t, target, session.EventToolCall, session.ToolCallData{
		Turn: turn, Step: 1, CallID: llm.ToolCallID(callID), Name: "bash",
		Arguments: `{"command":` + jsonString(command) + `}`,
	})
	appendEvent(t, target, session.EventToolResult, session.ToolResultData{
		Turn: turn, Step: 1,
		Message: llm.Message{
			Role: "tool", ID: llm.MessageID("msg-" + callID),
			Source:     llm.MessageSource{Kind: "tool", CallID: llm.ToolCallID(callID)},
			ToolCallID: llm.ToolCallID(callID),
			Content:    []llm.ContentBlock{{Type: llm.BlockText, Text: output}},
		},
	})
	return func() {
		appendEvent(t, target, session.EventStepEnd, session.StepData{Turn: turn, Step: 1})
		appendEvent(t, target, session.EventTurnEnd, session.TurnEndData{Turn: turn, Reason: session.TurnEndReason{Kind: "completed"}})
	}
}

// appendEvent appends one event, failing the test on rejection.
func appendEvent(t *testing.T, target *session.Session, eventType string, data any) {
	t.Helper()
	var surface *session.SurfaceIntent
	if sessionPartOfSurface(eventType) {
		intent := session.SurfaceIntent{SurfaceOp: session.AppendOp}
		surface = &intent
	}
	if _, err := target.Append(eventType, data, surface); err != nil {
		t.Fatalf("append %s: %v", eventType, err)
	}
}

// sessionPartOfSurface reports whether an event type carries a surface op.
func sessionPartOfSurface(eventType string) bool {
	for _, candidate := range session.SurfaceEventTypes {
		if candidate == eventType {
			return true
		}
	}
	return false
}

// create appends one completed `gh pr create` turn that prints `url`.
func createPull(t *testing.T, target *session.Session, callID, url string) {
	t.Helper()
	shellTurn(t, target, callID, "gh pr create --fill", url+"\n")
}

// pushBranch appends one completed `git push` turn of `branch`.
func pushBranch(t *testing.T, target *session.Session, callID, branch string) {
	t.Helper()
	shellTurn(t, target, callID, "git push -u origin "+branch, pushOutput(branch))
}

// records lists the plugin record payloads of one Session.
func records(target *session.Session) []BindingRecord {
	events := target.SnapshotEvents(0, target.Seq())
	out := []BindingRecord{}
	for _, event := range events {
		record, ok := session.PluginRecordOf(event)
		if !ok || record.Type != BINDING_RECORD {
			continue
		}
		var payload BindingRecord
		if event.DecodeData(&payload) == nil {
			out = append(out, payload)
		}
	}
	return out
}

// visible lists the URLs of the visible change requests of one Session.
func visible(target *session.Session, service *ForgeSessionService) []string {
	urls := []string{}
	for _, entry := range service.ChangeRequests(target) {
		urls = append(urls, entry.URL)
	}
	return urls
}
