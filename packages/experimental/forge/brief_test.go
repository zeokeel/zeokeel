// Ports of DSH packages/experimental/forge/tests/brief.spec.ts and
// tests/parts.spec.ts: brief watches, and fetches split by a provider's batch
// size. tests/cadence.spec.ts contributes the cadence cases below.

package forge

import (
	"context"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// briefLog records the brief updates one watcher receives.
type briefLog struct {
	mu      sync.Mutex
	updates []ChangeRequestBriefUpdate
}

func (l *briefLog) add(update ChangeRequestBriefUpdate) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.updates = append(l.updates, update)
}

func (l *briefLog) list() []ChangeRequestBriefUpdate {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ChangeRequestBriefUpdate{}, l.updates...)
}

func (l *briefLog) last() (ChangeRequestBriefUpdate, bool) {
	updates := l.list()
	if len(updates) == 0 {
		return ChangeRequestBriefUpdate{}, false
	}
	return updates[len(updates)-1], true
}

func briefWatch(t *testing.T, ctx cordis.Context, service *ForgeService, target ChangeRequestRef, known *ChangeRequestKnownState) (*briefLog, *cordis.Disposer) {
	t.Helper()
	log := &briefLog{}
	stop, err := service.WatchBrief(ctx, target, log.add, known)
	if err != nil {
		t.Fatal(err)
	}
	return log, stop
}

func TestReadsAChangeRequestThatOnlyBriefWatchersWatchThroughFetchBriefs(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, briefingProvider(state))
	log, _ := briefWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)

	sameJSON(t, "brief fetches", numbers(state.briefCalls()), [][]int{{1}})
	if len(state.fetchCalls()) != 0 {
		t.Fatalf("snapshot fetches %d", len(state.fetchCalls()))
	}
	updates := log.list()
	if len(updates) != 1 || updates[0].FetchedAt != 1_000_000 || updates[0].Brief == nil {
		t.Fatalf("updates %+v", updates)
	}
	sameJSON(t, "brief", *updates[0].Brief, snapshot(ref(1)).Brief())
	if service.Latest(ref(1)) != nil {
		t.Fatal("brief watch published a snapshot")
	}
	clock.Advance(t, service, 5_000)
	sameJSON(t, "second brief", numbers(state.briefCalls()), [][]int{{1}, {1}})
}

func TestReadsSnapshotsForBriefWatchersWhenTheProviderReadsNoBriefs(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, &fakePlain{fakeCore{state}})
	log, _ := briefWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1}})
	updates := log.list()
	if len(updates) != 1 || updates[0].Brief == nil {
		t.Fatalf("updates %+v", updates)
	}
	sameJSON(t, "brief", *updates[0].Brief, snapshot(ref(1)).Brief())
	latest := service.Latest(ref(1))
	if latest == nil || latest.Snapshot == nil {
		t.Fatalf("latest %+v", latest)
	}
}

func TestReadsTheSnapshotWhileASnapshotWatcherRemainsThenTheBriefAgain(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	running := snapshot(ref(1))
	running.ChecksRollup = RollupPending
	state.results[ChangeRequestKeyOf(ref(1))] = Read(running)
	provide(t, ctx, briefingProvider(state))
	list, _ := briefWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)

	panel, panelStop := snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)
	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1}})
	if len(panel.list()) != 1 {
		t.Fatalf("panel updates %+v", panel.list())
	}
	updates := list.list()
	if len(updates) != 2 {
		t.Fatalf("brief updates %+v", updates)
	}
	sameJSON(t, "second brief", *updates[1].Brief, running.Brief())

	clock.Advance(t, service, 1_000)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	if len(state.briefCalls()) != 1 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}

	panelStop.Dispose()
	clock.Advance(t, service, 1_000)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	if len(state.briefCalls()) != 2 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
	last, _ := list.last()
	if last.FetchedAt != 1_002_000 || last.Brief == nil {
		t.Fatalf("last %+v", last)
	}
	latest := service.Latest(ref(1))
	if latest == nil || latest.FetchedAt != 1_001_000 {
		t.Fatalf("latest %+v", latest)
	}
}

func TestDeliversAFailedBriefReadToBriefWatchersOnlyAndKeepsTheSnapshot(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	key := ChangeRequestKeyOf(ref(1))
	state.results[key] = Read(snapshot(ref(1)))
	provide(t, ctx, briefingProvider(state))
	list, _ := briefWatch(t, ctx, service, ref(1), nil)
	panel, panelStop := snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)
	panelStop.Dispose()
	state.results[key] = Failed[ChangeRequestSnapshot](ForgeFailure{Code: FailureNotFound, Message: "missing"})

	clock.Advance(t, service, 5_000)

	last, _ := list.last()
	if last.Failure == nil || last.FetchedAt != 1_005_000 || last.Failure.Code != FailureNotFound {
		t.Fatalf("last %+v", last)
	}
	if len(panel.list()) != 1 {
		t.Fatalf("panel %d", len(panel.list()))
	}
	latest := service.Latest(ref(1))
	if latest == nil || latest.FetchedAt != 1_000_000 || latest.Snapshot == nil {
		t.Fatalf("latest %+v", latest)
	}
	clock.Advance(t, service, 1_999)
	if len(state.briefCalls()) != 1 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
	clock.Advance(t, service, 1)
	if len(state.briefCalls()) != 2 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
}

func TestDeliversAFailedSnapshotReadToBothKindsOfWatchers(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	provide(t, ctx, briefingProvider(newFake("fake")))
	list, _ := briefWatch(t, ctx, service, ref(1), nil)
	panel, _ := snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 0)

	for _, updates := range [][]ChangeRequestUpdate{panel.list()} {
		if len(updates) != 1 || updates[0].Failure == nil || updates[0].Failure.Code != FailureNotFound {
			t.Fatalf("panel %+v", updates)
		}
	}
	last, _ := list.last()
	if last.Failure == nil || last.Failure.Code != FailureNotFound {
		t.Fatalf("brief %+v", last)
	}
	latest := service.Latest(ref(1))
	if latest == nil || latest.Failure == nil {
		t.Fatalf("latest %+v", latest)
	}
}

func TestTimesTheFirstPollOfABriefWatchFromTheKnownState(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	for _, number := range []int{1, 2, 3} {
		state.results[ChangeRequestKeyOf(ref(number))] = Read(snapshot(ref(number)))
	}
	provide(t, ctx, briefingProvider(state))
	briefWatch(t, ctx, service, ref(1), &ChangeRequestKnownState{State: StateMerged, Mergeability: Unknown, ChecksRollup: RollupNone, FetchedAt: 0})
	briefWatch(t, ctx, service, ref(2), &ChangeRequestKnownState{State: StateOpen, Mergeability: Mergeable, ChecksRollup: RollupSuccess, FetchedAt: 1_000_000 - 2_000})
	briefWatch(t, ctx, service, ref(3), &ChangeRequestKnownState{State: StateOpen, Mergeability: Mergeable, ChecksRollup: RollupPending, FetchedAt: 1_000_000 - 2_000})

	clock.Advance(t, service, 2_999)
	sameJSON(t, "first", numbers(state.briefCalls()), [][]int{{3}})
	clock.Advance(t, service, 1)
	sameJSON(t, "joined", numbers(state.briefCalls()), [][]int{{3}, {2, 3}})

	clock.Advance(t, service, 60_000)
	for _, calls := range state.briefCalls() {
		for _, entry := range calls {
			if entry.Number == 1 {
				t.Fatal("merged change request polled")
			}
		}
	}
	service.Refresh(ref(1), nil)
	clock.Advance(t, service, 0)
	sameJSON(t, "refreshed", numbers(state.briefCalls())[len(state.briefCalls())-1:], [][]int{{1}})
}

func TestIgnoresTheKnownStateOfAChangeRequestThatAlreadyHasAWatcher(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, briefingProvider(state))
	briefWatch(t, ctx, service, ref(1), nil)
	briefWatch(t, ctx, service, ref(1), &ChangeRequestKnownState{State: StateMerged, Mergeability: Unknown, FetchedAt: 0})

	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.briefCalls()), [][]int{{1}})
}

func TestKeepsPollingUntilTheLastWatcherOfEitherKindLeft(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, briefingProvider(state))
	_, listStop := briefWatch(t, ctx, service, ref(1), nil)
	_, panelStop := snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)

	listStop.Dispose()
	clock.Advance(t, service, 5_000)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	panelStop.Dispose()
	clock.Advance(t, service, 60_000)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	if len(state.briefCalls()) != 0 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
	if service.Latest(ref(1)) != nil {
		t.Fatal("latest survived")
	}
}

func TestPollsOnceAtTheActiveIntervalAfterAnUnknownMergeabilityThenAtTheIdleInterval(t *testing.T) {
	ctx, service, clock := forgeContext(t, cadenceConfig())
	state := newFake("fake")
	key := ChangeRequestKeyOf(ref(1))
	unknown := snapshot(ref(1))
	unknown.Mergeability = Unknown
	state.results[key] = Read(unknown)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)

	clock.Advance(t, service, 1_000)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 3_999)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	state.results[key] = Read(snapshot(ref(1)))
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	state.results[key] = Read(unknown)
	clock.Advance(t, service, 4_000)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 1_000)
	if len(state.fetchCalls()) != 5 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 3_999)
	if len(state.fetchCalls()) != 5 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestLeavesAChangeRequestAloneWhenARefreshAllowsTheAgeOfItsLatestPoll(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, briefingProvider(state))
	briefWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 500)

	maxAge := int64(500)
	service.Refresh(ref(1), &ChangeRequestWatchOptions{MaxAgeMs: &maxAge})
	service.Refresh(ref(9), &ChangeRequestWatchOptions{MaxAgeMs: &maxAge})
	clock.Advance(t, service, 1)
	if len(state.briefCalls()) != 1 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
	service.Refresh(ref(1), &ChangeRequestWatchOptions{MaxAgeMs: &maxAge})
	clock.Advance(t, service, 0)
	if len(state.briefCalls()) != 2 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
}

func TestLeavesAMergedChangeRequestAloneForAMaximumAgeRefresh(t *testing.T) {
	ctx, service, clock := forgeContext(t, cadenceConfig())
	state := newFake("fake")
	merged := snapshot(ref(1))
	merged.State = StateMerged
	state.results[ChangeRequestKeyOf(ref(1))] = Read(merged)
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 10_000)

	zero := int64(0)
	service.Refresh(ref(1), &ChangeRequestWatchOptions{MaxAgeMs: &zero})
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 1 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	service.Refresh(ref(1), nil)
	clock.Advance(t, service, 0)
	if len(state.fetchCalls()) != 2 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestPollsAnAnnouncedChangeAtOnceAndAtTheActiveIntervalForOneIdleInterval(t *testing.T) {
	ctx, service, clock := forgeContext(t, cadenceConfig())
	state := newFake("fake")
	state.results[ChangeRequestKeyOf(ref(1))] = Read(snapshot(ref(1)))
	provide(t, ctx, briefingProvider(state))
	briefWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 500)

	service.ExpectChange(ref(1))
	service.ExpectChange(ref(9))
	clock.Advance(t, service, 0)
	sameJSON(t, "announced", numbers(state.briefCalls()), [][]int{{1}, {1}})
	clock.Advance(t, service, 3_999)
	if len(state.briefCalls()) != 5 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
	clock.Advance(t, service, 1)
	if len(state.briefCalls()) != 6 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
	clock.Advance(t, service, 3_999)
	if len(state.briefCalls()) != 6 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
	clock.Advance(t, service, 1)
	if len(state.briefCalls()) != 7 {
		t.Fatalf("brief fetches %d", len(state.briefCalls()))
	}
}

func TestEndsAnAnnouncedChangeOnceAStatusReportsRunningChecks(t *testing.T) {
	ctx, service, clock := forgeContext(t, cadenceConfig())
	state := newFake("fake")
	key := ChangeRequestKeyOf(ref(1))
	state.results[key] = Read(snapshot(ref(1)))
	provide(t, ctx, &fakePlain{fakeCore{state}})
	snapshotWatch(t, ctx, service, ref(1), nil)
	clock.Advance(t, service, 0)

	pending := snapshot(ref(1))
	pending.ChecksRollup = RollupPending
	state.results[key] = Read(pending)
	service.ExpectChange(ref(1))
	clock.Advance(t, service, 0)
	state.results[key] = Read(snapshot(ref(1)))
	clock.Advance(t, service, 1_000)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 3_999)
	if len(state.fetchCalls()) != 3 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
	clock.Advance(t, service, 1)
	if len(state.fetchCalls()) != 4 {
		t.Fatalf("fetches %d", len(state.fetchCalls()))
	}
}

func TestReadsACallOfSnapshotBatchSizeChangeRequestsOfAHostInOrder(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake", "fake.test", "second.test")
	state.snapshotBatch, state.declareSnapB = 2, true
	second := ForgeRepository{Forge: "fake", Host: "second.test", Owner: "Octo", Name: "Demo"}
	provide(t, ctx, batchesOnlyProvider(state))
	targets := []ChangeRequestRef{
		ref(1),
		{Repository: second, Number: 2},
		{Repository: ForgeRepository{Forge: "fake", Host: "FAKE.test", Owner: "Octo", Name: "Demo"}, Number: 3},
		ref(4),
		{Repository: second, Number: 5},
		{Repository: second, Number: 6},
	}
	for _, target := range targets {
		snapshotWatch(t, ctx, service, target, nil)
	}

	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1, 3}, {4}, {2, 5}, {6}})
}

func TestReadsBriefsInPartsOfBriefBatchSizeOrSnapshotBatchSize(t *testing.T) {
	cases := []struct {
		label  string
		sizes  func(*fakeState)
		expect [][]int
	}{
		{"brief batch size", func(s *fakeState) { s.snapshotBatch, s.declareSnapB = 5, true; s.briefBatch, s.declareBriefB = 2, true }, [][]int{{1, 2}, {3}}},
		{"snapshot batch size only", func(s *fakeState) { s.snapshotBatch, s.declareSnapB = 2, true }, [][]int{{1, 2, 3}}},
	}
	for _, entry := range cases {
		ctx, service, clock := forgeContext(t, testConfig())
		state := newFake("fake")
		entry.sizes(state)
		for _, number := range []int{1, 2, 3} {
			state.results[ChangeRequestKeyOf(ref(number))] = Read(snapshot(ref(number)))
		}
		provide(t, ctx, briefBatchProvider(state))
		for _, number := range []int{1, 2, 3} {
			briefWatch(t, ctx, service, ref(number), nil)
		}
		clock.Advance(t, service, 0)
		sameJSON(t, entry.label, numbers(state.briefCalls()), entry.expect)
		if len(state.fetchCalls()) != 0 {
			t.Fatalf("%s: snapshot fetches %d", entry.label, len(state.fetchCalls()))
		}
	}
}

func TestReadsBriefsInPartsOfSnapshotBatchSizeThroughAProviderWithoutBriefs(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.snapshotBatch, state.declareSnapB = 2, true
	state.briefBatch, state.declareBriefB = 1, true
	for _, number := range []int{1, 2, 3} {
		state.results[ChangeRequestKeyOf(ref(number))] = Read(snapshot(ref(number)))
	}
	provide(t, ctx, batchesOnlyProvider(state))
	for _, number := range []int{1, 2, 3} {
		briefWatch(t, ctx, service, ref(number), nil)
	}

	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1, 2}, {3}})
}

func TestFailsOnlyTheChangeRequestsOfACallThatRejects(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.briefBatch, state.declareBriefB = 1, true
	state.snapshotBatch, state.declareSnapB = 1, true
	for _, number := range []int{1, 2, 3} {
		state.results[ChangeRequestKeyOf(ref(number))] = Read(snapshot(ref(number)))
	}
	state.briefImpl = func(_ context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestBrief], error) {
		if refs[0].Number == 2 {
			return nil, context.DeadlineExceeded
		}
		results := map[ChangeRequestKey]Result[ChangeRequestBrief]{}
		for _, entry := range refs {
			results[ChangeRequestKeyOf(entry)] = Read(snapshot(entry).Brief())
		}
		return results, nil
	}
	provide(t, ctx, briefBatchProvider(state))
	logs := []*briefLog{}
	for _, number := range []int{1, 2, 3} {
		log, _ := briefWatch(t, ctx, service, ref(number), nil)
		logs = append(logs, log)
	}

	clock.Advance(t, service, 0)

	messages := []string{}
	for _, log := range logs {
		last, _ := log.last()
		if last.Failure != nil {
			messages = append(messages, last.Failure.Message)
		} else if last.Brief != nil {
			messages = append(messages, last.Brief.Title)
		}
	}
	sameJSON(t, "outcomes", messages, []string{"Change 1", context.DeadlineExceeded.Error(), "Change 3"})
}

func TestCallsNothingForAPartWhoseWatchesAllEndedWhileTheyWaited(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.snapshotBatch, state.declareSnapB = 2, true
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
	provide(t, ctx, batchesOnlyProvider(state))
	stops := []*cordis.Disposer{}
	for _, number := range []int{1, 2, 3} {
		_, stop := snapshotWatch(t, ctx, service, ref(number), nil)
		stops = append(stops, stop)
	}
	clock.Advance(t, service, 0)

	stops[2].Dispose()
	held.release()
	clock.Advance(t, service, 0)
	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1, 2}})

	snapshotWatch(t, ctx, service, ref(4), nil)
	clock.Advance(t, service, 0)
	sameJSON(t, "next", numbers(state.fetchCalls()), [][]int{{1, 2}, {4}})
}

func TestCallsNoFurtherPartOfAProviderWithdrawnDuringACall(t *testing.T) {
	ctx, service, clock := forgeContext(t, testConfig())
	state := newFake("fake")
	state.snapshotBatch, state.declareSnapB = 2, true
	held := &heldProvider{}
	state.fetchImpl = func(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		return nil, held.hold(signal, func() {})
	}
	fiber := provide(t, ctx, batchesOnlyProvider(state))
	logs := []*watchLog{}
	for _, number := range []int{1, 2, 3} {
		log, _ := snapshotWatch(t, ctx, service, ref(number), nil)
		logs = append(logs, log)
	}
	clock.Advance(t, service, 0)

	fiber.Dispose()
	held.release()
	clock.Advance(t, service, 0)

	sameJSON(t, "fetches", numbers(state.fetchCalls()), [][]int{{1, 2}})
	for _, log := range logs {
		last, _ := log.last()
		if last.Failure == nil || last.Failure.Message != `no provider is registered for "fake"` {
			t.Fatalf("outcome %+v", last)
		}
	}
}

func TestRefusesAProviderWhoseBatchSizeIsNotPositive(t *testing.T) {
	cases := []struct {
		key  string
		size int
	}{
		{"snapshotBatchSize", 0},
		{"briefBatchSize", -1},
	}
	for _, entry := range cases {
		ctx, service, _ := forgeContext(t, testConfig())
		state := newFake("fake")
		if entry.key == "snapshotBatchSize" {
			state.snapshotBatch, state.declareSnapB = entry.size, true
		} else {
			state.briefBatch, state.declareBriefB = entry.size, true
		}
		_, err := mountErr(ctx, providerPlugin{provider: batchesOnlyProvider(state)}, nil)
		want := "forge: " + entry.key + ` of the "fake" provider must be a positive safe integer`
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v", entry.key, err)
		}
		if _, registered := service.Describe("fake"); registered {
			t.Fatalf("%s: provider registered", entry.key)
		}
	}
}
