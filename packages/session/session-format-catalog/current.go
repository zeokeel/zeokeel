// Port of DSH packages/session/session-format-catalog/src/current.ts.

package sessionformatcatalog

import (
	"fmt"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// SessionFormatVersion is @deepseek-ai/dsh-session SESSION_FORMAT_VERSION.
const SessionFormatVersion = session.SessionFormatVersion

// SessionLogValidator is @deepseek-ai/dsh-session validateSessionLog in
// 'detached' mode: header, events, inherited-event offset and message
// projections (nil for a header-only check). Its error is surfaced unchanged.
type SessionLogValidator func(header sf.Header, events []sf.Event, offset int, projections []SessionMessageProjection) error

// ValidateSessionLog is the installed Session validator
// (session.ValidateSessionLogValues). Tests may replace it.
var ValidateSessionLog SessionLogValidator = installedValidateSessionLog

func installedValidateSessionLog(header sf.Header, events []sf.Event, offset int, projections []SessionMessageProjection) error {
	values := make([]sf.Value, len(events))
	for i, event := range events {
		values[i] = event
	}
	count := session.SessionLogOffset(offset)
	return session.ValidateSessionLogValues(header, values, &count, session.SeedDetached, projections)
}

func versionSkew(version sf.Value) error {
	return fmt.Errorf("installed Session format is v%d, got v%s", SessionFormatVersion, sf.Stringify(version))
}

// ValidateInstalledCurrentSessionHeader validates current logical metadata
// through the installed Session package.
func ValidateInstalledCurrentSessionHeader(header sf.Header) error {
	if !sf.StrictEqual(header.At("version"), SessionFormatVersion) {
		return versionSkew(header.At("version"))
	}
	if ValidateSessionLog == nil {
		return nil
	}
	return ValidateSessionLog(header, []sf.Event{}, 0, nil)
}

// ValidateInstalledCurrentSessionArtifact validates current header, event
// envelopes, messages, surface operations and seed cut through the installed
// Session package.
func ValidateInstalledCurrentSessionArtifact(artifact *sf.Artifact) error {
	if !sf.StrictEqual(artifact.Header.At("version"), SessionFormatVersion) {
		return versionSkew(artifact.Header.At("version"))
	}
	if ValidateSessionLog == nil {
		return nil
	}
	return ValidateSessionLog(artifact.Header, artifact.Events, artifact.InheritedEventCount, CurrentSessionMessageProjections)
}
