// Port of DSH packages/llm/llm-deepseek/src/listing-cache.ts.
//
// Credential-scoped `/models` cache with single-flight loads, background
// refresh, and last-known-good retention.

package llmdeepseek

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"reflect"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// ListingCacheDependencies are the host-owned inputs of one cache instance.
type ListingCacheDependencies struct {
	// Settings returns the latest route configuration for automatic refresh;
	// nil stops following the listing. An error counts as a refresh failure.
	Settings func() (*ListingSettings, error)
	// Credential returns the headers carrying the credential the route sends
	// to url, or nil when it has none.
	Credential func(ctx context.Context, url string) (map[string]string, error)
	// Load performs one listing request; ctx carries the ListingTimeout deadline.
	Load ListingLoader
	// Now is the wall clock (ms) used for listing age.
	Now func() float64
	// Info reports a loaded listing.
	Info func(message string)
	// Warn reports the first failure of a failing streak.
	Warn func(message string)
	// Changed publishes a changed view; readers can immediately read Current().
	// A panic is reported through Warn.
	Changed func()
}

// ListingView is what request resolution reads.
type ListingView struct {
	// Authenticated is whether a credential is available for the listing endpoint.
	Authenticated bool
	// Listing is the last successful listing for this scope; nil until one succeeds.
	Listing *ModelListing
}

type listingFlight struct{ done chan struct{} }

// ModelListingCache is one route's listing cache; each endpoint and
// credential pair has its own scope.
type ModelListingCache struct {
	deps ListingCacheDependencies

	mu         sync.Mutex
	scope      *string
	listing    *ModelListing
	settledAt  *float64
	inflight   *listingFlight
	cancel     context.CancelFunc
	generation uint64
	failing    bool
	closed     bool
	timer      *time.Timer
	pending    map[chan struct{}]struct{}
}

// NewModelListingCache creates a cache over dependencies.
func NewModelListingCache(dependencies ListingCacheDependencies) *ModelListingCache {
	return &ModelListingCache{deps: dependencies, pending: map[chan struct{}]struct{}{}}
}

// Current returns the last published view, without I/O.
func (c *ModelListingCache) Current() ListingView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentLocked()
}

func (c *ModelListingCache) currentLocked() ListingView {
	return ListingView{Authenticated: c.scope != nil, Listing: c.listing}
}

// View resolves the view for the current credential. The first access of a
// scope waits for its load, which the request deadline bounds; later
// accesses return at once and refresh a stale listing in the background.
// Cancelling ctx abandons this wait only; the shared load continues.
func (c *ModelListingCache) View(ctx context.Context, settings ListingSettings) (ListingView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	headers, err := c.deps.Credential(ctx, settings.URL)
	if err != nil {
		return ListingView{}, err
	}
	if ctx.Err() != nil {
		return ListingView{}, context.Cause(ctx)
	}
	c.mu.Lock()
	if c.closed {
		defer c.mu.Unlock()
		return c.currentLocked(), nil
	}
	var scope *string
	if headers != nil {
		digest := sha256.Sum256([]byte(SerializeAuthHeaders(headers)))
		scope = ptr(settings.URL + "\n" + hex.EncodeToString(digest[:]))
	}
	if !sameScope(scope, c.scope) {
		c.rescope(scope)
	}
	if headers != nil {
		if c.settledAt == nil {
			flight, err := c.start(settings, headers)
			c.mu.Unlock()
			if err != nil {
				return ListingView{}, err
			}
			select {
			case <-flight.done:
			case <-ctx.Done():
				return ListingView{}, context.Cause(ctx)
			}
			return c.Current(), nil
		}
		if c.deps.Now()-*c.settledAt >= settings.MaxAgeMs {
			if _, err := c.start(settings, headers); err != nil {
				c.mu.Unlock()
				return ListingView{}, err
			}
		}
	}
	defer c.mu.Unlock()
	return c.currentLocked(), nil
}

func sameScope(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Invalidate discards the listing and aborts any in-flight load; the next
// access loads again and waits like a first access.
func (c *ModelListingCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rescope(c.scope)
}

// Dispose stops automatic refresh and aborts loads; later results and
// accesses change nothing. It returns after all admitted loads and automatic
// refreshes settle.
func (c *ModelListingCache) Dispose() {
	c.mu.Lock()
	c.closed = true
	c.generation++
	c.stopTimer()
	if c.cancel != nil {
		c.cancel()
	}
	waits := make([]chan struct{}, 0, len(c.pending))
	for done := range c.pending {
		waits = append(waits, done)
	}
	c.mu.Unlock()
	for _, done := range waits {
		<-done
	}
}

func (c *ModelListingCache) stopTimer() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

func (c *ModelListingCache) rescope(scope *string) {
	c.stopTimer()
	if c.cancel != nil {
		c.cancel()
	}
	c.scope = scope
	c.listing = nil
	c.settledAt = nil
	c.inflight = nil
	c.failing = false
	c.generation++
}

// admit registers one pending operation; false once the cache is closed.
func (c *ModelListingCache) admit() (chan struct{}, bool) {
	if c.closed {
		return nil, false
	}
	done := make(chan struct{})
	c.pending[done] = struct{}{}
	return done, true
}

func (c *ModelListingCache) settle(done chan struct{}) {
	delete(c.pending, done)
	close(done)
}

// start begins (or joins) the scope's load; c.mu is held.
func (c *ModelListingCache) start(settings ListingSettings, headers map[string]string) (*listingFlight, error) {
	if c.inflight != nil {
		return c.inflight, nil
	}
	requestCtx, cancel := context.WithCancel(context.Background())
	limit, err := timeout.NewDeadline(requestCtx, settings.TimeoutMs, ListingTimeout)
	if err != nil {
		cancel()
		return nil, err
	}
	c.stopTimer()
	c.generation++
	generation := c.generation
	c.cancel = cancel
	flight := &listingFlight{done: make(chan struct{})}
	pendingDone := make(chan struct{})
	c.pending[pendingDone] = struct{}{}
	c.inflight = flight
	go func() {
		listing, loadErr := c.deps.Load(limit.Signal, settings.URL, headers)
		var info, warn string
		changed := false
		c.mu.Lock()
		if generation == c.generation {
			if loadErr == nil {
				changed = c.listing == nil || !reflect.DeepEqual(*c.listing, listing)
				c.listing = &listing
				c.settledAt = ptr(c.deps.Now())
				c.failing = false
				info = fmt.Sprintf("model listing from %s loaded %d model(s), skipped %d row(s)", settings.URL, len(listing.Entries), listing.Skipped)
			} else {
				if !c.failing {
					fallback := "keeping the previous catalog"
					if c.listing == nil {
						fallback = "using the bundled catalog"
					}
					warn = fmt.Sprintf("model listing from %s failed (%s); %s", settings.URL, errorString(loadErr), fallback)
				}
				c.settledAt = ptr(c.deps.Now())
				c.failing = true
			}
		}
		c.mu.Unlock()
		if info != "" {
			c.deps.Info(info)
		}
		if warn != "" {
			c.deps.Warn(warn)
		}
		if changed {
			c.notify()
		}
		limit.Dispose()
		cancel()
		c.mu.Lock()
		if c.inflight == flight {
			c.inflight = nil
		}
		if generation == c.generation {
			c.schedule(settings)
		}
		c.settle(pendingDone)
		c.mu.Unlock()
		close(flight.done)
	}()
	return flight, nil
}

// errorString renders an error like JS String(error).
func errorString(err error) string {
	if err == nil {
		return "undefined"
	}
	if named, ok := err.(interface{ Name() string }); ok {
		return named.Name() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

func (c *ModelListingCache) notify() {
	defer func() {
		if recovered := recover(); recovered != nil {
			c.deps.Warn(fmt.Sprintf("model listing change notification failed (%v); reload the model catalog", recovered))
		}
	}()
	if c.deps.Changed != nil {
		c.deps.Changed()
	}
}

// schedule arms the refresh timer; c.mu is held.
func (c *ModelListingCache) schedule(settings ListingSettings) {
	c.stopTimer()
	if c.closed || settings.MaxAgeMs == 0 {
		return
	}
	age := 0.0
	if c.settledAt != nil {
		age = c.deps.Now() - *c.settledAt
	}
	delay := math.Min(timeout.MaxTimerDelayMs, math.Max(1, settings.MaxAgeMs-age))
	var timer *time.Timer
	timer = time.AfterFunc(time.Duration(delay*float64(time.Millisecond)), func() {
		c.mu.Lock()
		if c.timer != timer {
			c.mu.Unlock()
			return
		}
		c.timer = nil
		done, ok := c.admit()
		c.mu.Unlock()
		if !ok {
			return
		}
		c.refresh(settings)
		c.mu.Lock()
		c.settle(done)
		c.mu.Unlock()
	})
	c.timer = timer
}

func (c *ModelListingCache) refresh(previous ListingSettings) {
	settings := previous
	err := func() error {
		next, err := c.deps.Settings()
		if err != nil {
			return err
		}
		if next == nil {
			c.Invalidate()
			c.notify()
			return errStopRefresh
		}
		settings = *next
		wasAuthenticated := c.Current().Authenticated
		if _, err := c.View(context.Background(), settings); err != nil {
			return err
		}
		c.mu.Lock()
		closed, authenticated := c.closed, c.currentLocked().Authenticated
		c.mu.Unlock()
		if closed {
			return errStopRefresh
		}
		if wasAuthenticated && !authenticated {
			c.notify()
		}
		return nil
	}()
	if err == errStopRefresh {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		if c.closed {
			return
		}
		if !c.failing {
			message := fmt.Sprintf("model listing refresh failed (%s); keeping the previous catalog; check listing configuration and credentials", errorString(err))
			c.mu.Unlock()
			c.deps.Warn(message)
			c.mu.Lock()
		}
		c.failing = true
		c.settledAt = ptr(c.deps.Now())
	}
	if c.inflight == nil {
		c.schedule(settings)
	}
}

var errStopRefresh = fmt.Errorf("stop refresh")
