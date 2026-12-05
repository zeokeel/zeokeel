// Port of DSH packages/session/session-format-v3-to-v4/src/system-message.ts.
//
// Native system-message fields checked before physical recovery can discard a row.

package sessionformatv3tov4

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

func systemRecord(value sf.Value, subject string) (*sf.Object, error) {
	o, ok := sf.AsObject(value)
	if !ok {
		return nil, sf.Errorf("format v4 %s requires an object", subject)
	}
	return o, nil
}

func systemString(value sf.Value, subject string, nonempty bool) error {
	s, ok := value.(string)
	if !ok || nonempty && s == "" {
		suffix := ""
		if nonempty {
			suffix = " with content"
		}
		return sf.Errorf("format v4 %s requires a string%s", subject, suffix)
	}
	return nil
}

func systemPositive(value sf.Value, subject string) error {
	n, err := sf.SessionFormatCount(value, subject)
	if err != nil {
		return err
	}
	if n == 0 {
		return sf.Errorf("format v4 %s must be positive", subject)
	}
	return nil
}

var systemImageMediaTypes = map[sf.Value]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

func systemImage(value sf.Value) error {
	attachment, err := systemRecord(value, "system image attachment")
	if err != nil {
		return err
	}
	if err := systemString(attachment.At("attachmentId"), "system image attachmentId", true); err != nil {
		return err
	}
	if mt, ok := attachment.At("mediaType").(string); !ok || !systemImageMediaTypes[mt] {
		return sf.Errorf("format v4 system image requires a supported mediaType")
	}
	if _, err := sf.SessionFormatCount(attachment.At("bytes"), "system image bytes"); err != nil {
		return err
	}
	if err := systemPositive(attachment.At("width"), "system image width"); err != nil {
		return err
	}
	if err := systemPositive(attachment.At("height"), "system image height"); err != nil {
		return err
	}
	if !sf.IsUndefined(attachment.At("name")) {
		if err := systemString(attachment.At("name"), "system image name", false); err != nil {
			return err
		}
	}
	if !sf.IsUndefined(attachment.At("originalDimensions")) {
		original, err := systemRecord(attachment.At("originalDimensions"), "system image originalDimensions")
		if err != nil {
			return err
		}
		if err := systemPositive(original.At("width"), "system image original width"); err != nil {
			return err
		}
		if err := systemPositive(original.At("height"), "system image original height"); err != nil {
			return err
		}
	}
	return nil
}

// AssertV4SystemMessageFields validates system fields independently of
// historical message representations; additional JSON fields are preserved.
func AssertV4SystemMessageFields(row sf.Value) error {
	r, ok := sf.AsObject(row)
	if !ok || r.At("type") != "system/message" {
		return nil
	}
	data, err := systemRecord(r.At("data"), "system/message data")
	if err != nil {
		return err
	}
	if err := systemPositive(data.At("turn"), "system/message turn"); err != nil {
		return err
	}
	if err := systemPositive(data.At("step"), "system/message step"); err != nil {
		return err
	}
	message, err := systemRecord(data.At("message"), "system message")
	if err != nil {
		return err
	}
	if err := systemString(message.At("id"), "system message id", true); err != nil {
		return err
	}
	if message.At("role") != "system" {
		return sf.Errorf("format v4 system message requires system role")
	}
	content, ok := sf.AsArray(message.At("content"))
	if !ok {
		return sf.Errorf("format v4 system message requires content array")
	}
	for _, value := range content {
		block, err := systemRecord(value, "system content block")
		if err != nil {
			return err
		}
		if err := systemString(block.At("type"), "system content type", true); err != nil {
			return err
		}
		switch block.At("type") {
		case "text", "reasoning":
			if err := systemString(block.At("text"), "system content text", false); err != nil {
				return err
			}
		case "tool-call":
			if err := systemString(block.At("id"), "system tool-call id", true); err != nil {
				return err
			}
			if err := systemString(block.At("name"), "system tool-call name", true); err != nil {
				return err
			}
			if err := systemString(block.At("arguments"), "system tool-call arguments", false); err != nil {
				return err
			}
		case "image":
			if err := systemImage(block.At("attachment")); err != nil {
				return err
			}
		case "tool-result":
			return sf.Errorf("format v4 system content rejects retired tool-result wrappers")
		default:
			// ContentBlockMap is merge-extensible; only known block fields are interpreted here.
		}
	}
	return nil
}
