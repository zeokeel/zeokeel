// Port of DSH packages/core/agent-loop/tests/properties.spec.ts: the inbox/turn
// scheduling invariants over a deterministic corpus (DSH uses fast-check; Go
// drives the same shapes with a fixed table, matching the convention used by
// packages/core/session/properties_test.go).
//
// Invariants: every sent message appears exactly once in the log, in order;
// turn numbers strictly increase and each text-only send gets one turn; the
// status trace alternates idle/running and the harness ends idle.

package agentloop

import (
	"sync"
	"testing"
	"time"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// echoEntry is the never-exhausting reply the property fixture uses; the mock
// adapter pops one entry per call, so a run is bounded by its send count.
func echoEntries(count int) []scriptEntry {
	entries := make([]scriptEntry, count)
	for i := range entries {
		entries[i] = chunksEntry(textResponse("ok"))
	}
	return entries
}

func statusTrace(t *testing.T, h *harness, a coreagent.Agent) func() []coreagent.AgentStatus {
	t.Helper()
	var mu sync.Mutex
	var seen []coreagent.AgentStatus
	disposer, err := coreagent.OnStatus(h.root, func(p coreagent.StatusPayload) error {
		if p.Agent != a {
			return nil
		}
		mu.Lock()
		seen = append(seen, p.Status)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(disposer.Dispose)
	return func() []coreagent.AgentStatus {
		mu.Lock()
		defer mu.Unlock()
		return append([]coreagent.AgentStatus{}, seen...)
	}
}

func userMessageCountsByTurn(t *testing.T, s *session.Session) []int {
	t.Helper()
	var counts []int
	for _, event := range s.Events() {
		switch event.Type {
		case session.EventTurnStart:
			counts = append(counts, 0)
		case session.EventUserMessage:
			counts[len(counts)-1]++
		}
	}
	return counts
}

func turnEndNumbers(t *testing.T, s *session.Session) []int {
	t.Helper()
	var turns []int
	for _, event := range eventsOf(s, session.EventTurnEnd) {
		turns = append(turns, decode[session.TurnEndData](t, event).Turn)
	}
	return turns
}

// assertLegalStatusTrace asserts no repeated statuses and only known states.
func assertLegalStatusTrace(t *testing.T, trace []coreagent.AgentStatus) {
	t.Helper()
	for index, status := range trace {
		if status != coreagent.StatusIdle && status != coreagent.StatusRunning {
			t.Fatalf("trace = %v", trace)
		}
		if index > 0 && trace[index] == trace[index-1] {
			t.Fatalf("repeated status in %v", trace)
		}
	}
}

func TestPropertiesABurstGivesEveryMessageItsOwnTurn(t *testing.T) {
	corpus := [][]string{
		{"a"},
		{"a", "b"},
		{"one", "two", "three"},
		{"x", "y", "z", "w"},
		{"first", "second", "third", "fourth", "fifth"},
		{"1", "2", "3", "4", "5", "6"},
	}
	for _, texts := range corpus {
		h := newHarness(t, newMockAdapter(echoEntries(len(texts))...), nil)
		a := h.create(t, "a", nil)
		trace := statusTrace(t, h, a)
		for _, text := range texts {
			if err := a.Followup(userMessage(text)); err != nil {
				t.Fatal(err)
			}
		}
		waitIdle(t, a)
		s := a.Session()
		if got := userTexts(t, s); !equalStrings(got, texts) {
			t.Fatalf("burst %v: user messages %v", texts, got)
		}
		wantTurns := make([]int, len(texts))
		for index := range texts {
			wantTurns[index] = index + 1
		}
		var turns []int
		for _, event := range eventsOf(s, session.EventTurnStart) {
			turns = append(turns, decode[session.TurnStartData](t, event).Turn)
		}
		if len(turns) != len(wantTurns) {
			t.Fatalf("burst %v: turns %v", texts, turns)
		}
		for index := range wantTurns {
			if turns[index] != wantTurns[index] {
				t.Fatalf("burst %v: turns %v", texts, turns)
			}
		}
		if got := turnEndNumbers(t, s); len(got) != len(wantTurns) {
			t.Fatalf("burst %v: turn ends %v", texts, got)
		}
		counts := userMessageCountsByTurn(t, s)
		if len(counts) != len(texts) {
			t.Fatalf("burst %v: counts %v", texts, counts)
		}
		for index := range counts {
			if counts[index] != 1 {
				t.Fatalf("burst %v: counts %v", texts, counts)
			}
		}
		// DSH's single-threaded driver drains a synchronous burst in one
		// running window, so its spec can assert exactly [running, idle]. A Go
		// driver starts on its own goroutine, so a later send in the same caller
		// tick can land after the driver already committed idle: the burst may
		// span several legal running/idle windows (deviation 17). The invariant
		// that survives is the legal alternating trace that starts busy and ends
		// idle.
		observed := trace()
		if len(observed) == 0 || observed[0] != coreagent.StatusRunning || observed[len(observed)-1] != coreagent.StatusIdle {
			t.Fatalf("burst %v: trace %v", texts, observed)
		}
		assertLegalStatusTrace(t, observed)
		if err := rootDispose(h); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPropertiesSequentialSendsEachGetTheirOwnTurn(t *testing.T) {
	corpus := [][]string{
		{"a"},
		{"a", "b"},
		{"one", "two", "three"},
		{"x", "y", "z", "w"},
		{"1", "2", "3", "4", "5"},
	}
	for _, texts := range corpus {
		h := newHarness(t, newMockAdapter(echoEntries(len(texts))...), nil)
		a := h.create(t, "a", nil)
		for _, text := range texts {
			wait := watchNextIdle(t, h, a)
			if err := a.Followup(userMessage(text)); err != nil {
				t.Fatal(err)
			}
			wait()
		}
		s := a.Session()
		var turns []int
		for _, event := range eventsOf(s, session.EventTurnStart) {
			turns = append(turns, decode[session.TurnStartData](t, event).Turn)
		}
		if len(turns) != len(texts) {
			t.Fatalf("sequential %v: turns %v", texts, turns)
		}
		for index := range texts {
			if turns[index] != index+1 {
				t.Fatalf("sequential %v: turns %v", texts, turns)
			}
		}
		if got := userTexts(t, s); !equalStrings(got, texts) {
			t.Fatalf("sequential %v: user messages %v", texts, got)
		}
		if err := rootDispose(h); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPropertiesMixedSettledAndSameTickSendsKeepOneTurnPerMessage(t *testing.T) {
	type step struct {
		text   string
		settle bool
	}
	corpus := [][]step{
		{{"a", true}},
		{{"a", false}, {"b", true}},
		{{"one", true}, {"two", false}, {"three", true}},
		{{"x", false}, {"y", false}, {"z", true}},
		{{"1", true}, {"2", true}, {"3", false}, {"4", true}},
		{{"a", false}, {"b", true}, {"c", false}, {"d", false}, {"e", true}, {"f", false}},
	}
	for _, steps := range corpus {
		h := newHarness(t, newMockAdapter(echoEntries(len(steps))...), nil)
		a := h.create(t, "a", nil)
		for _, item := range steps {
			var wait func()
			if item.settle {
				wait = watchNextIdle(t, h, a)
			}
			if err := a.Followup(userMessage(item.text)); err != nil {
				t.Fatal(err)
			}
			if wait != nil {
				wait()
			}
		}
		// DSH awaits its last idle waiter; a Go driver can commit idle between
		// two queued turns (deviation 17), so the drain is observed on the log
		// instead: every queued message must reach its own finished turn.
		waitTurns(t, a.Session(), len(steps))
		s := a.Session()
		texts := make([]string, len(steps))
		for index, item := range steps {
			texts[index] = item.text
		}
		if got := userTexts(t, s); !equalStrings(got, texts) {
			t.Fatalf("mixed %v: user messages %v", texts, got)
		}
		var turns []int
		for _, event := range eventsOf(s, session.EventTurnStart) {
			turns = append(turns, decode[session.TurnStartData](t, event).Turn)
		}
		if len(turns) != len(texts) {
			t.Fatalf("mixed %v: turns %v", texts, turns)
		}
		for index := range turns {
			if turns[index] != index+1 {
				t.Fatalf("mixed %v: turns %v", texts, turns)
			}
		}
		counts := userMessageCountsByTurn(t, s)
		if len(counts) != len(texts) {
			t.Fatalf("mixed %v: counts %v", texts, counts)
		}
		for index := range counts {
			if counts[index] != 1 {
				t.Fatalf("mixed %v: counts %v", texts, counts)
			}
		}
		if err := rootDispose(h); err != nil {
			t.Fatal(err)
		}
	}
}

// waitTurns waits until the session records n finished turns and the agent is
// idle with no further turn arriving.
func waitTurns(t *testing.T, s *session.Session, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if len(eventsOf(s, session.EventTurnEnd)) >= n {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d turns finished", len(eventsOf(s, session.EventTurnEnd)), n)
		}
		time.Sleep(time.Millisecond)
	}
	// The last turn/end is committed after the driver leaves the turn loop;
	// a short stable window proves no further turn was admitted. The window is
	// how long the harness looks for that quiet gap, so the -race build scales
	// it (race_enabled_test.go); the 2 ms granularity and the check itself are
	// unchanged.
	settled := len(s.Events())
	for deadline = time.Now().Add(scaledWallClock(time.Second)); time.Now().Before(deadline); {
		time.Sleep(2 * time.Millisecond)
		if len(s.Events()) == settled {
			return
		}
		settled = len(s.Events())
	}
}

// rootDispose tears one harness's root down (DSH `ctx.fiber.dispose()` between
// corpus iterations; the harness cleanup is idempotent).
func rootDispose(h *harness) error {
	return h.root.DisposeAll()
}
