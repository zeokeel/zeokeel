// Performance regression baselines for the SQLite backend (task: 写入/查询
// 基线): group-commit append throughput, one Session's read/stat cost, and
// listing cost as the database grows. Bounds are deliberately loose (a 5–10×
// machine-speed swing passes) but catch algorithmic regressions: a commit per
// event, a full-table scan per read, or quadratic listing.
//
// ZEOKEEL_PERF_SLACK multiplies every absolute ceiling for slow hosts.

package sessionpersistencesqlite

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// sqlitePerfBudget widens an absolute ceiling by ZEOKEEL_PERF_SLACK.
func sqlitePerfBudget(d time.Duration) time.Duration {
	slack := 1.0
	if raw := os.Getenv("ZEOKEEL_PERF_SLACK"); raw != "" {
		var parsed float64
		if _, err := fmt.Sscanf(raw, "%g", &parsed); err == nil && parsed > 1 {
			slack = parsed
		}
	}
	return time.Duration(float64(d) * slack)
}

// perfEvent is one small, valid, contiguous event.
func perfEvent(seq int) session.SessionEvent {
	if seq%2 == 0 {
		return session.SessionEvent{Type: "turn/start", Seq: session.SessionSeq(seq), Time: int64(seq), Data: map[string]any{"turn": seq/2 + 1}}
	}
	return session.SessionEvent{Type: "turn/end", Seq: session.SessionSeq(seq), Time: int64(seq),
		Data: map[string]any{"turn": (seq + 1) / 2, "reason": map[string]any{"kind": "completed"}}}
}

func perfBatch(from, to int) []session.SessionEvent {
	out := make([]session.SessionEvent, 0, to-from)
	for seq := from; seq < to; seq++ {
		out = append(out, perfEvent(seq))
	}
	return out
}

// TestPerfBaselineAppendThroughput streams 2 000 events in batches of 20 and
// bounds the wall time. Group commit makes this fast; a transaction per event
// (each with its own fsync) would exceed the ceiling by an order of magnitude.
func TestPerfBaselineAppendThroughput(t *testing.T) {
	const batches = 100
	const perBatch = 20
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, m.root.DisposeAll()) }()
	handle, err := m.persistence.Create(bg, persistencetest.Meta("perf-append", "/work"), nil)
	must(t, err)
	start := time.Now()
	for batch := 0; batch < batches; batch++ {
		must(t, handle.Append(bg, perfBatch(batch*perBatch, (batch+1)*perBatch)))
	}
	must(t, handle.Close())
	elapsed := time.Since(start)
	t.Logf("append %d events in %d batches: %v (%.0f events/s)", batches*perBatch, batches, elapsed,
		float64(batches*perBatch)/elapsed.Seconds())
	if budget := sqlitePerfBudget(30 * time.Second); elapsed > budget {
		t.Fatalf("append throughput regression: %v for %d events (budget %v)", elapsed, batches*perBatch, budget)
	}
	if got := countEvents(t, m.persistence, "perf-append"); got != batches*perBatch {
		t.Fatalf("persisted %d events, want %d", got, batches*perBatch)
	}
}

// TestPerfBaselineSingleReadAndStat bounds one long Session's cold read and
// stat. A read that scans every event row of the whole database shows up here.
func TestPerfBaselineSingleReadAndStat(t *testing.T) {
	const events = 2000
	root := t.TempDir()
	m := mount(t, root, map[string]any{"compression": "none"})
	defer func() { must(t, m.root.DisposeAll()) }()
	handle, err := m.persistence.Create(bg, persistencetest.Meta("perf-read", "/work"), nil)
	must(t, err)
	for batch := 0; batch < events/100; batch++ {
		must(t, handle.Append(bg, perfBatch(batch*100, (batch+1)*100)))
	}
	must(t, handle.Close())

	start := time.Now()
	read, err := m.persistence.Open(bg, "perf-read", sessionpersistence.AccessRead)
	must(t, err)
	result, err := read.Read(bg, 0, sessionpersistence.ReadAll)
	must(t, err)
	readElapsed := time.Since(start)
	must(t, read.Close())
	if len(result.Events) != events {
		t.Fatalf("read %d events", len(result.Events))
	}
	start = time.Now()
	snapshot, err := m.persistence.Stat(bg, "perf-read")
	statElapsed := time.Since(start)
	must(t, err)
	if snapshot == nil || snapshot.Header.ID != "perf-read" {
		t.Fatalf("stat snapshot %+v", snapshot)
	}
	t.Logf("read %d events %v; stat %v", events, readElapsed, statElapsed)
	if budget := sqlitePerfBudget(20 * time.Second); readElapsed > budget {
		t.Fatalf("cold read regression: %v (budget %v)", readElapsed, budget)
	}
	if budget := sqlitePerfBudget(20 * time.Second); statElapsed > budget {
		t.Fatalf("stat regression: %v (budget %v)", statElapsed, budget)
	}
}

// TestPerfBaselineListingScaling bounds List() over a growing database and
// pins one Session's read against the corpus-proportional header listing:
// listing 80 Sessions may not take more than 12× listing 20, and reading one
// Session may not cost more than a small multiple of listing them all.
func TestPerfBaselineListingScaling(t *testing.T) {
	measure := func(sessions int) (list, read time.Duration) {
		root := t.TempDir()
		m := mount(t, root, map[string]any{"compression": "none"})
		defer func() { must(t, m.root.DisposeAll()) }()
		created := time.Now()
		for i := 0; i < sessions; i++ {
			id := session.SessionID(fmt.Sprintf("listed-%03d", i))
			handle, err := m.persistence.Create(bg, persistencetest.Meta(string(id), "/work"), nil)
			must(t, err)
			must(t, handle.Append(bg, perfBatch(0, 2)))
			must(t, handle.Close())
		}
		t.Logf("creating %d Sessions (create + one append each): %v (%.1f ms/Session)",
			sessions, time.Since(created), float64(time.Since(created).Milliseconds())/float64(sessions))
		start := time.Now()
		entries, err := m.persistence.List(bg)
		list = time.Since(start)
		must(t, err)
		if len(entries) != sessions {
			t.Fatalf("listed %d of %d", len(entries), sessions)
		}
		start = time.Now()
		handle, err := m.persistence.Open(bg, "listed-000", sessionpersistence.AccessRead)
		must(t, err)
		if _, err := handle.Read(bg, 0, sessionpersistence.ReadAll); err != nil {
			t.Fatal(err)
		}
		read = time.Since(start)
		must(t, handle.Close())
		return list, read
	}
	small, _ := measure(20)
	large, readLarge := measure(80)
	t.Logf("listing: 20 sessions %v, 80 sessions %v; reading one of 80 %v", small, large, readLarge)
	floor := 50 * time.Millisecond
	baseline := small
	if baseline < floor {
		baseline = floor
	}
	allowed := time.Duration(float64(baseline)*12) + floor
	if budget := sqlitePerfBudget(allowed); large > budget {
		t.Fatalf("listing scaled worse than linear: %v -> %v (allowed %v)", small, large, budget)
	}
	assertNearListing := func(name string, single time.Duration) {
		bound := 6*large + floor
		if budget := sqlitePerfBudget(bound); single > budget {
			t.Fatalf("%s costs more than 6x listing the corpus: %v vs list %v (allowed %v)", name, single, large, budget)
		}
	}
	assertNearListing("single read", readLarge)
}
