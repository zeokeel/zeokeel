// Port of DSH packages/session/session-format/src/catalog.ts.

package sessionformat

import "fmt"

// CreateSessionFormatCatalog compiles a build-static physical codec and
// adjacent migration catalog.
func CreateSessionFormatCatalog(options CatalogOptions) (Catalog, error) {
	chain, err := newCompiledChain(options.ChainOptions)
	if err != nil {
		return nil, err
	}
	codecs := map[int]Codec{}
	order := []int{}
	for _, codec := range options.Codecs {
		version, err := SessionFormatVersion(float64(codec.Version()), "Session format codec version")
		if err != nil {
			return nil, err
		}
		if _, dup := codecs[version]; dup {
			return nil, Errorf("Session format codec v%d is duplicated", version)
		}
		codecs[version] = codec
		order = append(order, version)
	}
	for version := 0; version <= chain.currentVersion; version++ {
		if _, ok := codecs[version]; !ok {
			return nil, Errorf("Session format codec v%d is missing", version)
		}
	}
	if len(codecs) != chain.currentVersion+1 {
		invalid := 0
		for _, v := range order {
			if v > chain.currentVersion {
				invalid = v
				break
			}
		}
		return nil, Errorf("Session format codec v%d is newer than current v%d", invalid, chain.currentVersion)
	}
	return &catalog{chain: chain, codecs: codecs, options: options}, nil
}

type catalog struct {
	chain   *compiledChain
	codecs  map[int]Codec
	options CatalogOptions
}

func (c *catalog) CurrentVersion() int { return c.chain.currentVersion }

func (c *catalog) ReadHeader(headerValue Value) HeaderReadResult {
	current := c.chain.currentVersion
	storedVersion, err := InspectSessionFormatVersion(headerValue)
	if err != nil {
		return malformed(current, err, -1)
	}
	if storedVersion > current {
		return HeaderReadResult{
			Status: HeaderUnsupported, StoredVersion: storedVersion, HasStoredVersion: true, TargetVersion: current,
			Reason: fmt.Sprintf("stored Session uses newer format v%d; this build writes v%d", storedVersion, current),
		}
	}
	codec, ok := c.codecs[storedVersion]
	if !ok {
		return HeaderReadResult{
			Status: HeaderUnsupported, StoredVersion: storedVersion, HasStoredVersion: true, TargetVersion: current,
			Reason: fmt.Sprintf("this build has no Session format codec for v%d", storedVersion),
		}
	}
	header, err := func() (Header, error) {
		decodedHeader, err := codec.DecodeHeader(headerValue)
		if err != nil {
			return nil, err
		}
		decoded, err := SnapshotSessionFormatHeader(decodedHeader, fmt.Sprintf("format v%d header", storedVersion))
		if err != nil {
			return nil, err
		}
		return c.chain.MigrateHeader(decoded)
	}()
	if err != nil {
		if _, ok := err.(*UnsupportedMigrationError); ok {
			return HeaderReadResult{
				Status: HeaderUnsupported, StoredVersion: storedVersion, HasStoredVersion: true, TargetVersion: current,
				Reason: err.Error(),
			}
		}
		return malformed(current, err, storedVersion)
	}
	status := HeaderMigrationRequired
	if storedVersion == current {
		status = HeaderCurrent
	}
	return HeaderReadResult{Status: status, StoredVersion: storedVersion, HasStoredVersion: true, TargetVersion: current, Header: header}
}

func (c *catalog) artifactCodec(headerValue Value) (int, Codec, error) {
	storedVersion, err := InspectSessionFormatVersion(headerValue)
	if err != nil {
		return 0, nil, err
	}
	if storedVersion > c.chain.currentVersion {
		return 0, nil, Unsupportedf("stored Session uses newer format v%d; this build writes v%d", storedVersion, c.chain.currentVersion)
	}
	codec, ok := c.codecs[storedVersion]
	if !ok {
		return 0, nil, Unsupportedf("this build has no Session format codec for v%d", storedVersion)
	}
	return storedVersion, codec, nil
}

func (c *catalog) EncodeCurrentHeader(header Header, inheritedEventCount int) (*Object, error) {
	v, err := InspectSessionFormatVersion(header)
	if err != nil {
		return nil, err
	}
	if v != c.chain.currentVersion {
		return nil, Errorf("encodeCurrent requires Session format v%d", c.chain.currentVersion)
	}
	encoded, err := c.options.CurrentEncoder.EncodeHeader(header, inheritedEventCount)
	if err != nil {
		return nil, err
	}
	ev, err := InspectSessionFormatVersion(encoded)
	if err != nil {
		return nil, err
	}
	if ev != c.chain.currentVersion {
		return nil, Errorf("current Session codec returned a non-current header")
	}
	return encoded, nil
}

func (c *catalog) EncodeCurrentEvent(event Event) (*Object, error) {
	return c.options.CurrentEncoder.EncodeEvent(event)
}

func (c *catalog) CreateRestore(headerValue Value, restoreOptions RestoreOptions) (Restore, error) {
	storedVersion, codec, err := c.artifactCodec(headerValue)
	if err != nil {
		return nil, err
	}
	decoder, err := codec.CreateDecoder(headerValue, restoreOptions.Recovery)
	if err != nil {
		return nil, err
	}
	sourceCut := decoder.HeaderInheritedEventCount()
	if storedVersion == c.chain.currentVersion {
		restorer := identityArtifact
		if restoreOptions.Validation == ValidationCurrent {
			restorer = c.options.RestoreCurrent
		}
		return &currentRestore{
			decoder: decoder, sourceInheritedEventCount: sourceCut, restoreArtifact: restorer,
			currentVersion: c.chain.currentVersion, collector: &EventCollector{},
		}, nil
	}
	collector := &EventCollector{}
	migration, err := c.chain.CreateStream(decoder.Header(), sourceCut, collector)
	if err != nil {
		return nil, err
	}
	restorer := c.options.RestoreTransformedCurrent
	if restoreOptions.Validation == ValidationCurrent {
		restorer = c.options.RestoreCurrent
	}
	return &migratingRestore{
		decoder: decoder, sourceInheritedEventCount: sourceCut, migration: migration, collector: collector,
		restoreArtifact: restorer, validation: restoreOptions.Validation,
		sourceVersion: storedVersion, currentVersion: c.chain.currentVersion,
	}, nil
}

type currentRestore struct {
	decoder                   ArtifactDecoder
	sourceInheritedEventCount OptionalCount
	restoreArtifact           func(*Artifact) (*Artifact, error)
	currentVersion            int
	collector                 *EventCollector
}

func (r *currentRestore) Header() Header { return r.decoder.Header() }

func (r *currentRestore) DecodeRow(rowValue Value) error {
	return r.decoder.DecodeRow(rowValue, r.collector)
}

func (r *currentRestore) Finish() (*Artifact, error) {
	inherited, err := finishDecoder(r.decoder, r.collector, r.sourceInheritedEventCount)
	if err != nil {
		return nil, err
	}
	restored, err := r.restoreArtifact(&Artifact{Header: r.decoder.Header(), InheritedEventCount: inherited, Events: r.collector.Values})
	if err != nil {
		return nil, err
	}
	return restoreCurrentVersion(restored, r.currentVersion)
}

type migratingRestore struct {
	decoder                   ArtifactDecoder
	sourceInheritedEventCount OptionalCount
	migration                 MigrationStream
	collector                 *EventCollector
	restoreArtifact           func(*Artifact) (*Artifact, error)
	validation                Validation
	sourceVersion             int
	currentVersion            int
}

func (r *migratingRestore) Header() Header { return r.migration.Header() }

func (r *migratingRestore) DecodeRow(rowValue Value) error {
	return r.decoder.DecodeRow(rowValue, r)
}

// EmitEvent forwards a decoded event into the migration stream.
func (r *migratingRestore) EmitEvent(event Event) error { return r.migration.EmitEvent(event) }

// EmitRun forwards a decoded run into the migration stream.
func (r *migratingRestore) EmitRun(run EventRun) error { return r.migration.EmitRun(run) }

func (r *migratingRestore) Finish() (*Artifact, error) {
	if _, err := finishDecoder(r.decoder, r, r.sourceInheritedEventCount); err != nil {
		return nil, err
	}
	inherited, err := r.migration.Finish()
	if err != nil {
		return nil, err
	}
	artifact := &Artifact{Header: r.migration.Header(), InheritedEventCount: inherited, Events: r.collector.Values}
	restored, err := r.restoreArtifact(artifact)
	if err != nil {
		if r.validation == ValidationCurrent {
			return nil, err
		}
		if _, ok := err.(*UnsupportedMigrationError); ok {
			return nil, err
		}
		return nil, &UnsupportedMigrationError{
			Message: fmt.Sprintf("Session migration from v%d to v%d refuses the transformed artifact: %s", r.sourceVersion, r.currentVersion, err.Error()),
			Cause:   err,
		}
	}
	return restoreCurrentVersion(restored, r.currentVersion)
}

func finishDecoder(decoder ArtifactDecoder, context MigrationContext, sourceInheritedEventCount OptionalCount) (int, error) {
	inherited, err := decoder.Finish(context)
	if err != nil {
		return 0, err
	}
	if sourceInheritedEventCount.Known && inherited != sourceInheritedEventCount.Value {
		return 0, Errorf("streaming decoder changed its predeclared inherited cut")
	}
	return inherited, nil
}

func restoreCurrentVersion(artifact *Artifact, currentVersion int) (*Artifact, error) {
	if HeaderVersion(artifact.Header) != currentVersion {
		return nil, Errorf("current Session restorer returned v%s; expected v%d", Stringify(artifact.Header.At("version")), currentVersion)
	}
	return artifact, nil
}

func identityArtifact(artifact *Artifact) (*Artifact, error) { return artifact, nil }

func malformed(targetVersion int, err error, storedVersion int) HeaderReadResult {
	return HeaderReadResult{
		Status: HeaderMalformed, StoredVersion: max(storedVersion, 0), HasStoredVersion: storedVersion >= 0,
		TargetVersion: targetVersion, Reason: err.Error(),
	}
}
