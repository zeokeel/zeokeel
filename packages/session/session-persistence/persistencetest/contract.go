// Port of DSH packages/session/session-persistence/tests/contract.ts.
//
// Reusable handle contract suite for any SessionPersistence backend. A backend
// test calls RunPersistenceContract with a factory yielding a fresh, empty
// backend (plus an optional same-storage reopen and an optional physical tail
// corruptor) so every backend is held to the same create/open/handle
// semantics.

package persistencetest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// ContractBackendInstance is one backend service instance plus its teardown.
type ContractBackendInstance struct {
	Persistence sessionpersistence.SessionPersistence
	Dispose     func()
}

// ContractBackend is a backend under test with optional storage capabilities.
type ContractBackend struct {
	ContractBackendInstance
	// Reopen opens a fresh instance over the same storage (nil = unsupported).
	Reopen func() ContractBackendInstance
	// CorruptTail injects a torn physical tail after one session's log.
	CorruptTail func(id session.SessionID, cwd string)
}

// Meta builds a minimal header.
func Meta(id, cwd string) session.SessionHeader {
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 1000, Cwd: cwd}
}

// Events parses JSON event envelopes.
func Events(t testing.TB, lines ...string) []session.SessionEvent {
	t.Helper()
	out := make([]session.SessionEvent, len(lines))
	for i, line := range lines {
		value, err := sf.ParseJSON([]byte(line))
		if err != nil {
			t.Fatalf("parse %s: %v", line, err)
		}
		event, err := session.EventFromValue(value)
		if err != nil {
			t.Fatalf("event %s: %v", line, err)
		}
		out[i] = event
	}
	return out
}

// OneTurnLog is a well-formed one-turn event log (contiguous seqs from 0).
func OneTurnLog(t testing.TB) []session.SessionEvent {
	return Events(t,
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`,
		`{"type":"user/message","seq":1,"time":2,"data":{"id":"one-turn-user","role":"user","content":[{"type":"text","text":"hi"}],"source":{"kind":"user"}},"surfaceOp":"append"}`,
		`{"type":"step/start","seq":2,"time":3,"data":{"turn":1,"step":1}}`,
		`{"type":"assistant/message","seq":3,"time":4,"data":{"turn":1,"step":1,"message":{"id":"one-turn-assistant","role":"assistant","content":[{"type":"text","text":"hello"}],"source":{"kind":"model","provider":"mock","model":"mock"}},"stream":[{"type":"chunk","time":3,"chunk":{"type":"block-start","index":0,"blockType":"text"}},{"type":"text-chunks","time0":3,"index":0,"dt":[],"texts":["hello"]},{"type":"chunk","time":4,"chunk":{"type":"block-end","index":0,"block":{"type":"text","text":"hello"}}},{"type":"chunk","time":4,"chunk":{"type":"finish","reason":{"kind":"stop"}}}]},"surfaceOp":"append"}`,
		`{"type":"step/end","seq":4,"time":5,"data":{"turn":1,"step":1}}`,
		`{"type":"turn/end","seq":5,"time":6,"data":{"turn":1,"reason":{"kind":"completed"}}}`,
	)
}

// SecondTurn is a contiguous second-turn batch continuing OneTurnLog.
func SecondTurn(t testing.TB) []session.SessionEvent {
	return Events(t,
		`{"type":"turn/start","seq":6,"time":9,"data":{"turn":2}}`,
		`{"type":"turn/end","seq":7,"time":10,"data":{"turn":2,"reason":{"kind":"completed"}}}`,
	)
}

// EqualEvents is vitest toEqual over event envelopes.
func EqualEvents(a, b []session.SessionEvent) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sf.DeepEqual(a[i].ToObject(), b[i].ToObject()) {
			return false
		}
	}
	return true
}

// Seqs lists event seqs.
func Seqs(events []session.SessionEvent) []int {
	out := make([]int, len(events))
	for i, event := range events {
		out[i] = int(event.Seq)
	}
	return out
}

func readAll(t *testing.T, handle sessionpersistence.SessionHandle, offset, length int) []session.SessionEvent {
	t.Helper()
	result, err := handle.Read(context.Background(), offset, length)
	if err != nil {
		t.Fatalf("read(%d, %d): %v", offset, length, err)
	}
	return result.Events
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expectAs[E error](t *testing.T, err error) {
	t.Helper()
	var target E
	if !errors.As(err, &target) {
		t.Fatalf("expected %T, got %v", target, err)
	}
}

func expectMatch(t *testing.T, err error, fragment string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), fragment) {
		t.Fatalf("expected error containing %q, got %v", fragment, err)
	}
}

func headerMatches(t *testing.T, got, want session.SessionHeader) {
	t.Helper()
	if got.ID != want.ID || got.Version != want.Version || got.CreatedAt != want.CreatedAt || got.Cwd != want.Cwd || got.IsSeeded != want.IsSeeded {
		t.Fatalf("header %+v does not match %+v", got, want)
	}
}

func snapshotIDs(snapshots []sessionpersistence.SessionPersistenceSnapshot) []session.SessionID {
	out := make([]session.SessionID, len(snapshots))
	for i, snapshot := range snapshots {
		out[i] = snapshot.Header.ID
	}
	return out
}

// RunPersistenceContract runs the backend-agnostic handle contract. newBackend must
// return a fresh backend over fresh, empty storage each call.
func RunPersistenceContract(t *testing.T, name string, newBackend func(t *testing.T) ContractBackend) {
	bg := context.Background()
	run := func(title string, body func(t *testing.T, backend ContractBackend)) {
		t.Run(name+"/"+title, func(t *testing.T) {
			backend := newBackend(t)
			defer backend.Dispose()
			body(t, backend)
		})
	}

	run("round-trips through one write handle", func(t *testing.T, b ContractBackend) {
		m := Meta("round-trip", "/work")
		log := OneTurnLog(t)
		handle, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		if handle.Access() != sessionpersistence.AccessWrite || handle.ID() != m.ID {
			t.Fatalf("access %s id %s", handle.Access(), handle.ID())
		}
		headerMatches(t, handle.Header(), m)
		must(t, handle.Append(bg, log))
		must(t, handle.Append(bg, nil))
		if got := readAll(t, handle, 0, sessionpersistence.ReadAll); !EqualEvents(got, log) {
			t.Fatalf("full read %v", Seqs(got))
		}
		if !EqualEvents(readAll(t, handle, 3, sessionpersistence.ReadAll), log[3:]) ||
			!EqualEvents(readAll(t, handle, 0, 2), log[:2]) ||
			!EqualEvents(readAll(t, handle, 1, 3), log[1:4]) {
			t.Fatal("slice reads differ")
		}
		if len(readAll(t, handle, len(log), sessionpersistence.ReadAll)) != 0 || len(readAll(t, handle, len(log)+100, sessionpersistence.ReadAll)) != 0 {
			t.Fatal("reads past the end must be empty")
		}
		must(t, handle.Flush(bg))
		must(t, handle.Close())
	})

	run("read rejects negative offsets and lengths", func(t *testing.T, b ContractBackend) {
		handle, err := b.Persistence.Create(bg, Meta("read-args", ""), nil)
		must(t, err)
		_, err = handle.Read(bg, -1, sessionpersistence.ReadAll)
		expectMatch(t, err, "non-negative safe integer")
		_, err = handle.Read(bg, 0, -1)
		expectMatch(t, err, "non-negative safe integer")
		must(t, handle.Close())
	})

	run("duplicate create rejects against a live pending session and allows the id after an erasing close", func(t *testing.T, b ContractBackend) {
		first, err := b.Persistence.Create(bg, Meta("dup-pending", ""), nil)
		must(t, err)
		_, err = b.Persistence.Create(bg, Meta("dup-pending", ""), nil)
		expectAs[*sessionpersistence.SessionAlreadyExistsError](t, err)
		must(t, first.Close())
		second, err := b.Persistence.Create(bg, Meta("dup-pending", ""), nil)
		must(t, err)
		must(t, second.Close())
	})

	run("concurrent duplicate creates: one wins", func(t *testing.T, b ContractBackend) {
		var wg sync.WaitGroup
		handles := make([]sessionpersistence.SessionHandle, 2)
		errs := make([]error, 2)
		for i := range 2 {
			wg.Go(func() { handles[i], errs[i] = b.Persistence.Create(bg, Meta("dup-race", ""), nil) })
		}
		wg.Wait()
		winners := 0
		for i := range 2 {
			if errs[i] == nil {
				winners++
				must(t, handles[i].Close())
			} else {
				expectAs[*sessionpersistence.SessionAlreadyExistsError](t, errs[i])
			}
		}
		if winners != 1 {
			t.Fatalf("winners = %d", winners)
		}
	})

	run("duplicate create rejects against a materialized artifact seen by a fresh instance", func(t *testing.T, b ContractBackend) {
		if b.Reopen == nil {
			t.Skip("no shared storage")
		}
		handle, err := b.Persistence.Create(bg, Meta("dup-stored", "/work"), nil)
		must(t, err)
		must(t, handle.Append(bg, OneTurnLog(t)))
		must(t, handle.Close())
		reopened := b.Reopen()
		defer reopened.Dispose()
		_, err = reopened.Persistence.Create(bg, Meta("dup-stored", "/work"), nil)
		expectAs[*sessionpersistence.SessionAlreadyExistsError](t, err)
	})

	run("open of an absent session rejects with not-found for both accesses", func(t *testing.T, b ContractBackend) {
		_, err := b.Persistence.Open(bg, "absent", sessionpersistence.AccessRead)
		expectAs[*sessionpersistence.SessionPersistenceNotFoundError](t, err)
		_, err = b.Persistence.Open(bg, "absent", sessionpersistence.AccessWrite)
		expectAs[*sessionpersistence.SessionPersistenceNotFoundError](t, err)
	})

	run("write ownership is single-holder per instance and released by close", func(t *testing.T, b ContractBackend) {
		m := Meta("owned", "")
		creator, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		_, err = b.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		expectAs[*sessionpersistence.SessionAlreadyOwnedError](t, err)
		must(t, creator.Append(bg, OneTurnLog(t)))
		_, err = b.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		expectAs[*sessionpersistence.SessionAlreadyOwnedError](t, err)
		must(t, creator.Close())
		writer, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		must(t, err)
		must(t, writer.Append(bg, SecondTurn(t)))
		if got := Seqs(readAll(t, writer, 0, sessionpersistence.ReadAll)); !slices.Equal(got, []int{0, 1, 2, 3, 4, 5, 6, 7}) {
			t.Fatalf("seqs %v", got)
		}
		must(t, writer.Close())
	})

	run("a read handle refuses append and flush", func(t *testing.T, b ContractBackend) {
		m := Meta("read-only", "")
		writer, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, writer.Append(bg, OneTurnLog(t)))
		must(t, writer.Close())
		reader, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		if reader.Access() != sessionpersistence.AccessRead {
			t.Fatal("access")
		}
		expectAs[*sessionpersistence.SessionReadOnlyError](t, reader.Append(bg, SecondTurn(t)))
		expectAs[*sessionpersistence.SessionReadOnlyError](t, reader.Flush(bg))
		if !EqualEvents(readAll(t, reader, 0, sessionpersistence.ReadAll), OneTurnLog(t)) {
			t.Fatal("refusals mutated the log")
		}
		must(t, reader.Close())
	})

	run("operations on a closed handle reject; close is idempotent", func(t *testing.T, b ContractBackend) {
		m := Meta("closed", "")
		handle, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, handle.Append(bg, OneTurnLog(t)))
		must(t, handle.Close())
		must(t, handle.Close())
		_, err = handle.Read(bg, 0, sessionpersistence.ReadAll)
		expectAs[*sessionpersistence.SessionHandleClosedError](t, err)
		expectAs[*sessionpersistence.SessionHandleClosedError](t, handle.Append(bg, SecondTurn(t)))
		expectAs[*sessionpersistence.SessionHandleClosedError](t, handle.Flush(bg))
		writer, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		must(t, err)
		must(t, writer.Append(bg, SecondTurn(t)))
		must(t, writer.Close())
		reopened, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		must(t, err)
		must(t, reopened.Close())
	})

	run("service-level flush materializes every active write handle and counts a closing one as flushed", func(t *testing.T, b ContractBackend) {
		materialized, err := b.Persistence.Create(bg, Meta("flush-all", ""), nil)
		must(t, err)
		abandoned, err := b.Persistence.Create(bg, Meta("flush-all-closing", ""), nil)
		must(t, err)
		closing := make(chan error, 1)
		go func() { closing <- abandoned.Close() }()
		must(t, b.Persistence.Flush(bg))
		must(t, <-closing)
		if b.Reopen != nil {
			reopened := b.Reopen()
			snapshot, err := reopened.Persistence.Stat(bg, "flush-all")
			must(t, err)
			if snapshot == nil {
				t.Fatal("flush did not materialize the empty session")
			}
			// The abandoned handle closed concurrently with the barrier; DSH
			// starts its close first, so it may have been swept or skipped.
			reopened.Dispose()
		}
		must(t, materialized.Close())
	})

	run("a created-but-unappended session is visible to this instance and invisible to a fresh one", func(t *testing.T, b ContractBackend) {
		m := Meta("lazy", "/work")
		creator, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		if len(readAll(t, creator, 0, sessionpersistence.ReadAll)) != 0 {
			t.Fatal("creator read")
		}
		snapshot, err := b.Persistence.Stat(bg, m.ID)
		must(t, err)
		if snapshot == nil {
			t.Fatal("stat missing")
		}
		headerMatches(t, snapshot.Header, m)
		list, err := b.Persistence.List(bg)
		must(t, err)
		if !slices.Contains(snapshotIDs(list), m.ID) {
			t.Fatal("list missing pending")
		}
		reader, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		if len(readAll(t, reader, 0, sessionpersistence.ReadAll)) != 0 {
			t.Fatal("reader read")
		}
		must(t, reader.Close())
		if b.Reopen != nil {
			reopened := b.Reopen()
			snapshot, err := reopened.Persistence.Stat(bg, m.ID)
			must(t, err)
			if snapshot != nil {
				t.Fatal("fresh instance sees pending session")
			}
			list, err := reopened.Persistence.List(bg)
			must(t, err)
			if slices.Contains(snapshotIDs(list), m.ID) {
				t.Fatal("fresh list sees pending session")
			}
			_, err = reopened.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
			expectAs[*sessionpersistence.SessionPersistenceNotFoundError](t, err)
			reopened.Dispose()
		}
		must(t, creator.Close())
	})

	run("close without an append erases the created session from this instance", func(t *testing.T, b ContractBackend) {
		m := Meta("never-was", "")
		creator, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, creator.Close())
		snapshot, err := b.Persistence.Stat(bg, m.ID)
		must(t, err)
		if snapshot != nil {
			t.Fatal("stat after erase")
		}
		_, err = b.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		expectAs[*sessionpersistence.SessionPersistenceNotFoundError](t, err)
	})

	run("flush materializes an empty session durably for a fresh instance", func(t *testing.T, b ContractBackend) {
		if b.Reopen == nil {
			t.Skip("no shared storage")
		}
		m := Meta("durable-empty", "/work")
		creator, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, creator.Flush(bg))
		must(t, creator.Close())
		reopened := b.Reopen()
		defer reopened.Dispose()
		list, err := reopened.Persistence.List(bg)
		must(t, err)
		if !slices.Contains(snapshotIDs(list), m.ID) {
			t.Fatal("list")
		}
		snapshot, err := reopened.Persistence.Stat(bg, m.ID)
		must(t, err)
		headerMatches(t, snapshot.Header, m)
		reader, err := reopened.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		if len(readAll(t, reader, 0, sessionpersistence.ReadAll)) != 0 {
			t.Fatal("read")
		}
		must(t, reader.Close())
	})

	run("freshness: reads started after an append observe that prefix on any handle", func(t *testing.T, b ContractBackend) {
		m := Meta("fresh", "")
		writer, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, writer.Append(bg, OneTurnLog(t)))
		before, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		if !EqualEvents(readAll(t, before, 0, sessionpersistence.ReadAll), OneTurnLog(t)) {
			t.Fatal("before")
		}
		must(t, writer.Append(bg, SecondTurn(t)))
		want := []int{0, 1, 2, 3, 4, 5, 6, 7}
		if got := Seqs(readAll(t, before, 0, sessionpersistence.ReadAll)); !slices.Equal(got, want) {
			t.Fatalf("before after append %v", got)
		}
		after, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		if got := Seqs(readAll(t, after, 0, sessionpersistence.ReadAll)); !slices.Equal(got, want) {
			t.Fatalf("after %v", got)
		}
		must(t, before.Close())
		must(t, after.Close())
		must(t, writer.Close())
	})

	run("a fresh instance continues the stored log at the committed next-seq", func(t *testing.T, b ContractBackend) {
		if b.Reopen == nil {
			t.Skip("no shared storage")
		}
		m := Meta("continue", "/work")
		creator, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, creator.Append(bg, OneTurnLog(t)))
		must(t, creator.Close())
		reopened := b.Reopen()
		defer reopened.Dispose()
		writer, err := reopened.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		must(t, err)
		must(t, writer.Append(bg, SecondTurn(t)))
		if got := Seqs(readAll(t, writer, 0, sessionpersistence.ReadAll)); !slices.Equal(got, []int{0, 1, 2, 3, 4, 5, 6, 7}) {
			t.Fatalf("seqs %v", got)
		}
		must(t, writer.Close())
	})

	run("append rejects a non-contiguous batch, naming the expected seq", func(t *testing.T, b ContractBackend) {
		handle, err := b.Persistence.Create(bg, Meta("contiguity", ""), nil)
		must(t, err)
		must(t, handle.Append(bg, OneTurnLog(t)))
		expectMatch(t, handle.Append(bg, OneTurnLog(t)), "expected 6")
		gapped := Events(t,
			`{"type":"turn/start","seq":6,"time":9,"data":{"turn":2}}`,
			`{"type":"turn/end","seq":8,"time":10,"data":{"turn":2,"reason":{"kind":"completed"}}}`,
		)
		expectMatch(t, handle.Append(bg, gapped), "expected 7")
		if got := Seqs(readAll(t, handle, 0, sessionpersistence.ReadAll)); !slices.Equal(got, []int{0, 1, 2, 3, 4, 5}) {
			t.Fatalf("seqs %v", got)
		}
		must(t, handle.Close())
	})

	run("append rejects non-JSON-serializable event data without storing anything", func(t *testing.T, b ContractBackend) {
		handle, err := b.Persistence.Create(bg, Meta("non-json", ""), nil)
		must(t, err)
		bad := []session.SessionEvent{{Type: "turn/start", Seq: 0, Time: 1, Data: map[string]any{"turn": 1, "extra": make(chan int)}}}
		expectMatch(t, handle.Append(bg, bad), "losslessly JSON-serializable")
		must(t, handle.Append(bg, OneTurnLog(t)))
		if !EqualEvents(readAll(t, handle, 0, sessionpersistence.ReadAll), OneTurnLog(t)) {
			t.Fatal("read")
		}
		must(t, handle.Close())
	})

	run("vocabulary fail-closed: an unknown stored event type refuses reads and write opens", func(t *testing.T, b ContractBackend) {
		m := Meta("foreign-vocabulary", "")
		handle, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, handle.Append(bg, OneTurnLog(t)))
		must(t, handle.Append(bg, Events(t, `{"type":"mystery/event","seq":6,"time":7,"data":{"payload":true}}`)))
		must(t, handle.Close())
		_, err = b.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		expectAs[*sessionpersistence.SessionFormatUnsupportedError](t, err)
		_, err = b.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		expectAs[*sessionpersistence.SessionFormatUnsupportedError](t, err)
		reader, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		if err == nil {
			_, err = reader.Read(bg, 0, sessionpersistence.ReadAll)
			must(t, reader.Close())
		}
		expectAs[*sessionpersistence.SessionFormatUnsupportedError](t, err)
		expectMatch(t, err, "mystery/event")
	})

	run("a torn physical tail is never served and is durably truncated by the write path", func(t *testing.T, b ContractBackend) {
		if b.Reopen == nil || b.CorruptTail == nil {
			t.Skip("no tail corruptor")
		}
		m := Meta("torn", "/work")
		creator, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, creator.Append(bg, OneTurnLog(t)))
		must(t, creator.Close())
		b.CorruptTail(m.ID, m.Cwd)
		instance := b.Reopen()
		reader, err := instance.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		if !EqualEvents(readAll(t, reader, 0, sessionpersistence.ReadAll), OneTurnLog(t)) {
			t.Fatal("torn read")
		}
		must(t, reader.Close())
		writer, err := instance.Persistence.Open(bg, m.ID, sessionpersistence.AccessWrite)
		must(t, err)
		must(t, writer.Append(bg, SecondTurn(t)))
		want := []int{0, 1, 2, 3, 4, 5, 6, 7}
		if got := Seqs(readAll(t, writer, 0, sessionpersistence.ReadAll)); !slices.Equal(got, want) {
			t.Fatalf("seqs %v", got)
		}
		must(t, writer.Close())
		instance.Dispose()
		verify := b.Reopen()
		defer verify.Dispose()
		reader, err = verify.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		if got := Seqs(readAll(t, reader, 0, sessionpersistence.ReadAll)); !slices.Equal(got, want) {
			t.Fatalf("verify seqs %v", got)
		}
		must(t, reader.Close())
	})

	run("stat and list agree on stable revisions that change after an append", func(t *testing.T, b ContractBackend) {
		m := Meta("revisions", "/work")
		writer, err := b.Persistence.Create(bg, m, nil)
		must(t, err)
		must(t, writer.Append(bg, OneTurnLog(t)))
		find := func() *sessionpersistence.SessionPersistenceSnapshot {
			list, err := b.Persistence.List(bg)
			must(t, err)
			for i := range list {
				if list[i].Header.ID == m.ID {
					return &list[i]
				}
			}
			t.Fatal("missing from list")
			return nil
		}
		first, err := b.Persistence.Stat(bg, m.ID)
		must(t, err)
		again, err := b.Persistence.Stat(bg, m.ID)
		must(t, err)
		if first == nil || again.Revision != first.Revision || find().Revision != first.Revision {
			t.Fatal("revisions unstable")
		}
		must(t, writer.Append(bg, SecondTurn(t)))
		changed, err := b.Persistence.Stat(bg, m.ID)
		must(t, err)
		if changed.Revision == first.Revision {
			t.Fatal("revision unchanged after append")
		}
		listed := find()
		if listed.Revision != changed.Revision {
			t.Fatal("list/stat revisions differ")
		}
		reader, err := b.Persistence.Open(bg, m.ID, sessionpersistence.AccessRead)
		must(t, err)
		headerMatches(t, changed.Header, reader.Header())
		headerMatches(t, listed.Header, reader.Header())
		headerMatches(t, changed.Header, m)
		must(t, reader.Close())
		must(t, writer.Close())
		absent, err := b.Persistence.Stat(bg, "absent-stat")
		must(t, err)
		if absent != nil {
			t.Fatal("absent stat")
		}
	})
}
