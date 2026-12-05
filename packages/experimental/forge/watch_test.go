// Ports of DSH packages/experimental/forge/tests/watch.spec.ts and
// tests/cadence.spec.ts: when polls run, what one fetch reads, and what
// watchers receive.

package forge

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// watchLog records the updates one watcher receives.
type watchLog struct {
	mu      sync.Mutex
	updates []ChangeRequestUpdate
}

func (l *watchLog) add(update ChangeRequestUpdate) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.updates = append(l.updates, update)
}

func (l *watchLog) list() []ChangeRequestUpdate {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ChangeRequestUpdate{}, l.updates...)
}

func (l *watchLog) last() (ChangeRequestUpdate, bool) {
	updates := l.list()
	if len(updates) == 0 {
		return ChangeRequestUpdate{}, false
	}
	return updates[len(updates)-1], true
}

// snapshotWatch registers one snapshot watcher.
func snapshotWatch(t *testing.T, ctx cordis.Context, service *ForgeService, target ChangeRequestRef, options *ChangeRequestWatchOptions) (*watchLog, *cordis.Disposer) {
	t.Helper()
	log := &watchLog{}
	stop, err := service.Watch(ctx, target, log.add, options)
	if err != nil {
		t.Fatal(err)
	}
	return log, stop
}

func TestFetchesANewWatchAtOnceAndKeepsTheLatestResult(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, &fakePlain{fakeCore{state}})
	log, _ := snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1}})
	updates := log.list()
	if len(updates) != 1 || updates[0].FetchedAt != 1_000_000 || updates[0].Snapshot == nil {
		t.Fatalf("updates %+v", updates)
	}
	sameJSON(t, "latest", service.Latest(ref(1)), updates[0])
	if service.Latest(ref(2)) != nil {
		t.Fatal("unwatched change request has a result")
	}
}

func TestKeepsPollingManyRounds(t *testing.T) {
	config := Config{ActiveIntervalMs: 1, IdleIntervalMs: 1, MaxBackoffMs: 1, FetchTimeoutMs: 500}
	ctx, service, clock := forgeContext(t, config)
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, &fakePlain{fakeCore{state}})
	log, _ := snapshotWatch(t, ctx, service, ref(1), nil)

	for step := 0; step < 300 && len(log.list()) < 1_000; step++ {
		clock.Advance(t, service, 10)
	}
	if len(log.list()) < 1_000 {
		t.Fatalf("only %d updates", len(log.list()))
	}
}

func TestBatchesDueChangeRequestsOfOneForgeIntoOneFetch(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)
	snapshotWatch(t, ctx, service, ref(2), nil)

	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1, 2}})
}

func TestPollsPendingAtTheActiveIntervalSettledAtTheIdleIntervalAndStopsAtTerminal(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	key := ChangeRequestKeyOf(ref(1))
	pending := snapshot(ref(1))
	pending.ChecksRollup = RollupPending
	state.results[key] = Read(pending)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)
	clock.Advance(t, service, 999)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	state.results[key] = Read(snapshot(ref(1)))
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 4_999)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	merged := snapshot(ref(1))
	merged.State = StateMerged
	state.results[key] = Read(merged)
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 60_000)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	// A submission still polls a merged change request at once.
	if _, err := service.SubmitReview(signal(), ref(1), ForgeReviewRequest{Kind: ReviewRequestReview, HeadSha: strings.Repeat("a", 40), Event: ReviewEventComment}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestBacksOffAfterConsecutiveFailuresUpToTheCapAndResets(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	provide(t, ctx, &fakePlain{fakeCore{state}})
	log, _ := snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)
	first, _ := log.last()
	if first.Failure == nil || first.Failure.Code != FailureNotFound {
		t.Fatalf("first %+v", first)
	}
	clock.Advance(t, service, int64(testConfig().ActiveIntervalMs)*2-1)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 3_999)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 5_999)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	pending := snapshot(ref(1))
	pending.ChecksRollup = RollupPending
	state.results[ChangeRequestKeyOf(ref(1))] = Read(pending)
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 1_000)
	if len(state.fetchCalls()) != 5 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestRunsOneFetchPerLaneWhileAnotherLaneProceeds(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	slow := newFake("fake")
	held := &heldProvider{}
	slow.fetchImpl = func(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		var results map[ChangeRequestKey]Result[ChangeRequestSnapshot]
		err := held.hold(signal, func() {
			results = map[ChangeRequestKey]Result[ChangeRequestSnapshot]{}
			for _, entry := range refs {
				value := snapshot(entry)
				value.ChecksRollup = RollupPending
				results[ChangeRequestKeyOf(entry)] = Read(value)
			}
		})
		return results, err
	}
	quick := newFake("other", "other.test")
	other := ChangeRequestRef{Repository: ForgeRepository{Forge: "other", Host: "other.test", Owner: "o", Name: "r"}, Number: 5}
	quick.results[ChangeRequestKeyOf(other)] = Read(snapshot(other))
	provide(t, ctx, &fakePlain{fakeCore{slow}})
	provide(t, ctx, &fakePlain{fakeCore{quick}})

	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)

	snapshotWatch(t, ctx, service, ref(2), nil)
	snapshotWatch(t, ctx, service, other, nil)
	clock.Advance(t, service, 0)
	sameJSON(t, "slow", numbers(slow.fetchCalls()), [][]int{{1}})
	sameJSON(t, "quick", numbers(quick.fetchCalls()), [][]int{{5}})

	held.release()
	clock.Advance(t, service, 0)
	sameJSON(t, "slow after release", numbers(slow.fetchCalls()), [][]int{{1}, {2}})
}

func TestStopsPollingAfterTheLastListenerLeaves(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	pending := snapshot(ref(1))
	pending.ChecksRollup = RollupPending
	state.results[ChangeRequestKeyOf(ref(1))] = Read(pending)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	first, firstStop := snapshotWatch(t, ctx, service, ref(1), nil)
	second, secondStop := snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)

	firstStop.Dispose()
	clock.Advance(t, service, 1_000)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	if len(first.list()) != 1 {
		t.Fatalf("first updates %d", len(first.list()))
	}
	secondStop.Dispose()
	secondStop.Dispose()
	clock.Advance(t, service, 10_000)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	if service.Latest(ref(1)) != nil {
		t.Fatal("latest survived the last watcher")
	}
	_ = second
}

func TestRefreshesAWatchAtOnceIncludingAfterATerminalState(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	merged := snapshot(ref(1))
	merged.State = StateMerged
	state.results[ChangeRequestKeyOf(ref(1))] = Read(merged)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 60_000)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}

	service.Refresh(ref(1), nil)
	service.Refresh(ref(9), nil)
	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1}, {1}})
}

func TestPollsAtOnceAfterAnActionSettlesWhateverItsOutcome(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	draft := snapshot(ref(1))
	draft.Draft = true
	state.results[ChangeRequestKeyOf(ref(1))] = Read(draft)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}

	if _, err := service.MarkReady(signal(), ref(1)); err != nil {
		t.Fatal(err)
	}
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}

	state.actionResult = &ForgeActionFailure{Code: ActionFailed, Message: "Pull Request is not mergeable"}
	if _, err := service.Merge(signal(), ref(1), MergeRequest{Method: MergeMethodMerge, HeadSha: strings.Repeat("a", 40)}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestPassesTheBaseCommitOfTheLatestStatusToADiffAtItsHeadOnly(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	head := strings.Repeat("a", 40)
	withBase := snapshot(ref(1))
	base := strings.Repeat("e", 40)
	withBase.BaseSha = &base
	state.results[ChangeRequestKeyOf(ref(1))] = Read(withBase)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)

	state.readResult = Read("diff --git a/x b/x")
	if result, err := service.Diff(signal(), ref(1), head); err != nil || result.Failure != nil {
		t.Fatalf("diff %+v %v", result, err)
	}
	if result, err := service.Diff(signal(), ref(1), strings.Repeat("f", 40)); err != nil || result.Failure != nil {
		t.Fatalf("diff %+v %v", result, err)
	}
	if result, err := service.Diff(signal(), ref(2), head); err != nil || result.Failure != nil {
		t.Fatalf("diff %+v %v", result, err)
	}

	if len(state.diffBaseList()) != 3 {
		t.Fatalf("diff calls %d", len(state.diffBaseList()))
	}
	if state.diffBaseList()[0] == nil || *state.diffBaseList()[0] != base {
		t.Fatalf("first base %v", state.diffBaseList()[0])
	}
	if state.diffBaseList()[1] != nil || state.diffBaseList()[2] != nil {
		t.Fatalf("later bases %v %v", state.diffBaseList()[1], state.diffBaseList()[2])
	}
}

func TestPollsAtOnceAfterAStaleDiffReadAndOnlyOncePerHead(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)
	head := strings.Repeat("a", 40)

	state.readResult = Read("diff --git a/x b/x")
	service.Diff(signal(), ref(1), head)
	state.readResult = Failed[string](ForgeFailure{Code: FailureNotFound, Message: "gone"})
	service.Diff(signal(), ref(1), head)
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}

	state.readResult = Failed[string](ForgeFailure{Code: FailureStale, Message: "the head moved"})
	if result, _ := service.Diff(signal(), ref(1), head); result.Failure == nil || result.Failure.Code != FailureStale {
		t.Fatalf("diff %+v", result)
	}
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	// A later stale read at the same head waits for the regular cadence.
	service.Diff(signal(), ref(1), head)
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, int64(testConfig().IdleIntervalMs))
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	// Another head may poll at once again.
	service.Diff(signal(), ref(1), strings.Repeat("b", 40))
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestPollsAtOnceAfterEveryAcceptedReviewWriteAndOncePerStaleHead(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, allProvider(state))
	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)
	head := strings.Repeat("a", 40)
	write := ForgeReviewWrite{Kind: ReviewWriteReply, HeadSha: head, Thread: "thread-1", Body: "Done"}

	result, err := service.WriteReview(signal(), ref(1), write)
	if err != nil || !result.OK {
		t.Fatalf("write %+v %v", result, err)
	}
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	state.writeReview = func(context.Context, ChangeRequestRef, ForgeReviewWrite) ForgeReviewWriteResult {
		return ForgeReviewWriteResult{OK: false, Code: "unknown", Message: "connection reset"}
	}
	service.WriteReview(signal(), ref(1), write)
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	state.writeReview = func(context.Context, ChangeRequestRef, ForgeReviewWrite) ForgeReviewWriteResult {
		return ForgeReviewWriteResult{OK: false, Code: "stale", Message: "the head moved"}
	}
	if result, _ := service.WriteReview(signal(), ref(1), write); result.Code != "stale" {
		t.Fatalf("write %+v", result)
	}
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	service.WriteReview(signal(), ref(1), write)
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	state.writeReview = func(context.Context, ChangeRequestRef, ForgeReviewWrite) ForgeReviewWriteResult {
		return ForgeReviewWriteResult{OK: false, Code: "unsupported", Message: "no writes"}
	}
	service.WriteReview(signal(), ref(1), write)
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestReportsUnavailableWhenTheProviderThrowsOmitsOrIsRemoved(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.fetchImpl = func(context.Context, []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		return nil, errors.New("network down")
	}
	fiber := provide(t, ctx, &fakePlain{fakeCore{state}})
	log, _ := snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)
	last, _ := log.last()
	if last.Failure == nil || last.Failure.Message != "network down" || last.Failure.Code != FailureUnavailable {
		t.Fatalf("last %+v", last)
	}
	state.fetchImpl = func(context.Context, []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		return nil, errors.New("plain failure")
	}
	clock.Advance(t, service, 2_000)
	last, _ = log.last()
	if last.Failure == nil || last.Failure.Message != "plain failure" {
		t.Fatalf("last %+v", last)
	}
	state.fetchImpl = func(context.Context, []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		return map[ChangeRequestKey]Result[ChangeRequestSnapshot]{}, nil
	}
	clock.Advance(t, service, 4_000)
	last, _ = log.last()
	if last.Failure == nil || last.Failure.Message != "provider returned no result for "+string(ChangeRequestKeyOf(ref(1))) {
		t.Fatalf("last %+v", last)
	}

	fiber.Dispose()
	last, _ = log.last()
	if last.Failure == nil || last.Failure.Message != `no provider is registered for "fake"` {
		t.Fatalf("last %+v", last)
	}
	clock.Advance(t, service, 6_000)
	if len(log.list()) != 5 {
		t.Fatalf("updates %d", len(log.list()))
	}
	last, _ = log.last()
	if last.Failure == nil || last.Failure.Message != `no provider is registered for "fake"` {
		t.Fatalf("last %+v", last)
	}
}

func TestNotifiesOnlyTheWatchesOfTheForgeWhoseProviderLeft(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	leaving := newFake("fake")
	leaving.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	staying := newFake("other", "other.test")
	other := ChangeRequestRef{Repository: ForgeRepository{Forge: "other", Host: "other.test", Owner: "o", Name: "r"}, Number: 5}
	staying.results[ChangeRequestKeyOf(other)] = Read(snapshot(other))
	fiber := provide(t, ctx, &fakePlain{fakeCore{leaving}})
	provide(t, ctx, &fakePlain{fakeCore{staying}})
	affected, _ := snapshotWatch(t, ctx, service, ref(1), nil)
	unaffected, _ := snapshotWatch(t, ctx, service, other, nil)
	clock.Advance(t, service, 0)

	fiber.Dispose()

	last, _ := affected.last()
	if last.Failure == nil || last.Failure.Code != FailureUnavailable {
		t.Fatalf("affected %+v", last)
	}
	if len(unaffected.list()) != 1 {
		t.Fatalf("unaffected %d", len(unaffected.list()))
	}
}

func TestDropsTheResultOfAFetchWhoseWatchEndedWhileItWasInFlight(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	held := &heldProvider{}
	state.fetchImpl = func(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		var results map[ChangeRequestKey]Result[ChangeRequestSnapshot]
		err := held.hold(signal, func() {
			results = map[ChangeRequestKey]Result[ChangeRequestSnapshot]{}
			for _, entry := range refs {
				results[ChangeRequestKeyOf(entry)] = Read(snapshot(entry))
			}
		})
		return results, err
	}
	provide(t, ctx, &fakePlain{fakeCore{state}})
	log, stop := snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)

	stop.Dispose()
	held.release()
	clock.Advance(t, service, 0)

	if len(log.list()) != 0 {
		t.Fatalf("updates %+v", log.list())
	}
	if service.Latest(ref(1)) != nil {
		t.Fatal("latest set")
	}
}

func TestAbortsAFetchThatOutlivesFetchTimeoutMs(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	held := &heldProvider{}
	signals := &signalLog{}
	state.fetchImpl = func(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		signals.add(signal)
		var results map[ChangeRequestKey]Result[ChangeRequestSnapshot]
		err := held.hold(signal, func() {
			results = map[ChangeRequestKey]Result[ChangeRequestSnapshot]{}
			for _, entry := range refs {
				results[ChangeRequestKeyOf(entry)] = Read(snapshot(entry))
			}
		})
		return results, err
	}
	provide(t, ctx, &fakePlain{fakeCore{state}})
	log, _ := snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)
	clock.Advance(t, service, 500)

	if signals.count() != 1 || signals.cause(0) == nil {
		t.Fatalf("signals %d", signals.count())
	}
	updates := log.list()
	if len(updates) != 1 || updates[0].FetchedAt != 1_000_500 || updates[0].Failure == nil ||
		updates[0].Failure.Message != "FORGE_FETCH_TIMEOUT after 500ms" {
		t.Fatalf("updates %+v", updates)
	}
}

// signalLog records the signals provider calls received.
type signalLog struct {
	mu      sync.Mutex
	signals []context.Context
}

func (l *signalLog) add(signal context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.signals = append(l.signals, signal)
}

func (l *signalLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.signals)
}

func (l *signalLog) cause(index int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if index >= len(l.signals) {
		return nil
	}
	return context.Cause(l.signals[index])
}

func TestCancelsFetchesWithoutNotifyingWhenTheServiceIsDisposed(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	clock := newManualClock(1_000_000)
	serviceFiber, err := mountErr(root, clockedPlugin{clock: clock, config: testConfig()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	service, err := root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	state := newFake("fake")
	held := &heldProvider{}
	signals := &signalLog{}
	state.fetchImpl = func(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		signals.add(signal)
		return nil, held.hold(signal, func() {})
	}
	provide(t, root, &fakePlain{fakeCore{state}})
	log, _ := snapshotWatch(t, root, service, ref(1), nil)
	clock.Advance(t, service, 0)

	// Disposal waits for the aborted call, so release it once the signal fired.
	disposed := make(chan struct{})
	go func() {
		serviceFiber.Dispose()
		close(disposed)
	}()
	for i := 0; i < 2_000 && (signals.count() != 1 || signals.cause(0) == nil); i++ {
		stdSleep()
	}
	held.release()
	<-disposed

	if len(log.list()) != 0 {
		t.Fatalf("updates %+v", log.list())
	}
	if clock.pending() != 0 {
		t.Fatalf("timers %d", clock.pending())
	}
}

func TestKeepsNotifyingOtherListenersWhenOneThrows(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, &fakePlain{fakeCore{state}})
	if _, err := service.Watch(ctx, ref(1), func(ChangeRequestUpdate) { panic("listener failed") }, nil); err != nil {
		t.Fatal(err)
	}
	log, _ := snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)

	if len(log.list()) != 1 {
		t.Fatalf("updates %d", len(log.list()))
	}
}

func TestPollsClosedRequestsAtTheIdleCadenceAndPublishesReopening(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	key := ChangeRequestKeyOf(ref(1))
	closed := snapshot(ref(1))
	closed.State = StateClosed
	state.results[key] = Read(closed)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	log, _ := snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)
	last, _ := log.last()
	if last.Snapshot == nil || last.Snapshot.State != StateClosed {
		t.Fatalf("last %+v", last)
	}
	state.results[key] = Read(snapshot(ref(1)))
	clock.Advance(t, service, int64(testConfig().IdleIntervalMs)-1)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 1)
	last, _ = log.last()
	if last.Snapshot == nil || last.Snapshot.State != StateOpen {
		t.Fatalf("last %+v", last)
	}
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestPollsEveryFifteenSecondsWhileChecksRunAndEverySixtyAfterByDefault(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	clock := newManualClock(1_000_000)
	if err := Activate(root, clock, nil); err != nil {
		t.Fatal(err)
	}
	service, err := root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	state := newFake("fake")
	key := ChangeRequestKeyOf(ref(1))
	pending := snapshot(ref(1))
	pending.ChecksRollup = RollupPending
	state.results[key] = Read(pending)
	provide(t, root, &fakePlain{fakeCore{state}})
	snapshotWatch(t, root, service, ref(1), nil)

	clock.Advance(t, service, 14_999)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	state.results[key] = Read(snapshot(ref(1)))
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 59_999)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

// stdSleep parks briefly while a goroutine makes progress.
func stdSleep() { time.Sleep(time.Millisecond) }
