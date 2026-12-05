// Port of DSH packages/session/session-persistence-jsonl/src/catalog-migration.ts.
//
// Collects the explicit subagent-child catalog facts a historical parent
// migration needs, with physical witnesses so publication can refuse a child
// that changed meanwhile.

package sessionpersistencejsonl

import (
	"context"
	"path/filepath"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	catalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
	v3tov4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

type catalogSource struct {
	header session.SessionHeader
	path   string
}

type catalogFailure struct {
	path string
	err  error
}

type preparedCatalogFacts struct {
	facts     []sf.Value
	failures  []catalogFailure
	witnesses []catalogWitness
}

type catalogWitness struct {
	path     string
	identity JsonlPhysicalIdentity
}

func (p *preparedCatalogFacts) validate() error {
	for _, witness := range p.witnesses {
		current, err := statIdentity(witness.path)
		if err != nil {
			return err
		}
		if current != witness.identity {
			return &JsonlGenerationSourceChangedError{Path: witness.path}
		}
	}
	return nil
}

func optionalString(v string) sf.Value {
	if v == "" {
		return sf.Undefined
	}
	return v
}

func prepareCatalogFacts(ctx context.Context, parentID session.SessionID, sources []catalogSource, compression JsonlCompression) (*preparedCatalogFacts, error) {
	out := &preparedCatalogFacts{}
	for _, source := range sources {
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		version, ok := ParseGenerationLogFilename(filepath.Base(source.path), compression)
		if !ok {
			return nil, sf.Unsupportedf("unrecognized historical child generation %s", source.path)
		}
		identity, err := statIdentity(source.path)
		if err != nil {
			return nil, err
		}
		witness := len(out.witnesses)
		out.witnesses = append(out.witnesses, catalogWitness{path: source.path, identity: identity})
		unavailable := sf.NewObject(
			"childId", string(source.header.ID),
			"childCreatedAt", float64(source.header.CreatedAt),
			"descriptorCount", float64(0),
			"descriptor", nil,
			"sourcePath", source.path,
		)
		restoreCatalog := catalog.SessionFormatCatalog
		if version <= 3 {
			restoreCatalog = catalog.HistoricalSessionFormatCatalog
		}
		artifact, restoredIdentity, err := ReadDecodedJsonlSource(ctx, source.path, version, compression, func(header *sf.Object) (sf.Restore, error) {
			return restoreCatalog.CreateRestore(header, sf.RestoreOptions{Recovery: sf.RecoveryRecoverable, Validation: sf.ValidationCurrent})
		})
		if err != nil {
			if ctxErr(ctx) != nil {
				return nil, ctx.Err()
			}
			out.failures = append(out.failures, catalogFailure{path: source.path, err: err})
			out.facts = append(out.facts, unavailable)
			continue
		}
		out.witnesses[witness].identity = restoredIdentity
		header := artifact.Header
		expected := source.header
		depth := 0
		if expected.DelegationDepth != nil {
			depth = *expected.DelegationDepth
		}
		createdAt, _ := sf.AsNumber(header.At("createdAt"))
		if sf.HeaderID(header) != string(expected.ID) || int64(createdAt) != expected.CreatedAt ||
			header.At("parentSession") != string(parentID) || header.At("origin") != "subagent" ||
			!sf.StrictEqual(header.At("cwd"), optionalString(expected.Cwd)) ||
			header.At("isSeeded") != expected.IsSeeded ||
			!sf.StrictEqual(header.At("delegationDepth"), float64(depth)) ||
			!sf.StrictEqual(header.At("agentPreset"), optionalString(expected.AgentPreset)) {
			return nil, &JsonlGenerationSourceChangedError{Path: source.path}
		}
		fact, err := v3tov4.HistoricalChildCatalogSource(artifact)
		if err != nil {
			out.failures = append(out.failures, catalogFailure{path: source.path, err: err})
			out.facts = append(out.facts, unavailable)
			continue
		}
		out.facts = append(out.facts, fact.With("sourcePath", source.path))
	}
	return out, nil
}
