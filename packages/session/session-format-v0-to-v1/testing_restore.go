// Port of DSH packages/session/session-format-v0-to-v1/src/testing/restore.ts.

package sessionformatv0tov1

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

type unusedEncoder struct{}

func (unusedEncoder) EncodeHeader(header sf.Header, _ int) (*sf.Object, error) { return header, nil }
func (unusedEncoder) EncodeEvent(event sf.Event) (*sf.Object, error)           { return event, nil }

var testingCatalog = func() sf.Catalog {
	c, err := sf.CreateSessionFormatCatalog(sf.CatalogOptions{
		ChainOptions: sf.ChainOptions{
			CurrentVersion: 1,
			Migrations:     []*sf.Migration{SessionFormatV0ToV1},
			RestoreCurrentHeader: func(header sf.Header) (sf.Header, error) {
				if err := AssertReleasedV1Header(header); err != nil {
					return nil, err
				}
				return header, nil
			},
		},
		Codecs:         []sf.Codec{ReleasedV0SessionFormatCodec, ReleasedV1SessionFormatCodec},
		CurrentEncoder: unusedEncoder{},
		RestoreCurrent: func(artifact *sf.Artifact) (*sf.Artifact, error) {
			if err := AssertReleasedV1Artifact(artifact); err != nil {
				return nil, err
			}
			return artifact, nil
		},
		RestoreTransformedCurrent: func(artifact *sf.Artifact) (*sf.Artifact, error) {
			if err := AssertReleasedV1MigrationSource(artifact); err != nil {
				return nil, err
			}
			return artifact, nil
		},
	})
	if err != nil {
		panic(err)
	}
	return c
}()

func testingRestore(header sf.Value, rows []sf.Value, recovery sf.Recovery, validation sf.Validation) (*sf.Artifact, error) {
	if recovery == "" {
		recovery = sf.RecoveryStrict
	}
	current, err := testingCatalog.CreateRestore(header, sf.RestoreOptions{Recovery: recovery, Validation: validation})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := current.DecodeRow(row); err != nil {
			return nil, err
		}
	}
	return current.Finish()
}

// RestoreV0ToV1 restores released v0 rows through the production decoder and
// v0-to-v1 stage (recovery "" means strict).
func RestoreV0ToV1(header sf.Value, rows []sf.Value, recovery sf.Recovery) (*sf.Artifact, error) {
	return testingRestore(header, rows, recovery, sf.ValidationTransformed)
}

// RestoreV1 restores released v1 rows through the production decoder and current collector.
func RestoreV1(header sf.Value, rows []sf.Value, recovery sf.Recovery) (*sf.Artifact, error) {
	return testingRestore(header, rows, recovery, sf.ValidationCurrent)
}
