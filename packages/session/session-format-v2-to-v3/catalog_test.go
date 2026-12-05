// Port of DSH packages/session/session-format-v2-to-v3/tests/catalog.ts.
//
// Fixed V0–V3 composition for released-edge tests, independent of the current writer.

package sessionformatv2tov3

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
	v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
)

// newV3Catalog composes the released V0–V3 chain restoring against known.
func newV3Catalog(known map[string]bool) sf.Catalog {
	restore := func(artifact *sf.Artifact) (*sf.Artifact, error) {
		return RestoreReleasedV3Artifact(artifact, known)
	}
	catalog, err := sf.CreateSessionFormatCatalog(sf.CatalogOptions{
		ChainOptions: sf.ChainOptions{
			CurrentVersion: 3,
			Migrations:     []*sf.Migration{v0.SessionFormatV0ToV1, v1.SessionFormatV1ToV2, SessionFormatV2ToV3},
			RestoreCurrentHeader: func(header sf.Header) (sf.Header, error) {
				if err := AssertReleasedV3Header(header); err != nil {
					return nil, err
				}
				return header, nil
			},
		},
		Codecs: []sf.Codec{
			v0.ReleasedV0SessionFormatCodec, v0.ReleasedV1SessionFormatCodec, v1.ReleasedV2SessionFormatCodec,
			ReleasedV3SessionFormatCodec,
		},
		CurrentEncoder:            ReleasedV3SessionFormatCodec,
		RestoreCurrent:            restore,
		RestoreTransformedCurrent: restore,
	})
	if err != nil {
		panic(err)
	}
	return catalog
}

// v3Catalog restores the released V3 result through its complete predecessor chain.
var v3Catalog = newV3Catalog(knownSessionEventTypes)

// emptyKnownCatalog is the specs' locally composed catalog restoring with `new Set()`.
var emptyKnownCatalog = newV3Catalog(map[string]bool{})
