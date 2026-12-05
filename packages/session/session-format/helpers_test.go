// Shared Go test doubles for the ports of tests/chain.spec.ts and tests/catalog.spec.ts.

package sessionformat

import (
	"errors"
	"iter"
	"regexp"
	"testing"
)

func j(t testing.TB, text string) Value {
	t.Helper()
	v, err := ParseJSON([]byte(text))
	if err != nil {
		t.Fatalf("bad JSON %s: %v", text, err)
	}
	return v
}

func jo(t testing.TB, text string) *Object { t.Helper(); return j(t, text).(*Object) }

func expectErr(t testing.TB, err error, pattern string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error matching %q, got nil", pattern)
	}
	if !regexp.MustCompile(pattern).MatchString(err.Error()) {
		t.Fatalf("error %q does not match %q", err.Error(), pattern)
	}
}

func expectEqual(t testing.TB, got, want Value) {
	t.Helper()
	if !DeepEqual(got, want) {
		t.Fatalf("got %s\nwant %s", Stringify(got), Stringify(want))
	}
}

type testStage struct {
	cut            OptionalCount
	transformEvent func(Event, MigrationContext) error
	transformRun   func(EventRun, MigrationContext) error
	finish         func(MigrationContext) (int, error)
}

func (s *testStage) HeaderInheritedEventCount() OptionalCount { return s.cut }
func (s *testStage) TransformEvent(e Event, c MigrationContext) error {
	return s.transformEvent(e, c)
}
func (s *testStage) TransformRun(r EventRun, c MigrationContext) error { return s.transformRun(r, c) }
func (s *testStage) Finish(c MigrationContext) (int, error)            { return s.finish(c) }

func identityStage(cut OptionalCount) *testStage {
	return &testStage{
		cut:            cut,
		transformEvent: func(e Event, c MigrationContext) error { return c.EmitEvent(e) },
		transformRun:   func(r EventRun, c MigrationContext) error { return c.EmitRun(r) },
		finish: func(MigrationContext) (int, error) {
			if cut.Known {
				return cut.Value, nil
			}
			return 0, nil
		},
	}
}

func testMigration(override func(*Migration)) *Migration {
	m := &Migration{
		Name: "@test/v0-to-v1", FromVersion: 0, ToVersion: 1,
		MigrateHeader: func(h Header) (Header, error) { return h.With("version", 1), nil },
		CreateStage: func(in MigrationStageInput) (MigrationStage, error) {
			return identityStage(in.SourceInheritedEventCount), nil
		},
		ValidateTargetHeader: func(Header) error { return nil },
	}
	if override != nil {
		override(m)
	}
	return m
}

type testRun struct{ event Event }

func (r testRun) RunType() string { return "test-run" }
func (r testRun) FirstSeq() int   { return 0 }
func (r testRun) EventCount() int { return 1 }
func (r testRun) Expand() iter.Seq[Event] {
	return func(yield func(Event) bool) { yield(r.event) }
}

type discardContext struct{}

func (discardContext) EmitEvent(Event) error  { return nil }
func (discardContext) EmitRun(EventRun) error { return nil }

func causeIs(err, cause error) bool { return errors.Is(err, cause) }
