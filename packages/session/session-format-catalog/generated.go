// Port of DSH packages/session/session-format-catalog/src/generated.ts
// (GENERATED in DSH by scripts/gen-session-format-catalog.ts; ported by hand).

package sessionformatcatalog

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
	v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
	v2 "github.com/zeokeel/zeokeel/packages/session/session-format-v2-to-v3"
	v3 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

// SessionFormatCatalogOptions is the static assembly shared by current reads
// and parent-specific historical restoration.
var SessionFormatCatalogOptions = sf.CatalogOptions{
	ChainOptions: sf.ChainOptions{
		CurrentVersion: 4,
		Migrations: []*sf.Migration{
			v0.SessionFormatV0ToV1,
			v1.SessionFormatV1ToV2,
			v2.SessionFormatV2ToV3,
			v3.SessionFormatV3ToV4,
		},
		RestoreCurrentHeader: func(header sf.Header) (sf.Header, error) {
			if err := v3.AssertReleasedV4Header(header); err != nil {
				return nil, err
			}
			if err := ValidateInstalledCurrentSessionHeader(header); err != nil {
				return nil, err
			}
			return header, nil
		},
	},
	Codecs: []sf.Codec{
		v0.ReleasedV0SessionFormatCodec,
		v0.ReleasedV1SessionFormatCodec,
		v1.ReleasedV2SessionFormatCodec,
		v2.ReleasedV3SessionFormatCodec,
		v3.ReleasedV4SessionFormatCodec,
	},
	CurrentEncoder: v3.ReleasedV4SessionFormatCodec,
	RestoreCurrent: func(artifact *sf.Artifact) (*sf.Artifact, error) {
		restored, err := v3.RestoreReleasedV4Artifact(artifact, session.KnownSessionEventTypes)
		if err != nil {
			return nil, err
		}
		if err := ValidateInstalledCurrentSessionArtifact(restored); err != nil {
			return nil, err
		}
		return restored, nil
	},
	RestoreTransformedCurrent: func(artifact *sf.Artifact) (*sf.Artifact, error) {
		return v3.RestoreReleasedV4Artifact(artifact, session.KnownSessionEventTypes)
	},
}

// SessionFormatCatalog is the physical codec dispatch and complete adjacent
// chain, independent of mounted plugins.
var SessionFormatCatalog = mustCatalog(SessionFormatCatalogOptions)

func mustCatalog(options sf.CatalogOptions) sf.Catalog {
	catalog, err := sf.CreateSessionFormatCatalog(options)
	if err != nil {
		panic(err)
	}
	return catalog
}
