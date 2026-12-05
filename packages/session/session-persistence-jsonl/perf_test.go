// Performance regression baselines (task: 写入/查询基线). DSH's own
// catalog-migration.perf.ts is threshold-free ("measure, print, compare by
// hand"); these Go peers keep the same spirit but turn the measurements into
// assertions with deliberately loose bounds — a 5–10× machine-speed swing must
// still pass, while an algorithmic regression (decoding every unrelated
// artifact, an fsync per event, quadratic listing) fails loudly.
//
// Every measured operation is domain work, not setup: setup happens before the
// timer and is wiped from the timer's scope explicitly.
//
// Set ZEOKEEL_PERF_LOG=1 to print the raw numbers (they are logged with
// t.Logf either way, but -v is off by default).

package sessionpersistencejsonl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	"github.com/zeokeel/zeokeel/packages/session/session-persistence/persistencetest"
)

// perfBudget returns the absolute ceiling for a measured operation, widened by
// ZEOKEEL_PERF_SLACK (a plain multiplier) for slow CI hosts.
func perfBudget(d time.Duration) time.Duration {
	slack := 1.0
	if raw := os.Getenv("ZEOKEEL_PERF_SLACK"); raw != "" {
		if parsed, err := parseFloat(raw); err == nil && parsed > 1 {
			slack = parsed
		}
	}
	return time.Duration(float64(d) * slack)
}

func parseFloat(raw string) (float64, error) {
	var value float64
	_, err := fmt.Sscanf(raw, "%g", &value)
	return value, err
}

// perfEvent is one small, valid, contiguous event used by the baselines.
func perfEvent(seq int) session.SessionEvent {
	if seq%2 == 0 {
		return session.SessionEvent{Type: "turn/start", Seq: session.SessionSeq(seq), Time: int64(seq), Data: map[string]any{"turn": seq/2 + 1}}
	}
	return session.SessionEvent{Type: "turn/end", Seq: session.SessionSeq(seq), Time: int64(seq),
		Data: map[string]any{"turn": (seq + 1) / 2, "reason": map[string]any{"kind": "completed"}}}
}

// perfBatch builds events [from, to) like perfEvent.
func perfBatch(from, to int) []session.SessionEvent {
	out := make([]session.SessionEvent, 0, to-from)
	for seq := from; seq < to; seq++ {
		out = append(out, perfEvent(seq))
	}
	return out
}

// TestPerfBaselineAppendThroughput bounds the cost of streaming a long session
// into a live log: 200 batches of 10 events (~2 000 events). A per-event
// fsync or a whole-log rewrite per batch would blow through the ceiling; the
// measured cost of both compressions is logged for trend watching.
func TestPerfBaselineAppendThroughput(t *testing.T) {
	const batches = 200
	const perBatch = 10
	for _, compression := range []JsonlCompression{CompressionNone, CompressionZstd} {
		t.Run("compression="+string(compression), func(t *testing.T) {
			root := t.TempDir()
			backend := newTestBackend(t, root, compression)
			defer backend.Dispose()
			handle, err := backend.Persistence.Create(bg, persistencetest.Meta("perf-append", "/work"), nil)
			must(t, err)
			defer func() { must(t, handle.Close()) }()

			start := time.Now()
			for batch := 0; batch < batches; batch++ {
				must(t, handle.Append(bg, perfBatch(batch*perBatch, (batch+1)*perBatch)))
			}
			elapsed := time.Since(start)
			t.Logf("append %d events in %d batches: %v (%.0f events/s) compression=%s",
				batches*perBatch, batches, elapsed, float64(batches*perBatch)/elapsed.Seconds(), compression)

			if budget := perfBudget(30 * time.Second); elapsed > budget {
				t.Fatalf("append throughput regression: %v for %d events (budget %v)", elapsed, batches*perBatch, budget)
			}
			// The log must actually hold every batch, not just look fast.
			if seqs := readSeqs(t, backend.Persistence, "perf-append"); len(seqs) != batches*perBatch {
				t.Fatalf("persisted %d events, want %d", len(seqs), batches*perBatch)
			}
		})
	}
}

// TestPerfBaselineSingleReadAndStat bounds the cost of opening and reading one
// long session plus statting it, both cold (first read decodes the artifact)
// and memoized. An fsync-per-append or a full copy on read shows up here.
func TestPerfBaselineSingleReadAndStat(t *testing.T) {
	const events = 2000
	root := t.TempDir()
	backend := newTestBackend(t, root, CompressionNone)
	defer backend.Dispose()
	handle, err := backend.Persistence.Create(bg, persistencetest.Meta("perf-read", "/work"), nil)
	must(t, err)
	for batch := 0; batch < events/100; batch++ {
		must(t, handle.Append(bg, perfBatch(batch*100, (batch+1)*100)))
	}
	must(t, handle.Close())

	readOnce := func() time.Duration {
		start := time.Now()
		if seqs := readSeqs(t, backend.Persistence, "perf-read"); len(seqs) != events {
			t.Fatalf("read %d events", len(seqs))
		}
		return time.Since(start)
	}
	cold := readOnce()
	memo := readOnce()

	start := time.Now()
	snapshot, err := backend.Persistence.Stat(bg, "perf-read")
	statElapsed := time.Since(start)
	must(t, err)
	if snapshot == nil || snapshot.Header.ID != "perf-read" {
		t.Fatalf("stat snapshot %+v", snapshot)
	}
	t.Logf("read %d events: cold %v memoized %v; stat %v", events, cold, memo, statElapsed)

	if budget := perfBudget(20 * time.Second); cold > budget {
		t.Fatalf("cold read regression: %v (budget %v)", cold, budget)
	}
	if budget := perfBudget(20 * time.Second); statElapsed > budget {
		t.Fatalf("stat regression: %v (budget %v)", statElapsed, budget)
	}
}

// TestPerfBaselineCorpusScaling is the Go peer of catalog-migration.perf.ts:
// one Session live in a corpus of unrelated artifacts (each a v3 generation
// with children, so a catastrophic resolve has plenty to chew on). Reading and
// statting that Session must not pay for the corpus: 200 unrelated artifacts
// may not cost more than a generous multiple of the empty-corpus baseline.
//
// This is the assertion that catches "resolve scans and decodes everything":
// compared with 0 unrelated artifacts, a full-scan resolve is two to three
// orders of magnitude slower, far outside the allowed factor.
func TestPerfBaselineCorpusScaling(t *testing.T) {
	const children = 8
	const childEvents = 200
	measure := func(unrelated int) (stat, read, list time.Duration) {
		root := t.TempDir()
		// The corpus: `unrelated` extra v3 generations plus the parent and its
		// subagent children, exactly as catalog-migration.perf.ts lays them out.
		for i := 0; i <= unrelated+children; i++ {
			id := session.SessionID(fmt.Sprintf("session-%d", i))
			child := i >= 1 && i <= children
			if i == 0 {
				id = "parent"
			}
			writePerfCorpusArtifact(t, root, id, child, childEvents)
		}
		backend := newTestBackend(t, root, CompressionNone)
		defer backend.Dispose()

		best := func(operation func()) time.Duration {
			best := time.Duration(1 << 62)
			for sample := 0; sample < 3; sample++ {
				start := time.Now()
				operation()
				if elapsed := time.Since(start); elapsed < best {
					best = elapsed
				}
			}
			return best
		}
		stat = best(func() {
			if _, err := backend.Persistence.Stat(bg, "parent"); err != nil {
				t.Fatal(err)
			}
		})
		read = best(func() {
			handle, err := backend.Persistence.Open(bg, "parent", sessionpersistence.AccessRead)
			must(t, err)
			result, err := handle.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, err)
			// The parent's catalog is rebuilt from its children, so a correct
			// read sees exactly this corpus's children and nothing else.
			if len(result.Events) != children {
				types := make([]string, 0, len(result.Events))
				for _, event := range result.Events {
					types = append(types, fmt.Sprintf("%s@%d", event.Type, event.Seq))
				}
				t.Fatalf("parent events %d, want %d: %v", len(result.Events), children, types)
			}
			must(t, handle.Close())
		})
		// Listing every artifact's header is the corpus-proportional work the
		// design does pay; it is the reference a single-Session read must stay
		// near, however large the corpus grows.
		list = best(func() {
			entries, err := backend.Persistence.List(bg)
			must(t, err)
			if len(entries) != unrelated+children+1 {
				t.Fatalf("listed %d of %d", len(entries), unrelated+children+1)
			}
		})
		return stat, read, list
	}

	baselineStat, baselineRead, _ := measure(0)
	largeStat, largeRead, largeList := measure(200)
	t.Logf("corpus scaling: stat %v -> %v, read %v -> %v, list(201 artifacts) %v (0 -> 200 unrelated artifacts)",
		baselineStat, largeStat, baselineRead, largeRead, largeList)

	// Floor every baseline so a sub-microsecond measurement cannot make the
	// ratio meaningless.
	floor := 50 * time.Millisecond
	assertScaled := func(name string, baseline, large time.Duration, factor float64) {
		allowed := time.Duration(float64(maxDuration(baseline, floor))*factor) + floor
		if budget := perfBudget(allowed); large > budget {
			t.Fatalf("%s grew with unrelated artifacts: %v -> %v (allowed %v)", name, baseline, large, budget)
		}
	}
	assertScaled("stat", baselineStat, largeStat, 8)
	assertScaled("read", baselineRead, largeRead, 8)
	// Stronger, machine-independent bound: one Session's stat and read must
	// stay within a small multiple of listing the whole corpus (header-only
	// work). A read path that decodes every artifact fails this while still
	// passing the growth check above.
	assertNearListing := func(name string, single time.Duration) {
		allowed := 6*largeList + 50*time.Millisecond
		if budget := perfBudget(allowed); single > budget {
			t.Fatalf("%s costs more than 6x listing the corpus: %v vs list %v (allowed %v)", name, single, largeList, budget)
		}
	}
	assertNearListing("stat", largeStat)
	assertNearListing("read", largeRead)
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// writePerfCorpusArtifact lays one v3 generation (header + optional subagent
// descriptor and filler events) directly on disk.
func writePerfCorpusArtifact(t *testing.T, root string, id session.SessionID, child bool, events int) {
	t.Helper()
	path, err := GenerationLogPath(root, "", id, 3, CompressionNone)
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	var body strings.Builder
	header := fmt.Sprintf(`{"type":"session","version":3,"id":%q,"createdAt":1,"isSeeded":false,"delegationDepth":%d`,
		string(id), map[bool]int{true: 1, false: 0}[child])
	if child {
		header += `,"origin":"subagent","parentSession":"parent"`
	}
	body.WriteString(header + "}\n")
	if child {
		body.WriteString(`{"seq":0,"time":1,"type":"subagent/descriptor","data":{"version":3,"mode":"one-shot","provider":"spawn"}}` + "\n")
		for seq := 1; seq < events; seq++ {
			fmt.Fprintf(&body, `{"seq":%d,"time":2,"type":"feedback/record","data":{"text":%q}}`+"\n",
				seq, strings.Repeat("Synthetic migration observation. ", 4))
		}
	}
	must(t, os.WriteFile(path, []byte(body.String()), 0o600))
}

// TestPerfBaselineListingScaling bounds List() over a growing corpus. Listing
// reads each artifact's header only; the 4× corpus may take a generous 12× the
// time (plus a floor), which still fails for a quadratic implementation.
func TestPerfBaselineListingScaling(t *testing.T) {
	measure := func(sessions int) time.Duration {
		root := t.TempDir()
		backend := newTestBackend(t, root, CompressionNone)
		defer backend.Dispose()
		for i := 0; i < sessions; i++ {
			handle, err := backend.Persistence.Create(bg,
				persistencetest.Meta(fmt.Sprintf("listed-%03d", i), "/work"), nil)
			must(t, err)
			must(t, handle.Append(bg, perfBatch(0, 10)))
			must(t, handle.Close())
		}
		start := time.Now()
		entries, err := backend.Persistence.List(bg)
		elapsed := time.Since(start)
		must(t, err)
		if len(entries) != sessions {
			t.Fatalf("listed %d of %d", len(entries), sessions)
		}
		return elapsed
	}
	small := measure(50)
	large := measure(200)
	t.Logf("listing: 50 sessions %v, 200 sessions %v", small, large)
	allowed := time.Duration(float64(maxDuration(small, 50*time.Millisecond))*12) + 50*time.Millisecond
	if budget := perfBudget(allowed); large > budget {
		t.Fatalf("listing scaled worse than linear: %v -> %v (allowed %v)", small, large, budget)
	}
}
