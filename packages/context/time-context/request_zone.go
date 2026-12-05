// Port of DSH src/request-zone.ts: browser-zone facts from committed or
// proposed user messages and model-facing policy text.

package timecontext

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	utiltime "github.com/zeokeel/zeokeel/packages/util/time"
)

// Browser-zone context kinds.
const (
	BrowserResolved = "resolved"
	BrowserMixed    = "mixed"
	BrowserMissing  = "missing"
)

// BrowserTimeZoneContext is the browser-zone facts for the messages selected
// while preparing a request: Kind is BrowserResolved with TimeZone,
// BrowserMixed with TimeZones, or BrowserMissing.
type BrowserTimeZoneContext struct {
	Kind      string
	TimeZone  string
	TimeZones []string
}

// TypeError is a JS `TypeError` refusal; Cause is the platform refusal when
// one was caught.
type TypeError struct {
	Message string
	Cause   error
}

func (e *TypeError) Error() string { return e.Message }

// ErrorName answers the JS constructor name.
func (e *TypeError) ErrorName() string { return "TypeError" }

// Unwrap answers the cause.
func (e *TypeError) Unwrap() error { return e.Cause }

// ReportedBrowserTimeZone reads the raw zone reported by a user source;
// validation belongs to request preparation. Only user sources with a string
// `clientTimeZone` contribute.
func ReportedBrowserTimeZone(message llm.Message) (string, bool) {
	source := message.Source
	if source.Kind != llm.SourceUser || source.Raw == nil {
		return "", false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(source.Raw, &fields) != nil {
		return "", false
	}
	raw, ok := fields["clientTimeZone"]
	if !ok {
		return "", false
	}
	var zone string
	if json.Unmarshal(raw, &zone) != nil {
		return "", false
	}
	return zone, true
}

// browserTimeZone validates a reported zone at request preparation,
// preserving the platform refusal.
func browserTimeZone(value string) (string, error) {
	resolved := utiltime.CanonicalizeTimeZone(value)
	if resolved.Kind == utiltime.KindAccepted {
		if resolved.TimeZone != value {
			return "", &TypeError{Message: "browser time zone must be canonical: " + jsonString(value)}
		}
		return value, nil
	}
	switch resolved.Reason {
	case utiltime.TimeZoneUnsupported:
		return "", &TypeError{Message: "browser time zone is unsupported: " + jsonString(value), Cause: resolved.Cause}
	case utiltime.TimeZoneBlank, utiltime.TimeZonePadded, utiltime.TimeZoneNotAreaLocation:
		return "", &TypeError{Message: "browser time zone must be canonical UTC or IANA Area/Location: " + jsonString(value)}
	default:
		return "", &TypeError{Message: "browser time zone must be canonical: " + jsonString(value)}
	}
}

// DeriveBrowserTimeZoneContext derives the unique, mixed, or missing browser
// zone for the selected request messages. enteredTimeZones are reported zones
// from committed messages, before the proposed messages. It answers a
// *TypeError when a user source carries an invalid or noncanonical zone.
func DeriveBrowserTimeZoneContext(messages []llm.Message, enteredTimeZones []string) (BrowserTimeZoneContext, error) {
	reported := slices.Clone(enteredTimeZones)
	for _, message := range messages {
		if zone, ok := ReportedBrowserTimeZone(message); ok {
			reported = append(reported, zone)
		}
	}
	zones := []string{}
	for _, value := range reported {
		zone, err := browserTimeZone(value)
		if err != nil {
			return BrowserTimeZoneContext{}, err
		}
		if !slices.Contains(zones, zone) {
			zones = append(zones, zone)
		}
	}
	// JS default sort compares UTF-16 code units; zone names are ASCII.
	slices.Sort(zones)
	switch len(zones) {
	case 0:
		return BrowserTimeZoneContext{Kind: BrowserMissing}, nil
	case 1:
		return BrowserTimeZoneContext{Kind: BrowserResolved, TimeZone: zones[0]}, nil
	default:
		return BrowserTimeZoneContext{Kind: BrowserMixed, TimeZones: zones}, nil
	}
}

// RenderBrowserTimeZoneContext renders the model instruction for one
// browser-zone context: one durable policy line.
func RenderBrowserTimeZoneContext(context BrowserTimeZoneContext) string {
	switch context.Kind {
	case BrowserResolved:
		return "Browser time zone for this request: " + context.TimeZone + ". " +
			"Interpret otherwise-unqualified dates and times in this zone."
	case BrowserMixed:
		return "Browser time zone for this request: mixed " + jsonValue(context.TimeZones) + ". " +
			"Ask the user to clarify otherwise-unqualified dates and times."
	default:
		return "Browser time zone for this request: unavailable. " +
			"Ask the user to clarify otherwise-unqualified dates and times."
	}
}

// jsonString is JSON.stringify of one string.
func jsonString(value string) string { return jsonValue(value) }

// jsonValue is JSON.stringify: no HTML escaping.
func jsonValue(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}
