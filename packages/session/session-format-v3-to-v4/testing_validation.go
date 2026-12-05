// Port of DSH packages/session/session-format-v3-to-v4/src/testing/validation.ts.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

// AssertReleasedV4Artifact validates an artifact through the native codec
// without vocabulary-aware restoration.
func AssertReleasedV4Artifact(artifact *sf.Artifact) error {
	codec := ReleasedV4SessionFormatCodec
	headerRecord, err := codec.EncodeHeader(artifact.Header, artifact.InheritedEventCount)
	if err != nil {
		return err
	}
	decoder, err := codec.CreateDecoder(headerRecord, sf.RecoveryStrict)
	if err != nil {
		return err
	}
	output := &sf.EventCollector{}
	for _, event := range artifact.Events {
		row, err := codec.EncodeEvent(event)
		if err != nil {
			return err
		}
		if err := decoder.DecodeRow(row, output); err != nil {
			return err
		}
	}
	_, err = decoder.Finish(output)
	return err
}
