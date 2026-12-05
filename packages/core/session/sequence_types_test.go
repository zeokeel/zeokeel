// Port of DSH packages/core/session/tests/sequence-types.spec.ts.

package session

import (
	"math"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestSequenceTypesAdmitNonNegativeSafeIntegers(t *testing.T) {
	seq, err := NewSessionSeq(3)
	mustOK(t, err)
	if seq != 3 {
		t.Fatalf("seq = %d", seq)
	}
	offset, err := NewSessionLogOffset(4)
	mustOK(t, err)
	if offset != 4 {
		t.Fatalf("offset = %d", offset)
	}
}

func TestSequenceTypesRejectInvalidPositions(t *testing.T) {
	for _, value := range []int{-1, -1, 1<<53 + 1} {
		_, err := NewSessionSeq(value)
		mustErr(t, err, "SessionSeq must be a non-negative safe integer")
		_, err = NewSessionLogOffset(value)
		mustErr(t, err, "SessionLogOffset must be a non-negative safe integer")
	}
}

func TestSequenceTypesKeepEventIdentitiesSeparateFromLogOffsets(t *testing.T) {
	s, err := NewSession("typed-positions", nil, nil, nil, nil)
	mustOK(t, err)
	event, err := s.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	if event.Seq != 0 || s.FirstLiveSeq() != 0 || s.Seq() != 1 {
		t.Fatalf("event.seq %d firstLiveSeq %d seq %d", event.Seq, s.FirstLiveSeq(), s.Seq())
	}
}

func TestSequenceTypesKeepForkLineageOutsideHeaderIntegers(t *testing.T) {
	source, err := NewSession("source", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = source.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = source.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: "completed"}}, nil)
	mustOK(t, err)
	id := SessionID("child")
	header := &SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: 1, IsSeeded: true}
	cut := source.Seq()
	child, err := NewSession(id, source.Events(), header, &cut, nil)
	mustOK(t, err)
	if !child.Header().IsSeeded {
		t.Fatal("header must stay seeded")
	}
	if child.InheritedEventCount() != 2 {
		t.Fatalf("inheritedEventCount = %d", child.InheritedEventCount())
	}
	own := types(child.OwnEvents())
	eqStrings(t, own, []string{"session/end-seed"})
	if child.IsOwnSeq(1) || !child.IsOwnSeq(2) || child.IsOwnSeq(3) {
		t.Fatal("IsOwnSeq boundaries")
	}
	fresh, err := NewSession("fresh", nil, nil, nil, nil)
	mustOK(t, err)
	if fresh.Header().IsSeeded || fresh.InheritedEventCount() != 0 {
		t.Fatal("fresh session must be unseeded")
	}
}

func TestSequenceTypesAppendChildSetupAfterInheritedMarker(t *testing.T) {
	parent, err := NewSession("suffix-parent", nil, nil, nil, nil)
	mustOK(t, err)
	_, err = parent.Append(EventTurnStart, TurnStartData{Turn: 1}, nil)
	mustOK(t, err)
	_, err = parent.Append(EventTurnEnd, TurnEndData{Turn: 1, Reason: TurnEndReason{Kind: "completed"}}, nil)
	mustOK(t, err)
	id := SessionID("suffix-child")
	cut := parent.Seq()
	header := &SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: 1, IsSeeded: true}
	child, err := NewSession(id, parent.Events(), header, &cut, nil)
	mustOK(t, err)
	_, err = child.Append(EventRequestContext, map[string]any{"provider": "provider", "model": "model"}, nil)
	mustOK(t, err)
	eqStrings(t, types(child.OwnEvents()), []string{"session/end-seed", "request/context"})
	if child.IsOwnSeq(1) || !child.IsOwnSeq(2) || !child.IsOwnSeq(3) {
		t.Fatal("IsOwnSeq boundaries")
	}
}

func TestSequenceTypesAcceptChildClosersAfterInheritedMarker(t *testing.T) {
	id := SessionID("marked-fork")
	header := &SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: 1, IsSeeded: true}
	seed := []SessionEvent{
		ev(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
		ev(t, `{"type":"session/end-seed","seq":1,"time":2,"data":{"inherited":true}}`),
		ev(t, `{"type":"turn/end","seq":2,"time":3,"data":{"turn":1,"reason":{"kind":"forked"}}}`),
	}
	cut := SessionLogOffset(1)
	child, err := NewSession(id, seed, header, &cut, nil)
	mustOK(t, err)
	if len(child.Events()) != 3 {
		t.Fatalf("seed must be retained verbatim: %d events", len(child.Events()))
	}
	eqStrings(t, types(child.OwnEvents()), []string{"session/end-seed", "turn/end"})
	if child.FirstLiveSeq() != 3 {
		t.Fatalf("firstLiveSeq = %d", child.FirstLiveSeq())
	}
	later := append(append([]SessionEvent{}, seed...), ev(t, `{"type":"session/end-seed","seq":3,"time":4,"data":{"inherited":true}}`))
	_, err = NewSession(id, later, header, &cut, nil)
	mustErr(t, err, "final inherited marker")
}

func TestSequenceTypesRequireInheritedCutForSeededHeader(t *testing.T) {
	id := SessionID("missing-cut")
	header := &SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: 1, IsSeeded: true}
	_, err := NewSession(id, []SessionEvent{}, header, nil, nil)
	mustErr(t, err, "seeded session requires an inherited event count")
}

func TestSequenceTypesRequireExplicitSeedForSeededLineage(t *testing.T) {
	id := SessionID("missing-seed")
	header := &SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: 1, IsSeeded: true}
	cut := SessionLogOffset(0)
	_, err := NewSession(id, nil, header, &cut, nil)
	mustErr(t, err, "seeded session requires an explicit constructor seed")
}

func TestSequenceTypesRequireExactCut(t *testing.T) {
	unseededID := SessionID("unseeded-nonzero-cut")
	one := SessionLogOffset(1)
	_, err := NewSession(unseededID, nil, &SessionHeader{Version: SessionFormatVersion, ID: unseededID, CreatedAt: 1}, &one, nil)
	mustErr(t, err, "unseeded session inherited event count must be 0")

	seededID := SessionID("seeded-oversized-cut")
	_, err = NewSession(seededID, []SessionEvent{}, &SessionHeader{Version: SessionFormatVersion, ID: seededID, CreatedAt: 1, IsSeeded: true}, &one, nil)
	mustErr(t, err, "inherited event count exceeds its event log")

	shortCutID := SessionID("seeded-short-cut")
	seed := []SessionEvent{
		ev(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
		ev(t, `{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
	}
	_, err = NewSession(shortCutID, seed, &SessionHeader{Version: SessionFormatVersion, ID: shortCutID, CreatedAt: 1, IsSeeded: true}, &one, nil)
	mustErr(t, err, "constructor seed must equal its inherited prefix")
}

func TestSequenceTypesRevalidateSuppliedInheritedCount(t *testing.T) {
	id := SessionID("bad-inherited-count")
	bad := SessionLogOffset(-1)
	_, err := NewSession(id, []SessionEvent{}, &SessionHeader{Version: SessionFormatVersion, ID: id, CreatedAt: 1, IsSeeded: true}, &bad, nil)
	mustErr(t, err, "SessionLogOffset must be a non-negative safe integer")
}

// TestSequenceTypesNegateZeroRejected keeps the Go stand-in for DSH's
// `-0` sequence check: the JS value model keeps negative zero, while Go
// offsets are integers, so the check is asserted on the value layer.
func TestSequenceTypesNegateZeroRejected(t *testing.T) {
	negativeZero := math.Copysign(0, -1)
	if sf.IsJSONValue(negativeZero) || !sf.IsNegativeZero(negativeZero) {
		t.Fatal("negative zero must be outside the lossless JSON domain")
	}
	if _, err := sf.SnapshotSessionFormatJson(negativeZero, "value"); err == nil {
		t.Fatal("negative zero must be refused by the snapshot")
	}
}
