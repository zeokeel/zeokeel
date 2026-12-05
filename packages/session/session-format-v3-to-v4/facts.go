// Port of DSH packages/session/session-format-v3-to-v4/src/facts.ts.
//
// Historical child identity reduced to the fields required by a parent's catalog.

package sessionformatv3tov4

import (
	"fmt"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// HistoricalChildCatalogSource collects a child's own descriptor without
// requiring one before its parent catalog is read.
func HistoricalChildCatalogSource(artifact *sf.Artifact) (*sf.Object, error) {
	header := artifact.Header
	if header.At("origin") != "subagent" || sf.IsUndefined(header.At("parentSession")) {
		return nil, sf.Unsupportedf("catalog migration requires a subagent child with a direct parent")
	}
	var descriptors []sf.Event
	for _, event := range artifact.Events {
		if sf.EventType(event) == "subagent/descriptor" && sf.EventSeq(event) >= artifact.InheritedEventCount {
			descriptors = append(descriptors, event)
		}
	}
	var descriptor sf.Value
	if len(descriptors) > 0 {
		descriptor = descriptors[0].At("data")
		if sf.IsUndefined(descriptor) {
			descriptor = nil
		}
	}
	source := sf.NewObject(
		"childId", header.At("id"), "childCreatedAt", header.At("createdAt"),
		"descriptorCount", len(descriptors), "descriptor", descriptor,
	)
	if _, err := ChildCatalogFact(source); err != nil {
		return nil, err
	}
	return source, nil
}

// ChildCatalogSource validates supplemental child evidence supplied across the
// migration JSON interface.
func ChildCatalogSource(value sf.Value) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok || sf.TypeOf(o.At("childId")) != "string" || !o.Has("descriptor") {
		return nil, sf.Unsupportedf("catalog migration requires historical child identity and descriptor evidence")
	}
	if _, err := sf.SessionFormatCount(o.At("childCreatedAt"), "catalog child creation time"); err != nil {
		return nil, err
	}
	if _, err := sf.SessionFormatCount(o.At("descriptorCount"), "child descriptor count"); err != nil {
		return nil, err
	}
	return o, nil
}

// ChildCatalogFact interprets only the discovery fields of known historical
// descriptors; it returns nil without exactly one supported own descriptor.
func ChildCatalogFact(source *sf.Object) (*sf.Object, error) {
	id := source.At("childId")
	descriptor, isObj := sf.AsObject(source.At("descriptor"))
	known := isObj && (numEq(descriptor.At("version"), 1) || numEq(descriptor.At("version"), 2) || numEq(descriptor.At("version"), 3))
	if !numEq(source.At("descriptorCount"), 1) || !known {
		return nil, nil
	}
	if sf.TypeOf(descriptor.At("provider")) != "string" {
		return nil, sf.Unsupportedf("%s has an invalid subagent descriptor provider", ChildCatalogSubject(source))
	}
	mode := descriptor.At("mode")
	if !numEq(descriptor.At("version"), 1) && mode != "continuable" && mode != "one-shot" {
		return nil, sf.Unsupportedf("%s has an invalid subagent descriptor mode", ChildCatalogSubject(source))
	}
	if numEq(descriptor.At("version"), 1) {
		// V1 described only continuable children and carried no mode field.
		mode = "continuable"
	}
	return CatalogFact(sf.NewObject(
		"version", 0, "childId", id, "childCreatedAt", source.At("childCreatedAt"),
		"mode", mode, "label", descriptor.At("label"),
	), ChildCatalogSubject(source))
}

// CatalogFact validates the historical fields used for catalog membership
// without interpreting extensions. An empty subject means "subagent/catalog".
func CatalogFact(value sf.Value, subject string) (*sf.Object, error) {
	if subject == "" {
		subject = "subagent/catalog"
	}
	o, ok := sf.AsObject(value)
	invalid := !ok
	if !invalid {
		version, mode, label := o.At("version"), o.At("mode"), o.At("label")
		invalid = (!numEq(version, 0) && !numEq(version, 1) && !numEq(version, 2)) ||
			sf.TypeOf(o.At("childId")) != "string" ||
			(mode != "continuable" && mode != "one-shot" && mode != "external" && mode != "unknown") ||
			(numEq(version, 2) != (mode == "external")) ||
			(numEq(version, 0) && mode == "unknown") ||
			(mode == "continuable" && sf.TypeOf(label) != "string") ||
			(!sf.IsUndefined(label) && sf.TypeOf(label) != "string")
	}
	if invalid {
		return nil, sf.Errorf("%s requires a supported versioned catalog fact", subject)
	}
	if _, err := sf.SessionFormatCount(o.At("childCreatedAt"), "catalog child creation time"); err != nil {
		return nil, err
	}
	return o, nil
}

// ChildCatalogSubject names the child and its optional storage-owned location
// in a migration diagnostic.
func ChildCatalogSubject(source *sf.Object) string {
	subject := fmt.Sprintf("Session %s", jsString(source.At("childId")))
	if p, ok := source.At("sourcePath").(string); ok {
		subject += fmt.Sprintf(" (raw log: %s)", p)
	}
	return subject
}
