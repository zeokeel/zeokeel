// Port of DSH packages/session/session-format-v1-to-v2/src/validation.ts.

package sessionformatv1tov2

import (
	"path/filepath"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
)

var (
	headerRequired  = []string{"version", "id", "createdAt", "isSeeded", "delegationDepth"}
	headerOptional  = []string{"cwd", "parentSession", "origin", "agentPreset"}
	eventRequired   = []string{"type", "seq", "time", "data"}
	surfaceTypes    = set("user/message", "assistant/message", "tool/result")
	surfaceOptional = []string{"ignorable", "sourceEventSeqs", "surfaceOp"}
	logOptional     = []string{"ignorable"}

	releasedV2RelationshipExtensions = v0.ReleasedRelationshipExtensions{
		StepEvents:                      set("assistant/attempt"),
		PreservedSourceTitleRequestText: true,
	}
)

// AssertReleasedV2Header validates the exact logical header written by released v2.
func AssertReleasedV2Header(header sf.Header) (err error) {
	defer catch(&err)
	var value sf.Value = header
	if header == nil {
		value = nil
	}
	assertReleasedV2Header(value)
	return nil
}

func assertReleasedV2Header(value sf.Value) {
	record := must(ReleasedV2Record(value, "format v2 header"))
	check(AssertReleasedV2Keys(record, headerRequired, headerOptional, "format v2 header"))
	if !sf.StrictEqual(record.At("version"), 2) {
		throw(sf.Errorf("expected format v2 header"))
	}
	if _, ok := record.At("id").(string); !ok {
		throw(sf.Errorf("format v2 header id must be a string"))
	}
	must(sf.SessionFormatCount(record.At("createdAt"), "format v2 header createdAt"))
	must(sf.SessionFormatCount(record.At("delegationDepth"), "format v2 header delegationDepth"))
	if _, ok := record.At("isSeeded").(bool); !ok {
		throw(sf.Errorf("format v2 header isSeeded must be boolean"))
	}
	if cwd := record.At("cwd"); !sf.IsUndefined(cwd) {
		s, ok := cwd.(string)
		if !ok || !filepath.IsAbs(s) {
			throw(sf.Errorf("format v2 header cwd must be absolute"))
		}
	}
	for _, key := range []string{"parentSession", "agentPreset"} {
		if v := record.At(key); !sf.IsUndefined(v) {
			if _, ok := v.(string); !ok {
				throw(sf.Errorf("format v2 header %s must be a string", key))
			}
		}
	}
	if v := record.At("origin"); !sf.IsUndefined(v) && v != "subagent" {
		throw(sf.Errorf(`format v2 header origin must be "subagent"`))
	}
}

func validateReleasedV2Artifact(artifact *sf.Artifact, mode string, knownEventTypes map[string]bool, relationshipHeaderVersion sf.Value) {
	check(AssertReleasedV2Header(artifact.Header))
	cut := must(sf.SessionFormatCount(float64(artifact.InheritedEventCount), "format v2 inherited event count"))
	if cut > len(artifact.Events) {
		throw(sf.Errorf("format v2 inherited event count exceeds its events"))
	}
	seeded := artifact.Header.At("isSeeded") == true
	if !seeded && cut != 0 {
		throw(sf.Errorf("unseeded format v2 Session has inherited events"))
	}
	lastInheritedMarker := -1
	for index, event := range artifact.Events {
		var ev sf.Value = event
		if event == nil {
			ev = nil
		}
		record := must(ReleasedV2Record(ev, sf.Errorf("format v2 event %d", index).Message))
		typ, ok := record.At("type").(string)
		if !ok {
			throw(sf.Errorf("format v2 event %d type must be a string", index))
		}
		_, hasDisposition := ReleasedV2EventDispositions[typ]
		installed := knownEventTypes[typ]
		ignorableUnknown := !hasDisposition && record.At("ignorable") == true
		if mode == "current" && !hasDisposition && !installed && !ignorableUnknown {
			throw(sf.Unsupportedf("format v2 contains unknown event type %s at seq %d", sf.Stringify(typ), index))
		}
		surface := hasDisposition && surfaceTypes[typ]
		optional := surfaceOptional
		if mode != "physical" && hasDisposition && !surface {
			optional = logOptional
		}
		check(AssertReleasedV2Keys(record, eventRequired, optional, sf.Errorf("format v2 event %d", index).Message))
		if !sf.StrictEqual(record.At("seq"), float64(index)) {
			throw(sf.Errorf("format v2 event %d is not dense", index))
		}
		must(sf.SessionFormatSafeInteger(record.At("time"), sf.Errorf("format v2 event %d time", index).Message))
		if v := record.At("ignorable"); !sf.IsUndefined(v) && v != true {
			throw(sf.Errorf("format v2 event %d ignorable must be true when present", index))
		}
		if typ == "session/end-seed" {
			data := must(ReleasedV2Record(event.At("data"), sf.Errorf("session/end-seed %d data", index).Message))
			if data.At("inherited") == true {
				lastInheritedMarker = index
			}
		}
	}
	if seeded && lastInheritedMarker != cut {
		throw(sf.Errorf("format v2 seeded header disagrees with its last inherited end-seed marker"))
	}
	if !seeded && lastInheritedMarker >= 0 {
		throw(sf.Errorf("format v2 unseeded Session contains an inherited end-seed marker"))
	}
	if mode == "current" {
		check(v0.AssertReleasedArtifactRelationships(&sf.Artifact{
			Header:              artifact.Header.With("version", relationshipHeaderVersion),
			InheritedEventCount: artifact.InheritedEventCount,
			Events:              artifact.Events,
		}, releasedV2RelationshipExtensions))
	}
}

// ReleasedV2Record requires one released-v2 value to be a JSON object.
func ReleasedV2Record(value sf.Value, label string) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return nil, sf.Errorf("%s must be an object", label)
	}
	return o, nil
}

// AssertReleasedV2Keys requires one released-v2 object to contain exactly the admitted keys.
func AssertReleasedV2Keys(value *sf.Object, required, optional []string, label string) error {
	allowed := set(append(append([]string{}, required...), optional...)...)
	for _, key := range required {
		if !value.Has(key) {
			return sf.Errorf("%s lacks required field %s", label, key)
		}
	}
	for _, key := range value.Keys() {
		if !allowed[key] {
			return sf.Errorf("%s has unexpected field %s", label, key)
		}
	}
	return nil
}

// RestoreReleasedV2Artifact restores and validates one decoded released-v2
// artifact. relationshipHeaderVersion optionally overrides the logical
// generation whose version-sensitive relationships are checked (default: the
// artifact header's version).
func RestoreReleasedV2Artifact(artifact *sf.Artifact, knownEventTypes map[string]bool, relationshipHeaderVersion ...int) (out *sf.Artifact, err error) {
	defer catch(&err)
	var version sf.Value = artifact.Header.At("version")
	if len(relationshipHeaderVersion) > 0 {
		version = float64(relationshipHeaderVersion[0])
	}
	validateReleasedV2Artifact(artifact, "current", knownEventTypes, version)
	return artifact, nil
}

// AssertReleasedV2PhysicalArtifact validates the released-v2 physical envelope
// without interpreting event vocabulary.
func AssertReleasedV2PhysicalArtifact(artifact *sf.Artifact) (err error) {
	defer catch(&err)
	validateReleasedV2Artifact(artifact, "physical", nil, artifact.Header.At("version"))
	return nil
}
