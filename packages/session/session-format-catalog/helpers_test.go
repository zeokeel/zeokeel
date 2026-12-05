// Go-only test helpers for the catalog spec ports.

package sessionformatcatalog

import (
	"regexp"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

var (
	strictCurrent     = sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationCurrent}
	strictTransformed = sf.RestoreOptions{Recovery: sf.RecoveryStrict, Validation: sf.ValidationTransformed}
)

// j parses one JSON literal with JSON.parse semantics.
func j(t testing.TB, text string) sf.Value {
	t.Helper()
	v, err := sf.ParseJSON([]byte(text))
	if err != nil {
		t.Fatalf("bad JSON literal %s: %v", text, err)
	}
	return v
}

func o(t testing.TB, text string) *sf.Object {
	t.Helper()
	obj, ok := sf.AsObject(j(t, text))
	if !ok {
		t.Fatalf("not an object: %s", text)
	}
	return obj
}

func artifactValue(a *sf.Artifact) sf.Value {
	return sf.NewObject(
		"header", a.Header,
		"inheritedEventCount", a.InheritedEventCount,
		"events", sf.EventsValue(a.Events),
	)
}

func eventsJSON(events []sf.Event) string { return sf.Stringify(sf.EventsValue(events)) }

func mustCatalogWithChildren(t testing.TB, children ...sf.Value) sf.Catalog {
	t.Helper()
	if children == nil {
		children = []sf.Value{}
	}
	catalog, err := CreateSessionFormatCatalogWithChildren(children)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

// restoreAll creates a restore, decodes every row and finishes.
func restoreAll(t testing.TB, catalog sf.Catalog, header sf.Value, options sf.RestoreOptions, rows ...sf.Value) (*sf.Artifact, error) {
	t.Helper()
	restore, err := catalog.CreateRestore(header, options)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := restore.DecodeRow(row); err != nil {
			return nil, err
		}
	}
	return restore.Finish()
}

func expectEqual(t testing.TB, got, want sf.Value) {
	t.Helper()
	if !sf.DeepEqual(got, want) {
		t.Fatalf("mismatch\n got %s\nwant %s", sf.Stringify(got), sf.Stringify(want))
	}
}

func expectErrorMatching(t testing.TB, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error matching %s", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %q does not match %s", err, pattern)
	}
}
