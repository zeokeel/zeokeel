// Port of DSH packages/session/session-format/src/chain.ts.

package sessionformat

import "fmt"

// DefineSessionFormatMigration validates and copies one adjacent migration declaration.
func DefineSessionFormatMigration(migration *Migration) (*Migration, error) {
	if migration.Name == "" {
		return nil, Errorf("Session migration name must be a non-empty string")
	}
	from, err := SessionFormatVersion(float64(migration.FromVersion), migration.Name+" fromVersion")
	if err != nil {
		return nil, err
	}
	if _, err := SessionFormatVersion(float64(migration.ToVersion), migration.Name+" toVersion"); err != nil {
		return nil, err
	}
	if migration.ToVersion != from+1 {
		return nil, Errorf("%s must declare adjacent v%d->v%d", migration.Name, from, from+1)
	}
	copied := *migration
	return &copied, nil
}

// MustDefineSessionFormatMigration is DefineSessionFormatMigration for
// package-level declarations; it panics on an invalid declaration.
func MustDefineSessionFormatMigration(migration *Migration) *Migration {
	m, err := DefineSessionFormatMigration(migration)
	if err != nil {
		panic(err)
	}
	return m
}

// CreateSessionFormatChain compiles a unique, complete adjacent migration chain.
func CreateSessionFormatChain(options ChainOptions) (Chain, error) {
	return newCompiledChain(options)
}

type compiledChain struct {
	currentVersion       int
	migrations           []*Migration
	restoreCurrentHeader func(Header) (Header, error)
}

func newCompiledChain(options ChainOptions) (*compiledChain, error) {
	current, err := SessionFormatVersion(float64(options.CurrentVersion), "current Session format version")
	if err != nil {
		return nil, err
	}
	c := &compiledChain{currentVersion: current, restoreCurrentHeader: options.RestoreCurrentHeader}
	byFrom := map[int]*Migration{}
	names := map[string]bool{}
	for _, candidate := range options.Migrations {
		migration, err := DefineSessionFormatMigration(candidate)
		if err != nil {
			return nil, err
		}
		if _, dup := byFrom[migration.FromVersion]; dup {
			return nil, Errorf("Session migration v%d->v%d is duplicated", migration.FromVersion, migration.ToVersion)
		}
		if names[migration.Name] {
			return nil, Errorf("Session migration name %s is duplicated", Stringify(migration.Name))
		}
		byFrom[migration.FromVersion] = migration
		names[migration.Name] = true
	}
	ordered := make([]*Migration, 0, current)
	for version := 0; version < current; version++ {
		migration, ok := byFrom[version]
		if !ok {
			return nil, Unsupportedf("Session migration v%d->v%d is missing", version, version+1)
		}
		ordered = append(ordered, migration)
	}
	if len(byFrom) != len(ordered) {
		return nil, Errorf("Session migration from v%d does not lead to current v%d", firstInsertion(options.Migrations, current), current)
	}
	c.migrations = ordered
	return c, nil
}

func firstInsertion(migrations []*Migration, current int) int {
	for _, m := range migrations {
		if m.FromVersion >= current {
			return m.FromVersion
		}
	}
	return current
}

func (c *compiledChain) CurrentVersion() int { return c.currentVersion }

func (c *compiledChain) plan(fromVersion Value) ([]*Migration, error) {
	from, err := SessionFormatVersion(fromVersion, "stored Session format version")
	if err != nil {
		return nil, err
	}
	if from > c.currentVersion {
		return nil, Unsupportedf("stored Session uses newer format v%d; this build writes v%d", from, c.currentVersion)
	}
	return append([]*Migration(nil), c.migrations[from:]...), nil
}

type compiledStage struct {
	migration *Migration
	stage     MigrationStage
}

func (c *compiledChain) CreateStream(sourceHeader Header, sourceCut OptionalCount, output MigrationContext) (MigrationStream, error) {
	header := sourceHeader
	validatedSourceCut := UnknownCount
	if sourceCut.Known {
		n, err := SessionFormatCount(float64(sourceCut.Value), "Session inherited event count")
		if err != nil {
			return nil, err
		}
		validatedSourceCut = Count(n)
	}
	inheritedEventCount := validatedSourceCut
	var stages []compiledStage
	plan, err := c.plan(header.At("version"))
	if err != nil {
		return nil, err
	}
	for index, migration := range plan {
		targetHeader, err := c.advanceHeader(migration, header)
		if err != nil {
			return nil, err
		}
		kind := "transformed"
		if index == 0 {
			kind = "decoded"
		}
		stage, err := migration.CreateStage(MigrationStageInput{
			SourceHeader:              header,
			TargetHeader:              targetHeader,
			SourceInheritedEventCount: inheritedEventCount,
			SourceKind:                kind,
		})
		if err != nil {
			return nil, unsupportedRefusal(migration, err, "")
		}
		header = targetHeader
		stages = append(stages, compiledStage{migration: migration, stage: stage})
		inheritedEventCount = stage.HeaderInheritedEventCount()
	}
	return newCompiledStream(header, validatedSourceCut, stages, output), nil
}

func (c *compiledChain) MigrateHeader(source Header) (Header, error) {
	current, err := SnapshotSessionFormatHeader(source, "stored Session header")
	if err != nil {
		return nil, err
	}
	plan, err := c.plan(current.At("version"))
	if err != nil {
		return nil, err
	}
	for _, migration := range plan {
		if current, err = c.advanceHeader(migration, current); err != nil {
			return nil, err
		}
	}
	restored, err := c.restoreCurrentHeader(current)
	if err != nil {
		return nil, err
	}
	if current, err = SnapshotSessionFormatHeader(restored, "current Session header restoration"); err != nil {
		return nil, err
	}
	if HeaderVersion(current) != c.currentVersion {
		return nil, Errorf("current Session header restorer returned v%d; expected v%d", HeaderVersion(current), c.currentVersion)
	}
	return current, nil
}

func (c *compiledChain) advanceHeader(migration *Migration, source Header) (Header, error) {
	input, err := SnapshotSessionFormatHeader(source, migration.Name+" header input")
	if err != nil {
		return nil, unsupportedRefusal(migration, err, "Session header")
	}
	target, err := migration.MigrateHeader(input)
	if err != nil {
		return nil, unsupportedRefusal(migration, err, "Session header")
	}
	current, err := SnapshotSessionFormatHeader(target, migration.Name+" header output")
	if err != nil {
		return nil, err
	}
	if HeaderVersion(current) != migration.ToVersion {
		return nil, Errorf("%s header returned v%d; expected v%d", migration.Name, HeaderVersion(current), migration.ToVersion)
	}
	if err := migration.ValidateTargetHeader(current); err != nil {
		return nil, unsupportedRefusal(migration, err, "Session header")
	}
	return current, nil
}

type chainedMigrationContext struct {
	entry  compiledStage
	output MigrationContext
}

func (c *chainedMigrationContext) EmitEvent(event Event) error {
	if err := c.entry.stage.TransformEvent(event, c.output); err != nil {
		return unsupportedRefusal(c.entry.migration, err, "")
	}
	return nil
}

func (c *chainedMigrationContext) EmitRun(run EventRun) error {
	if err := c.entry.stage.TransformRun(run, c.output); err != nil {
		return unsupportedRefusal(c.entry.migration, err, "")
	}
	return nil
}

func (c *chainedMigrationContext) finish() (int, error) {
	targetCut, err := c.entry.stage.Finish(c.output)
	if err != nil {
		return 0, unsupportedRefusal(c.entry.migration, err, "")
	}
	if pre := c.entry.stage.HeaderInheritedEventCount(); pre.Known && pre.Value != targetCut {
		return 0, Errorf("%s changed its predeclared inherited cut", c.entry.migration.Name)
	}
	return targetCut, nil
}

type compiledStream struct {
	header                    Header
	sourceInheritedEventCount OptionalCount
	input                     MigrationContext
	stages                    []*chainedMigrationContext
}

func newCompiledStream(header Header, sourceCut OptionalCount, entries []compiledStage, output MigrationContext) *compiledStream {
	stages := make([]*chainedMigrationContext, len(entries))
	downstream := output
	for i := len(entries) - 1; i >= 0; i-- {
		ctx := &chainedMigrationContext{entry: entries[i], output: downstream}
		stages[i] = ctx
		downstream = ctx
	}
	return &compiledStream{header: header, sourceInheritedEventCount: sourceCut, input: downstream, stages: stages}
}

func (s *compiledStream) Header() Header              { return s.header }
func (s *compiledStream) EmitEvent(event Event) error { return s.input.EmitEvent(event) }
func (s *compiledStream) EmitRun(run EventRun) error  { return s.input.EmitRun(run) }

func (s *compiledStream) Finish() (int, error) {
	inherited := s.sourceInheritedEventCount
	for _, stage := range s.stages {
		n, err := stage.finish()
		if err != nil {
			return 0, err
		}
		inherited = Count(n)
	}
	return SessionFormatCount(inherited.AsValue(), "finished Session inherited event count")
}

// unsupportedRefusal wraps a stage failure as an unsupported migration refusal
// (`throwUnsupportedRefusal`). An empty subject means "Session".
func unsupportedRefusal(migration *Migration, err error, subject string) error {
	if _, direct := err.(*UnsupportedMigrationError); direct {
		return err
	}
	if subject == "" {
		subject = "Session"
	}
	return &UnsupportedMigrationError{
		Message: fmt.Sprintf("%s refuses this format v%d %s: %s", migration.Name, migration.FromVersion, subject, err.Error()),
		Cause:   err,
	}
}
