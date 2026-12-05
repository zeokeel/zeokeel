// Port of DSH packages/core/session/tests/store-membership.spec.ts.

package session

import (
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

const testPluginRecord PluginRecordType = "plugin:test/store-membership"

func appendTurnStart(s *Session) error {
	_, err := s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	return err
}

func appendTestRecord(s *Session) error {
	_, err := AppendPluginRecord(s, testPluginRecord, map[string]any{"value": 1.0})
	return err
}

func TestStoreMembershipKeepsIndependentHistoryLocal(t *testing.T) {
	root, store := newStore(t)
	for _, tc := range []struct {
		name   string
		append func(*Session) error
	}{
		{"events", appendTurnStart},
		{"plugin records", appendTestRecord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := NewSession("independent", nil, nil, nil, nil)
			mustOK(t, err)
			var observed []SessionEvent
			_, err = OnEvent(root, func(_ *Session, event SessionEvent) { observed = append(observed, event) })
			mustOK(t, err)
			var initialHistoryLen int
			_, err = OnCreated(root, func(created *Session) error {
				initialHistoryLen = len(created.Events())
				mustErr(t, tc.append(created), "cannot append before session/created completes")
				return nil
			})
			mustOK(t, err)
			var disposalErr error
			_, err = OnDisposed(root, func(disposed *Session) { disposalErr = tc.append(disposed) })
			mustOK(t, err)

			mustOK(t, tc.append(session))
			history := session.Events()
			if len(history) != 1 || len(observed) != 0 {
				t.Fatalf("history %d observed %d", len(history), len(observed))
			}
			detach, err := store.Enter(session)
			mustOK(t, err)
			mustErr(t, tc.append(session), "cannot append before session/created completes")
			mustOK(t, store.Announce(session))
			if initialHistoryLen != 1 {
				t.Fatalf("session/created must see the existing history, got %d", initialHistoryLen)
			}
			if len(observed) != 0 {
				t.Fatalf("announcement must not replay history: %d", len(observed))
			}
			mustOK(t, tc.append(session))
			if len(history) != 1 {
				t.Fatal("snapshot must not grow")
			}
			if len(observed) != 1 || observed[0].Seq != 1 {
				t.Fatalf("observed = %+v", observed)
			}
			detach()
			mustErr(t, disposalErr, "cannot append outside a SessionStore")
			mustErr(t, tc.append(session), "cannot append outside a SessionStore")
			if session.Seq() != 2 {
				t.Fatalf("seq = %d", session.Seq())
			}
		})
	}
}

func TestStoreMembershipAllowsWritesOnlyBetweenAnnouncementAndRemoval(t *testing.T) {
	for _, tc := range []struct {
		name   string
		append func(*Session) error
	}{
		{"events", appendTurnStart},
		{"plugin records", appendTestRecord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, store := newStore(t)
			session, err := store.Prepare("membership", nil)
			mustOK(t, err)
			var observed []SessionEvent
			_, err = OnEvent(root, func(_ *Session, event SessionEvent) { observed = append(observed, event) })
			mustOK(t, err)
			empty := session.Seq()

			mustErr(t, tc.append(session), "cannot append outside a SessionStore")
			if session.Seq() != empty || len(observed) != 0 {
				t.Fatal("a detached prepared session must stay read-only")
			}
			detach, err := store.Enter(session)
			mustOK(t, err)
			mustErr(t, tc.append(session), "cannot append before session/created completes")
			_, err = OnCreated(root, func(created *Session) error {
				if created != session {
					return nil
				}
				mustErr(t, tc.append(session), "cannot append before session/created completes")
				if session.Seq() != empty {
					t.Error("a creating session must stay read-only")
				}
				return nil
			})
			mustOK(t, err)
			mustOK(t, store.Announce(session))
			mustOK(t, tc.append(session))
			if session.Seq() != 1 || len(observed) != 1 {
				t.Fatalf("seq %d observed %d", session.Seq(), len(observed))
			}
			detach()
			replacement, err := store.Create(root, session.ID(), nil)
			mustOK(t, err)
			if live, ok := store.Get(session.ID()); !ok || live != replacement {
				t.Fatal("a detached id must be reusable")
			}
			mustErr(t, tc.append(session), "cannot append outside a SessionStore")
			if session.Seq() != 1 || replacement.Seq() != 0 || len(observed) != 1 {
				t.Fatal("the detached session must stay frozen")
			}
		})
	}
}

func TestStoreMembershipKeepsWritesDisabledAfterAFailedAnnouncement(t *testing.T) {
	root, store := newStore(t)
	session, err := store.Prepare("failed-announcement", nil)
	mustOK(t, err)
	_, err = store.Enter(session)
	mustOK(t, err)
	_, err = OnCreated(root, func(*Session) error { return errCreationObserver })
	mustOK(t, err)
	mustErr(t, store.Announce(session), "creation observer failed")
	mustErr(t, appendTurnStart(session), "cannot append before session/created completes")
	mustErr(t, store.Announce(session), "already announced")
	if session.Seq() != 0 {
		t.Fatalf("seq = %d", session.Seq())
	}
}

func TestStoreMembershipAppendsToConstructorRestoreAndForkHistory(t *testing.T) {
	root, _ := newStore(t)
	var observed []SessionEvent
	_, err := OnEvent(root, func(_ *Session, event SessionEvent) { observed = append(observed, event) })
	mustOK(t, err)
	seed := []SessionEvent{ev(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`)}
	id := SessionID("history")
	created, err := NewSession(id, seed, nil, nil, nil)
	mustOK(t, err)
	header := created.Header()
	restored, err := RestoreSession(id, seed, header, 0, SeedSharedFrozen, nil)
	mustOK(t, err)
	childID := SessionID("child")
	childHeader := header
	childHeader.ID = childID
	childHeader.ParentSession = id
	childHeader.IsSeeded = true
	one := SessionLogOffset(1)
	forked, err := NewSession(childID, seed, &childHeader, &one, nil)
	mustOK(t, err)
	for _, session := range []*Session{created, restored, forked} {
		history := session.Events()
		if len(history) != 2 {
			t.Fatalf("%s: history = %d", session.ID(), len(history))
		}
		if history[0].Type != EventTurnStart {
			t.Fatalf("seed must be retained: %+v", history[0])
		}
		if history[1].Type != EventEndSeed || history[1].Seq != 1 {
			t.Fatalf("marker = %+v", history[1])
		}
		inherited, _ := history[1].Data.(*sf.Object)
		if session == forked {
			if inherited == nil || inherited.At("inherited") != true {
				t.Fatalf("forked marker = %s", sf.Stringify(history[1].Data))
			}
		} else if inherited == nil || inherited.Len() != 0 {
			t.Fatalf("marker data = %s", sf.Stringify(history[1].Data))
		}
		_, err := session.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: "completed"}}, nil)
		mustOK(t, err)
		if len(history) != 2 || session.Seq() != 3 {
			t.Fatalf("%s: history %d seq %d", session.ID(), len(history), session.Seq())
		}
	}
	if len(observed) != 0 {
		t.Fatalf("independent sessions must not publish: %d", len(observed))
	}
}

func TestStoreMembershipKeepsPreparedRestoredHistoryReadOnly(t *testing.T) {
	root, store := newStore(t)
	for _, state := range []SessionSeedEventState{SeedDetached, SeedSharedFrozen} {
		t.Run(string(state), func(t *testing.T) {
			source, err := NewSession("restored", nil, nil, nil, nil)
			mustOK(t, err)
			mustOK(t, appendTurnStart(source))
			session, err := store.PrepareRestored(source.ID(), RestoredSessionOptions{
				Seed:                source.Events(),
				Meta:                source.Header(),
				InheritedEventCount: 0,
				EventState:          state,
			})
			mustOK(t, err)
			// A restored log keeps its events and gains the ordinary resume
			// marker (DSH appends `session/end-seed` for restores).
			if session.Seq() != 2 {
				t.Fatalf("seq = %d", session.Seq())
			}
			history := session.Events()
			_, err = session.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: "completed"}}, nil)
			mustErr(t, err, "cannot append outside a SessionStore")
			if len(session.Events()) != len(history) {
				t.Fatal("a refused append must not grow the history")
			}
			_ = root
		})
	}
}

func TestStoreMembershipRevokesWritesWhenTheOwningFiberReleases(t *testing.T) {
	root, store := newStore(t)
	session, err := store.Create(root, "owned", nil)
	mustOK(t, err)
	mustOK(t, appendTurnStart(session))
	mustOK(t, root.DisposeAll())
	_, err = session.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: "completed"}}, nil)
	mustErr(t, err, "cannot append outside a SessionStore")
	if session.Seq() != 1 {
		t.Fatalf("seq = %d", session.Seq())
	}
}

var errCreationObserver = creationObserverError("creation observer failed")

type creationObserverError string

func (e creationObserverError) Error() string { return string(e) }

var _ = strings.Contains
