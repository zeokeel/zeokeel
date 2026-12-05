// Port of DSH packages/session/session-format-v3-to-v4/src/validation.ts.
//
// Native V4 metadata and generation-owned relationship validation.

package sessionformatv3tov4

import (
	"regexp"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var v4HeaderRequired = []string{"version", "id", "createdAt", "isSeeded", "delegationDepth"}

var v4HeaderAllowed = map[string]bool{
	"version": true, "id": true, "createdAt": true, "isSeeded": true, "delegationDepth": true,
	"cwd": true, "parentSession": true, "origin": true, "agentPreset": true,
}

// AssertReleasedV4Header validates the exact native V4 logical header.
func AssertReleasedV4Header(header sf.Value) error {
	h, ok := sf.AsObject(header)
	if !ok || !numEq(h.At("version"), 4) {
		return sf.Errorf("expected format v4 header")
	}
	for _, key := range v4HeaderRequired {
		if !h.Has(key) {
			return sf.Errorf("format v4 header lacks required field %s", key)
		}
	}
	for _, key := range h.Keys() {
		if !v4HeaderAllowed[key] {
			return sf.Errorf("format v4 header has unexpected field %s", key)
		}
	}
	if sf.TypeOf(h.At("id")) != "string" {
		return sf.Errorf("format v4 header id must be a string")
	}
	if _, err := sf.SessionFormatCount(h.At("createdAt"), "format v4 header createdAt"); err != nil {
		return err
	}
	if _, err := sf.SessionFormatCount(h.At("delegationDepth"), "format v4 header delegationDepth"); err != nil {
		return err
	}
	if sf.TypeOf(h.At("isSeeded")) != "boolean" {
		return sf.Errorf("format v4 header isSeeded must be boolean")
	}
	if cwd := h.At("cwd"); !sf.IsUndefined(cwd) {
		if s, ok := cwd.(string); !ok || !isAbsolutePath(s) {
			return sf.Errorf("format v4 header cwd must be absolute")
		}
	}
	for _, key := range []string{"parentSession", "agentPreset"} {
		if v := h.At(key); !sf.IsUndefined(v) && sf.TypeOf(v) != "string" {
			return sf.Errorf("format v4 header %s must be a string", key)
		}
	}
	if origin := h.At("origin"); !sf.IsUndefined(origin) && origin != "subagent" && origin != "side" {
		return sf.Errorf("format v4 header origin must be \"subagent\" or \"side\"")
	}
	return nil
}

// RestoreReleasedV4Artifact validates V4 inheritance, vocabulary, native
// message admission, and lifecycle, compaction, tool, retry, title, command,
// catalog, and delivery ownership. Installed Session restoration owns common
// event envelopes and message acceptance. It returns the same artifact.
func RestoreReleasedV4Artifact(artifact *sf.Artifact, knownEventTypes map[string]bool) (*sf.Artifact, error) {
	if err := AssertReleasedV4Header(artifact.Header); err != nil {
		return nil, err
	}
	cut, err := sf.SessionFormatCount(float64(artifact.InheritedEventCount), "format v4 inherited event count")
	if err != nil {
		return nil, err
	}
	if cut > len(artifact.Events) {
		return nil, sf.Errorf("format v4 inherited event count exceeds its events")
	}
	seeded := artifact.Header.At("isSeeded") == true
	if !seeded && cut != 0 {
		return nil, sf.Errorf("unseeded format v4 Session has inherited events")
	}
	lastInheritedMarker := -1
	for index, event := range artifact.Events {
		typ := sf.EventType(event)
		if !knownEventTypes[typ] && event.At("ignorable") != true {
			return nil, sf.Unsupportedf("format v4 contains unknown event type %s at seq %d", sf.Stringify(event.At("type")), index)
		}
		if !numEq(event.At("seq"), index) {
			return nil, sf.Errorf("format v4 event %d is not dense", index)
		}
		if !knownEventTypes[typ] {
			continue
		}
		for _, check := range []func(sf.Value) error{AssertV4RetiredSyntax, AssertV4SystemMessageFields} {
			if err := check(event); err != nil {
				return nil, err
			}
		}
		if err := AssertV4ToolResultMessage(event); err != nil {
			return nil, err
		}
		if err := AssertV4ForkResult(event); err != nil {
			return nil, err
		}
		if data, ok := sf.AsObject(event.At("data")); typ == "session/end-seed" && ok && data.At("inherited") == true {
			lastInheritedMarker = index
		}
	}
	if seeded && lastInheritedMarker != cut {
		return nil, sf.Errorf("format v4 seeded header disagrees with its last inherited end-seed marker")
	}
	if !seeded && lastInheritedMarker != -1 {
		return nil, sf.Errorf("format v4 unseeded Session contains an inherited end-seed marker")
	}
	if err := AssertReleasedV4Relationships(artifact, knownEventTypes); err != nil {
		return nil, err
	}
	return artifact, nil
}

// ValidateDeliveryAccepted validates delivery generation and active-generation
// coordinates before evaluating ownership. It returns the active delivery's
// nonempty Session id (ok true), or ok false for other events and generations.
func ValidateDeliveryAccepted(event sf.Event, currentVersion int) (id string, ok bool, err error) {
	if sf.EventType(event) != "session-log-deepseek/delivery-accepted" {
		return "", false, nil
	}
	data, isObj := sf.AsObject(event.At("data"))
	if !isObj {
		return "", false, sf.Errorf("delivery-accepted data must be an object")
	}
	versionValue := data.At("sessionFormatVersion")
	if sf.IsUndefined(versionValue) {
		versionValue = 0.0
	}
	version, err := sf.SessionFormatCount(versionValue, "delivery sessionFormatVersion")
	if err != nil {
		return "", false, err
	}
	if version != currentVersion {
		return "", false, nil
	}
	throughSeq, err := sf.SessionFormatCount(data.At("throughSeq"), "delivery throughSeq")
	if err != nil {
		return "", false, err
	}
	if throughSeq >= sf.EventSeq(event) {
		return "", false, sf.Errorf("delivery throughSeq must precede its marker")
	}
	sessionID, isString := data.At("sessionId").(string)
	if !isString || sessionID == "" {
		return "", false, sf.Errorf("delivery requires a nonempty Session id")
	}
	return sessionID, true, nil
}

// AssertReleasedV4Relationships validates native developer fields, message
// sources, lifecycle, catalog, and delivery relationships without changing
// event vocabulary or tail recovery.
func AssertReleasedV4Relationships(artifact *sf.Artifact, knownEventTypes map[string]bool) error {
	ids := map[string]bool{}
	names := map[string]bool{}
	for _, event := range artifact.Events {
		typ := sf.EventType(event)
		if !knownEventTypes[typ] {
			continue
		}
		if err := AssertV4DeveloperData(event); err != nil {
			return err
		}
		if err := AssertV4MessageSources(event); err != nil {
			return err
		}
		deliveryID, active, err := ValidateDeliveryAccepted(event, 4)
		if err != nil {
			return err
		}
		if active && sf.EventSeq(event) >= artifact.InheritedEventCount && deliveryID != sf.HeaderID(artifact.Header) {
			return sf.Errorf("current-generation delivery marker names the wrong Session")
		}
		if typ == "subagent/catalog" && sf.EventSeq(event) >= artifact.InheritedEventCount {
			fact, err := nativeCatalogFact(event.At("data"))
			if err != nil {
				return err
			}
			id := jsString(fact.At("childId"))
			if ids[id] {
				return sf.Errorf("duplicate catalog child %s", id)
			}
			ids[id] = true
			// Sibling names are unique by construction, so a log that repeats one makes name lookup ambiguous.
			if sf.IsUndefined(fact.At("name")) {
				continue
			}
			name := jsString(fact.At("name"))
			if names[name] {
				return sf.Errorf("duplicate catalog child name %s", name)
			}
			names[name] = true
		}
	}
	return AssertV4LifecycleRelationships(artifact, knownEventTypes)
}

var catalogChildName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// nativeCatalogFact validates an own native V4 catalog payload: a historical
// version or version 3, which adds the child's name and is written only by
// native V4 creation.
func nativeCatalogFact(value sf.Value) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok || !numEq(o.At("version"), 3) {
		return CatalogFact(value, "")
	}
	mode, label := o.At("mode"), o.At("label")
	name, nameOK := o.At("name").(string)
	if sf.TypeOf(o.At("childId")) != "string" ||
		(mode != "continuable" && mode != "external") ||
		!nameOK || !catalogChildName.MatchString(name) || name == "lead" ||
		(mode == "continuable" && sf.TypeOf(label) != "string") ||
		(!sf.IsUndefined(label) && sf.TypeOf(label) != "string") {
		return nil, sf.Errorf("subagent/catalog requires a supported versioned catalog fact")
	}
	if _, err := sf.SessionFormatCount(o.At("childCreatedAt"), "catalog child creation time"); err != nil {
		return nil, err
	}
	return o, nil
}
