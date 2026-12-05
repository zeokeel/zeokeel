// Port of DSH packages/skill/skill/tests/skill.spec.ts.

package skill

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/scope"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func memorySkill(name, description string, rank float64) SkillCandidate {
	return SkillCandidate{
		SkillSummary: SkillSummary{
			Name: name, Description: description,
			Invocation: SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
			Provider:   "memory", Source: "memory",
		},
		Rank:    rank,
		Locator: name + " body.",
	}
}

type memoryProvider struct {
	name       string
	mu         sync.Mutex
	candidates []SkillCandidate
	listCalls  atomic.Int32
}

func newMemory(candidates ...SkillCandidate) *memoryProvider {
	return &memoryProvider{name: "memory", candidates: candidates}
}

func (p *memoryProvider) Name() string { return p.name }

func (p *memoryProvider) List(SkillLookupOptions) (SkillProviderObservation, error) {
	p.listCalls.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	return CompleteObservation(slices.Clone(p.candidates)...), nil
}

func (p *memoryProvider) Get(candidate SkillCandidate, _ SkillLookupOptions) (*SkillDefinition, error) {
	return &SkillDefinition{SkillSummary: candidate.SkillSummary, Content: candidate.Locator.(string), Metadata: candidate.Metadata}, nil
}

func (p *memoryProvider) replace(candidates ...SkillCandidate) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.candidates = candidates
}

// funcProvider is an inline provider literal.
type funcProvider struct {
	name string
	list func(SkillLookupOptions) (SkillProviderObservation, error)
	get  func(SkillCandidate, SkillLookupOptions) (*SkillDefinition, error)
}

func (p funcProvider) Name() string { return p.name }
func (p funcProvider) List(o SkillLookupOptions) (SkillProviderObservation, error) {
	return p.list(o)
}
func (p funcProvider) Get(c SkillCandidate, o SkillLookupOptions) (*SkillDefinition, error) {
	if p.get == nil {
		return nil, nil
	}
	return p.get(c, o)
}

func loadLocator(c SkillCandidate, _ SkillLookupOptions) (*SkillDefinition, error) {
	return &SkillDefinition{SkillSummary: c.SkillSummary, Content: c.Locator.(string)}, nil
}

func setup(t *testing.T, config cordis.Value) (cordis.Context, *SkillRegistry) {
	t.Helper()
	root := cordis.Root()
	if _, err := root.Plugin(Plugin{}, config); err != nil {
		t.Fatal(err)
	}
	registry, ok := root.Get(Key)
	if !ok {
		t.Fatal("skills service missing")
	}
	return root, registry
}

func register(t *testing.T, ctx cordis.Context, r *SkillRegistry, provider SkillProvider) *cordis.Disposer {
	t.Helper()
	disposer, err := r.RegisterProvider(ctx, func(SkillProviderControl) (SkillProvider, error) { return provider, nil })
	if err != nil {
		t.Fatal(err)
	}
	return disposer
}

func names(t *testing.T, r *SkillRegistry, options SkillViewOptions) []string {
	t.Helper()
	listed, err := r.List(options)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, skill := range listed {
		out = append(out, skill.Name)
	}
	return out
}

func expectNames(t *testing.T, r *SkillRegistry, options SkillViewOptions, want ...string) {
	t.Helper()
	if got := names(t, r, options); !slices.Equal(got, append([]string{}, want...)) {
		t.Fatalf("names = %v, want %v", got, want)
	}
}

func get(t *testing.T, r *SkillRegistry, name string, options SkillViewOptions) *SkillDefinition {
	t.Helper()
	definition, err := r.Get(name, options)
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

func TestRegistersProvidersResolvesDuplicatesFirstWinsAndDisposesProviders(t *testing.T) {
	ctx, r := setup(t, nil)
	provider := newMemory(memorySkill("z-skill", "Z skill", 20), memorySkill("a-skill", "A skill", 10), memorySkill("shadowed", "Lower priority", 20))
	override := memorySkill("shadowed", "Higher priority", 5)
	override.Provider, override.Source, override.Locator = "override", "override", "Override body."
	disposeMemory := register(t, ctx, r, provider)
	register(t, ctx, r, funcProvider{name: "override", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		return CompleteObservation(override), nil
	}, get: loadLocator})

	listed, _ := r.List(SkillViewOptions{})
	var rows []string
	for _, skill := range listed {
		rows = append(rows, skill.Name+"|"+skill.Description+"|"+skill.Provider)
	}
	if !slices.Equal(rows, []string{"a-skill|A skill|memory", "shadowed|Higher priority|override", "z-skill|Z skill|memory"}) {
		t.Fatalf("rows = %v", rows)
	}
	if got := get(t, r, "shadowed", SkillViewOptions{}); got.Content != "Override body." {
		t.Fatalf("content = %q", got.Content)
	}
	sameRank := memorySkill("same-rank-skill", "Same rank", 10)
	sameRank.Provider = "same-rank"
	register(t, ctx, r, funcProvider{name: "same-rank", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		return CompleteObservation(sameRank), nil
	}})
	listed, _ = r.List(SkillViewOptions{})
	for _, skill := range listed {
		if skill.Name == "same-rank-skill" && skill.Provider != "same-rank" {
			t.Fatal("same rank provider")
		}
	}
	if _, err := r.RegisterProvider(ctx, func(SkillProviderControl) (SkillProvider, error) { return newMemory(), nil }); err == nil || !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("duplicate = %v", err)
	}
	var rejected context.Context
	if _, err := r.RegisterProvider(ctx, func(control SkillProviderControl) (SkillProvider, error) {
		rejected = control.Signal
		return funcProvider{name: "runtime"}, nil
	}); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("reserved = %v", err)
	}
	if rejected.Err() == nil {
		t.Fatal("reserved registration signal not aborted")
	}
	factoryFailure := errors.New("factory failed")
	var failed context.Context
	if _, err := r.RegisterProvider(ctx, func(control SkillProviderControl) (SkillProvider, error) {
		failed = control.Signal
		return nil, factoryFailure
	}); err != factoryFailure {
		t.Fatalf("factory = %v", err)
	}
	if context.Cause(failed) != factoryFailure {
		t.Fatal("factory failure is the abort reason")
	}

	disposeMemory.Dispose()
	expectNames(t, r, SkillViewOptions{}, "same-rank-skill", "shadowed")
}

func TestInvocationNeutralCatalogAndIndependentPolicies(t *testing.T) {
	ctx, r := setup(t, nil)
	for _, entry := range []struct {
		name       string
		invocation *SkillInvocationPolicy
	}{
		{"both", nil},
		{"model-only", &SkillInvocationPolicy{true, false}},
		{"user-only", &SkillInvocationPolicy{false, true}},
		{"trusted-only", &SkillInvocationPolicy{false, false}},
	} {
		if _, err := r.Register(ctx, SkillRegistration{Name: entry.name, Description: entry.name, Source: "runtime", Invocation: entry.invocation, Content: entry.name + " body."}); err != nil {
			t.Fatal(err)
		}
	}
	listed, _ := r.List(SkillViewOptions{})
	var model, user []string
	for _, skill := range listed {
		if IsModelInvocable(skill.Invocation) {
			model = append(model, skill.Name)
		}
		if IsUserInvocable(skill.Invocation) {
			user = append(user, skill.Name)
		}
	}
	expectNames(t, r, SkillViewOptions{}, "both", "model-only", "trusted-only", "user-only")
	if !slices.Equal(model, []string{"both", "model-only"}) || !slices.Equal(user, []string{"both", "user-only"}) {
		t.Fatalf("model=%v user=%v", model, user)
	}
	if got := get(t, r, "trusted-only", SkillViewOptions{}); got.Content != "trusted-only body." {
		t.Fatal(got.Content)
	}
	if got := get(t, r, "both", SkillViewOptions{}); got.Invocation != (SkillInvocationPolicy{true, true}) || got.Provider != "runtime" {
		t.Fatal(got)
	}
}

func TestRejectsMalformedCandidateScalars(t *testing.T) {
	for i, c := range []struct {
		patch    func(*SkillCandidate)
		expected string
	}{
		{func(c *SkillCandidate) { c.Name = "Bad_Name" }, `returned invalid skill name "Bad_Name"`},
		{func(c *SkillCandidate) { c.Description = "" }, "without a description"},
		{func(c *SkillCandidate) { c.Rank = posInf() }, "invalid rank"},
		{func(c *SkillCandidate) { c.Provider = "other" }, `for provider "other"`},
	} {
		ctx, r := setup(t, nil)
		candidate := memorySkill("candidate", "Candidate", 1)
		candidate.Provider = "candidate-provider"
		c.patch(&candidate)
		register(t, ctx, r, funcProvider{name: "candidate-provider", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
			return CompleteObservation(candidate), nil
		}})
		_, err := r.List(SkillViewOptions{})
		var skillErr *SkillError
		if err == nil || !strings.Contains(err.Error(), c.expected) || !errors.As(err, &skillErr) {
			t.Fatalf("case %d: %v", i, err)
		}
		if code, _ := dsherror.CodeOf(err); code != SKILL_INVALID_DEFINITION || skillErr.Name != "SkillError" {
			t.Fatalf("case %d code %q", i, code)
		}
	}
}

func posInf() float64 { var zero float64; return 1 / zero }

func TestBorrowsTheExactLookupOptions(t *testing.T) {
	ctx, r := setup(t, nil)
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seen []SkillLookupOptions
	register(t, ctx, r, funcProvider{name: "memory", list: func(o SkillLookupOptions) (SkillProviderObservation, error) {
		seen = append(seen, o)
		return CompleteObservation(memorySkill("borrowed", "Borrowed", 1)), nil
	}, get: func(c SkillCandidate, o SkillLookupOptions) (*SkillDefinition, error) {
		seen = append(seen, o)
		return loadLocator(c, o)
	}})
	options := SkillViewOptions{SkillLookupOptions: SkillLookupOptions{Cwd: "/work", Signal: signal}}
	if got := get(t, r, "borrowed", options); got.Content != "borrowed body." {
		t.Fatal(got)
	}
	if len(seen) != 2 || seen[0].Cwd != "/work" || seen[0].Signal != signal || seen[1].Signal != signal {
		t.Fatalf("seen = %v", seen)
	}
}

func TestRechecksCancellationAfterCachedDiscovery(t *testing.T) {
	ctx, r := setup(t, nil)
	loads := 0
	register(t, ctx, r, funcProvider{name: "memory", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		return CompleteObservation(memorySkill("cached", "Cached", 1)), nil
	}, get: func(c SkillCandidate, o SkillLookupOptions) (*SkillDefinition, error) {
		loads++
		return loadLocator(c, o)
	}})
	expectNames(t, r, SkillViewOptions{}, "cached")
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("cancelled after discovery")
	cancel(reason)
	if _, err := r.Get("cached", SkillViewOptions{SkillLookupOptions: SkillLookupOptions{Signal: signal}}); err != reason {
		t.Fatalf("err = %v", err)
	}
	if loads != 0 {
		t.Fatal("provider loaded after abort")
	}
}

func TestCachesDiscoverySkipsFailingProvidersAndInvalidatesOnRuntimeSkills(t *testing.T) {
	ctx, r := setup(t, map[string]any{"collectCacheMaxEntries": 1})
	provider := newMemory(memorySkill("first-skill", "First", 10))
	register(t, ctx, r, provider)
	expectNames(t, r, SkillViewOptions{}, "first-skill")
	provider.replace(memorySkill("second-skill", "Second", 10))
	expectNames(t, r, SkillViewOptions{}, "first-skill")

	disposeRuntime, err := r.Register(ctx, SkillRegistration{
		Name: "runtime-skill", Description: "Runtime", Source: "runtime",
		ResourceBase: &SkillResourceBase{Kind: "opaque", Description: "runtime memory"},
		Path:         "memory://runtime-skill", Metadata: map[string]any{"owner": "tests"}, Content: "Runtime body.",
	})
	if err != nil {
		t.Fatal(err)
	}
	expectNames(t, r, SkillViewOptions{}, "runtime-skill", "second-skill")
	if got := get(t, r, "runtime-skill", SkillViewOptions{}); got.Content != "Runtime body." || got.Path != "memory://runtime-skill" || got.Metadata["owner"] != "tests" {
		t.Fatal(got)
	}
	disposeRuntime.Dispose()
	names(t, r, SkillViewOptions{SkillLookupOptions: SkillLookupOptions{Cwd: "/tmp/first-cache-key"}})
	names(t, r, SkillViewOptions{SkillLookupOptions: SkillLookupOptions{Cwd: "/tmp/second-cache-key"}})

	var fail atomic.Bool
	fail.Store(true)
	var flakyCalls atomic.Int32
	flaky := memorySkill("flaky-skill", "Flaky", 10)
	flaky.Provider = "flaky"
	register(t, ctx, r, funcProvider{name: "flaky", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		flakyCalls.Add(1)
		if fail.Load() {
			return SkillProviderObservation{}, errors.New("transient discovery failure")
		}
		return CompleteObservation(flaky), nil
	}})
	incomplete, err := r.Snapshot(SkillViewOptions{})
	if err != nil || incomplete.Complete || len(incomplete.Skills) != 1 || incomplete.Skills[0].Name != "second-skill" || flakyCalls.Load() != 1 {
		t.Fatalf("incomplete = %+v %v %d", incomplete, err, flakyCalls.Load())
	}
	expectNames(t, r, SkillViewOptions{}, "second-skill")
	if flakyCalls.Load() != 2 {
		t.Fatal("incomplete catalogs are not cached")
	}
	fail.Store(false)
	expectNames(t, r, SkillViewOptions{}, "flaky-skill", "second-skill")
	expectNames(t, r, SkillViewOptions{}, "flaky-skill", "second-skill")
	if flakyCalls.Load() != 3 {
		t.Fatalf("flaky calls = %d", flakyCalls.Load())
	}
}

func TestKeepsIncompleteObservationCandidatesLoadableWithoutCaching(t *testing.T) {
	ctx, r := setup(t, nil)
	var listCalls atomic.Int32
	candidate := memorySkill("available-skill", "Available", 10)
	candidate.Provider = "incomplete-candidates"
	register(t, ctx, r, funcProvider{name: "incomplete-candidates", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		listCalls.Add(1)
		return SkillProviderObservation{Candidates: []SkillCandidate{candidate}, Complete: false}, nil
	}, get: loadLocator})
	snapshot, _ := r.Snapshot(SkillViewOptions{})
	if snapshot.Complete || len(snapshot.Skills) != 1 {
		t.Fatal(snapshot)
	}
	if got := get(t, r, "available-skill", SkillViewOptions{}); got.Content != "available-skill body." {
		t.Fatal(got)
	}
	expectNames(t, r, SkillViewOptions{}, "available-skill")
	if listCalls.Load() != 3 {
		t.Fatalf("list calls = %d", listCalls.Load())
	}
}

func TestInvalidatesOnlyTheExactRegisteredProvider(t *testing.T) {
	ctx, r := setup(t, nil)
	provider := newMemory(memorySkill("first-skill", "First", 10))
	var control SkillProviderControl
	dispose, err := r.RegisterProvider(ctx, func(given SkillProviderControl) (SkillProvider, error) {
		control = given
		return provider, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot, _ := r.Snapshot(SkillViewOptions{}); !snapshot.Complete {
		t.Fatal("complete")
	}
	provider.replace(memorySkill("second-skill", "Second", 10))
	expectNames(t, r, SkillViewOptions{}, "first-skill")
	control.Invalidate()
	expectNames(t, r, SkillViewOptions{}, "second-skill")
	dispose.Dispose()
	if control.Signal.Err() == nil {
		t.Fatal("signal not aborted on dispose")
	}
	replacement := newMemory(memorySkill("replacement-skill", "Replacement", 10))
	register(t, ctx, r, replacement)
	expectNames(t, r, SkillViewOptions{}, "replacement-skill")
	control.Invalidate()
	expectNames(t, r, SkillViewOptions{}, "replacement-skill")
	if replacement.listCalls.Load() != 1 {
		t.Fatalf("replacement list calls = %d", replacement.listCalls.Load())
	}
}

func TestEmitsCatalogInvalidations(t *testing.T) {
	ctx, r := setup(t, nil)
	var changes atomic.Int32
	if _, err := ctx.On(EventChange, func([]cordis.Value) cordis.EventResult { changes.Add(1); return cordis.Continue() }); err != nil {
		t.Fatal(err)
	}
	var control SkillProviderControl
	disposeProvider, _ := r.RegisterProvider(ctx, func(given SkillProviderControl) (SkillProvider, error) {
		control = given
		return newMemory(memorySkill("provider-skill", "Provider", 10)), nil
	})
	expect := func(n int32) {
		t.Helper()
		if changes.Load() != n {
			t.Fatalf("changes = %d, want %d", changes.Load(), n)
		}
	}
	expect(1)
	control.Invalidate()
	expect(2)
	disposeRuntime, _ := r.Register(ctx, SkillRegistration{Name: "runtime-skill", Description: "Runtime", Source: "runtime", Content: "Runtime body."})
	expect(3)
	disposeRuntime.Dispose()
	expect(4)
	disposeProvider.Dispose()
	expect(5)
	control.Invalidate()
	expect(5)
}

func TestRetriesAnInFlightCatalogInvalidatedByItsProvider(t *testing.T) {
	ctx, r := setup(t, nil)
	started := make(chan struct{})
	gate := make(chan struct{})
	provider := newMemory(memorySkill("fresh-skill", "Fresh", 10))
	var calls atomic.Int32
	var control SkillProviderControl
	if _, err := r.RegisterProvider(ctx, func(given SkillProviderControl) (SkillProvider, error) {
		control = given
		return funcProvider{name: "memory", list: func(o SkillLookupOptions) (SkillProviderObservation, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-gate
				return CompleteObservation(memorySkill("stale-skill", "Stale", 10)), nil
			}
			return provider.List(o)
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	result := make(chan []string)
	go func() { result <- names(t, r, SkillViewOptions{}) }()
	<-started
	control.Invalidate()
	close(gate)
	if got := <-result; !slices.Equal(got, []string{"fresh-skill"}) || calls.Load() != 2 {
		t.Fatalf("got %v calls %d", got, calls.Load())
	}
}

func TestBoundsRepeatedInFlightInvalidation(t *testing.T) {
	ctx, r := setup(t, nil)
	var listCalls atomic.Int32
	if _, err := r.RegisterProvider(ctx, func(control SkillProviderControl) (SkillProvider, error) {
		return funcProvider{name: "self-invalidating", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
			n := listCalls.Add(1)
			control.Invalidate()
			candidate := memorySkill("bounded-skill", "Attempt "+string(rune('0'+n)), 10)
			candidate.Provider = "self-invalidating"
			return CompleteObservation(candidate), nil
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := r.Snapshot(SkillViewOptions{})
	if snapshot.Complete || snapshot.Skills[0].Description != "Attempt 2" || listCalls.Load() != 2 {
		t.Fatalf("%+v %d", snapshot, listCalls.Load())
	}
	snapshot, _ = r.Snapshot(SkillViewOptions{})
	if snapshot.Skills[0].Description != "Attempt 4" || listCalls.Load() != 4 {
		t.Fatalf("%+v %d", snapshot, listCalls.Load())
	}
}

func TestInvalidatesAProviderWhoseLoadedDefinitionChangedIdentity(t *testing.T) {
	ctx, r := setup(t, nil)
	var listCalls atomic.Int32
	candidate := memorySkill("old-name", "Old name", 1)
	candidate.Provider = "renamed"
	register(t, ctx, r, funcProvider{name: "renamed", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		listCalls.Add(1)
		return CompleteObservation(candidate), nil
	}, get: func(c SkillCandidate, _ SkillLookupOptions) (*SkillDefinition, error) {
		summary := c.SkillSummary
		summary.Name = "new-name"
		return &SkillDefinition{SkillSummary: summary, Content: "Fresh body."}, nil
	}})
	if got := get(t, r, "old-name", SkillViewOptions{}); got != nil {
		t.Fatal(got)
	}
	names(t, r, SkillViewOptions{})
	if listCalls.Load() != 2 {
		t.Fatalf("list calls = %d", listCalls.Load())
	}
}

func TestReturnsNilWhenACandidateDisappearsAndPropagatesLoadFailures(t *testing.T) {
	ctx, r := setup(t, nil)
	vanished := memorySkill("vanished-skill", "Vanished", 10)
	vanished.Provider = "vanished-body"
	register(t, ctx, r, funcProvider{name: "vanished-body", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		return CompleteObservation(vanished), nil
	}})
	if got := get(t, r, "vanished-skill", SkillViewOptions{}); got != nil {
		t.Fatal(got)
	}
	failing := memorySkill("failing-skill", "Failing", 10)
	failing.Provider = "failing-loader"
	register(t, ctx, r, funcProvider{name: "failing-loader", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		return CompleteObservation(failing), nil
	}, get: func(SkillCandidate, SkillLookupOptions) (*SkillDefinition, error) {
		return nil, errors.New("load failed")
	}})
	signal, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := r.Get("failing-skill", SkillViewOptions{SkillLookupOptions: SkillLookupOptions{Signal: signal}}); err == nil || err.Error() != "load failed" {
		t.Fatalf("err = %v", err)
	}
}

func TestAbandonsAnInFlightCatalogWhenProviderRegistrationsChange(t *testing.T) {
	ctx, r := setup(t, nil)
	started := make(chan struct{})
	gate := make(chan struct{})
	stale := memorySkill("stale-skill", "Stale", 10)
	stale.Provider = "delayed"
	dispose := register(t, ctx, r, funcProvider{name: "delayed", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		close(started)
		<-gate
		return CompleteObservation(stale), nil
	}})
	result := make(chan []string)
	go func() { result <- names(t, r, SkillViewOptions{}) }()
	<-started
	dispose.Dispose()
	close(gate)
	if got := <-result; len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestStopsWaitingForDiscoveryWhenItsLookupSignalAborts(t *testing.T) {
	ctx, r := setup(t, nil)
	started := make(chan struct{})
	held := make(chan struct{})
	defer close(held)
	var seen context.Context
	register(t, ctx, r, funcProvider{name: "uncooperative", list: func(o SkillLookupOptions) (SkillProviderObservation, error) {
		seen = o.Signal
		close(started)
		<-held
		return CompleteObservation(), nil
	}})
	signal, cancel := context.WithCancelCause(context.Background())
	reason := errors.New("discovery cancelled")
	outcome := make(chan error, 1)
	go func() {
		_, err := r.List(SkillViewOptions{SkillLookupOptions: SkillLookupOptions{Signal: signal}})
		outcome <- err
	}()
	<-started
	cancel(reason)
	select {
	case err := <-outcome:
		if err != reason {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
	if seen != signal {
		t.Fatal("signal not borrowed")
	}
}

func TestRejectsInvalidRuntimeRegistrationsAndIgnoresDuplicates(t *testing.T) {
	ctx, r := setup(t, nil)
	if _, err := r.Register(ctx, SkillRegistration{Name: "Bad_Name", Description: "Bad", Source: "runtime", Content: "bad"}); err == nil || !strings.Contains(err.Error(), "invalid skill name") {
		t.Fatal(err)
	}
	if _, err := r.Register(ctx, SkillRegistration{Name: "no-description", Source: "runtime", Content: "bad"}); err == nil || !strings.Contains(err.Error(), "requires a description") {
		t.Fatal(err)
	}
	if get(t, r, "missing-skill", SkillViewOptions{}) != nil || get(t, r, "Bad_Name", SkillViewOptions{}) != nil {
		t.Fatal("missing")
	}
	disposeFirst, _ := r.Register(ctx, SkillRegistration{Name: "same-skill", Description: "First", Source: "runtime", Content: "first"})
	disposeSecond, _ := r.Register(ctx, SkillRegistration{Name: "same-skill", Description: "Second", Source: "runtime", Content: "second"})
	disposeSecond.Dispose()
	if got := get(t, r, "same-skill", SkillViewOptions{}); got.Description != "First" {
		t.Fatal(got)
	}
	disposeFirst.Dispose()
	if get(t, r, "same-skill", SkillViewOptions{}) != nil {
		t.Fatal("disposed")
	}
}

func TestInvalidRegistryCaps(t *testing.T) {
	for _, value := range []float64{0, 1.5, -1} {
		if _, err := NewSkillRegistry(cordis.Root(), Config{CollectCacheMaxEntries: &value}); err == nil ||
			err.Error() != "skill: collectCacheMaxEntries must be an integer greater than or equal to 1" {
			t.Fatalf("cap %v: %v", value, err)
		}
	}
}

func TestRenderSkillContent(t *testing.T) {
	text := RenderSkillContent("demo-skill", "memory", &SkillResourceBase{Kind: "directory", Path: "/tmp/demo"}, "Do the thing.")
	want := strings.Join([]string{
		`<skill_content name="demo-skill">`,
		"<skill_resources>",
		"Base directory for this skill: /tmp/demo",
		"Resolve relative paths mentioned by this skill against the base directory before using them. Load referenced resources only as needed.",
		"</skill_resources>",
		"",
		"<skill_instructions>",
		"Do the thing.",
		"</skill_instructions>",
		"</skill_content>",
	}, "\n")
	if text != want {
		t.Fatalf("text =\n%s", text)
	}
	url := RenderSkillContent("url-skill", "memory", &SkillResourceBase{Kind: "url", URL: "https://example.test/base/"}, "Body.")
	if !strings.Contains(url, "Base URL for this skill: https://example.test/base/") ||
		!strings.Contains(url, "Resolve relative URLs mentioned by this skill against the base URL before using them.") {
		t.Fatal(url)
	}
	if opaque := RenderSkillContent("opaque-skill", "memory", &SkillResourceBase{Kind: "opaque", Description: "archive <bundle>"}, "Body."); !strings.Contains(opaque, "Resources for this skill: archive &lt;bundle&gt;") {
		t.Fatal(opaque)
	}
	if fallback := RenderSkillContent("provider-skill", "remote <hub>", nil, "Body."); !strings.Contains(fallback, `Resources for this skill are managed by provider "remote &lt;hub&gt;".`) {
		t.Fatal(fallback)
	}
	hostile := RenderSkillContent(`x"&<y`, "memory", &SkillResourceBase{Kind: "directory", Path: "/tmp"}, "Keep </skill_content> and <tags> as-is.")
	if !strings.Contains(hostile, `<skill_content name="x&quot;&amp;&lt;y">`) || !strings.Contains(hostile, "Keep </skill_content> and <tags> as-is.") {
		t.Fatal(hostile)
	}
}

type presetKey struct{ preset string }

func mustScope(t *testing.T, ctx cordis.Context, key scope.ScopeKey) *scope.Scope {
	t.Helper()
	s, err := scope.CreateScope(ctx, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func scoped(key scope.ScopeKey) SkillViewOptions { return SkillViewOptions{Scope: key} }

func TestFilesAScopedProviderIntoItsLayerOnly(t *testing.T) {
	ctx, r := setup(t, nil)
	register(t, ctx, r, newMemory(memorySkill("global-skill", "Global", 100)))
	presetKey := &presetKey{"a"}
	preset := mustScope(t, ctx, presetKey)
	candidate := memorySkill("preset-skill", "Preset", 300)
	candidate.Provider, candidate.Source, candidate.Locator = "preset-local", "preset", "Preset body."
	register(t, preset.Ctx, r, funcProvider{name: "preset-local", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		return CompleteObservation(candidate), nil
	}, get: loadLocator})
	expectNames(t, r, SkillViewOptions{}, "global-skill")
	expectNames(t, r, scoped(scope.ScopeOf(preset.Ctx)), "global-skill", "preset-skill")
	if got := get(t, r, "preset-skill", scoped(presetKey)); got.Content != "Preset body." {
		t.Fatal(got)
	}
	if get(t, r, "preset-skill", SkillViewOptions{}) != nil {
		t.Fatal("leaked into global view")
	}
	_ = preset.Dispose()
}

func TestNearestLayerWinsRegardlessOfRank(t *testing.T) {
	ctx, r := setup(t, nil)
	register(t, ctx, r, newMemory(memorySkill("shared-name", "Global wins ranks", 10)))
	key := &presetKey{"shadow"}
	preset := mustScope(t, ctx, key)
	shadow := memorySkill("shared-name", "Preset shadow", 900)
	shadow.Provider, shadow.Locator = "preset-local", "Preset shadow body."
	register(t, preset.Ctx, r, funcProvider{name: "preset-local", list: func(SkillLookupOptions) (SkillProviderObservation, error) {
		return CompleteObservation(shadow), nil
	}, get: loadLocator})
	listed, _ := r.List(scoped(key))
	if len(listed) != 1 || listed[0].Description != "Preset shadow" {
		t.Fatal(listed)
	}
	if got := get(t, r, "shared-name", scoped(key)); got.Content != "Preset shadow body." {
		t.Fatal(got)
	}
	global, _ := r.List(SkillViewOptions{})
	if global[0].Description != "Global wins ranks" {
		t.Fatal(global)
	}
	_ = preset.Dispose()
}

func TestResolvesTheScopeChainAndRecomposeFollowsTheNewParent(t *testing.T) {
	ctx, r := setup(t, nil)
	keyA, keyB := &presetKey{"a"}, &presetKey{"b"}
	presetA, presetB := mustScope(t, ctx, keyA), mustScope(t, ctx, keyB)
	for _, entry := range []struct {
		s     *scope.Scope
		label string
	}{{presetA, "a"}, {presetB, "b"}} {
		if _, err := r.Register(entry.s.Ctx, SkillRegistration{Name: "skill-" + entry.label, Description: "Skill " + entry.label, Source: "preset", Content: "Body " + entry.label + "."}); err != nil {
			t.Fatal(err)
		}
	}
	agentKey := &presetKey{"agent"}
	binding, err := scope.BindScopeParent(agentKey, keyA)
	if err != nil {
		t.Fatal(err)
	}
	expectNames(t, r, scoped(agentKey), "skill-a")
	if err := binding.Rebind(keyB); err != nil {
		t.Fatal(err)
	}
	expectNames(t, r, scoped(agentKey), "skill-b")
	_ = presetA.Dispose()
	_ = presetB.Dispose()
}

func TestScopesProviderNameUniquenessPerLayer(t *testing.T) {
	ctx, r := setup(t, nil)
	register(t, ctx, r, newMemory())
	keyA, keyB := &presetKey{"a"}, &presetKey{"b"}
	presetA, presetB := mustScope(t, ctx, keyA), mustScope(t, ctx, keyB)
	register(t, presetA.Ctx, r, newMemory(memorySkill("a-only", "A", 100)))
	register(t, presetB.Ctx, r, newMemory(memorySkill("b-only", "B", 100)))
	if _, err := r.RegisterProvider(presetA.Ctx, func(SkillProviderControl) (SkillProvider, error) { return newMemory(), nil }); err == nil ||
		err.Error() != `a skill provider named "memory" is already registered in this scope` {
		t.Fatal(err)
	}
	expectNames(t, r, scoped(keyA), "a-only")
	expectNames(t, r, scoped(keyB), "b-only")
	_ = presetA.Dispose()
	_ = presetB.Dispose()
}

func TestRuntimeDuplicatesPerLayerAndScopedShadowing(t *testing.T) {
	ctx, r := setup(t, nil)
	if _, err := r.Register(ctx, SkillRegistration{Name: "told-twice", Description: "Global runtime", Source: "runtime", Content: "Global body."}); err != nil {
		t.Fatal(err)
	}
	key := &presetKey{"runtime"}
	preset := mustScope(t, ctx, key)
	disposeShadow, err := r.Register(preset.Ctx, SkillRegistration{Name: "told-twice", Description: "Preset runtime", Source: "preset", Content: "Preset body."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Register(preset.Ctx, SkillRegistration{Name: "told-twice", Description: "Ignored", Source: "preset", Content: "Ignored."}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, r, "told-twice", scoped(key)); got.Content != "Preset body." {
		t.Fatal(got)
	}
	if got := get(t, r, "told-twice", SkillViewOptions{}); got.Content != "Global body." {
		t.Fatal(got)
	}
	disposeShadow.Dispose()
	if got := get(t, r, "told-twice", scoped(key)); got.Content != "Global body." {
		t.Fatal(got)
	}
	_ = preset.Dispose()
}

func TestDisposedScopedRegistrationLeavesItsViewAndNotifies(t *testing.T) {
	ctx, r := setup(t, nil)
	var changes atomic.Int32
	if _, err := ctx.On(EventChange, func([]cordis.Value) cordis.EventResult { changes.Add(1); return cordis.Continue() }); err != nil {
		t.Fatal(err)
	}
	key := &presetKey{"hmr"}
	preset := mustScope(t, ctx, key)
	register(t, preset.Ctx, r, newMemory(memorySkill("scoped-skill", "Scoped", 100)))
	expectNames(t, r, scoped(key), "scoped-skill")
	notified := changes.Load()
	_ = preset.Dispose()
	if changes.Load() <= notified {
		t.Fatal("no change notification")
	}
	expectNames(t, r, scoped(key))
}

func TestScopedProviderControlInvalidatesOnlyWhileLive(t *testing.T) {
	ctx, r := setup(t, nil)
	key := &presetKey{"invalidate"}
	preset := mustScope(t, ctx, key)
	provider := newMemory(memorySkill("watched", "Watched", 100))
	var control SkillProviderControl
	dispose, err := r.RegisterProvider(preset.Ctx, func(given SkillProviderControl) (SkillProvider, error) {
		control = given
		return provider, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	expectNames(t, r, scoped(key), "watched")
	provider.replace(memorySkill("replaced", "Replaced", 100))
	control.Invalidate()
	expectNames(t, r, scoped(key), "replaced")
	dispose.Dispose()
	provider.replace(memorySkill("ignored", "Ignored", 100))
	control.Invalidate()
	expectNames(t, r, scoped(key))
	_ = preset.Dispose()
}
