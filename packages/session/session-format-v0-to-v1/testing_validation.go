// Port of DSH packages/session/session-format-v0-to-v1/src/testing/validation.ts.

package sessionformatv0tov1

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

var releasedV0EventTypeSet = func() map[string]bool {
	out := map[string]bool{}
	for k := range ReleasedV0EventDispositions {
		out[k] = true
	}
	return out
}()

// AssertReleasedV0SourceArtifact validates one decoded released-v0 source artifact in tests.
func AssertReleasedV0SourceArtifact(artifact *sf.Artifact) error {
	if err := AssertReleasedSessionFormatHeader(artifact.Header, 0); err != nil {
		return err
	}
	return AssertReleasedArtifactCoordinates(artifact, true, releasedV0EventTypeSet, false, true)
}

// AssertNormalizedReleasedV0Artifact validates normalized v0 output before the identity header bump in tests.
func AssertNormalizedReleasedV0Artifact(artifact *sf.Artifact) error {
	if err := AssertReleasedSessionFormatHeader(artifact.Header, 0); err != nil {
		return err
	}
	if err := AssertReleasedArtifactCoordinates(artifact, false, releasedV0EventTypeSet, false, true); err != nil {
		return err
	}
	for _, event := range artifact.Events {
		if err := AssertReleasedEventPayload(event, 0); err != nil {
			return err
		}
	}
	return AssertReleasedArtifactRelationships(artifact, ReleasedRelationshipExtensions{LegacyInterruptedTurnRestart: true})
}

// AssertReleasedV1MigrationSource validates v1 input accepted by the v1-to-v2 migration in tests.
func AssertReleasedV1MigrationSource(artifact *sf.Artifact) error {
	return assertReleasedV1(artifact, ReleasedRelationshipExtensions{LegacyInterruptedTurnRestart: true})
}

// AssertReleasedV1Artifact validates the exact released-v1 logical artifact in tests.
func AssertReleasedV1Artifact(artifact *sf.Artifact) error {
	return assertReleasedV1(artifact, ReleasedRelationshipExtensions{})
}

func assertReleasedV1(artifact *sf.Artifact, extensions ReleasedRelationshipExtensions) error {
	if err := AssertReleasedSessionFormatHeader(artifact.Header, 1); err != nil {
		return err
	}
	if err := AssertReleasedArtifactCoordinates(artifact, false, releasedV0EventTypeSet, false, true); err != nil {
		return err
	}
	for _, event := range artifact.Events {
		if _, ok := ReleasedV0EventDispositions[sf.EventType(event)]; ok {
			if err := AssertReleasedEventPayload(event, 1); err != nil {
				return err
			}
		}
	}
	return AssertReleasedArtifactRelationships(artifact, extensions)
}

// AssertReleasedV1PhysicalArtifact validates released-v1 physical decoding
// without interpreting event vocabulary in tests.
func AssertReleasedV1PhysicalArtifact(artifact *sf.Artifact) error {
	if err := AssertReleasedSessionFormatHeader(artifact.Header, 1); err != nil {
		return err
	}
	return AssertReleasedArtifactCoordinates(artifact, false, nil, true, false)
}
