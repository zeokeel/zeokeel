// Port of DSH packages/session/session-format-catalog/src/historical.ts.

package sessionformatcatalog

import (
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v0 "github.com/zeokeel/zeokeel/packages/session/session-format-v0-to-v1"
	v1 "github.com/zeokeel/zeokeel/packages/session/session-format-v1-to-v2"
	v2 "github.com/zeokeel/zeokeel/packages/session/session-format-v2-to-v3"
	v3 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
)

func restoreHistoricalV3(artifact *sf.Artifact) (*sf.Artifact, error) {
	return v2.RestoreReleasedV3Artifact(artifact, v3.ReleasedV3EventTypes)
}

// HistoricalSessionFormatCatalog decodes V0–V3 for historical child identity;
// it never publishes or completes parent catalogs.
var HistoricalSessionFormatCatalog = mustCatalog(sf.CatalogOptions{
	ChainOptions: sf.ChainOptions{
		CurrentVersion: 3,
		Migrations:     []*sf.Migration{v0.SessionFormatV0ToV1, v1.SessionFormatV1ToV2, v2.SessionFormatV2ToV3},
		RestoreCurrentHeader: func(header sf.Header) (sf.Header, error) {
			if err := v2.AssertReleasedV3Header(header); err != nil {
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
	},
	CurrentEncoder:            v2.ReleasedV3SessionFormatCodec,
	RestoreCurrent:            restoreHistoricalV3,
	RestoreTransformedCurrent: restoreHistoricalV3,
})
