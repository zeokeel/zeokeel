// Port of DSH packages/session/session-format/tests/chain.spec.ts.

package sessionformat

import (
	"errors"
	"testing"
)

func currentHeaderFixture(t testing.TB) *Object {
	return jo(t, `{"version":1,"id":"session-1","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
}

func eventFixture(t testing.TB) *Object {
	return jo(t, `{"type":"turn/start","seq":0,"time":2,"data":{"turn":1}}`)
}

func chainOf(t testing.TB, edge *Migration) Chain {
	t.Helper()
	c, err := CreateSessionFormatChain(ChainOptions{
		CurrentVersion: 1, Migrations: []*Migration{edge},
		RestoreCurrentHeader: func(h Header) (Header, error) { return h, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func identityHeader(h Header) (Header, error) { return h, nil }

func TestSessionFormatChain(t *testing.T) {
	t.Run("bypasses adjacent stages for current input", func(t *testing.T) {
		calls := 0
		current := chainOf(t, testMigration(func(m *Migration) {
			m.CreateStage = func(in MigrationStageInput) (MigrationStage, error) {
				calls++
				return identityStage(in.SourceInheritedEventCount), nil
			}
		}))
		events := &EventCollector{}
		stream, err := current.CreateStream(currentHeaderFixture(t), Count(0), events)
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.EmitEvent(eventFixture(t))
		expectEqual(t, stream.Header(), currentHeaderFixture(t))
		if n, err := stream.Finish(); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		expectEqual(t, EventsValue(events.Values), []Value{eventFixture(t)})
		if calls != 0 {
			t.Fatal("stage created")
		}
	})

	t.Run("composes one adjacent stage and its header conversion", func(t *testing.T) {
		current := chainOf(t, testMigration(nil))
		source := currentHeaderFixture(t).With("version", 0)
		events := &EventCollector{}
		stream, err := current.CreateStream(source, Count(0), events)
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.EmitEvent(eventFixture(t))
		if HeaderVersion(stream.Header()) != 1 {
			t.Fatal("version")
		}
		if n, err := stream.Finish(); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		expectEqual(t, EventsValue(events.Values), []Value{eventFixture(t)})
		h, err := current.MigrateHeader(source)
		if err != nil || HeaderVersion(h) != 1 {
			t.Fatal(h, err)
		}
	})

	t.Run("rejects invalid declarations and incomplete chain construction", func(t *testing.T) {
		base := testMigration(nil)
		_, err := DefineSessionFormatMigration(testMigration(func(m *Migration) { m.Name = "" }))
		expectErr(t, err, "name")
		_, err = DefineSessionFormatMigration(testMigration(func(m *Migration) { m.ToVersion = 2 }))
		expectErr(t, err, "adjacent")
		_, err = CreateSessionFormatChain(ChainOptions{CurrentVersion: 1, RestoreCurrentHeader: identityHeader})
		expectErr(t, err, "missing")
		_, err = CreateSessionFormatChain(ChainOptions{CurrentVersion: 1, Migrations: []*Migration{base, base}, RestoreCurrentHeader: identityHeader})
		expectErr(t, err, "duplicated")
		_, err = CreateSessionFormatChain(ChainOptions{CurrentVersion: 2, Migrations: []*Migration{base, testMigration(func(m *Migration) {
			m.FromVersion, m.ToVersion = 1, 2
		})}, RestoreCurrentHeader: identityHeader})
		expectErr(t, err, "name .* duplicated")
		_, err = CreateSessionFormatChain(ChainOptions{CurrentVersion: 1, Migrations: []*Migration{base, testMigration(func(m *Migration) {
			m.Name, m.FromVersion, m.ToVersion = "@test/v1-to-v2", 1, 2
		})}, RestoreCurrentHeader: identityHeader})
		expectErr(t, err, "does not lead")
	})

	t.Run("composes stages whose inherited cut is derived from the body", func(t *testing.T) {
		first := testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) {
				return identityStage(UnknownCount), nil
			}
		})
		second := testMigration(func(m *Migration) {
			m.Name, m.FromVersion, m.ToVersion = "@test/v1-to-v2", 1, 2
			m.MigrateHeader = func(h Header) (Header, error) { return h.With("version", 2), nil }
		})
		current, err := CreateSessionFormatChain(ChainOptions{CurrentVersion: 2, Migrations: []*Migration{first, second}, RestoreCurrentHeader: identityHeader})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := current.CreateStream(currentHeaderFixture(t).With("version", 0), Count(0), discardContext{})
		if err != nil {
			t.Fatal(err)
		}
		if n, err := stream.Finish(); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		calls := 0
		secondStage := *second
		secondStage.CreateStage = func(in MigrationStageInput) (MigrationStage, error) {
			calls++
			if in.SourceKind != "transformed" {
				t.Fatal(in.SourceKind)
			}
			return identityStage(Count(0)), nil
		}
		complete, err := CreateSessionFormatChain(ChainOptions{CurrentVersion: 2, Migrations: []*Migration{testMigration(nil), &secondStage}, RestoreCurrentHeader: identityHeader})
		if err != nil {
			t.Fatal(err)
		}
		stream, err = complete.CreateStream(currentHeaderFixture(t).With("version", 0), Count(0), discardContext{})
		if err != nil {
			t.Fatal(err)
		}
		if n, err := stream.Finish(); err != nil || n != 0 || calls != 1 {
			t.Fatal(n, err, calls)
		}
	})

	t.Run("rejects newer inputs and wrong header versions", func(t *testing.T) {
		current := chainOf(t, testMigration(func(m *Migration) { m.MigrateHeader = identityHeader }))
		source := currentHeaderFixture(t).With("version", 0)
		_, err := current.CreateStream(currentHeaderFixture(t).With("version", 2), Count(0), discardContext{})
		expectErr(t, err, "newer")
		_, err = current.CreateStream(currentHeaderFixture(t).With("version", -1), Count(0), discardContext{})
		expectErr(t, err, "non-negative")
		_, err = current.CreateStream(source, Count(0), discardContext{})
		expectErr(t, err, "header returned v0")
		_, err = current.MigrateHeader(source)
		expectErr(t, err, "header returned v0")
	})

	t.Run("classifies stage failures as unsupported and preserves explicit refusals", func(t *testing.T) {
		source := currentHeaderFixture(t).With("version", 0)
		policyFailure := errors.New("target relationship is invalid")
		failed := chainOf(t, testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) { return nil, policyFailure }
		}))
		_, refusal := failed.CreateStream(source, Count(0), discardContext{})
		if !IsUnsupportedMigration(refusal) || !causeIs(refusal, policyFailure) {
			t.Fatal(refusal)
		}
		expectErr(t, refusal, "target relationship is invalid")

		already := Unsupportedf("explicit edge refusal")
		preserved := chainOf(t, testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) { return nil, already }
		}))
		if _, err := preserved.CreateStream(source, Count(0), discardContext{}); err != error(already) {
			t.Fatal(err)
		}

		finishFailure := errors.New("finish relationship is invalid")
		finishing, _ := chainOf(t, testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) {
				s := identityStage(Count(0))
				s.finish = func(MigrationContext) (int, error) { return 0, finishFailure }
				return s, nil
			}
		})).CreateStream(source, Count(0), discardContext{})
		if _, err := finishing.Finish(); !IsUnsupportedMigration(err) || !causeIs(err, finishFailure) {
			t.Fatal(err)
		}

		eventFailure := errors.New("event relationship is invalid")
		eventFailing, _ := chainOf(t, testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) {
				s := identityStage(Count(0))
				s.transformEvent = func(Event, MigrationContext) error { return eventFailure }
				return s, nil
			}
		})).CreateStream(source, Count(0), discardContext{})
		expectErr(t, eventFailing.EmitEvent(eventFixture(t)), "event relationship is invalid")

		runFailure := errors.New("run relationship is invalid")
		runFailing, _ := chainOf(t, testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) {
				s := identityStage(Count(0))
				s.transformRun = func(EventRun, MigrationContext) error { return runFailure }
				return s, nil
			}
		})).CreateStream(source, Count(0), discardContext{})
		if err := runFailing.EmitRun(testRun{eventFixture(t)}); !IsUnsupportedMigration(err) || !causeIs(err, runFailure) {
			t.Fatal(err)
		}
	})

	t.Run("collects compact runs as expanded events", func(t *testing.T) {
		collector := &EventCollector{}
		_ = collector.EmitRun(testRun{eventFixture(t)})
		expectEqual(t, EventsValue(collector.Values), []Value{eventFixture(t)})
	})

	t.Run("validates every adjacent target header and the final current header", func(t *testing.T) {
		validated := 0
		validate := func(h Header) error {
			validated++
			if h.At("targetMarker") != true {
				return errors.New("target header lacks marker")
			}
			return nil
		}
		restoreCurrentHeader := func(h Header) (Header, error) {
			if _, ok := h.At("id").(string); !ok {
				return nil, errors.New("current header lacks id")
			}
			return h, nil
		}
		current, _ := CreateSessionFormatChain(ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(func(m *Migration) {
			m.ValidateTargetHeader = validate
		})}, RestoreCurrentHeader: restoreCurrentHeader})
		source := currentHeaderFixture(t).With("version", 0)
		_, refusal := current.MigrateHeader(source)
		if !IsUnsupportedMigration(refusal) || validated != 1 {
			t.Fatal(refusal, validated)
		}
		expectErr(t, refusal, "target header lacks marker")

		rejecting, _ := CreateSessionFormatChain(ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(func(m *Migration) {
			m.MigrateHeader = func(Header) (Header, error) { return nil, errors.New("historical header policy") }
		})}, RestoreCurrentHeader: restoreCurrentHeader})
		_, err := rejecting.MigrateHeader(source)
		expectErr(t, err, "historical header policy")

		badCurrent, _ := CreateSessionFormatChain(ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(nil)},
			RestoreCurrentHeader: func(Header) (Header, error) { return NewObject("version", 1), nil }})
		_, err = badCurrent.MigrateHeader(currentHeaderFixture(t))
		expectErr(t, err, "current Session header restoration id")

		wrong, _ := CreateSessionFormatChain(ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(nil)},
			RestoreCurrentHeader: func(h Header) (Header, error) { return h.With("version", 0), nil }})
		_, err = wrong.MigrateHeader(currentHeaderFixture(t))
		expectErr(t, err, "header restorer returned v0")
	})
}
