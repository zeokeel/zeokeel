// Port of DSH packages/session/session-persistence-sqlite/src/codec.ts.
//
// SQLite stores logical Session headers and events without JSONL row
// encoding.

package sessionpersistencesqlite

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v3tov4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

// SqliteSessionFormatVersion is SQLite's logical format version; a new
// Session version requires an explicit storage migration.
const SqliteSessionFormatVersion = 4

var headerKeys = map[string]bool{"version": true, "id": true, "createdAt": true, "isSeeded": true, "cwd": true,
	"parentSession": true, "origin": true, "delegationDepth": true, "agentPreset": true}

// zodIssue mirrors a ZodError: a validation failure of one member.
type zodIssue struct{ path, message string }

func (e *zodIssue) Error() string { return fmt.Sprintf("%s: %s", e.path, e.message) }

func nonNegInt(v sf.Value) (int64, bool) {
	if !sf.IsSafeInteger(v) {
		return 0, false
	}
	n, _ := sf.AsNumber(v)
	if n < 0 {
		return 0, false
	}
	return int64(n), true
}

// decodeHeader reads current logical Session metadata from a stored JSON
// object (zod strict schema; `delegationDepth` defaults to 0).
func decodeHeader(value sf.Value) (session.SessionHeader, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return session.SessionHeader{}, &zodIssue{"", "expected object"}
	}
	for _, key := range o.Keys() {
		if !headerKeys[key] {
			return session.SessionHeader{}, &zodIssue{key, "unrecognized key"}
		}
	}
	var h session.SessionHeader
	if n, ok := sf.AsNumber(o.At("version")); !ok || n != SqliteSessionFormatVersion {
		return h, &zodIssue{"version", "invalid literal"}
	}
	h.Version = SqliteSessionFormatVersion
	id, ok := o.At("id").(string)
	if !ok {
		return h, &zodIssue{"id", "expected string"}
	}
	h.ID = session.SessionID(id)
	created, ok := nonNegInt(o.At("createdAt"))
	if !ok {
		return h, &zodIssue{"createdAt", "expected non-negative integer"}
	}
	h.CreatedAt = created
	seeded, ok := o.At("isSeeded").(bool)
	if !ok {
		return h, &zodIssue{"isSeeded", "expected boolean"}
	}
	h.IsSeeded = seeded
	if v := o.At("cwd"); !sf.IsUndefined(v) {
		cwd, ok := v.(string)
		if !ok || !filepath.IsAbs(cwd) {
			return h, &zodIssue{"cwd", "invalid cwd"}
		}
		h.Cwd = cwd
	}
	if v := o.At("parentSession"); !sf.IsUndefined(v) {
		parent, ok := v.(string)
		if !ok {
			return h, &zodIssue{"parentSession", "expected string"}
		}
		h.ParentSession = session.SessionID(parent)
	}
	if v := o.At("origin"); !sf.IsUndefined(v) {
		origin, ok := v.(string)
		if !ok || (origin != "subagent" && origin != "side") {
			return h, &zodIssue{"origin", "invalid option"}
		}
		h.Origin = session.SessionOrigin(origin)
	}
	depth := 0
	if v := o.At("delegationDepth"); !sf.IsUndefined(v) {
		n, ok := nonNegInt(v)
		if !ok {
			return h, &zodIssue{"delegationDepth", "expected non-negative integer"}
		}
		depth = int(n)
	}
	h.DelegationDepth = &depth
	if v := o.At("agentPreset"); !sf.IsUndefined(v) {
		preset, ok := v.(string)
		if !ok {
			return h, &zodIssue{"agentPreset", "expected string"}
		}
		h.AgentPreset = preset
	}
	return h, nil
}

// headerObject renders a decoded header in DSH's stored member order: the
// zod output (version, id, createdAt, isSeeded, delegationDepth) followed by
// the optional members decodeHeader spreads back in.
func headerObject(h session.SessionHeader) *sf.Object {
	depth := 0
	if h.DelegationDepth != nil {
		depth = *h.DelegationDepth
	}
	o := sf.NewObject("version", float64(h.Version), "id", string(h.ID), "createdAt", float64(h.CreatedAt),
		"isSeeded", h.IsSeeded, "delegationDepth", float64(depth))
	if h.Cwd != "" {
		o.Set("cwd", h.Cwd)
	}
	if h.ParentSession != "" {
		o.Set("parentSession", string(h.ParentSession))
	}
	if h.Origin != "" {
		o.Set("origin", string(h.Origin))
	}
	if h.AgentPreset != "" {
		o.Set("agentPreset", h.AgentPreset)
	}
	return o
}

// headerJSON is `JSON.stringify(header)` of a decoded header.
func headerJSON(h session.SessionHeader) string { return sf.Stringify(headerObject(h)) }

// materializeHeader preserves the seeded/cut checks before reserving or
// importing a Session and normalizes the metadata for JSON storage.
func materializeHeader(metadata session.SessionHeader, inheritedEventCount *session.SessionLogOffset) (session.SessionHeader, error) {
	if metadata.IsSeeded && inheritedEventCount == nil {
		return session.SessionHeader{}, errors.New("seeded session header requires an inherited event count")
	}
	cut := 0
	if inheritedEventCount != nil {
		cut = int(*inheritedEventCount)
	}
	if !metadata.IsSeeded && cut != 0 {
		return session.SessionHeader{}, errors.New("unseeded session header inherited event count must be 0")
	}
	return decodeHeader(metadata.ToObject())
}

var envelopeKeys = map[string]bool{"type": true, "seq": true, "time": true, "data": true, "ignorable": true,
	"sourceEventSeqs": true, "surfaceOp": true}

// decodeEnvelope validates the envelope members of one stored event without
// judging its type or payload.
func decodeEnvelope(value sf.Value) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return nil, &zodIssue{"", "expected object"}
	}
	for _, key := range o.Keys() {
		if !envelopeKeys[key] {
			return nil, &zodIssue{key, "unrecognized key"}
		}
	}
	if _, ok := o.At("type").(string); !ok {
		return nil, &zodIssue{"type", "expected string"}
	}
	if _, ok := nonNegInt(o.At("seq")); !ok {
		return nil, &zodIssue{"seq", "expected non-negative integer"}
	}
	if !sf.IsSafeInteger(o.At("time")) {
		return nil, &zodIssue{"time", "expected integer"}
	}
	if sf.IsUndefined(o.At("data")) {
		return nil, &zodIssue{"data", "required"}
	}
	if v := o.At("ignorable"); !sf.IsUndefined(v) && v != true {
		return nil, &zodIssue{"ignorable", "invalid literal"}
	}
	if v := o.At("sourceEventSeqs"); !sf.IsUndefined(v) {
		list, ok := sf.AsArray(v)
		if !ok {
			return nil, &zodIssue{"sourceEventSeqs", "expected array"}
		}
		for _, item := range list {
			if _, ok := nonNegInt(item); !ok {
				return nil, &zodIssue{"sourceEventSeqs", "expected non-negative integer"}
			}
		}
	}
	if v := o.At("surfaceOp"); !sf.IsUndefined(v) && v != "append" {
		op, ok := sf.AsObject(v)
		valid := ok && op.Len() == 3 && op.At("op") == "replace"
		if valid {
			_, a := nonNegInt(op.At("startSeq"))
			_, b := nonNegInt(op.At("endSeq"))
			valid = a && b
		}
		if !valid {
			return nil, &zodIssue{"surfaceOp", "invalid input"}
		}
	}
	return o, nil
}

// decodeEvent reads a logical event envelope; native payload validation
// remains in Session adoption.
func decodeEvent(value sf.Value) (session.SessionEvent, error) {
	if err := v3tov4.AssertV4RowAdmission(value, session.KnownSessionEventTypes); err != nil {
		return session.SessionEvent{}, err
	}
	envelope, err := decodeEnvelope(value)
	if err != nil {
		return session.SessionEvent{}, err
	}
	return session.EventFromValue(envelope)
}
