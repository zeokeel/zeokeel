// Port of DSH packages/core/session/tests/session-log.spec.ts.

package session

import (
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const checkedID = SessionID("checked-log")

func construct(mode SessionSeedEventState, header SessionHeader, events []SessionEvent, cut SessionLogOffset) error {
	var err error
	if mode == "" {
		_, err = NewSession(header.ID, events, &header, &cut, nil)
	} else {
		_, err = RestoreSession(header.ID, events, header, cut, mode, nil)
	}
	return err
}

func TestValidateSessionLogInvalidLogs(t *testing.T) {
	type invalid struct {
		name   string
		header func(*SessionHeader)
		events []string
		cut    int
		msg    string
	}
	cases := []invalid{
		{name: "negative createdAt", header: func(h *SessionHeader) { h.CreatedAt = -1 }, msg: "session header createdAt must be a non-negative safe integer"},
		{name: "relative cwd", header: func(h *SessionHeader) { h.Cwd = "relative" }, msg: `session header cwd must be an absolute path, got "relative"`},
		{name: "sequence gap", events: []string{turnStart(2)}, msg: "seed event at index 0 has seq 2 (expected 0); seed must be contiguous from 0"},
		{name: "unknown surface event", events: []string{`{"type":"fixture/unknown","seq":0,"time":0,"data":{},"surfaceOp":"append"}`}, msg: "invalid seed event at index 0"},
		{name: "unseeded nonzero cut", cut: 1, msg: "unseeded session inherited event count must be 0"},
		{name: "cut beyond the log", header: func(h *SessionHeader) { h.IsSeeded = true }, cut: 2, msg: "session inherited event count exceeds its event log"},
		{name: "cut before the final inherited marker", header: func(h *SessionHeader) { h.IsSeeded = true }, events: []string{inheritedMarker(0), inheritedMarker(1)}, msg: "session inherited event count must identify the final inherited marker"},
	}
	for _, mode := range []SessionSeedEventState{"", SeedDetached, SeedSharedFrozen} {
		for _, c := range cases {
			t.Run(string(mode)+"/"+c.name, func(t *testing.T) {
				header := BuildSessionHeader(checkedID, nil)
				if c.header != nil {
					c.header(&header)
				}
				events := []string{turnStart(0)}
				if c.events != nil {
					events = c.events
				}
				err := ValidateSessionLog(header, evs(t, events...), ValidateSessionLogOptions{InheritedEventCount: offset(c.cut), EventState: mode})
				mustErr(t, err, c.msg)
				mustErr(t, construct(mode, header, evs(t, events...), SessionLogOffset(c.cut)), c.msg)
			})
		}
		for _, valid := range []struct {
			name   string
			seeded bool
			events []string
			cut    int
		}{
			{"unseeded log", false, []string{turnStart(0)}, 0},
			{"seeded log ending at its cut", true, []string{turnStart(0)}, 1},
			{"seeded log with a marked cut", true, []string{turnStart(0), inheritedMarker(1)}, 1},
		} {
			header := BuildSessionHeader(checkedID, &SessionHeaderMeta{IsSeeded: valid.seeded})
			mustOK(t, ValidateSessionLog(header, evs(t, valid.events...), ValidateSessionLogOptions{InheritedEventCount: offset(valid.cut), EventState: mode}))
			mustOK(t, construct(mode, header, evs(t, valid.events...), SessionLogOffset(valid.cut)))
		}
	}
}

func TestValidateSessionLogMissingTypeEnvelope(t *testing.T) {
	_, err := EventFromValue(jv(t, `{"seq":0,"time":0,"data":{}}`))
	mustErr(t, err, "invalid event envelope")
	err = ValidateSessionLogValues(BuildSessionHeader(checkedID, nil).ToObject(), []any{jv(t, `{"seq":0,"time":0,"data":{}}`)}, offset(0), "", nil)
	mustErr(t, err, "seed event at index 0 has an invalid event envelope")
}

func TestValidateSessionLogOrderAndSeededRequirements(t *testing.T) {
	header := BuildSessionHeader(checkedID, nil)
	header.CreatedAt = -1
	events := evs(t, turnStart(2))
	mustErr(t, ValidateSessionLog(header, events, ValidateSessionLogOptions{}), "seed event at index 0 has seq 2")
	mustErr(t, ValidateSessionLog(header, events, ValidateSessionLogOptions{InheritedEventCount: offset(0), EventState: SeedDetached}), "session header createdAt")

	seeded := BuildSessionHeader(checkedID, &SessionHeaderMeta{IsSeeded: true})
	mustErr(t, ValidateSessionLog(seeded, nil, ValidateSessionLogOptions{}), "seeded session requires an explicit constructor seed")
	mustErr(t, ValidateSessionLog(seeded, []SessionEvent{}, ValidateSessionLogOptions{}), "seeded session requires an inherited event count")
	mustErr(t, ValidateSessionLog(seeded, evs(t, turnStart(0), `{"type":"turn/start","seq":1,"time":0,"data":{"turn":1}}`), ValidateSessionLogOptions{InheritedEventCount: offset(1)}),
		"seeded session constructor seed must equal its inherited prefix or mark its inherited cut")
}

func TestValidateSessionLogTakesIdentityFromHeader(t *testing.T) {
	header := BuildSessionHeader("other", nil)
	mustOK(t, ValidateSessionLog(header, evs(t, turnStart(0)), ValidateSessionLogOptions{}))
	_, err := NewSession(checkedID, evs(t, turnStart(0)), &header, nil, nil)
	mustErr(t, err, `session header id "other" does not match session id "checked-log"`)
}

func TestValidateSessionLogLeavesBorrowedInputs(t *testing.T) {
	header := BuildSessionHeader(checkedID, &SessionHeaderMeta{IsSeeded: true})
	events := evs(t, turnStart(0))
	mustOK(t, ValidateSessionLog(header, events, ValidateSessionLogOptions{InheritedEventCount: offset(1)}))
	if len(events) != 1 {
		t.Fatal(events)
	}
	s, err := NewSession(checkedID, events, &header, offset(1), nil)
	mustOK(t, err)
	eqStrings(t, types(s.Events()), []string{"turn/start", "session/end-seed"})
}

func TestValidateSessionLogProjections(t *testing.T) {
	projection := &SessionMessageProjection{
		Type: "test/session-log-project",
		Project: func(SessionEvent, SessionMessageProjectionContext) (map[SessionSeq]llm.Message, error) {
			return nil, errors.New("rejected decision")
		},
	}
	header := BuildSessionHeader(checkedID, nil)
	events := evs(t, userEvent(0), `{"type":"test/session-log-project","seq":1,"time":0,"data":{"seq":0}}`)
	mustOK(t, ValidateSessionLog(header, events, ValidateSessionLogOptions{}))
	mustErr(t, ValidateSessionLog(header, events, ValidateSessionLogOptions{Projections: []*SessionMessageProjection{projection}}), "invalid seed event at index 1: rejected decision")
	_, err := NewSession(checkedID, events, &header, nil, []*SessionMessageProjection{projection})
	mustErr(t, err, "invalid seed event at index 1: rejected decision")
}

func TestBuildSessionHeader(t *testing.T) {
	saved := nowMillis
	defer func() { nowMillis = saved }()
	header := BuildSessionHeader(checkedID, nil)
	if header.Version != SessionFormatVersion || header.ID != checkedID || header.IsSeeded || header.Cwd != "" {
		t.Fatal(header)
	}
	createdAt := int64(5)
	depth := 2
	full := BuildSessionHeader(checkedID, &SessionHeaderMeta{Cwd: "/work", ParentSession: "parent", CreatedAt: &createdAt, IsSeeded: true, Origin: OriginSubagent, DelegationDepth: &depth, AgentPreset: "general"})
	got, _ := full.ToObject().MarshalJSON()
	if string(got) != `{"version":4,"id":"checked-log","createdAt":5,"cwd":"/work","parentSession":"parent","isSeeded":true,"origin":"subagent","delegationDepth":2,"agentPreset":"general"}` {
		t.Fatal(string(got))
	}
	short := BuildSessionHeader(checkedID, &SessionHeaderMeta{CreatedAt: &createdAt, Cwd: "/work"})
	s, err := NewSession(checkedID, nil, &short, nil, nil)
	mustOK(t, err)
	if s.Header().Cwd != "/work" || s.Header().CreatedAt != 5 {
		t.Fatal(s.Header())
	}
}

func TestNeedsInheritedSeedMarker(t *testing.T) {
	seeded := BuildSessionHeader(checkedID, &SessionHeaderMeta{IsSeeded: true})
	unseeded := BuildSessionHeader(checkedID, nil)
	if !NeedsInheritedSeedMarker(seeded, evs(t, turnStart(0)), 1) ||
		NeedsInheritedSeedMarker(seeded, evs(t, turnStart(0), inheritedMarker(1)), 1) ||
		NeedsInheritedSeedMarker(unseeded, evs(t, turnStart(0)), 0) {
		t.Fatal("marker rules")
	}
	if !NeedsInheritedSeedMarker(seeded, evs(t, inheritedMarker(0), `{"type":"turn/start","seq":1,"time":0,"data":{"turn":1}}`), 2) {
		t.Fatal("ancestor marker must not count")
	}
	if !NeedsInheritedSeedMarker(seeded, evs(t, turnStart(0), `{"type":"session/end-seed","seq":1,"time":0,"data":{}}`), 1) {
		t.Fatal("untagged marker must not count")
	}
}
