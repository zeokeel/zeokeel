// Port of DSH packages/llm/llm-deepseek/tests/listing-cache.spec.ts
// (credential-scoped listing cache: first-use waits, background refresh,
// retention, and disposal).

package llmdeepseek

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

const tokenHeader = "x-test-token"

// maxAge is long in real time so the automatic timer stays out of the way;
// the fake clock decides staleness.
const testMaxAge = 60_000

func listingOf(ids ...string) ModelListing {
	entries := []ListingEntry{}
	for _, id := range ids {
		entries = append(entries, ListingEntry{ID: id, Requirement: ClientRequirement{Kind: "none"},
			Capabilities: ListedCapabilities{Usable: true, Facts: ListedFacts{InputModalities: []string{"text"}}}})
	}
	return ModelListing{Entries: entries}
}

type pendingLoad struct {
	token  string
	signal context.Context
	settle chan loadResult
}

type loadResult struct {
	listing ModelListing
	err     error
}

type cacheHarness struct {
	t        *testing.T
	cache    *ModelListingCache
	settings ListingSettings
	clock    atomic.Int64
	mu       sync.Mutex
	token    *string
	loads    []*pendingLoad
	infos    []string
	warns    []string
	changed  atomic.Int32
}

func newCacheHarness(t *testing.T, timeoutMs float64) *cacheHarness {
	h := &cacheHarness{t: t, token: ptr("token-a")}
	h.settings = ListingSettings{URL: "https://api.example/models", ListingTiming: ListingTiming{TimeoutMs: timeoutMs, MaxAgeMs: testMaxAge}}
	h.cache = NewModelListingCache(ListingCacheDependencies{
		Settings: func() (*ListingSettings, error) { s := h.settings; return &s, nil },
		Credential: func(context.Context, string) (map[string]string, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.token == nil {
				return nil, nil
			}
			return map[string]string{tokenHeader: *h.token}, nil
		},
		Load: func(signal context.Context, _ string, headers map[string]string) (ModelListing, error) {
			load := &pendingLoad{token: headers[tokenHeader], signal: signal, settle: make(chan loadResult, 1)}
			h.mu.Lock()
			h.loads = append(h.loads, load)
			h.mu.Unlock()
			select {
			case result := <-load.settle:
				return result.listing, result.err
			case <-signal.Done():
				return ModelListing{}, context.Cause(signal)
			}
		},
		Now:     func() float64 { return float64(h.clock.Load()) },
		Info:    func(m string) { h.mu.Lock(); h.infos = append(h.infos, m); h.mu.Unlock() },
		Warn:    func(m string) { h.mu.Lock(); h.warns = append(h.warns, m); h.mu.Unlock() },
		Changed: func() { h.changed.Add(1) },
	})
	t.Cleanup(h.cache.Dispose)
	return h
}

func (h *cacheHarness) credential(token *string) { h.mu.Lock(); h.token = token; h.mu.Unlock() }

// load waits for the nth load to start.
func (h *cacheHarness) load(n int) *pendingLoad {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		if len(h.loads) > n {
			load := h.loads[n]
			h.mu.Unlock()
			return load
		}
		h.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	h.t.Fatalf("load %d never started", n)
	return nil
}

func (h *cacheHarness) loadCount() int { h.mu.Lock(); defer h.mu.Unlock(); return len(h.loads) }

func (h *cacheHarness) warnings() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string{}, h.warns...)
}

// settled waits until the cache has no load in flight.
func (h *cacheHarness) settled() {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.cache.mu.Lock()
		idle := h.cache.inflight == nil
		h.cache.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(time.Millisecond)
	}
	h.t.Fatal("load never settled")
}

type viewResult struct {
	view ListingView
	err  error
}

func (h *cacheHarness) viewAsync(ctx context.Context) chan viewResult {
	out := make(chan viewResult, 1)
	go func() {
		view, err := h.cache.View(ctx, h.settings)
		out <- viewResult{view, err}
	}()
	return out
}

func (h *cacheHarness) view() ListingView {
	h.t.Helper()
	view, err := h.cache.View(context.Background(), h.settings)
	if err != nil {
		h.t.Fatal(err)
	}
	return view
}

func sameListing(view ListingView, want ModelListing) bool {
	return view.Listing != nil && reflect.DeepEqual(*view.Listing, want)
}

func TestListingCacheUnauthenticated(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	h.credential(nil)
	if view := h.view(); view.Authenticated || view.Listing != nil || h.loadCount() != 0 {
		t.Fatalf("%+v", view)
	}
}

func TestListingCacheSharesFirstLoad(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	first, second := h.viewAsync(context.Background()), h.viewAsync(context.Background())
	h.load(0).settle <- loadResult{listing: listingOf("a")}
	for _, result := range []viewResult{<-first, <-second} {
		if result.err != nil || !result.view.Authenticated || !sameListing(result.view, listingOf("a")) {
			t.Fatalf("%+v", result)
		}
	}
	if h.loadCount() != 1 || !sameListing(h.cache.Current(), listingOf("a")) {
		t.Fatal(h.loadCount())
	}
	if !reflect.DeepEqual(h.infos, []string{"model listing from https://api.example/models loaded 1 model(s), skipped 0 row(s)"}) {
		t.Fatal(h.infos)
	}
}

func TestListingCacheFirstWaitBoundedByDeadline(t *testing.T) {
	h := newCacheHarness(t, 5)
	if view := h.view(); !view.Authenticated || view.Listing != nil {
		t.Fatalf("%+v", view)
	}
	if reason := timeout.TimeoutOf(context.Cause(h.load(0).signal), ListingTimeout); reason == nil || reason.TimeoutMs != 5 {
		t.Fatalf("%v", context.Cause(h.load(0).signal))
	}
	if warns := h.warnings(); len(warns) != 1 || !strings.Contains(warns[0], "using the bundled catalog") {
		t.Fatal(warns)
	}
}

func TestListingCacheCallerAbortAbandonsOnlyItsWait(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	ctx, cancel := context.WithCancelCause(context.Background())
	waiting := h.viewAsync(ctx)
	load := h.load(0)
	cancel(errors.New("caller left"))
	if result := <-waiting; result.err == nil || result.err.Error() != "caller left" {
		t.Fatal(result.err)
	}
	if load.signal.Err() != nil {
		t.Fatal("shared load aborted")
	}
	load.settle <- loadResult{listing: listingOf("a")}
	h.settled()
	if !sameListing(h.view(), listingOf("a")) {
		t.Fatal("listing lost")
	}
	gone, stop := context.WithCancelCause(context.Background())
	stop(errors.New("gone"))
	if _, err := h.cache.View(gone, h.settings); err == nil || err.Error() != "gone" {
		t.Fatal(err)
	}
}

func TestListingCacheStaleRefreshAndFailingStreak(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	first := h.viewAsync(context.Background())
	h.load(0).settle <- loadResult{listing: listingOf("a")}
	<-first
	h.clock.Add(testMaxAge / 2)
	h.view()
	if h.loadCount() != 1 {
		t.Fatal(h.loadCount())
	}
	h.clock.Add(testMaxAge / 2)
	if !sameListing(h.view(), listingOf("a")) {
		t.Fatal("listing lost")
	}
	h.load(1)
	h.load(1).settle <- loadResult{err: errors.New("down")}
	h.settled()
	if warns := h.warnings(); len(warns) != 1 || !strings.Contains(warns[0], "keeping the previous catalog") {
		t.Fatal(warns)
	}
	h.clock.Add(testMaxAge)
	h.view()
	h.load(2).settle <- loadResult{err: errors.New("still down")}
	h.settled()
	if len(h.warnings()) != 1 {
		t.Fatal(h.warnings())
	}
	h.clock.Add(testMaxAge)
	h.view()
	h.load(3).settle <- loadResult{listing: listingOf("a", "b")}
	h.settled()
	if !sameListing(h.cache.Current(), listingOf("a", "b")) || h.changed.Load() != 2 {
		t.Fatal(h.cache.Current(), h.changed.Load())
	}
	h.clock.Add(testMaxAge)
	h.view()
	h.load(4).settle <- loadResult{err: errors.New("down again")}
	h.settled()
	if len(h.warnings()) != 2 {
		t.Fatal(h.warnings())
	}
}

func TestListingCacheRescopesOnAnotherCredential(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	first := h.viewAsync(context.Background())
	h.load(0)
	h.credential(ptr("token-b"))
	second := h.viewAsync(context.Background())
	if load := h.load(1); load.token != "token-b" {
		t.Fatal(load.token)
	}
	if h.load(0).signal.Err() == nil {
		t.Fatal("previous scope's load not aborted")
	}
	h.load(1).settle <- loadResult{listing: listingOf("b")}
	if result := <-second; !sameListing(result.view, listingOf("b")) {
		t.Fatalf("%+v", result)
	}
	<-first
	if !sameListing(h.cache.Current(), listingOf("b")) {
		t.Fatal("previous credential's result kept")
	}
	h.credential(nil)
	if view := h.view(); view.Authenticated || view.Listing != nil {
		t.Fatalf("%+v", view)
	}
}

func TestListingCacheDisposeAndInvalidate(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	waiting := h.viewAsync(context.Background())
	load := h.load(0)
	h.cache.Dispose()
	if load.signal.Err() == nil {
		t.Fatal("load not aborted")
	}
	<-waiting
	if view := h.view(); view.Listing != nil || h.loadCount() != 1 || len(h.warnings()) != 0 {
		t.Fatalf("%+v %v", view, h.warnings())
	}

	h = newCacheHarness(t, 60_000)
	first := h.viewAsync(context.Background())
	h.load(0).settle <- loadResult{listing: listingOf("a")}
	<-first
	h.cache.Invalidate()
	if h.cache.Current().Listing != nil {
		t.Fatal("listing kept")
	}
	next := h.viewAsync(context.Background())
	h.load(1).settle <- loadResult{listing: listingOf("a")}
	if result := <-next; !sameListing(result.view, listingOf("a")) {
		t.Fatalf("%+v", result)
	}
	// Identical listings do not notify.
	if h.changed.Load() != 2 {
		t.Fatal(h.changed.Load())
	}
	h.clock.Add(testMaxAge)
	h.view()
	h.load(2).settle <- loadResult{listing: listingOf("a")}
	h.settled()
	if h.changed.Load() != 2 {
		t.Fatal(h.changed.Load())
	}
}

func TestListingCacheReportsFailedChangeObserver(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	h.cache.deps.Changed = func() { panic("observer failed") }
	first := h.viewAsync(context.Background())
	h.load(0).settle <- loadResult{listing: listingOf("a")}
	<-first
	h.settled()
	if !sameListing(h.cache.Current(), listingOf("a")) {
		t.Fatal("listing not committed")
	}
	if warns := h.warnings(); len(warns) != 1 || warns[0] != "model listing change notification failed (observer failed); reload the model catalog" {
		t.Fatal(warns)
	}
}

func TestListingCacheAutomaticRefresh(t *testing.T) {
	h := newCacheHarness(t, 60_000)
	h.settings.MaxAgeMs = 20
	first := h.viewAsync(context.Background())
	h.load(0).settle <- loadResult{listing: listingOf("a")}
	<-first
	h.clock.Add(20)
	// The timer fires after maxAge real milliseconds and reloads without a read.
	h.load(1).settle <- loadResult{listing: listingOf("a", "b")}
	h.settled()
	deadline := time.Now().Add(5 * time.Second)
	for !sameListing(h.cache.Current(), listingOf("a", "b")) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !sameListing(h.cache.Current(), listingOf("a", "b")) || h.changed.Load() != 2 {
		t.Fatal(h.changed.Load())
	}
	h.cache.Dispose()
}
