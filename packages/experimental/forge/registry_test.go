// Ports of DSH packages/experimental/forge/tests/registry.spec.ts (provider
// registry, delegation, and load-time validation), tests/viewer.spec.ts, and
// tests/review-changed.spec.ts (announcements and merge bases).

package forge

import (
	"context"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// cadenceConfig matches the cadence spec's intervals.
func cadenceConfig() Config {
	return Config{ActiveIntervalMs: 1_000, IdleIntervalMs: 4_000, MaxBackoffMs: 16_000, FetchTimeoutMs: 500}
}

func testConfig() Config {
	return Config{ActiveIntervalMs: 1_000, IdleIntervalMs: 5_000, MaxBackoffMs: 6_000, FetchTimeoutMs: 500}
}

func signal() context.Context { return context.Background() }

func TestRegisterRejectsASecondProviderOfTheSameForge(t *testing.T) {
	ctx, _, _ := forgeContext(t, testConfig())
	provide(t, ctx, plainProvider("fake"))
	if _, err := mountErr(ctx, providerPlugin{provider: plainProvider("fake")}, nil); err == nil ||
		!strings.Contains(err.Error(), `forge: a provider for "fake" is already registered`) {
		t.Fatalf("got %v", err)
	}
}

func TestRegisterRefusesAHostAnotherProviderServes(t *testing.T) {
	ctx, _, _ := forgeContext(t, testConfig())
	provide(t, ctx, plainProvider("fake", "fake.test", "shared.test"))
	other := newFake("other", "other.test", "Shared.TEST")
	_, err := mountErr(ctx, providerPlugin{provider: &fakePlain{fakeCore{other}}}, nil)
	if err == nil || !strings.Contains(err.Error(), `forge: host "Shared.TEST" is already served by the "fake" provider`) {
		t.Fatalf("got %v", err)
	}
	service, _ := ctx.Require(Key)
	if _, ok := service.Describe("other"); ok {
		t.Fatal("refused provider described")
	}
}

func TestDescribeTheFamilyOfEachRegisteredProvider(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	provide(t, ctx, plainProvider("fake"))
	description, ok := service.Describe("fake")
	sameJSON(t, "describe", description, ForgeDescription{Forge: "fake", Label: "Fake", ChangeRequestNoun: NounPullRequest})
	if !ok {
		t.Fatal("expected a description")
	}
	if _, ok := service.Describe("missing"); ok {
		t.Fatal("missing forge described")
	}
}

func TestResolveRemotesAndChangeRequestURLsThroughTheServingProvider(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	provide(t, ctx, plainProvider("fake"))
	other := newFake("other", "other.test")
	provide(t, ctx, &fakePlain{fakeCore{other}})

	repository, ok := service.RepositoryFromRemote("fake://fake.test/Octo/Demo")
	sameJSON(t, "repository", repository, ForgeRepository{Forge: "fake", Host: "fake.test", Owner: "Octo", Name: "Demo"})
	if !ok {
		t.Fatal("remote not mapped")
	}
	mapped, _ := service.ChangeRequestFromURL("https://fake.test/Octo/Demo/change/7")
	sameJSON(t, "ref", mapped, ref(7))
	if _, ok := service.RepositoryFromRemote("https://unknown.test/a/b"); ok {
		t.Fatal("unknown host mapped")
	}
	if _, ok := service.ChangeRequestFromURL("https://unknown.test/a/b/pull/1"); ok {
		t.Fatal("unknown host parsed")
	}
	crossed, ok := service.ChangeRequestFromURL("https://other.test/a/b/change/2")
	if !ok {
		t.Fatal("other host not parsed")
	}
	sameJSON(t, "crossed", crossed, ChangeRequestRef{Repository: ForgeRepository{Forge: "other", Host: "other.test", Owner: "a", Name: "b"}, Number: 2})
}

func TestDelegateRepositoryOperationsToTheForgeProvider(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	state := newFake("fake")
	state.heads["topic"] = []ChangeRequestRef{ref(3)}
	state.readiness = ForgeReadiness{State: ReadinessUnauthenticated, Message: strptr("run gh auth login"), SignIn: &SignInCommand{Command: "gh auth login"}}
	provide(t, ctx, &fakePlain{fakeCore{state}})

	url, err := service.ChangeRequestURL(ref(3))
	if err != nil || url != "https://fake.test/Octo/Demo/change/3" {
		t.Fatalf("url %q %v", url, err)
	}
	found, err := service.FindByHead(signal(), demoRepository, "topic")
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "found", found, []ChangeRequestRef{ref(3)})
	readiness, err := service.Readiness(signal(), "fake", "fake.test")
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, "readiness", readiness, state.readiness)
}

func TestRejectOperationsForAForgeWithoutAProvider(t *testing.T) {
	_, service, _ := forgeContext(t, testConfig())
	elsewhere := demoRepository
	elsewhere.Forge = "missing"
	if _, err := service.ChangeRequestURL(ref(1)); err == nil {
		if _, err := service.ChangeRequestURL(ChangeRequestRef{Repository: elsewhere, Number: 1}); err == nil ||
			!strings.Contains(err.Error(), `forge: no provider is registered for "missing"`) {
			t.Fatalf("got %v", err)
		}
	}
	missing := ChangeRequestRef{Repository: elsewhere, Number: 1}
	for _, call := range []func() error{
		func() error { _, err := service.FindByHead(signal(), elsewhere, "topic"); return err },
		func() error { _, err := service.Readiness(signal(), "missing", "fake.test"); return err },
		func() error { _, err := service.MarkReady(signal(), missing); return err },
		func() error {
			_, err := service.Merge(signal(), missing, MergeRequest{Method: MergeMethodSquash, HeadSha: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})
			return err
		},
		func() error {
			_, err := service.Diff(signal(), missing, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
			return err
		},
		func() error {
			_, err := service.FileText(signal(), missing, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "x")
			return err
		},
		func() error {
			_, err := service.FileURL(missing, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "x")
			return err
		},
	} {
		err := call()
		if err == nil || !strings.Contains(err.Error(), `forge: no provider is registered for "missing"`) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestReportUnsupportedCapabilitiesAndForwardSupportedOnes(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	handle := registerProvider(t, service, ctx, plainProvider("fake"))
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	result, err := service.SubmitReview(signal(), ref(3), ForgeReviewRequest{Kind: ReviewRequestReview, HeadSha: head, Event: ReviewEventComment, Body: "Check the guard"})
	if err != nil || result.OK || result.Code != string(FailureUnsupported) {
		t.Fatalf("submit %+v %v", result, err)
	}
	review, err := service.ReadReview(signal(), ref(3), head)
	if err != nil || review.Failure == nil || review.Failure.Message != "This provider does not support review reads" {
		t.Fatalf("review %+v %v", review, err)
	}
	write, err := service.WriteReview(signal(), ref(3), ForgeReviewWrite{Kind: ReviewWriteResolve, HeadSha: head, Thread: "thread-1", Resolved: true})
	if err != nil || write.OK || write.Message != "This provider does not support review writes" {
		t.Fatalf("write %+v %v", write, err)
	}
	marks, failure, err := service.ViewedFiles(signal(), ref(3), head)
	if err != nil || marks != nil || failure != nil {
		t.Fatalf("viewed %v %v %v", marks, failure, err)
	}
	set, err := service.SetViewed(signal(), ref(3), ForgeViewedRequest{Path: "src/a.ts", Viewed: true, HeadSha: head})
	if err != nil || set == nil || set.Message != "This provider keeps no viewed marks" {
		t.Fatalf("setViewed %+v %v", set, err)
	}
	commits, commitsFailure, err := service.Commits(signal(), ref(3))
	if err != nil || commits != nil || commitsFailure != nil {
		t.Fatalf("commits %v %v %v", commits, commitsFailure, err)
	}
	compared, err := service.Compare(signal(), ref(3), head, head)
	if err != nil || compared.Failure == nil || compared.Failure.Message != "This provider does not read commits" {
		t.Fatalf("compare %+v %v", compared, err)
	}
	base, err := service.MergeBase(signal(), ref(3), head, head)
	if err != nil || base.Failure == nil || base.Failure.Message != "This provider does not name merge bases" {
		t.Fatalf("mergeBase %+v %v", base, err)
	}
	checks, err := service.FetchChecks(signal(), ref(3))
	if err != nil || checks.Failure == nil || checks.Failure.Message != "This provider does not support complete check reads" {
		t.Fatalf("checks %+v %v", checks, err)
	}
	description, err := service.ReadDescription(signal(), ref(3))
	if err != nil || description.Failure == nil || description.Failure.Message != "This provider does not read descriptions" {
		t.Fatalf("description %+v %v", description, err)
	}
	activity, err := service.ReadActivity(signal(), ref(3))
	if err != nil || activity.Failure == nil || activity.Failure.Message != "This provider does not read activity" {
		t.Fatalf("activity %+v %v", activity, err)
	}
	comment, err := service.AddComment(signal(), ref(3), "Thanks")
	if err != nil || comment == nil || comment.Message != "This provider adds no comments" {
		t.Fatalf("comment %+v %v", comment, err)
	}

	// A provider that declares the capabilities answers instead.
	full := newFake("fake")
	fullSnapshot := snapshot(ref(3))
	full.checks = Read(fullSnapshot)
	full.description = Read(ChangeRequestDescription{Body: "Body", Labels: []ChangeRequestLabel{}, Images: map[string]string{}, CreatedAt: "2026-11-10T00:00:00Z"})
	full.activity = Read(ChangeRequestActivity{Items: []ChangeRequestActivityItem{}, ViewerCanComment: true})
	full.review = Read(ForgeReviewData{HeadSha: head, Threads: []ForgeReviewThread{}, ReviewEvents: []ForgeReviewEvent{}})
	full.commits = Read(ForgeCommitList{HeadSha: head, Commits: []ForgeCommit{}})
	full.compare = Read("diff --git a/x b/x")
	full.mergeBase = Read("cccccccccccccccccccccccccccccccccccccccc")
	handle.Replace(allProvider(full))

	submitted, err := service.SubmitReview(signal(), ref(3), ForgeReviewRequest{Kind: ReviewRequestComment, HeadSha: head, Comment: &ForgeLineComment{Path: "a", Side: "R", StartLine: 1, EndLine: 1, Body: "x"}})
	if err != nil || !submitted.OK {
		t.Fatalf("submitted %+v %v", submitted, err)
	}
	read, err := service.ReadReview(signal(), ref(3), head)
	if err != nil || read.Failure != nil || read.Value.HeadSha != head {
		t.Fatalf("read %+v %v", read, err)
	}
	written, err := service.WriteReview(signal(), ref(3), ForgeReviewWrite{Kind: ReviewWriteResolve, HeadSha: head, Thread: "t", Resolved: true})
	if err != nil || !written.OK {
		t.Fatalf("written %+v %v", written, err)
	}
	full.viewed = Read(ForgeViewedFiles{HeadSha: head, Files: map[string]ForgeViewedState{"src/a.ts": ViewedViewed}})
	gotMarks, failure, err := service.ViewedFiles(signal(), ref(3), head)
	if err != nil || failure != nil || gotMarks == nil || gotMarks.HeadSha != head {
		t.Fatalf("marks %v %v %v", gotMarks, failure, err)
	}
	if set, err := service.SetViewed(signal(), ref(3), ForgeViewedRequest{Path: "src/a.ts", Viewed: true, HeadSha: head}); err != nil || set != nil {
		t.Fatalf("setViewed %+v %v", set, err)
	}
	if list, failure, err := service.Commits(signal(), ref(3)); err != nil || failure != nil || list.HeadSha != head {
		t.Fatalf("commits %v %v %v", list, failure, err)
	}
	if compared, err := service.Compare(signal(), ref(3), head, head); err != nil || compared.Failure != nil || compared.Value != "diff --git a/x b/x" {
		t.Fatalf("compare %+v %v", compared, err)
	}
	if base, err := service.MergeBase(signal(), ref(3), head, head); err != nil || base.Value != "cccccccccccccccccccccccccccccccccccccccc" {
		t.Fatalf("mergeBase %+v %v", base, err)
	}
	if checks, err := service.FetchChecks(signal(), ref(3)); err != nil || checks.Failure != nil || checks.Value.Ref.Number != 3 {
		t.Fatalf("checks %+v %v", checks, err)
	}
	if description, err := service.ReadDescription(signal(), ref(3)); err != nil || description.Value.Body != "Body" {
		t.Fatalf("description %+v %v", description, err)
	}
	if activity, err := service.ReadActivity(signal(), ref(3)); err != nil || !activity.Value.ViewerCanComment {
		t.Fatalf("activity %+v %v", activity, err)
	}
	if comment, err := service.AddComment(signal(), ref(3), "Thanks"); err != nil || comment != nil {
		t.Fatalf("comment %+v %v", comment, err)
	}
	if len(full.fetchCalls()) != 0 {
		t.Fatalf("check reads polled: %v", numbers(full.fetchCalls()))
	}
}

func TestFailsOverviewActionsOfAProviderWithoutThemAndForwardsThem(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	handle := registerProvider(t, service, ctx, plainProvider("fake"))

	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cases := []struct {
		call func() (*ForgeActionFailure, error)
		want string
	}{
		{func() (*ForgeActionFailure, error) {
			return service.RerunChecks(signal(), ref(3), ForgeRerunRequest{HeadSha: head})
		}, "This provider reruns no checks"},
		{func() (*ForgeActionFailure, error) {
			return service.RequestReviews(signal(), ref(3), ForgeReviewersRequest{Reviewers: []ReviewerSelector{{Kind: ReviewerUser, Login: "mona"}}})
		}, "This provider requests no reviews"},
		{func() (*ForgeActionFailure, error) {
			return service.UpdateBranch(signal(), ref(3), BranchUpdateRequest{Method: BranchUpdateRebase, HeadSha: head})
		}, "This provider updates no branches"},
		{func() (*ForgeActionFailure, error) {
			return service.SetAutoMerge(signal(), ref(3), AutoMergeRequest{Enabled: true, Method: MergeMethodSquash, HeadSha: head})
		}, "This provider sets no automatic merge"},
	}
	for _, entry := range cases {
		failure, err := entry.call()
		if err != nil || failure == nil || failure.Message != entry.want || failure.Code != ActionFailed {
			t.Fatalf("%s: %+v %v", entry.want, failure, err)
		}
	}
	candidates, err := service.ReviewerCandidates(signal(), ref(3), "mo")
	if err != nil || candidates.Failure == nil || candidates.Failure.Message != "This provider requests no reviews" {
		t.Fatalf("candidates %+v %v", candidates, err)
	}

	full := newFake("fake")
	full.candidates = Read([]ForgeReviewerCandidate{{Login: "mona", Suggested: true}})
	handle.Replace(allProvider(full))
	if failure, err := service.SetAutoMerge(signal(), ref(3), AutoMergeRequest{Enabled: false}); err != nil || failure != nil {
		t.Fatalf("setAutoMerge %+v %v", failure, err)
	}
	if failure, err := service.RerunChecks(signal(), ref(3), ForgeRerunRequest{HeadSha: head}); err != nil || failure != nil {
		t.Fatalf("rerun %+v %v", failure, err)
	}
	if failure, err := service.RequestReviews(signal(), ref(3), ForgeReviewersRequest{}); err != nil || failure != nil {
		t.Fatalf("requestReviews %+v %v", failure, err)
	}
	if got, err := service.ReviewerCandidates(signal(), ref(3), "mo"); err != nil || got.Failure != nil || len(got.Value) != 1 {
		t.Fatalf("candidates %+v %v", got, err)
	}
	full.actionResult = &ForgeActionFailure{Code: ActionStale, Message: "moved"}
	if failure, err := service.UpdateBranch(signal(), ref(3), BranchUpdateRequest{}); err != nil || failure == nil || failure.Code != ActionStale {
		t.Fatalf("updateBranch %+v %v", failure, err)
	}
}

func TestDelegateChangeRequestActionsAndReturnTheirOutcome(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	state := newFake("fake")
	provide(t, ctx, &fakePlain{fakeCore{state}})

	if failure, err := service.MarkReady(signal(), ref(3)); err != nil || failure != nil {
		t.Fatalf("ready %+v %v", failure, err)
	}
	state.actionResult = &ForgeActionFailure{Code: ActionStale, Message: "Head branch was modified"}
	failure, err := service.Merge(signal(), ref(3), MergeRequest{Method: MergeMethodRebase, HeadSha: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"})
	if err != nil || failure == nil || failure.Code != ActionStale {
		t.Fatalf("merge %+v %v", failure, err)
	}
	sameJSON(t, "actions", state.actionList(), []string{"ready 3", "merge 3 rebase bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"})
}

func TestReadsFileTextAndDelegatesDiff(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	state := newFake("fake")
	state.readResult = Read("diff --git a/x b/x")
	provide(t, ctx, &fakePlain{fakeCore{state}})

	diff, err := service.Diff(signal(), ref(3), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || diff.Failure != nil || diff.Value != "diff --git a/x b/x" {
		t.Fatalf("diff %+v %v", diff, err)
	}
	state.readResult = Failed[string](ForgeFailure{Code: FailureNotFound, Message: "gone"})
	text, err := service.FileText(signal(), ref(3), "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "src/a.ts")
	if err != nil || text.Failure == nil || text.Failure.Code != FailureNotFound {
		t.Fatalf("text %+v %v", text, err)
	}
	url, err := service.FileURL(ref(3), "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "src/a.ts")
	if err != nil || url != "https://fake.test/Octo/Demo/blob/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/src/a.ts" {
		t.Fatalf("url %q %v", url, err)
	}
	sameJSON(t, "actions", state.actionList(), []string{
		"diff 3 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"text 3 bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb src/a.ts",
	})
}

func TestRemovesAProviderWhenItsFiberOrDisposerEnds(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	fiber := provide(t, ctx, plainProvider("fake"))
	if _, ok := service.ChangeRequestFromURL("https://fake.test/Octo/Demo/change/1"); !ok {
		t.Fatal("provider registered")
	}
	fiber.Dispose()
	if _, ok := service.ChangeRequestFromURL("https://fake.test/Octo/Demo/change/1"); ok {
		t.Fatal("provider still registered")
	}
	if _, ok := service.RepositoryFromRemote("fake://fake.test/Octo/Demo"); ok {
		t.Fatal("remote still mapped")
	}

	second := provide(t, ctx, plainProvider("second", "second.test"))
	_ = second
	if _, ok := service.RepositoryFromRemote("fake://second.test/Octo/Demo"); !ok {
		t.Fatal("second provider registered")
	}
}

func TestUnregisterThroughTheReturnedHandle(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	handle, err := service.Register(ctx, plainProvider("fake"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := service.RepositoryFromRemote("fake://fake.test/Octo/Demo"); !ok {
		t.Fatal("provider registered")
	}
	handle.Unregister()
	if _, ok := service.RepositoryFromRemote("fake://fake.test/Octo/Demo"); ok {
		t.Fatal("provider still registered")
	}
}

func TestBuildCaseInsensitiveKeys(t *testing.T) {
	upper := ChangeRequestRef{Repository: ForgeRepository{Forge: "fake", Host: "FAKE.test", Owner: "OCTO", Name: "DEMO"}, Number: 9}
	if got := ChangeRequestKeyOf(upper); got != "fake:fake.test/octo/demo#9" {
		t.Fatalf("got %q", got)
	}
	if ChangeRequestKeyOf(ref(9)) != ChangeRequestKeyOf(upper) {
		t.Fatal("keys differ")
	}
}

func TestRejectsInvalidConfigAtLoad(t *testing.T) {
	cases := []struct {
		key   string
		value float64
	}{
		{"activeIntervalMs", 0},
		{"idleIntervalMs", -1},
		{"maxBackoffMs", 1.5},
		{"fetchTimeoutMs", 2_147_483_648},
	}
	for _, entry := range cases {
		config := testConfig()
		switch entry.key {
		case "activeIntervalMs":
			config.ActiveIntervalMs = entry.value
		case "idleIntervalMs":
			config.IdleIntervalMs = entry.value
		case "maxBackoffMs":
			config.MaxBackoffMs = entry.value
		case "fetchTimeoutMs":
			config.FetchTimeoutMs = entry.value
		}
		root := cordis.Root()
		err := ActivateWith(root, ActivateOptions{Clock: newManualClock(0), Config: &config})
		_ = root.DisposeAll()
		want := "forge: " + entry.key + " must be a positive integer no greater than 2147483647"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v", entry.key, err)
		}
	}
	config := testConfig()
	config.ActiveIntervalMs = 30_000
	config.MaxBackoffMs = 1_000
	root := cordis.Root()
	err := ActivateWith(root, ActivateOptions{Clock: newManualClock(0), Config: &config})
	_ = root.DisposeAll()
	if err == nil || !strings.Contains(err.Error(), "maxBackoffMs must be greater than or equal to activeIntervalMs") {
		t.Fatalf("got %v", err)
	}
}

func TestViewerSourcesListOnlyProvidersThatDeclareAndReadLists(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	provide(t, ctx, plainProvider("plain"))
	declareOnly := newFake("declared", "declared.test")
	provide(t, ctx, &fakePlain{fakeCore{declareOnly}})
	lister := newFake("fake")
	lister.viewer = ForgeViewerCapability{Hosts: []string{"fake.test"}, Filters: []ForgeViewerFilter{ViewerReviewRequested, ViewerAuthored}, MaxItems: 40}
	provide(t, ctx, viewerProvider(lister))

	sources := service.ViewerSources()
	if len(sources) != 1 || sources[0].Forge != "fake" || sources[0].MaxItems != 40 || len(sources[0].Filters) != 2 ||
		sources[0].Hosts[0] != "fake.test" {
		t.Fatalf("sources %+v", sources)
	}
}

func TestDelegatesViewerReadsAndCounts(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	state := newFake("fake")
	state.viewer = ForgeViewerCapability{Hosts: []string{"fake.test"}, Filters: []ForgeViewerFilter{ViewerReviewRequested, ViewerAuthored}, MaxItems: 40}
	state.listResult = Read(ForgeViewerList{Viewer: "octo", Items: []ChangeRequestSummary{}, Total: 0})
	state.countResult = Read(map[ForgeViewerFilter]int{ViewerReviewRequested: 3, ViewerAuthored: 1})
	provide(t, ctx, viewerProvider(state))

	query := ForgeViewerQuery{Host: "fake.test", Filter: ViewerReviewRequested, Limit: 20}
	list, err := service.ListForViewer(signal(), "fake", query)
	if err != nil || list.Failure != nil || list.Value.Viewer != "octo" {
		t.Fatalf("list %+v %v", list, err)
	}
	counts, err := service.CountForViewer(signal(), "fake", "fake.test")
	if err != nil || counts.Failure != nil || counts.Value[ViewerReviewRequested] != 3 || counts.Value[ViewerAuthored] != 1 {
		t.Fatalf("counts %+v %v", counts, err)
	}
	if viewerLists, viewerCounts := state.viewerCalls(); viewerLists != 1 || viewerCounts != 1 {
		lists, counts := state.viewerCalls()
		t.Fatalf("calls %d/%d", lists, counts)
	}
}

func TestReportsOtherHostsAndListsAsUnsupportedWithoutAsking(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	state := newFake("fake")
	state.viewer = ForgeViewerCapability{Hosts: []string{"fake.test"}, Filters: []ForgeViewerFilter{ViewerReviewRequested}, MaxItems: 40}
	provide(t, ctx, viewerProvider(state))

	cases := []struct {
		read func() (Result[ForgeViewerList], error)
		want string
	}{
		{func() (Result[ForgeViewerList], error) {
			return service.ListForViewer(signal(), "fake", ForgeViewerQuery{Host: "other.test", Filter: ViewerReviewRequested, Limit: 5})
		}, "This provider does not list change requests on other.test"},
		{func() (Result[ForgeViewerList], error) {
			return service.ListForViewer(signal(), "fake", ForgeViewerQuery{Host: "fake.test", Filter: ViewerInvolved, Limit: 5})
		}, "This provider does not read the involved list"},
	}
	for _, entry := range cases {
		result, err := entry.read()
		if err != nil || result.Failure == nil || result.Failure.Message != entry.want {
			t.Fatalf("%s: %+v %v", entry.want, result, err)
		}
	}
	if lists, _ := state.viewerCalls(); lists != 0 {
		t.Fatalf("asked the provider %d times", lists)
	}
}

func TestReviewChangedAnnouncesAcceptedChanges(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	state := newFake("fake")
	state.viewed = Read(ForgeViewedFiles{HeadSha: head, Files: map[string]ForgeViewedState{}})
	provide(t, ctx, allProvider(state))

	var changes [][2]any
	_, err := ctx.On(EventReviewChanged, func(args []cordis.Value) cordis.EventResult {
		if len(args) >= 2 {
			changes = append(changes, [2]any{args[0], args[1]})
		}
		return cordis.Continue()
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.WriteReview(signal(), ref(3), ForgeReviewWrite{Kind: ReviewWriteResolve, HeadSha: head, Thread: "thread-1", Resolved: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SubmitReview(signal(), ref(3), ForgeReviewRequest{Kind: ReviewRequestReview, HeadSha: head, Event: ReviewEventApprove}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetViewed(signal(), ref(3), ForgeViewedRequest{Path: "src/a.ts", Viewed: false, HeadSha: head}); err != nil {
		t.Fatal(err)
	}
	service.awaitQuiet()
	if len(changes) != 3 {
		t.Fatalf("announced %d changes", len(changes))
	}
	sameJSON(t, "write", changes[0][1], ForgeReviewChange{Kind: "write", Write: ReviewWriteResolve, HeadSha: head})
	sameJSON(t, "submit", changes[1][1], ForgeReviewChange{Kind: "submit", HeadSha: head})
	sameJSON(t, "viewed", changes[2][1], ForgeReviewChange{Kind: "viewed", Path: "src/a.ts", Viewed: false, HeadSha: head})
	sameJSON(t, "ref", changes[0][0], ref(3))
}

func TestReviewChangedAnnouncesNothingForRefusedWrites(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	state := newFake("fake")
	state.writeReview = func(context.Context, ChangeRequestRef, ForgeReviewWrite) ForgeReviewWriteResult {
		return ForgeReviewWriteResult{OK: false, Code: "unknown", Message: "no answer"}
	}
	state.submitReview = func(context.Context, ChangeRequestRef, ForgeReviewRequest) ForgeReviewResult {
		return ForgeReviewResult{OK: false, Code: "unknown", Message: "no answer"}
	}
	state.setViewedFail = &ForgeActionFailure{Code: ActionFailed, Message: "refused"}
	provide(t, ctx, allProvider(state))

	changes := 0
	_, err := ctx.On(EventReviewChanged, func([]cordis.Value) cordis.EventResult {
		changes++
		return cordis.Continue()
	})
	if err != nil {
		t.Fatal(err)
	}
	service.WriteReview(signal(), ref(3), ForgeReviewWrite{Kind: ReviewWriteResolve, HeadSha: head})
	service.SubmitReview(signal(), ref(3), ForgeReviewRequest{Kind: ReviewRequestComment, HeadSha: head})
	service.SetViewed(signal(), ref(3), ForgeViewedRequest{Path: "src/a.ts", Viewed: true, HeadSha: head})
	service.awaitQuiet()
	if changes != 0 {
		t.Fatalf("announced %d changes", changes)
	}
}

func TestAnnouncesNothingWhenTheProviderLacksTheAction(t *testing.T) {
	ctx, service, _ := forgeContext(t, testConfig())
	changes := 0
	_, err := ctx.On(EventReviewChanged, func([]cordis.Value) cordis.EventResult {
		changes++
		return cordis.Continue()
	})
	if err != nil {
		t.Fatal(err)
	}
	provide(t, ctx, plainProvider("fake"))
	service.WriteReview(signal(), ref(3), ForgeReviewWrite{Kind: ReviewWriteResolve, HeadSha: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"})
	service.awaitQuiet()
	if changes != 0 {
		t.Fatalf("announced %d changes", changes)
	}
}

func strptr(value string) *string { return &value }
