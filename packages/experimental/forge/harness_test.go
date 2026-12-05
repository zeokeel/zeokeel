// Harness for the forge specs: a manually advanced clock, a composition with
// only the forge service, and scripted providers that record every call.

package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// manualClock is a Clock whose timers fire only when Advance runs them, the
// way the DSH specs' fake timers do.
type manualClock struct {
	mu     sync.Mutex
	now    int64
	seq    uint64
	timers []*manualTimer
}

type manualTimer struct {
	at      int64
	seq     uint64
	fn      func()
	stopped bool
	clock   *manualClock
}

func newManualClock(now int64) *manualClock { return &manualClock{now: now} }

// Now implements Clock.
func (c *manualClock) Now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AfterFunc implements Clock.
func (c *manualClock) AfterFunc(delay stdtime.Duration, fn func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	timer := &manualTimer{at: c.now + int64(delay/stdtime.Millisecond), seq: c.seq, fn: fn, clock: c}
	c.timers = append(c.timers, timer)
	return timer
}

// Stop implements Timer.
func (t *manualTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	if t.stopped {
		return false
	}
	t.stopped = true
	return true
}

// pending reports the number of armed timers.
func (c *manualClock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, timer := range c.timers {
		if !timer.stopped {
			count++
		}
	}
	return count
}

// next returns the earliest armed timer at or before `limit`.
func (c *manualClock) next(limit int64) *manualTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	var earliest *manualTimer
	for _, timer := range c.timers {
		if timer.stopped || timer.at > limit {
			continue
		}
		if earliest == nil || timer.at < earliest.at || (timer.at == earliest.at && timer.seq < earliest.seq) {
			earliest = timer
		}
	}
	return earliest
}

// Advance runs every timer due within `ms` and then moves the clock to the
// target time, waiting for the work each timer starts, like
// `advanceTimersByTimeAsync`.
func (c *manualClock) Advance(t *testing.T, s *ForgeService, ms int64) {
	t.Helper()
	target := c.Now() + ms
	for {
		// Work that just settled may have armed a timer that is already due.
		s.awaitQuiet()
		timer := c.next(target)
		if timer == nil {
			break
		}
		c.mu.Lock()
		timer.stopped = true
		c.now = timer.at
		c.mu.Unlock()
		timer.fn()
	}
	c.mu.Lock()
	c.now = target
	c.mu.Unlock()
}

// awaitQuiet waits until no tracked work runs. A call the test holds open stays
// tracked, so the wait is bounded.
func (s *ForgeService) awaitQuiet() {
	deadline := stdtime.Now().Add(500 * stdtime.Millisecond)
	for stdtime.Now().Before(deadline) {
		s.mu.Lock()
		fetching := len(s.fetching)
		s.mu.Unlock()
		if fetching == 0 && s.pending.running() == 0 {
			return
		}
		stdtime.Sleep(200 * stdtime.Microsecond)
	}
}

// fakeState is the scripted state of a fake provider. mu guards the recorded
// call lists, which tests read while a held call may still be running.
type fakeState struct {
	mu    sync.Mutex
	forge string
	hosts []string
	label string
	noun  ChangeRequestNoun

	results      map[ChangeRequestKey]Result[ChangeRequestSnapshot]
	briefResults map[ChangeRequestKey]Result[ChangeRequestBrief]

	fetchImpl     func(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error)
	briefImpl     func(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestBrief], error)
	briefFetches  [][]ChangeRequestRef
	fetches       [][]ChangeRequestRef
	snapshotBatch int
	briefBatch    int
	declareSnapB  bool
	declareBriefB bool

	heads    map[string][]ChangeRequestRef
	lookups  []fakeLookup
	findImpl func(signal context.Context, branch string) ([]ChangeRequestRef, error)

	actions      []string
	actionResult *ForgeActionFailure
	readResult   Result[string]
	diffBases    []*string
	readiness    ForgeReadiness

	viewer      ForgeViewerCapability
	listResult  Result[ForgeViewerList]
	countResult Result[map[ForgeViewerFilter]int]
	listCalls   int
	countCalls  int

	checks        Result[ChangeRequestSnapshot]
	description   Result[ChangeRequestDescription]
	activity      Result[ChangeRequestActivity]
	review        Result[ForgeReviewData]
	writeReview   func(signal context.Context, ref ChangeRequestRef, write ForgeReviewWrite) ForgeReviewWriteResult
	submitReview  func(signal context.Context, ref ChangeRequestRef, request ForgeReviewRequest) ForgeReviewResult
	viewed        Result[ForgeViewedFiles]
	setViewedFail *ForgeActionFailure
	commits       Result[ForgeCommitList]
	compare       Result[string]
	mergeBase     Result[string]
	candidates    Result[[]ForgeReviewerCandidate]
	actionHandler func(name string) (*ForgeActionFailure, error)
}

func newFake(forgeName string, hosts ...string) *fakeState {
	if len(hosts) == 0 {
		hosts = []string{forgeName + ".test"}
	}
	return &fakeState{
		forge:        forgeName,
		hosts:        hosts,
		label:        "Fake",
		noun:         NounPullRequest,
		results:      map[ChangeRequestKey]Result[ChangeRequestSnapshot]{},
		briefResults: map[ChangeRequestKey]Result[ChangeRequestBrief]{},
		heads:        map[string][]ChangeRequestRef{},
		readResult:   Read(""),
		readiness:    ForgeReadiness{State: ReadinessReady},
	}
}

type fakeLookup struct {
	repository ForgeRepository
	branch     string
	signal     context.Context
}

// fakeCore is the required provider contract.
type fakeCore struct{ st *fakeState }

func (f fakeCore) Forge() string                        { return f.st.forge }
func (f fakeCore) Hosts() []string                      { return f.st.hosts }
func (f fakeCore) Label() string                        { return f.st.label }
func (f fakeCore) ChangeRequestNoun() ChangeRequestNoun { return f.st.noun }

// MapRemote reads `fake://host/owner/name`.
func (f fakeCore) MapRemote(url string) (ForgeRepository, bool) {
	if !strings.HasPrefix(url, "fake://") {
		return ForgeRepository{}, false
	}
	parts := strings.Split(url[len("fake://"):], "/")
	if len(parts) != 3 {
		return ForgeRepository{}, false
	}
	host, owner, name := parts[0], parts[1], parts[2]
	if !f.serves(host) {
		return ForgeRepository{}, false
	}
	return ForgeRepository{Forge: f.st.forge, Host: host, Owner: owner, Name: name}, true
}

func (f fakeCore) serves(host string) bool {
	for _, served := range f.st.hosts {
		if lower(served) == lower(host) {
			return true
		}
	}
	return false
}

// ChangeRequestFromURL reads `https://host/owner/name/change/<n>`.
func (f fakeCore) ChangeRequestFromURL(url string) (ChangeRequestRef, bool) {
	if !strings.HasPrefix(url, "https://") {
		return ChangeRequestRef{}, false
	}
	parts := strings.Split(url[len("https://"):], "/")
	if len(parts) != 5 || parts[3] != "change" {
		return ChangeRequestRef{}, false
	}
	host, owner, name := parts[0], parts[1], parts[2]
	number, err := strconv.Atoi(parts[4])
	if err != nil || !f.serves(host) {
		return ChangeRequestRef{}, false
	}
	return ChangeRequestRef{Repository: ForgeRepository{Forge: f.st.forge, Host: host, Owner: owner, Name: name}, Number: number}, true
}

// ChangeRequestURL is the fake provider's canonical URL.
func (f fakeCore) ChangeRequestURL(ref ChangeRequestRef) string {
	repo := ref.Repository
	return fmt.Sprintf("https://%s/%s/%s/change/%d", repo.Host, repo.Owner, repo.Name, ref.Number)
}

// Fetch records the call and answers from the scripted results.
func (f fakeCore) Fetch(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
	f.st.mu.Lock()
	f.st.fetches = append(f.st.fetches, refs)
	f.st.mu.Unlock()
	if f.st.fetchImpl != nil {
		return f.st.fetchImpl(signal, refs)
	}
	results := map[ChangeRequestKey]Result[ChangeRequestSnapshot]{}
	for _, ref := range refs {
		key := ChangeRequestKeyOf(ref)
		if result, ok := f.st.results[key]; ok {
			results[key] = result
		} else {
			results[key] = Failed[ChangeRequestSnapshot](ForgeFailure{Code: FailureNotFound, Message: "missing"})
		}
	}
	return results, nil
}

// FindByHead answers the scripted heads.
func (f fakeCore) FindByHead(signal context.Context, repository ForgeRepository, branch string) ([]ChangeRequestRef, error) {
	f.st.mu.Lock()
	f.st.lookups = append(f.st.lookups, fakeLookup{repository: repository, branch: branch, signal: signal})
	f.st.mu.Unlock()
	if f.st.findImpl != nil {
		return f.st.findImpl(signal, branch)
	}
	return f.st.heads[branch], nil
}

// Readiness answers the scripted readiness.
func (f fakeCore) Readiness(context.Context, string) (ForgeReadiness, error) {
	return f.st.readiness, nil
}

// MarkReady records the action.
func (f fakeCore) MarkReady(_ context.Context, ref ChangeRequestRef) (*ForgeActionFailure, error) {
	f.st.mu.Lock()
	f.st.actions = append(f.st.actions, fmt.Sprintf("ready %d", ref.Number))
	f.st.mu.Unlock()
	return f.st.actionResult, nil
}

// Merge records the action.
func (f fakeCore) Merge(_ context.Context, ref ChangeRequestRef, request MergeRequest) (*ForgeActionFailure, error) {
	f.st.mu.Lock()
	f.st.actions = append(f.st.actions, fmt.Sprintf("merge %d %s %s", ref.Number, request.Method, request.HeadSha))
	f.st.mu.Unlock()
	return f.st.actionResult, nil
}

// Diff records the read and answers the scripted result.
func (f fakeCore) Diff(_ context.Context, ref ChangeRequestRef, headSha string, base *string) Result[string] {
	f.st.mu.Lock()
	f.st.actions = append(f.st.actions, fmt.Sprintf("diff %d %s", ref.Number, headSha))
	f.st.diffBases = append(f.st.diffBases, base)
	f.st.mu.Unlock()
	return f.st.readResult
}

// FileText records the read and answers the scripted result.
func (f fakeCore) FileText(_ context.Context, ref ChangeRequestRef, commit, path string) Result[string] {
	f.st.mu.Lock()
	f.st.actions = append(f.st.actions, fmt.Sprintf("text %d %s %s", ref.Number, commit, path))
	f.st.mu.Unlock()
	return f.st.readResult
}

// FileURL is the fake provider's file page.
func (f fakeCore) FileURL(ref ChangeRequestRef, commit, path string) string {
	repo := ref.Repository
	return fmt.Sprintf("https://%s/%s/%s/blob/%s/%s", repo.Host, repo.Owner, repo.Name, commit, path)
}

// briefCap is `fetchBriefs`.
type briefCap struct{ st *fakeState }

func (c briefCap) FetchBriefs(signal context.Context, refs []ChangeRequestRef) (map[ChangeRequestKey]Result[ChangeRequestBrief], error) {
	c.st.mu.Lock()
	c.st.briefFetches = append(c.st.briefFetches, refs)
	c.st.mu.Unlock()
	if c.st.briefImpl != nil {
		return c.st.briefImpl(signal, refs)
	}
	results := map[ChangeRequestKey]Result[ChangeRequestBrief]{}
	for _, ref := range refs {
		key := ChangeRequestKeyOf(ref)
		if result, ok := c.st.briefResults[key]; ok {
			results[key] = result
			continue
		}
		snapshot, ok := c.st.results[key]
		if !ok {
			results[key] = Failed[ChangeRequestBrief](ForgeFailure{Code: FailureNotFound, Message: "missing"})
			continue
		}
		if snapshot.Failure != nil {
			results[key] = Result[ChangeRequestBrief]{Failure: snapshot.Failure}
			continue
		}
		results[key] = Read(snapshot.Value.Brief())
	}
	return results, nil
}

// snapshotBatchCap declares `snapshotBatchSize`.
type snapshotBatchCap struct{ st *fakeState }

func (c snapshotBatchCap) SnapshotBatchSize() (int, bool) {
	return c.st.snapshotBatch, c.st.declareSnapB
}

// briefBatchCap declares `briefBatchSize`.
type briefBatchCap struct{ st *fakeState }

func (c briefBatchCap) BriefBatchSize() (int, bool) { return c.st.briefBatch, c.st.declareBriefB }

// checksCap is `fetchChecks`.
type checksCap struct{ st *fakeState }

func (c checksCap) FetchChecks(context.Context, ChangeRequestRef) Result[ChangeRequestSnapshot] {
	return c.st.checks
}

// viewerCap is `viewer` + `listForViewer` + `countForViewer`.
type viewerCap struct{ st *fakeState }

func (c viewerCap) ViewerCapability() ForgeViewerCapability { return c.st.viewer }

func (c viewerCap) ListForViewer(context.Context, ForgeViewerQuery) Result[ForgeViewerList] {
	c.st.mu.Lock()
	c.st.listCalls++
	c.st.mu.Unlock()
	return c.st.listResult
}

func (c viewerCap) CountForViewer(context.Context, string) Result[map[ForgeViewerFilter]int] {
	c.st.mu.Lock()
	c.st.countCalls++
	c.st.mu.Unlock()
	return c.st.countResult
}

// reviewCap is the review reads, writes, and submission.
type reviewCap struct{ st *fakeState }

func (c reviewCap) ReadReview(context.Context, ChangeRequestRef, string) Result[ForgeReviewData] {
	return c.st.review
}

func (c reviewCap) WriteReview(signal context.Context, ref ChangeRequestRef, write ForgeReviewWrite) ForgeReviewWriteResult {
	if c.st.writeReview != nil {
		return c.st.writeReview(signal, ref, write)
	}
	return ForgeReviewWriteResult{OK: true}
}

func (c reviewCap) SubmitReview(signal context.Context, ref ChangeRequestRef, request ForgeReviewRequest) ForgeReviewResult {
	if c.st.submitReview != nil {
		return c.st.submitReview(signal, ref, request)
	}
	return ForgeReviewResult{OK: true, URL: "https://" + ref.Repository.Host + "/review"}
}

// viewedCap is `viewedFiles` + `setViewed`.
type viewedCap struct{ st *fakeState }

func (c viewedCap) ViewedFiles(context.Context, ChangeRequestRef, string) Result[ForgeViewedFiles] {
	return c.st.viewed
}

func (c viewedCap) SetViewed(context.Context, ChangeRequestRef, ForgeViewedRequest) (*ForgeActionFailure, error) {
	return c.st.setViewedFail, nil
}

// commitsCap is `commits` + `compare`.
type commitsCap struct{ st *fakeState }

func (c commitsCap) Commits(context.Context, ChangeRequestRef) Result[ForgeCommitList] {
	return c.st.commits
}

func (c commitsCap) Compare(context.Context, ChangeRequestRef, string, string) Result[string] {
	return c.st.compare
}

// mergeBaseCap is `mergeBase`.
type mergeBaseCap struct{ st *fakeState }

func (c mergeBaseCap) MergeBase(context.Context, ChangeRequestRef, string, string) Result[string] {
	return c.st.mergeBase
}

// overviewCap is rerun, review requests, branch updates, and auto merge.
type overviewCap struct{ st *fakeState }

func (c overviewCap) RerunChecks(context.Context, ChangeRequestRef, ForgeRerunRequest) (*ForgeActionFailure, error) {
	return c.action("rerunChecks")
}

func (c overviewCap) RequestReviews(context.Context, ChangeRequestRef, ForgeReviewersRequest) (*ForgeActionFailure, error) {
	return c.action("requestReviews")
}

func (c overviewCap) ReviewerCandidates(context.Context, ChangeRequestRef, string) Result[[]ForgeReviewerCandidate] {
	return c.st.candidates
}

func (c overviewCap) UpdateBranch(context.Context, ChangeRequestRef, BranchUpdateRequest) (*ForgeActionFailure, error) {
	return c.action("updateBranch")
}

func (c overviewCap) SetAutoMerge(context.Context, ChangeRequestRef, AutoMergeRequest) (*ForgeActionFailure, error) {
	return c.action("setAutoMerge")
}

func (c overviewCap) action(name string) (*ForgeActionFailure, error) {
	if c.st.actionHandler != nil {
		return c.st.actionHandler(name)
	}
	return c.st.actionResult, nil
}

// detailsCap is description, activity, and comments.
type detailsCap struct{ st *fakeState }

func (c detailsCap) ReadDescription(context.Context, ChangeRequestRef) Result[ChangeRequestDescription] {
	return c.st.description
}

func (c detailsCap) ReadActivity(context.Context, ChangeRequestRef) Result[ChangeRequestActivity] {
	return c.st.activity
}

func (c detailsCap) AddComment(context.Context, ChangeRequestRef, string) (*ForgeActionFailure, error) {
	return c.st.actionResult, nil
}

// Provider compositions: each type satisfies exactly the capabilities it
// embeds, so the registry sees DSH's optional-method presence faithfully.

type fakePlain struct{ fakeCore }

type fakeBrief struct {
	fakeCore
	briefCap
}

type fakeBriefBatches struct {
	fakeCore
	briefCap
	snapshotBatchCap
	briefBatchCap
}

type fakeBatchesOnly struct {
	fakeCore
	snapshotBatchCap
	briefBatchCap
}

type fakeViewer struct {
	fakeCore
	viewerCap
}

type fakeChecks struct {
	fakeCore
	checksCap
}

type fakeReview struct {
	fakeCore
	reviewCap
}

type fakeViewed struct {
	fakeCore
	viewedCap
}

type fakeCommits struct {
	fakeCore
	commitsCap
}

type fakeMergeBase struct {
	fakeCore
	mergeBaseCap
}

type fakeOverview struct {
	fakeCore
	overviewCap
}

type fakeDetails struct {
	fakeCore
	detailsCap
}

// Constructors for the provider compositions.
func plainProvider(forgeName string, hosts ...string) *fakePlain {
	return &fakePlain{fakeCore{newFake(forgeName, hosts...)}}
}

func briefProvider(forgeName string, hosts ...string) *fakeBrief {
	state := newFake(forgeName, hosts...)
	return &fakeBrief{fakeCore: fakeCore{state}, briefCap: briefCap{state}}
}

// briefingProvider builds a brief-reading provider over an existing state.
func briefingProvider(state *fakeState) *fakeBrief {
	return &fakeBrief{fakeCore: fakeCore{state}, briefCap: briefCap{state}}
}

// allProvider builds a provider that declares every optional capability over
// one scratch state.
func allProvider(state *fakeState) *fakeAll {
	return &fakeAll{
		fakeCore: fakeCore{state},
		briefCap: briefCap{state}, snapshotBatchCap: snapshotBatchCap{state}, briefBatchCap: briefBatchCap{state},
		checksCap: checksCap{state}, reviewCap: reviewCap{state}, viewedCap: viewedCap{state}, commitsCap: commitsCap{state},
		mergeBaseCap: mergeBaseCap{state}, overviewCap: overviewCap{state}, detailsCap: detailsCap{state},
	}
}

func viewerProvider(state *fakeState) *fakeViewer {
	return &fakeViewer{fakeCore: fakeCore{state}, viewerCap: viewerCap{state}}
}

func checksProvider(state *fakeState) *fakeChecks {
	return &fakeChecks{fakeCore: fakeCore{state}, checksCap: checksCap{state}}
}

func reviewProvider(state *fakeState) *fakeReview {
	return &fakeReview{fakeCore: fakeCore{state}, reviewCap: reviewCap{state}}
}

func viewedProvider(state *fakeState) *fakeViewed {
	return &fakeViewed{fakeCore: fakeCore{state}, viewedCap: viewedCap{state}}
}

func commitsProvider(state *fakeState) *fakeCommits {
	return &fakeCommits{fakeCore: fakeCore{state}, commitsCap: commitsCap{state}}
}

func mergeBaseProvider(state *fakeState) *fakeMergeBase {
	return &fakeMergeBase{fakeCore: fakeCore{state}, mergeBaseCap: mergeBaseCap{state}}
}

func overviewProvider(state *fakeState) *fakeOverview {
	return &fakeOverview{fakeCore: fakeCore{state}, overviewCap: overviewCap{state}}
}

func detailsProvider(state *fakeState) *fakeDetails {
	return &fakeDetails{fakeCore: fakeCore{state}, detailsCap: detailsCap{state}}
}

func batchesOnlyProvider(state *fakeState) *fakeBatchesOnly {
	return &fakeBatchesOnly{fakeCore: fakeCore{state}, snapshotBatchCap: snapshotBatchCap{state}, briefBatchCap: briefBatchCap{state}}
}

// briefBatchProvider builds a brief-reading provider that names batch sizes.
func briefBatchProvider(state *fakeState) *fakeBriefBatches {
	return &fakeBriefBatches{fakeCore: fakeCore{state}, briefCap: briefCap{state}, snapshotBatchCap: snapshotBatchCap{state}, briefBatchCap: briefBatchCap{state}}
}

// fakeAll declares every capability the tests exercise.
type fakeAll struct {
	fakeCore
	briefCap
	snapshotBatchCap
	briefBatchCap
	checksCap
	reviewCap
	viewedCap
	commitsCap
	mergeBaseCap
	overviewCap
	detailsCap
}

// providerPlugin registers a provider from its own fiber.
type providerPlugin struct{ provider Provider }

func (providerPlugin) Name() string     { return "forge-test-provider" }
func (providerPlugin) Inject() []string { return []string{ServiceName} }
func (p providerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := p.providerRegister(ctx)
	return err
}

func (p providerPlugin) providerRegister(ctx cordis.Context) (*RegistrationHandle, error) {
	key, err := ctx.Require(Key)
	if err != nil {
		return nil, err
	}
	return key.Register(ctx, p.provider)
}

// clockedPlugin loads the registry on its own fiber with the test clock, so a
// full disposal stops the service before its dependent provider fibers, as DSH
// does.
type clockedPlugin struct {
	clock  Clock
	config Config
}

func (clockedPlugin) Name() string     { return ServiceName }
func (clockedPlugin) Inject() []string { return nil }

func (p clockedPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return ActivateWith(ctx, ActivateOptions{Clock: p.clock, Config: &p.config})
}

// forgeContext boots a context with only the forge service and the test clock.
func forgeContext(t *testing.T, config Config) (cordis.Context, *ForgeService, *manualClock) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	clock := newManualClock(1_000_000)
	if _, err := mountErr(root, clockedPlugin{clock: clock, config: config}, nil); err != nil {
		t.Fatal(err)
	}
	service, err := root.Require(Key)
	if err != nil {
		t.Fatal(err)
	}
	return root, service, clock
}

// mountErr loads one plugin, returning its activation error.
func mountErr(ctx cordis.Context, plugin cordis.Plugin, config cordis.Value) (*cordis.Fiber, error) {
	fiber, err := ctx.Plugin(plugin, config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	return fiber, err
}

// registerProvider installs a provider through the service handle, so a
// replacement can take over the family.
func registerProvider(t *testing.T, service *ForgeService, ctx cordis.Context, provider Provider) *RegistrationHandle {
	t.Helper()
	handle, err := service.Register(ctx, provider)
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

// provide registers a provider from a new fiber, returning that fiber.
func provide(t *testing.T, ctx cordis.Context, provider Provider) *cordis.Fiber {
	t.Helper()
	fiber, err := ctx.Plugin(providerPlugin{provider: provider}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fiber.State() != cordis.Active {
		t.Fatal(fiber.Error())
	}
	return fiber
}

// demoRepository is the repository the default fake provider serves.
var demoRepository = ForgeRepository{Forge: "fake", Host: "fake.test", Owner: "Octo", Name: "Demo"}

// ref builds a change request reference in demoRepository.
func ref(number int) ChangeRequestRef {
	return ChangeRequestRef{Repository: demoRepository, Number: number}
}

// snapshot builds an open, mergeable snapshot whose checks passed.
func snapshot(target ChangeRequestRef) ChangeRequestSnapshot {
	author := "octo"
	return ChangeRequestSnapshot{
		Ref:            target,
		URL:            fmt.Sprintf("https://%s/%s/%s/change/%d", target.Repository.Host, target.Repository.Owner, target.Repository.Name, target.Number),
		Title:          fmt.Sprintf("Change %d", target.Number),
		State:          StateOpen,
		Author:         &author,
		HeadBranch:     "topic",
		HeadSha:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		BaseBranch:     "main",
		Additions:      12,
		Deletions:      3,
		Mergeability:   Mergeable,
		MergeReady:     true,
		MergeMethods:   []MergeMethod{MergeMethodSquash, MergeMethodMerge, MergeMethodRebase},
		ReviewDecision: DecisionNone,
		ChecksRollup:   RollupSuccess,
		UpdatedAt:      "2026-10-09T00:00:00Z",
		Reviewers:      []ChangeRequestReviewer{},
		BranchUpdates:  []BranchUpdateMethod{},
		Checks:         []ChangeRequestCheck{},
		ClosingIssues:  []ChangeRequestIssue{},
	}
}

// sameJSON compares two values through their canonical JSON rendering.
func sameJSON(t *testing.T, label string, got, want any) {
	t.Helper()
	gotJSON, gotErr := json.Marshal(got)
	wantJSON, wantErr := json.Marshal(want)
	if gotErr != nil || wantErr != nil {
		t.Fatalf("%s: %v / %v", label, gotErr, wantErr)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("%s:\n got %s\nwant %s", label, gotJSON, wantJSON)
	}
}

func (f *fakeState) fetchCalls() [][]ChangeRequestRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]ChangeRequestRef{}, f.fetches...)
}

func (f *fakeState) briefCalls() [][]ChangeRequestRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]ChangeRequestRef{}, f.briefFetches...)
}

func (f *fakeState) actionList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.actions...)
}

func (f *fakeState) diffBaseList() []*string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*string{}, f.diffBases...)
}

func (f *fakeState) viewerCalls() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalls, f.countCalls
}

func numbers(calls [][]ChangeRequestRef) [][]int {
	out := make([][]int, 0, len(calls))
	for _, refs := range calls {
		row := make([]int, 0, len(refs))
		for _, ref := range refs {
			row = append(row, ref.Number)
		}
		out = append(out, row)
	}
	return out
}

// heldProvider makes every provider call block until release or the signal
// aborts, the way DSH's `held` helper does.
type heldProvider struct {
	mu       sync.Mutex
	releases []func()
}

func (h *heldProvider) hold(signal context.Context, resolve func()) error {
	released := make(chan struct{}, 1)
	h.mu.Lock()
	h.releases = append(h.releases, func() {
		select {
		case released <- struct{}{}:
		default:
		}
	})
	h.mu.Unlock()
	select {
	case <-released:
		resolve()
		return nil
	case <-signal.Done():
		return context.Cause(signal)
	}
}

func (h *heldProvider) release() {
	h.mu.Lock()
	releases := h.releases
	h.releases = nil
	h.mu.Unlock()
	for _, release := range releases {
		release()
	}
}
