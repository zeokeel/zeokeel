// Ports of DSH packages/experimental/forge-session/tests/service.spec.ts: the
// bindings, discovery, track/dismiss, watch, and command-rule lifecycle of
// `ctx.forgeSession`, over a live Session store and projection registry.

package forgesession

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	sp "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

func TestListsCreatedBindingsWithTheirReferenceAndNoPollingResult(t *testing.T) {
	b := openBench(t, Config{}, nil)
	createPull(t, b.session, "create", fakePullURL(1))

	entries := b.service.ChangeRequests(b.session)
	if len(entries) != 1 {
		t.Fatalf("entries %+v", entries)
	}
	entry := entries[0]
	if entry.URL != fakePullURL(1) || entry.Origin != OriginCreated || entry.Update != nil {
		t.Fatalf("entry %+v", entry)
	}
	if entry.Ref == nil || entry.Ref.Number != 1 || entry.Ref.Repository.Host != "fake.test" {
		t.Fatalf("ref %+v", entry.Ref)
	}
}

func TestListsAURLThatNoProviderServesWithoutAReference(t *testing.T) {
	b := openBench(t, Config{}, nil)
	createPull(t, b.session, "create", "https://github.com/octo/demo/pull/5")

	entries := b.service.ChangeRequests(b.session)
	if len(entries) != 1 || entries[0].Ref != nil || entries[0].Update != nil {
		t.Fatalf("entries %+v", entries)
	}
}

func TestKeepsBindingsPerSession(t *testing.T) {
	b := openBench(t, Config{}, nil)
	stores, _ := b.root.Require(session.Key)
	other, err := stores.Create(b.root, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	createPull(t, b.session, "create", fakePullURL(1))

	if entries := b.service.ChangeRequests(other); len(entries) != 0 {
		t.Fatalf("other %+v", entries)
	}
}

func TestRecordsChangeRequestsFoundForAPushedBranch(t *testing.T) {
	b := openBench(t, Config{}, nil)
	b.provider.heads["feat"] = []forge.ChangeRequestRef{fakePull(7)}
	pushBranch(t, b.session, "push", "feat")

	waitFor(t, "discovery", func() bool { return len(records(b.session)) == 1 })
	sameJSON(t, "records", records(b.session), []BindingRecord{{Action: ActionDiscover, URL: fakePullURL(7)}})
	sameJSON(t, "lookups", b.provider.lookupNumbers(), []string{"feat"})
	entries := b.service.ChangeRequests(b.session)
	if len(entries) != 1 || entries[0].Origin != OriginDiscovered || entries[0].Ref == nil {
		t.Fatalf("entries %+v", entries)
	}
}

func TestNeverRestoresADismissedBinding(t *testing.T) {
	b := openBench(t, Config{}, nil)
	createPull(t, b.session, "create", fakePullURL(7))
	if err := b.service.Dismiss(b.session, fakePullURL(7)); err != nil {
		t.Fatal(err)
	}
	b.provider.heads["feat"] = []forge.ChangeRequestRef{fakePull(7)}
	pushBranch(t, b.session, "push", "feat")
	waitFor(t, "lookup", func() bool { return len(b.provider.lookupNumbers()) == 1 })
	time.Sleep(30 * time.Millisecond)

	sameJSON(t, "records", records(b.session), []BindingRecord{{Action: ActionDismiss, URL: fakePullURL(7)}})
	if entries := b.service.ChangeRequests(b.session); len(entries) != 0 {
		t.Fatalf("entries %+v", entries)
	}
}

func TestRecordsTheOpenChangeRequestsOfAReportedBranch(t *testing.T) {
	b := openBench(t, Config{}, nil)
	b.provider.heads["feat"] = []forge.ChangeRequestRef{fakePull(7), fakePull(8)}
	createPull(t, b.session, "create", fakePullURL(8))

	if err := b.service.DiscoverBranch(b.session, "fake.test:octo/demo.git", "feat"); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "lookups", b.provider.lookupNumbers(), []string{"feat"})
	sameJSON(t, "records", records(b.session), []BindingRecord{
		{Action: ActionDiscover, URL: fakePullURL(7)},
	})

	if err := b.service.DiscoverBranch(b.session, "github.com:octo/demo.git", "feat"); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "unserved", b.provider.lookupNumbers(), []string{"feat"})
}

func TestLooksUpAgainOnEveryPushOfABranch(t *testing.T) {
	b := openBench(t, Config{}, nil)
	pushBranch(t, b.session, "first", "feat")
	waitFor(t, "first lookup", func() bool { return len(b.provider.lookupNumbers()) == 1 })
	b.provider.heads["feat"] = []forge.ChangeRequestRef{fakePull(8)}
	pushBranch(t, b.session, "second", "feat")

	waitFor(t, "second lookup", func() bool { return len(records(b.session)) == 1 })
	sameJSON(t, "records", records(b.session), []BindingRecord{{Action: ActionDiscover, URL: fakePullURL(8)}})
}

func TestLogsAFailedLookupAndBindsNothing(t *testing.T) {
	b := openBench(t, Config{}, nil)
	b.provider.findImpl = func(string, context.Context) ([]forge.ChangeRequestRef, error) {
		return nil, errors.New("gh is not signed in")
	}
	pushBranch(t, b.session, "push", "feat")
	waitFor(t, "lookup", func() bool { return len(b.provider.lookupNumbers()) == 1 })
	time.Sleep(30 * time.Millisecond)

	if got := records(b.session); len(got) != 0 {
		t.Fatalf("records %+v", got)
	}
}

func TestTimesOutALookup(t *testing.T) {
	b := openBench(t, Config{DiscoveryTimeoutMs: 20}, nil)
	b.provider.findImpl = func(_ string, signal context.Context) ([]forge.ChangeRequestRef, error) {
		<-signal.Done()
		return nil, context.Cause(signal)
	}
	pushBranch(t, b.session, "push", "feat")
	waitFor(t, "lookup", func() bool { return len(b.provider.lookupNumbers()) == 1 })
	waitFor(t, "timeout", func() bool {
		b.provider.mu.Lock()
		defer b.provider.mu.Unlock()
		return b.provider.lookups[0].signal.Err() != nil
	})
	time.Sleep(30 * time.Millisecond)
	if got := records(b.session); len(got) != 0 {
		t.Fatalf("records %+v", got)
	}
}

func TestTracksAURLOnceUnderItsCanonicalForm(t *testing.T) {
	b := openBench(t, Config{}, nil)
	if err := b.service.Track(b.session, "http://FAKE.test/octo/demo/pull/3/files"); err != nil {
		t.Fatal(err)
	}
	if err := b.service.Track(b.session, fakePullURL(3)); err != nil {
		t.Fatal(err)
	}

	sameJSON(t, "records", records(b.session), []BindingRecord{{Action: ActionTrack, URL: fakePullURL(3)}})
	entries := b.service.ChangeRequests(b.session)
	if len(entries) != 1 || entries[0].Origin != OriginTracked || entries[0].Ref == nil || entries[0].Ref.Number != 3 {
		t.Fatalf("entries %+v", entries)
	}
}

func TestRejectsAURLThatNoProviderRecognizes(t *testing.T) {
	b := openBench(t, Config{}, nil)
	err := b.service.Track(b.session, "https://github.com/octo/demo/pull/1")
	if err == nil || err.Error() != `forge-session: no forge provider recognizes "https://github.com/octo/demo/pull/1"` {
		t.Fatalf("got %v", err)
	}
	if got := records(b.session); len(got) != 0 {
		t.Fatalf("records %+v", got)
	}
}

func TestDismissesAVisibleBindingOnceAndRestoresItThroughTrack(t *testing.T) {
	b := openBench(t, Config{}, nil)
	createPull(t, b.session, "create", fakePullURL(1))
	if err := b.service.Dismiss(b.session, fakePullURL(1)+"?tab=checks"); err != nil {
		t.Fatal(err)
	}
	if err := b.service.Dismiss(b.session, fakePullURL(1)); err != nil {
		t.Fatal(err)
	}
	if err := b.service.Dismiss(b.session, fakePullURL(9)); err != nil {
		t.Fatal(err)
	}
	if entries := b.service.ChangeRequests(b.session); len(entries) != 0 {
		t.Fatalf("entries %+v", entries)
	}

	if err := b.service.Track(b.session, fakePullURL(1)); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "records", records(b.session), []BindingRecord{
		{Action: ActionDismiss, URL: fakePullURL(1)},
		{Action: ActionTrack, URL: fakePullURL(1)},
	})
	entries := b.service.ChangeRequests(b.session)
	if len(entries) != 1 || entries[0].Origin != OriginCreated {
		t.Fatalf("entries %+v", entries)
	}
}

// watchLog records the lists one Session listener receives.
type watchLog struct {
	mu      sync.Mutex
	entries [][]SessionChangeRequest
}

func (l *watchLog) add(entries []SessionChangeRequest) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, entries)
}

func (l *watchLog) list() [][]SessionChangeRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]SessionChangeRequest{}, l.entries...)
}

func TestPollsVisibleChangeRequestsAndNotifiesAfterResultsAndBindings(t *testing.T) {
	b := openBench(t, Config{}, nil)
	createPull(t, b.session, "create", fakePullURL(1))
	createPull(t, b.session, "unserved", "https://github.com/octo/demo/pull/5")
	log := &watchLog{}
	if _, err := b.service.Watch(b.root, b.session, log.add, nil); err != nil {
		t.Fatal(err)
	}

	waitFor(t, "polled", func() bool {
		lists := log.list()
		return len(lists) > 0 && lists[len(lists)-1][0].Update != nil
	})
	last := log.list()[len(log.list())-1]
	if len(last) != 2 || last[0].URL != fakePullURL(1) || last[1].Ref != nil {
		t.Fatalf("list %+v", last)
	}

	createPull(t, b.session, "second", fakePullURL(2))
	waitFor(t, "second binding", func() bool {
		lists := log.list()
		if len(lists) == 0 {
			return false
		}
		current := lists[len(lists)-1]
		return len(current) == 3 && current[2].URL == fakePullURL(2)
	})
	waitFor(t, "second polled", func() bool {
		lists := log.list()
		current := lists[len(lists)-1]
		return len(current) >= 3 && current[2].Update != nil
	})
}

func TestDoesNotNotifyForEventsThatLeaveTheBindingsUnchanged(t *testing.T) {
	// A slow cadence keeps polling results out of the window under test; the
	// end of a turn that ran a tool may still poll (as in DSH), so the
	// assertion is on the binding set each delivery carries.
	b := openBenchWithForge(t, Config{}, nil, forge.Config{ActiveIntervalMs: 5_000, IdleIntervalMs: 5_000, MaxBackoffMs: 5_000, FetchTimeoutMs: 500})
	createPull(t, b.session, "create", fakePullURL(1))
	log := &watchLog{}
	if _, err := b.service.Watch(b.root, b.session, log.add, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first list", func() bool { return len(log.list()) >= 1 })
	time.Sleep(100 * time.Millisecond)
	before := len(log.list())
	baseline := visible(b.session, b.service)

	shellTurn(t, b.session, "list", "ls", "README.md")
	if err := b.service.Track(b.session, fakePullURL(1)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)

	for _, entries := range log.list()[before:] {
		urls := []string{}
		for _, entry := range entries {
			urls = append(urls, entry.URL)
		}
		sameJSON(t, "delivered bindings", urls, baseline)
	}
	if current := visible(b.session, b.service); len(current) != len(baseline) {
		t.Fatalf("bindings changed: %v", current)
	}
}

func TestFoldsCommandsARunBeforeARuleRegisters(t *testing.T) {
	b := openBench(t, Config{}, []*ForgeCommandRule{})
	createPull(t, b.session, "create", fakePullURL(1))
	if entries := b.service.ChangeRequests(b.session); len(entries) != 0 {
		t.Fatalf("entries before registration %+v", entries)
	}

	mount(t, b.root, rulesPlugin{rules: []*ForgeCommandRule{ghCommands()}}, nil)
	waitFor(t, "refolded", func() bool {
		entries := b.service.ChangeRequests(b.session)
		return len(entries) == 1 && entries[0].Origin == OriginCreated
	})
}

func TestRejectsAnInvalidDiscoveryTimeoutAtLoad(t *testing.T) {
	for _, value := range []float64{0, 1.5, 2_147_483_648} {
		root := cordis.Root()
		if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := root.Plugin(sp.Plugin{}, nil); err != nil {
			t.Fatal(err)
		}
		if err := forge.ActivateWith(root, forge.ActivateOptions{Clock: forge.SystemClock{}, Config: ptrConfig(forgeConfig())}); err != nil {
			t.Fatal(err)
		}
		fiber, err := root.Plugin(clockedForgeSessionPlugin{config: Config{DiscoveryTimeoutMs: value}}, nil)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		_ = root.DisposeAll()
		want := "forge-session: discoveryTimeoutMs must be a positive integer no greater than 2147483647"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v: got %v", value, err)
		}
	}
}

// clockedForgeSessionPlugin mounts the service with an explicit configuration.
type clockedForgeSessionPlugin struct{ config Config }

func (clockedForgeSessionPlugin) Name() string     { return ServiceName }
func (clockedForgeSessionPlugin) Inject() []string { return (&Plugin{}).Inject() }

func (p clockedForgeSessionPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return ActivateWith(ctx, p.config)
}

func TestUnregistersItsProjectionWhenTheServiceFiberIsDisposed(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	mount(t, root, session.Plugin{}, nil)
	mount(t, root, sp.Plugin{}, nil)
	if err := forge.ActivateWith(root, forge.ActivateOptions{Clock: forge.SystemClock{}, Config: ptrConfig(forgeConfig())}); err != nil {
		t.Fatal(err)
	}
	provider := newFakeProvider()
	mount(t, root, providerPlugin{provider: provider}, nil)
	serviceFiber := mount(t, root, clockedForgeSessionPlugin{config: Config{DiscoveryTimeoutMs: 30_000}}, nil)
	service, err := root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	mount(t, root, rulesPlugin{rules: []*ForgeCommandRule{ghCommands()}}, nil)
	stores, err := root.Require(session.Key)
	if err != nil {
		t.Fatal(err)
	}
	target, err := stores.Create(root, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	createPull(t, target, "create", fakePullURL(1))

	registries, err := root.Require(sp.Key)
	if err != nil {
		t.Fatal(err)
	}
	// The rule row above schedules an asynchronous rebuild that releases the
	// current projection and registers a new one at the compiled rules'
	// stateVersion (DSH `stateVersion: rules.version`). Wait for the service to
	// serve the new rules before capturing the row: asserting while the swap is
	// in flight compares a row from the old unit with a table mid-swap, which is
	// the intermittent `released unit map[]`.
	// Settle until the served version stops changing: a rebuild replaces the
	// unit at the compiled rules' `stateVersion`, so the row is stable only once
	// the swap has landed. Asserting across an in-flight swap is what made this
	// test flaky on a loaded CI machine.
	last := -1
	waitFor(t, "the projection re-registered with the new rules", func() bool {
		current, err := registries.Checkpoint(target)
		if err != nil {
			return false
		}
		got, ok := current["forgeChangeRequests"]
		if !ok {
			return false
		}
		stable := got.Ver == last
		last = got.Ver
		return stable
	})
	checkpoint, err := registries.Checkpoint(target)
	if err != nil {
		t.Fatal(err)
	}
	row, ok := checkpoint["forgeChangeRequests"]
	if !ok {
		t.Fatalf("checkpoint %+v", checkpoint)
	}

	serviceFiber.Dispose()

	released, err := registries.Checkpoint(target)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := released["forgeChangeRequests"]; !ok || got.Ver != row.Ver {
		t.Fatalf("released unit %+v", released)
	}
	fresh, err := stores.Create(root, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := registries.Checkpoint(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := empty["forgeChangeRequests"]; ok {
		t.Fatalf("new session still projected: %+v", empty)
	}
	pushBranch(t, target, "push", "feat")
	time.Sleep(50 * time.Millisecond)
	if lookups := provider.lookupNumbers(); len(lookups) != 0 {
		t.Fatalf("discovery ran after disposal: %v", lookups)
	}
	_ = service
}
