// Go-only: the pieces of @opentelemetry/sdk-logs and
// @opentelemetry/otlp-transformer (JsonLogsSerializer) that this package uses.
// No OTel Go SDK is a dependency, so the log record model, severity names, and
// the OTLP/HTTP JSON request encoding are written here, matching the JS
// serializer's output: hrTimes as decimal nanosecond strings, integral numbers
// as `intValue` numbers, other numbers as `doubleValue`, undefined fields
// omitted.

package otel

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
)

// SeverityNumber is the OTel log severity (`@opentelemetry/api-logs`).
type SeverityNumber int

// Severity numbers (SeverityNumber enum).
const (
	SeverityUnspecified SeverityNumber = 0
	SeverityTrace       SeverityNumber = 1
	SeverityDebug       SeverityNumber = 5
	SeverityInfo        SeverityNumber = 9
	SeverityWarn        SeverityNumber = 13
	SeverityError       SeverityNumber = 17
	SeverityFatal       SeverityNumber = 21
)

// String is the enum member name (`SeverityNumber[n]`): INFO, INFO2, ...
func (s SeverityNumber) String() string {
	if s <= 0 || s > 24 {
		return "UNSPECIFIED"
	}
	names := [...]string{"TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL"}
	base := names[(s-1)/4]
	if offset := (s - 1) % 4; offset > 0 {
		return base + strconv.Itoa(int(offset)+1)
	}
	return base
}

// Attribute is one ordered attribute (JS object key order is preserved).
type Attribute struct {
	Key   string
	Value any
}

// Attributes is an ordered attribute map. Values are string, bool, integer
// and float kinds, []byte, []any, map[string]any, or nested Attributes
// (rendered as kvlistValue).
type Attributes []Attribute

// with returns a copy with key set: an existing key keeps its position (JS
// object spread semantics), a new key is appended.
func (a Attributes) with(key string, value any) Attributes {
	out := make(Attributes, len(a), len(a)+1)
	copy(out, a)
	for i := range out {
		if out[i].Key == key {
			out[i].Value = value
			return out
		}
	}
	return append(out, Attribute{Key: key, Value: value})
}

// Scope is an instrumentation scope.
type Scope struct {
	Name    string
	Version string
}

// resource is the OTLP resource shared by one channel's records.
type resource struct {
	attributes Attributes
}

// LogRecord is one emitted log record (SDK ReadableLogRecord).
type LogRecord struct {
	EventName        string
	Body             any
	TimeUnixNano     int64
	ObservedUnixNano int64
	SeverityNumber   SeverityNumber
	SeverityText     string
	Attributes       Attributes

	resource *resource
	scope    Scope
}

// msToNanos converts Unix milliseconds (possibly fractional) to nanoseconds.
func msToNanos(ms float64) int64 {
	whole := math.Floor(ms)
	return int64(whole)*1_000_000 + int64(math.Round((ms-whole)*1_000_000))
}

// serializeRequest is the request serializer (test seam for
// JsonLogsSerializer.serializeRequest).
var serializeRequest = serializeLogsRequest

// serializeLogsRequest encodes records as one OTLP ExportLogsServiceRequest
// JSON body, grouped by resource then scope in first-seen order.
func serializeLogsRequest(records []*LogRecord) ([]byte, error) {
	type scopeGroup struct {
		scope   Scope
		records []*LogRecord
	}
	type resourceGroup struct {
		resource *resource
		scopes   []*scopeGroup
	}
	var groups []*resourceGroup
	for _, record := range records {
		var group *resourceGroup
		for _, candidate := range groups {
			if candidate.resource == record.resource {
				group = candidate
				break
			}
		}
		if group == nil {
			group = &resourceGroup{resource: record.resource}
			groups = append(groups, group)
		}
		var scope *scopeGroup
		for _, candidate := range group.scopes {
			if candidate.scope == record.scope {
				scope = candidate
				break
			}
		}
		if scope == nil {
			scope = &scopeGroup{scope: record.scope}
			group.scopes = append(group.scopes, scope)
		}
		scope.records = append(scope.records, record)
	}
	var buf bytes.Buffer
	buf.WriteString(`{"resourceLogs":[`)
	for i, group := range groups {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(`{"resource":{"attributes":`)
		var attributes Attributes
		if group.resource != nil {
			attributes = group.resource.attributes
		}
		if err := writeAttributes(&buf, attributes); err != nil {
			return nil, err
		}
		buf.WriteString(`,"droppedAttributesCount":0},"scopeLogs":[`)
		for j, scope := range group.scopes {
			if j > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(`{"scope":{"name":`)
			writeString(&buf, scope.scope.Name)
			if scope.scope.Version != "" {
				buf.WriteString(`,"version":`)
				writeString(&buf, scope.scope.Version)
			}
			buf.WriteString(`},"logRecords":[`)
			for k, record := range scope.records {
				if k > 0 {
					buf.WriteByte(',')
				}
				if err := writeLogRecord(&buf, record); err != nil {
					return nil, err
				}
			}
			buf.WriteString(`]}`)
		}
		buf.WriteString(`]}`)
	}
	buf.WriteString(`]}`)
	return buf.Bytes(), nil
}

func writeLogRecord(buf *bytes.Buffer, record *LogRecord) error {
	buf.WriteString(`{"timeUnixNano":"`)
	buf.WriteString(strconv.FormatInt(record.TimeUnixNano, 10))
	buf.WriteString(`","observedTimeUnixNano":"`)
	buf.WriteString(strconv.FormatInt(record.ObservedUnixNano, 10))
	buf.WriteString(`","severityNumber":`)
	buf.WriteString(strconv.Itoa(int(record.SeverityNumber)))
	if record.SeverityText != "" {
		buf.WriteString(`,"severityText":`)
		writeString(buf, record.SeverityText)
	}
	buf.WriteString(`,"body":`)
	if err := writeAnyValue(buf, record.Body); err != nil {
		return err
	}
	if record.EventName != "" {
		buf.WriteString(`,"eventName":`)
		writeString(buf, record.EventName)
	}
	buf.WriteString(`,"attributes":`)
	if err := writeAttributes(buf, record.Attributes); err != nil {
		return err
	}
	buf.WriteString(`,"droppedAttributesCount":0}`)
	return nil
}

func writeAttributes(buf *bytes.Buffer, attributes Attributes) error {
	buf.WriteByte('[')
	for i, attribute := range attributes {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(`{"key":`)
		writeString(buf, attribute.Key)
		buf.WriteString(`,"value":`)
		if err := writeAnyValue(buf, attribute.Value); err != nil {
			return err
		}
		buf.WriteByte('}')
	}
	buf.WriteByte(']')
	return nil
}

// errNonFinite is the serialization failure of a NaN or infinite number.
var errNonFinite = errors.New("otel: attribute number is not finite")

// writeAnyValue renders one OTLP AnyValue (otlp-transformer toAnyValue).
func writeAnyValue(buf *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case nil:
		buf.WriteString(`{}`)
	case string:
		buf.WriteString(`{"stringValue":`)
		writeString(buf, v)
		buf.WriteByte('}')
	case bool:
		buf.WriteString(`{"boolValue":` + strconv.FormatBool(v) + `}`)
	case int:
		buf.WriteString(`{"intValue":` + strconv.Itoa(v) + `}`)
	case int32:
		buf.WriteString(`{"intValue":` + strconv.FormatInt(int64(v), 10) + `}`)
	case int64:
		buf.WriteString(`{"intValue":` + strconv.FormatInt(v, 10) + `}`)
	case uint32:
		buf.WriteString(`{"intValue":` + strconv.FormatUint(uint64(v), 10) + `}`)
	case uint64:
		buf.WriteString(`{"intValue":` + strconv.FormatUint(v, 10) + `}`)
	case float32:
		return writeAnyValue(buf, float64(v))
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return errNonFinite
		}
		if v == math.Trunc(v) && math.Abs(v) < 1e21 {
			buf.WriteString(`{"intValue":` + strconv.FormatFloat(v, 'f', -1, 64) + `}`)
		} else {
			buf.WriteString(`{"doubleValue":` + strconv.FormatFloat(v, 'g', -1, 64) + `}`)
		}
	case []byte:
		buf.WriteString(`{"bytesValue":"` + base64.StdEncoding.EncodeToString(v) + `"}`)
	case []any:
		buf.WriteString(`{"arrayValue":{"values":[`)
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeAnyValue(buf, item); err != nil {
				return err
			}
		}
		buf.WriteString(`]}}`)
	case Attributes:
		buf.WriteString(`{"kvlistValue":{"values":`)
		if err := writeAttributes(buf, v); err != nil {
			return err
		}
		buf.WriteString(`}}`)
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		ordered := make(Attributes, len(keys))
		for i, key := range keys {
			ordered[i] = Attribute{Key: key, Value: v[key]}
		}
		return writeAnyValue(buf, ordered)
	default:
		return errors.New("otel: unsupported attribute value type")
	}
	return nil
}

// writeString writes s as a JSON string (no HTML escaping, as JSON.stringify).
func writeString(buf *bytes.Buffer, s string) {
	text, _ := marshalJSON(s)
	buf.Write(text)
}

// marshalJSON encodes value like JSON.stringify: no HTML escaping, no
// trailing newline.
func marshalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}
