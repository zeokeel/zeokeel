// Port of DSH packages/session/session-format-v0-to-v1/src/validation.ts.

package sessionformatv0tov1

import (
	"fmt"
	"path/filepath"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var (
	headerRequired    = []string{"version", "id", "createdAt", "isSeeded", "delegationDepth"}
	headerOptional    = []string{"cwd", "parentSession", "origin", "agentPreset"}
	eventRequired     = []string{"type", "seq", "time", "data"}
	surfaceOptional   = []string{"ignorable", "sourceEventSeqs", "surfaceOp"}
	logOptional       = []string{"ignorable"}
	legacySourceTypes = map[string]bool{
		"steering/message":     true,
		"request/header-delta": true,
		"mode/set":             true,
		"compact/start":        true,
		"compact/summary":      true,
		"compact/end":          true,
		"compact/prune":        true,
	}
)

// AssertReleasedSessionFormatHeader validates the logical header shared by released v0 and v1.
func AssertReleasedSessionFormatHeader(header sf.Header, version int) error {
	label := fmt.Sprintf("format v%d header", version)
	r, err := releasedV0Record(header, label)
	if err != nil {
		return err
	}
	if err := assertReleasedV0Keys(r, headerRequired, headerOptional, label); err != nil {
		return err
	}
	if !sf.StrictEqual(r.At("version"), version) {
		return sf.Errorf("expected format v%d header", version)
	}
	if _, ok := r.At("id").(string); !ok {
		return sf.Errorf("format v%d header id must be a string", version)
	}
	if _, err := sf.SessionFormatCount(r.At("createdAt"), label+" createdAt"); err != nil {
		return err
	}
	if _, ok := r.At("isSeeded").(bool); !ok {
		return sf.Errorf("format v%d header isSeeded must be a boolean", version)
	}
	if _, err := sf.SessionFormatCount(r.At("delegationDepth"), label+" delegationDepth"); err != nil {
		return err
	}
	for _, key := range []string{"cwd", "parentSession", "agentPreset"} {
		if v := r.At(key); !undef(v) {
			if _, ok := v.(string); !ok {
				return sf.Errorf("format v%d header %s must be a string", version, key)
			}
		}
	}
	if cwd, ok := r.At("cwd").(string); ok && !isAbsolute(cwd) {
		return sf.Errorf("format v%d header cwd must be absolute", version)
	}
	if origin := r.At("origin"); !undef(origin) && origin != "subagent" {
		return sf.Errorf("format v%d header origin must be \"subagent\"", version)
	}
	return nil
}

// isAbsolute mirrors node:path isAbsolute on the host platform.
func isAbsolute(p string) bool { return filepath.IsAbs(p) }

// AssertReleasedV1Header validates one released-v1 logical header.
func AssertReleasedV1Header(header sf.Header) error {
	return AssertReleasedSessionFormatHeader(header, 1)
}

// RestoreReleasedV1Artifact restores v1 against the installed build's ordinary
// event vocabulary without freezing payload additions.
func RestoreReleasedV1Artifact(artifact *sf.Artifact, knownEventTypes map[string]bool) (*sf.Artifact, error) {
	if err := AssertReleasedV1Header(artifact.Header); err != nil {
		return nil, err
	}
	if err := AssertReleasedArtifactCoordinates(artifact, false, knownEventTypes, false, false); err != nil {
		return nil, err
	}
	return artifact, nil
}

// AssertReleasedArtifactCoordinates validates released-v0/v1 artifact
// coordinates under an explicit vocabulary policy. A nil knownEventTypes means
// "not vocabulary-aware" (DSH `undefined`).
func AssertReleasedArtifactCoordinates(
	artifact *sf.Artifact,
	allowLegacySteering bool,
	knownEventTypes map[string]bool,
	vocabularyNeutral bool,
	frozenEnvelope bool,
) error {
	inheritedEventCount, err := sf.SessionFormatCount(float64(artifact.InheritedEventCount), "Session inheritedEventCount")
	if err != nil {
		return err
	}
	if inheritedEventCount > len(artifact.Events) {
		return sf.Errorf("Session inheritedEventCount exceeds its event count")
	}
	if artifact.Header.At("isSeeded") != true && inheritedEventCount != 0 {
		return sf.Errorf("unseeded Session inheritedEventCount must be 0")
	}
	for index, event := range artifact.Events {
		r, err := releasedV0Record(event, fmt.Sprintf("Session event %d", index))
		if err != nil {
			return err
		}
		typ, ok := r.At("type").(string)
		if !ok {
			return sf.Errorf("Session event %d type must be a string", index)
		}
		_, hasDisposition := ReleasedV0EventDispositions[typ]
		legacy := allowLegacySteering && legacySourceTypes[typ]
		currentKnown := knownEventTypes[typ]
		ignorableCurrent := !allowLegacySteering && !currentKnown && r.At("ignorable") == true
		if !currentKnown && !legacy && !ignorableCurrent && !vocabularyNeutral {
			if allowLegacySteering {
				return sf.Unsupportedf(
					"format v0 contains unknown historical event type %s at seq %d; migration refuses unknown historical events even when ignorable",
					sf.Stringify(typ), index)
			}
			return sf.Unsupportedf("format v1 contains unknown required event type %s at seq %d", sf.Stringify(typ), index)
		}
		surface := typ == "steering/message"
		if hasDisposition {
			surface = surfaceTypes[typ]
		}
		optional := surfaceOptional
		if frozenEnvelope && !surface {
			optional = logOptional
		}
		if err := assertReleasedV0Keys(r, eventRequired, optional, fmt.Sprintf("Session event %d", index)); err != nil {
			return err
		}
		if !sf.StrictEqual(r.At("seq"), index) {
			return sf.Errorf("Session event %d has non-dense seq %s", index, sf.Stringify(r.At("seq")))
		}
		if _, err := sf.SessionFormatSafeInteger(r.At("time"), fmt.Sprintf("Session event %d time", index)); err != nil {
			return err
		}
		if ig := r.At("ignorable"); !undef(ig) && ig != true {
			return sf.Errorf("Session event %d ignorable must be true when present", index)
		}
		if frozenEnvelope && surface {
			if err := AssertReleasedSurfaceMetadata(r, index, typ, "allow-empty-assistant"); err != nil {
				return err
			}
		}
	}
	return nil
}

// AssertReleasedSurfaceMetadata validates shared-layout surface references for
// one released generation; assistantSources is "allow-empty-assistant" or
// "forbid-assistant".
func AssertReleasedSurfaceMetadata(r *sf.Object, seq int, typ string, assistantSources string) error {
	sources := r.At("sourceEventSeqs")
	if typ == "assistant/message" && !undef(sources) && assistantSources == "forbid-assistant" {
		return sf.Errorf("assistant/message %d retains obsolete chunk references", seq)
	}
	if !undef(sources) {
		list, ok := sf.AsArray(sources)
		if !ok {
			return sf.Errorf("%s %d sourceEventSeqs must be an array", typ, seq)
		}
		seen := map[int]bool{}
		for _, source := range list {
			current, err := sf.SessionFormatCount(source, fmt.Sprintf("%s %d sourceEventSeqs member", typ, seq))
			if err != nil {
				return err
			}
			if current >= seq || seen[current] {
				return sf.Errorf("%s %d sourceEventSeqs must be unique earlier seqs", typ, seq)
			}
			seen[current] = true
		}
		if len(list) == 0 && typ != "assistant/message" {
			return sf.Errorf("%s %d sourceEventSeqs must be non-empty", typ, seq)
		}
	}
	operation := r.At("surfaceOp")
	if undef(operation) || operation == "append" {
		return nil
	}
	label := fmt.Sprintf("%s %d surfaceOp", typ, seq)
	replacement, err := releasedV0Record(operation, label)
	if err != nil {
		return err
	}
	if err := assertReleasedV0Keys(replacement, []string{"op", "start", "end"}, nil, label); err != nil {
		return err
	}
	if replacement.At("op") != "replace" {
		return sf.Errorf("%s %d surfaceOp must replace", typ, seq)
	}
	start, err := sf.SessionFormatCount(replacement.At("start"), fmt.Sprintf("%s %d surface start", typ, seq))
	if err != nil {
		return err
	}
	end, err := sf.SessionFormatCount(replacement.At("end"), fmt.Sprintf("%s %d surface end", typ, seq))
	if err != nil {
		return err
	}
	if start >= seq || end >= seq {
		return sf.Errorf("%s %d has an invalid surface replacement", typ, seq)
	}
	return nil
}

// AssertReleasedEventPayload validates one exact known payload after legacy normalization.
func AssertReleasedEventPayload(event sf.Event, version int) error {
	typ := sf.EventType(event)
	seq := sf.EventSeq(event)
	disposition, ok := ReleasedV0EventDispositions[typ]
	if !ok {
		return sf.Unsupportedf(
			"format v0 contains unknown historical event type %s at seq %d; migration refuses unknown historical events even when ignorable",
			sf.Stringify(typ), seq)
	}
	data, err := releasedV0Record(event.At("data"), fmt.Sprintf("%s %d data", typ, seq))
	if err != nil {
		return err
	}
	if typ == "subagent/descriptor" {
		known := false
		for _, v := range SubagentDescriptorVersions {
			if sf.StrictEqual(data.At("version"), v) {
				known = true
			}
		}
		if !known {
			descriptorVersion, err := sf.SessionFormatCount(data.At("version"), fmt.Sprintf("%s %d version", typ, seq))
			if err != nil {
				return err
			}
			if version == 0 {
				return sf.Unsupportedf("%s %d uses unsupported descriptor version %d", typ, seq, descriptorVersion)
			}
			return nil
		}
	}
	versionOptional := disposition.Optional
	if version == 1 && typ == "session-log-deepseek/delivery-accepted" {
		versionOptional = append(append([]string{}, disposition.Optional...), "sessionFormatVersion")
	}
	if err := assertReleasedV0Keys(data, disposition.Required, versionOptional, fmt.Sprintf("%s %d data", typ, seq)); err != nil {
		return err
	}
	for _, key := range disposition.Opaque {
		if data.Has(key) && !sf.IsJSONValue(data.At(key)) {
			return sf.Errorf("%s %d opaque %s is not lossless JSON", typ, seq, key)
		}
	}
	return AssertReleasedPayloadSemantics(event, version)
}
