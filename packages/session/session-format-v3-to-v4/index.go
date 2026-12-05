// Port of DSH packages/session/session-format-v3-to-v4/src/index.ts.
//
// Tool-role V3-to-V4 migration with native V4 framing and delivery validation.
// Exports: ReleasedV3SessionFormatCodec (re-export, deps.go), codec.go,
// migration.go, AssertReleasedV4Header / AssertReleasedV4Relationships /
// RestoreReleasedV4Artifact (validation.go), HistoricalChildCatalogSource
// (facts.go), and ReleasedV3EventTypes (extension_identities.go).

package sessionformatv3tov4
