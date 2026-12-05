// Port of DSH packages/session/session-format/tests/catalog.spec.ts.

package sessionformat

import (
	"errors"
	"testing"
)

type testDecoder struct {
	header    Header
	cut       OptionalCount
	decodeRow func(Value, MigrationContext) error
	finish    func(MigrationContext) (int, error)
}

func (d *testDecoder) Header() Header                           { return d.header }
func (d *testDecoder) HeaderInheritedEventCount() OptionalCount { return d.cut }
func (d *testDecoder) DecodeRow(v Value, c MigrationContext) error {
	return d.decodeRow(v, c)
}
func (d *testDecoder) Finish(c MigrationContext) (int, error) { return d.finish(c) }

type testCodec struct {
	version       int
	decodeHeader  func(Value) (Header, error)
	createDecoder func(Value, Recovery) (ArtifactDecoder, error)
	encodeHeader  func(Header, int) (*Object, error)
}

func (c *testCodec) Version() int                                  { return c.version }
func (c *testCodec) DecodeHeader(v Value) (Header, error)          { return c.decodeHeader(v) }
func (c *testCodec) EncodeEvent(e Event) (*Object, error)          { return e, nil }
func (c *testCodec) EncodeHeader(h Header, n int) (*Object, error) { return c.encodeHeader(h, n) }
func (c *testCodec) CreateDecoder(v Value, r Recovery) (ArtifactDecoder, error) {
	return c.createDecoder(v, r)
}

func codecFixture(version, inherited int) *testCodec {
	return &testCodec{
		version:      version,
		decodeHeader: func(v Value) (Header, error) { return v.(*Object), nil },
		createDecoder: func(v Value, _ Recovery) (ArtifactDecoder, error) {
			return &testDecoder{
				header: v.(*Object), cut: Count(inherited),
				decodeRow: func(row Value, c MigrationContext) error { return c.EmitEvent(row.(*Object)) },
				finish:    func(MigrationContext) (int, error) { return inherited, nil },
			}, nil
		},
		encodeHeader: func(h Header, _ int) (*Object, error) { return h, nil },
	}
}

func withVersion(version int) func(*Artifact) (*Artifact, error) {
	return func(a *Artifact) (*Artifact, error) {
		c := *a
		c.Header = a.Header.With("version", version)
		return &c, nil
	}
}

func catalogFixture(t testing.TB, migration *Migration, restoreVersion int, source Codec, encoder CurrentEncoder,
	restoreCurrentHeader func(Header) (Header, error)) Catalog {
	t.Helper()
	if migration == nil {
		migration = testMigration(nil)
	}
	if source == nil {
		source = codecFixture(0, 0)
	}
	if encoder == nil {
		encoder = codecFixture(1, 0)
	}
	if restoreCurrentHeader == nil {
		restoreCurrentHeader = identityHeader
	}
	c, err := CreateSessionFormatCatalog(CatalogOptions{
		ChainOptions: ChainOptions{CurrentVersion: 1, Migrations: []*Migration{migration}, RestoreCurrentHeader: restoreCurrentHeader},
		Codecs:       []Codec{source, codecFixture(1, 0)}, CurrentEncoder: encoder,
		RestoreCurrent: withVersion(restoreVersion), RestoreTransformedCurrent: withVersion(restoreVersion),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func oldHeaderFixture(t testing.TB) *Object {
	return jo(t, `{"version":0,"id":"old","createdAt":1,"isSeeded":false,"delegationDepth":0}`)
}

func mustRestore(t testing.TB, c Catalog, header Value, validation Validation) Restore {
	t.Helper()
	r, err := c.CreateRestore(header, RestoreOptions{Recovery: RecoveryStrict, Validation: validation})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSessionFormatCatalog(t *testing.T) {
	event := eventFixture(t)

	t.Run("classifies headers and restores physical rows through the compiled chain", func(t *testing.T) {
		calls := 0
		current := catalogFixture(t, testMigration(func(m *Migration) {
			m.CreateStage = func(in MigrationStageInput) (MigrationStage, error) {
				calls++
				return identityStage(in.SourceInheritedEventCount), nil
			}
		}), 1, nil, nil, nil)
		r := current.ReadHeader(oldHeaderFixture(t))
		if r.Status != HeaderMigrationRequired || r.StoredVersion != 0 || r.TargetVersion != 1 {
			t.Fatal(r)
		}
		expectEqual(t, r.Header, oldHeaderFixture(t).With("version", 1))
		if r := current.ReadHeader(jo(t, `{"version":2}`)); r.Status != HeaderUnsupported || r.StoredVersion != 2 {
			t.Fatal(r)
		}
		if r := current.ReadHeader(oldHeaderFixture(t).With("version", 1)); r.Status != HeaderCurrent || r.StoredVersion != 1 {
			t.Fatal(r)
		}
		if r := current.ReadHeader(jo(t, `{"version":"broken"}`)); r.Status != HeaderMalformed || r.TargetVersion != 1 {
			t.Fatal(r)
		}
		restore := mustRestore(t, current, oldHeaderFixture(t), ValidationCurrent)
		_ = restore.DecodeRow(event)
		a, err := restore.Finish()
		if err != nil || HeaderVersion(a.Header) != 1 || calls != 1 {
			t.Fatal(a, err, calls)
		}
		expectEqual(t, EventsValue(a.Events), []Value{event})
	})

	t.Run("restores current rows without a migration and encodes one record at a time", func(t *testing.T) {
		current := catalogFixture(t, nil, 1, nil, nil, nil)
		header := oldHeaderFixture(t).With("version", 1)
		restore := mustRestore(t, current, header, ValidationCurrent)
		_ = restore.DecodeRow(event)
		a, err := restore.Finish()
		if err != nil || a.InheritedEventCount != 0 {
			t.Fatal(err)
		}
		expectEqual(t, a.Header, header)
		expectEqual(t, EventsValue(a.Events), []Value{event})
		if h, err := current.EncodeCurrentHeader(header, 0); err != nil || !DeepEqual(h, header) {
			t.Fatal(err)
		}
		if e, err := current.EncodeCurrentEvent(event); err != nil || !DeepEqual(e, event) {
			t.Fatal(err)
		}
		_, err = current.EncodeCurrentHeader(oldHeaderFixture(t), 0)
		expectErr(t, err, "requires Session format v1")

		physical := mustRestore(t, current, header, ValidationTransformed)
		_ = physical.DecodeRow(event)
		if a, err := physical.Finish(); err != nil || !DeepEqual(a.Header, header) {
			t.Fatal(err)
		}
		transformed := mustRestore(t, current, oldHeaderFixture(t), ValidationTransformed)
		_ = transformed.DecodeRow(event)
		if a, err := transformed.Finish(); err != nil || HeaderVersion(a.Header) != 1 {
			t.Fatal(err)
		}
	})

	t.Run("classifies migrated target validation failures as unsupported", func(t *testing.T) {
		targetFailure := errors.New("target artifact is incompatible")
		current, _ := CreateSessionFormatCatalog(CatalogOptions{
			ChainOptions: ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(nil)}, RestoreCurrentHeader: identityHeader},
			Codecs:       []Codec{codecFixture(0, 0), codecFixture(1, 0)}, CurrentEncoder: codecFixture(1, 0),
			RestoreCurrent:            identityArtifact,
			RestoreTransformedCurrent: func(*Artifact) (*Artifact, error) { return nil, targetFailure },
		})
		restore := mustRestore(t, current, oldHeaderFixture(t), ValidationTransformed)
		_ = restore.DecodeRow(event)
		if _, err := restore.Finish(); !IsUnsupportedMigration(err) || !causeIs(err, targetFailure) {
			t.Fatal(err)
		}
	})

	t.Run("preserves current-validation failures and explicit migration refusals", func(t *testing.T) {
		currentFailure := errors.New("installed current validation failed")
		c, _ := CreateSessionFormatCatalog(CatalogOptions{
			ChainOptions: ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(nil)}, RestoreCurrentHeader: identityHeader},
			Codecs:       []Codec{codecFixture(0, 0), codecFixture(1, 0)}, CurrentEncoder: codecFixture(1, 0),
			RestoreCurrent:            func(*Artifact) (*Artifact, error) { return nil, currentFailure },
			RestoreTransformedCurrent: identityArtifact,
		})
		if _, err := mustRestore(t, c, oldHeaderFixture(t), ValidationCurrent).Finish(); err != currentFailure {
			t.Fatal(err)
		}
		explicit := Unsupportedf("explicit target refusal")
		c, _ = CreateSessionFormatCatalog(CatalogOptions{
			ChainOptions: ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(nil)}, RestoreCurrentHeader: identityHeader},
			Codecs:       []Codec{codecFixture(0, 0), codecFixture(1, 0)}, CurrentEncoder: codecFixture(1, 0),
			RestoreCurrent:            identityArtifact,
			RestoreTransformedCurrent: func(*Artifact) (*Artifact, error) { return nil, explicit },
		})
		if _, err := mustRestore(t, c, oldHeaderFixture(t), ValidationTransformed).Finish(); err != error(explicit) {
			t.Fatal(err)
		}
	})

	t.Run("rejects a current encoder that returns a non-current header", func(t *testing.T) {
		bad := codecFixture(1, 0)
		bad.encodeHeader = func(h Header, _ int) (*Object, error) { return h.With("version", 0), nil }
		current := catalogFixture(t, nil, 1, nil, bad, nil)
		_, err := current.EncodeCurrentHeader(oldHeaderFixture(t).With("version", 1), 0)
		expectErr(t, err, "non-current header")
	})

	t.Run("rejects duplicate, missing, and future codec declarations", func(t *testing.T) {
		options := func(codecs ...Codec) CatalogOptions {
			return CatalogOptions{
				ChainOptions: ChainOptions{CurrentVersion: 1, Migrations: []*Migration{testMigration(nil)}, RestoreCurrentHeader: identityHeader},
				Codecs:       codecs, CurrentEncoder: codecFixture(1, 0),
				RestoreCurrent: identityArtifact, RestoreTransformedCurrent: identityArtifact,
			}
		}
		_, err := CreateSessionFormatCatalog(options(codecFixture(0, 0), codecFixture(0, 0), codecFixture(1, 0)))
		expectErr(t, err, "codec v0 is duplicated")
		_, err = CreateSessionFormatCatalog(options(codecFixture(0, 0)))
		expectErr(t, err, "codec v1 is missing")
		_, err = CreateSessionFormatCatalog(options(codecFixture(0, 0), codecFixture(1, 0), codecFixture(2, 0)))
		expectErr(t, err, "codec v2 is newer")
	})

	t.Run("preserves unsupported header and migration failures", func(t *testing.T) {
		refusing := codecFixture(0, 0)
		refusing.decodeHeader = func(Value) (Header, error) { return nil, errors.New("bad header") }
		refusing.createDecoder = func(Value, Recovery) (ArtifactDecoder, error) { return nil, errors.New("bad body") }
		current := catalogFixture(t, nil, 1, refusing, nil, nil)
		if r := current.ReadHeader(oldHeaderFixture(t)); r.Status != HeaderMalformed || r.Reason != "bad header" {
			t.Fatal(r)
		}
		_, err := current.CreateRestore(oldHeaderFixture(t), RestoreOptions{Recovery: RecoveryStrict, Validation: ValidationCurrent})
		expectErr(t, err, "bad body")
		_, err = current.CreateRestore(jo(t, `{"version":2}`), RestoreOptions{Recovery: RecoveryStrict, Validation: ValidationCurrent})
		expectErr(t, err, "newer")
	})

	t.Run("classifies migrated header refusals as unsupported and current corruption as malformed", func(t *testing.T) {
		unsupported := catalogFixture(t, testMigration(func(m *Migration) {
			m.ValidateTargetHeader = func(Header) error { return errors.New("target header lacks marker") }
		}), 1, nil, nil, nil)
		if r := unsupported.ReadHeader(oldHeaderFixture(t)); r.Status != HeaderUnsupported {
			t.Fatal(r)
		} else {
			expectErr(t, errors.New(r.Reason), "target header lacks marker")
		}
		malformedCatalog := catalogFixture(t, nil, 1, nil, nil, func(Header) (Header, error) {
			return nil, errors.New("current header is corrupt")
		})
		if r := malformedCatalog.ReadHeader(oldHeaderFixture(t).With("version", 1)); r.Status != HeaderMalformed || r.Reason != "current header is corrupt" {
			t.Fatal(r)
		}
	})

	t.Run("enforces decoder, stage, and restorer lifecycle results", func(t *testing.T) {
		changedCut := testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) {
				s := identityStage(Count(1))
				s.finish = func(MigrationContext) (int, error) { return 0, nil }
				return s, nil
			}
		})
		changed := mustRestore(t, catalogFixture(t, changedCut, 1, codecFixture(0, 1), nil, nil), oldHeaderFixture(t).With("isSeeded", true), ValidationCurrent)
		_, err := changed.Finish()
		expectErr(t, err, "changed its predeclared inherited cut")

		trailing := mustRestore(t, catalogFixture(t, testMigration(func(m *Migration) {
			m.CreateStage = func(MigrationStageInput) (MigrationStage, error) {
				return &testStage{
					cut:            Count(0),
					transformEvent: func(Event, MigrationContext) error { return nil },
					transformRun:   func(EventRun, MigrationContext) error { return nil },
					finish:         func(c MigrationContext) (int, error) { return 0, c.EmitEvent(event) },
				}, nil
			}
		}), 1, nil, nil, nil), oldHeaderFixture(t), ValidationCurrent)
		if a, err := trailing.Finish(); err != nil || !DeepEqual(EventsValue(a.Events), []Value{event}) {
			t.Fatal(err)
		}

		wrongVersion := mustRestore(t, catalogFixture(t, nil, 0, nil, nil, nil), oldHeaderFixture(t), ValidationCurrent)
		_, err = wrongVersion.Finish()
		expectErr(t, err, "returned v0")

		changedDecoderCut := codecFixture(0, 0)
		changedDecoderCut.createDecoder = func(v Value, _ Recovery) (ArtifactDecoder, error) {
			return &testDecoder{header: v.(*Object), cut: Count(0),
				decodeRow: func(Value, MigrationContext) error { return nil },
				finish:    func(MigrationContext) (int, error) { return 1, nil }}, nil
		}
		_, err = mustRestore(t, catalogFixture(t, nil, 1, changedDecoderCut, nil, nil), oldHeaderFixture(t), ValidationCurrent).Finish()
		expectErr(t, err, "decoder changed its predeclared inherited cut")

		deferredCut := codecFixture(0, 0)
		deferredCut.createDecoder = func(v Value, _ Recovery) (ArtifactDecoder, error) {
			return &testDecoder{header: v.(*Object), cut: UnknownCount,
				decodeRow: func(Value, MigrationContext) error { return nil },
				finish:    func(MigrationContext) (int, error) { return 0, nil }}, nil
		}
		if a, err := mustRestore(t, catalogFixture(t, nil, 1, deferredCut, nil, nil), oldHeaderFixture(t), ValidationCurrent).Finish(); err != nil || a.InheritedEventCount != 0 {
			t.Fatal(err)
		}
	})

	t.Run("expands an unhandled compact run without an intermediate array", func(t *testing.T) {
		source := codecFixture(0, 0)
		source.createDecoder = func(v Value, _ Recovery) (ArtifactDecoder, error) {
			return &testDecoder{header: v.(*Object), cut: Count(0),
				decodeRow: func(_ Value, c MigrationContext) error { return c.EmitRun(testRun{event}) },
				finish:    func(MigrationContext) (int, error) { return 0, nil }}, nil
		}
		restore := mustRestore(t, catalogFixture(t, nil, 1, source, nil, nil), oldHeaderFixture(t), ValidationCurrent)
		_ = restore.DecodeRow(NewObject())
		if a, err := restore.Finish(); err != nil || !DeepEqual(EventsValue(a.Events), []Value{event}) {
			t.Fatal(err)
		}
	})
}
