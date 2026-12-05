// Port of DSH packages/experimental/deepseek-chat-import/src/format.ts.
//
// JSON validation for the DeepSeek chat export (`export_format_version: 3`).
//
// Only fields the importer reads are validated. Fragment types the importer
// does not map are accepted unchecked so later exporter additions do not
// reject otherwise importable conversations. DSH validates with zod; the
// checks here are the same, and the messages of the conversation-file issues
// follow zod 4's wording.

package deepseekchatimport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SupportedExportFormatVersion is the only `manifest.json` format version
// this importer reads.
const SupportedExportFormatVersion = 3

// ExportSessionIndexRow is one validated `chat_session_index.json` row, its
// times converted to epoch milliseconds so ordering never re-parses them.
type ExportSessionIndexRow struct {
	ID         string
	InsertedAt int64
	UpdatedAt  int64
}

// ExportFragmentEnvelope is one fragment before type-specific validation: its
// string `type` and the whole object.
type ExportFragmentEnvelope struct {
	Type   string
	Fields map[string]any
}

// ExportMessage is one validated message-tree node.
type ExportMessage struct {
	ID         int64
	ParentID   *int64
	Role       string
	Status     string
	InsertedAt string
	Fragments  []ExportFragmentEnvelope
}

// ExportSessionFile is one validated `chat_sessions/{id}.json`: one
// conversation and its complete message tree. CurrentMessageID nil means the
// field is absent or null; branch selection then falls back to the greatest
// message id.
type ExportSessionFile struct {
	ID               string
	Title            *string
	CurrentMessageID *int64
	InsertedAt       string
	Messages         []ExportMessage
}

// ExportSearchResult is one `TOOL_SEARCH` result.
type ExportSearchResult struct {
	URL         string
	Title       *string
	Snippet     *string
	PublishedAt *string
}

// ExportReadLinkResult is one `READ_LINK` result.
type ExportReadLinkResult struct {
	URL   *string
	Title *string
}

// ExportFileEntry is one `FILE` fragment entry.
type ExportFileEntry struct {
	ID       string
	FileName string
	// FileSize is the declared byte size shown on the synthetic file card; an
	// archive without it reports 0 bytes.
	FileSize   int64
	IsImage    bool
	ExportPath *string
}

// KnownFragment is a fragment type the importer maps, with its fields
// validated. Which fields are meaningful depends on Type.
type KnownFragment struct {
	Type string
	// Content of REQUEST, RESPONSE, THINK, TEMPLATE_RESPONSE, TIP.
	Content string
	// ElapsedSecs of THINK (nil when absent or null).
	ElapsedSecs *float64
	// Queries and SearchResults of TOOL_SEARCH.
	Queries       []string
	SearchResults []ExportSearchResult
	// LinkResults of READ_LINK.
	LinkResults []ExportReadLinkResult
	// Status of the tool fragments; HasStatus is false for a TOOL_SEARCH
	// without one.
	Status    string
	HasStatus bool
	// StageID of the tool fragments (nil when absent or null).
	StageID *int64
	// URL and Title of TOOL_OPEN.
	URL   *string
	Title *string
	// Files of FILE.
	Files []ExportFileEntry
}

// validator collects zod-style issue messages.
type validator struct{ issues []string }

func (v *validator) fail(message string) { v.issues = append(v.issues, message) }

// received is zod 4's parsed-type name of a JSON value.
func received(value any, present bool) string {
	if !present {
		return "undefined"
	}
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}

func (v *validator) invalidType(expected string, value any, present bool) {
	v.fail(fmt.Sprintf("Invalid input: expected %s, received %s", expected, received(value, present)))
}

// str validates a required string; minLength 1 adds zod's `.min(1)`.
func (v *validator) str(object map[string]any, key string, minLength int) (string, bool) {
	value, present := object[key]
	text, ok := value.(string)
	if !ok {
		v.invalidType("string", value, present)
		return "", false
	}
	if minLength > 0 && len(text) < minLength {
		v.fail(fmt.Sprintf("Too small: expected string to have >=%d characters", minLength))
		return "", false
	}
	return text, true
}

// nullableString validates `string | null`; optional also admits absence.
func (v *validator) nullableString(object map[string]any, key string, optional bool) (*string, bool) {
	value, present := object[key]
	if !present && optional {
		return nil, true
	}
	if present && value == nil {
		return nil, true
	}
	text, ok := value.(string)
	if !ok {
		v.invalidType("string", value, present)
		return nil, false
	}
	return &text, true
}

// safeInteger is zod 4's `.int()`: a number that is a safe integer.
func safeInteger(number float64) bool {
	return number == math.Trunc(number) && math.Abs(number) <= 1<<53-1
}

// integer validates `z.number().int()` with an optional `.nonnegative()`.
func (v *validator) integer(value any, present, nonnegative bool) (int64, bool) {
	number, ok := value.(float64)
	if !ok {
		v.invalidType("number", value, present)
		return 0, false
	}
	if !safeInteger(number) {
		v.fail("Invalid input: expected int, received number")
		return 0, false
	}
	if nonnegative && number < 0 {
		v.fail("Too small: expected number to be >=0")
		return 0, false
	}
	return int64(number), true
}

// nullableInteger validates `int().nonnegative?().nullable()` with optional
// absence.
func (v *validator) nullableInteger(object map[string]any, key string, nonnegative, optional bool) (*int64, bool) {
	value, present := object[key]
	if (!present && optional) || (present && value == nil) {
		return nil, true
	}
	number, ok := v.integer(value, present, nonnegative)
	if !ok {
		return nil, false
	}
	return &number, true
}

func (v *validator) object(value any, present bool) (map[string]any, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		v.invalidType("object", value, present)
	}
	return object, ok
}

func (v *validator) array(value any, present bool) ([]any, bool) {
	list, ok := value.([]any)
	if !ok {
		v.invalidType("array", value, present)
	}
	return list, ok
}

// parseJSON decodes one JSON file the way `JSON.parse(new
// TextDecoder().decode(bytes))` does: a leading byte order mark is dropped and
// a document that is not exactly one JSON value fails. ok is false for text
// that is not JSON.
func parseJSON(data []byte) (value any, ok bool) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); err == nil {
		return nil, false
	}
	// JSON.parse admits only JSON whitespace after the value.
	rest := data[decoder.InputOffset():]
	if len(bytes.Trim(rest, " \t\r\n")) != 0 {
		return nil, false
	}
	return value, true
}

// parseManifestVersion validates `manifest.json` (`{export_format_version:
// number}`) and reports its version.
func parseManifestVersion(value any) (float64, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return 0, false
	}
	version, ok := object["export_format_version"].(float64)
	return version, ok
}

// parseSessionIndex validates `chat_session_index.json`: one row per
// conversation, carrying the update order the import selects by. The index's
// title, pinned flag, and message count are not read and stay unvalidated.
func parseSessionIndex(value any) ([]ExportSessionIndexRow, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	rows := make([]ExportSessionIndexRow, 0, len(list))
	valid := true
	for _, item := range list {
		var v validator
		object, ok := v.object(item, true)
		if !ok {
			valid = false
			continue
		}
		id, idOK := v.str(object, "id", 1)
		inserted, insertedOK := exportTime(object, "inserted_at")
		updated, updatedOK := exportTime(object, "updated_at")
		if !idOK || !insertedOK || !updatedOK {
			valid = false
			continue
		}
		rows = append(rows, ExportSessionIndexRow{ID: id, InsertedAt: inserted, UpdatedAt: updated})
	}
	return rows, valid
}

func exportTime(object map[string]any, key string) (int64, bool) {
	text, ok := object[key].(string)
	if !ok {
		return 0, false
	}
	return ParseExportTime(text)
}

// parseSessionFile validates one conversation file and reports zod's issue
// messages when it fails.
func parseSessionFile(value any) (*ExportSessionFile, []string) {
	var v validator
	object, ok := v.object(value, true)
	if !ok {
		return nil, v.issues
	}
	file := &ExportSessionFile{}
	file.ID, _ = v.str(object, "id", 1)
	file.Title, _ = v.nullableString(object, "title", false)
	file.CurrentMessageID, _ = v.nullableInteger(object, "current_message_id", true, true)
	file.InsertedAt, _ = v.str(object, "inserted_at", 0)
	rawMessages, present := object["messages"]
	if list, ok := v.array(rawMessages, present); ok {
		for _, item := range list {
			if message, ok := v.message(item); ok {
				file.Messages = append(file.Messages, message)
			}
		}
	}
	if len(v.issues) > 0 {
		return nil, v.issues
	}
	return file, nil
}

func (v *validator) message(item any) (ExportMessage, bool) {
	before := len(v.issues)
	object, ok := v.object(item, true)
	if !ok {
		return ExportMessage{}, false
	}
	var message ExportMessage
	id, present := object["id"]
	message.ID, _ = v.integer(id, present, true)
	parent, present := object["parent_id"]
	if !present || parent != nil {
		if number, ok := v.integer(parent, present, true); ok {
			message.ParentID = &number
		}
	}
	role, present := object["role"]
	if text, ok := role.(string); ok && (text == "USER" || text == "ASSISTANT") {
		message.Role = text
	} else {
		v.fail(`Invalid option: expected one of "USER"|"ASSISTANT"`)
	}
	_ = present
	message.Status, _ = v.str(object, "status", 0)
	message.InsertedAt, _ = v.str(object, "inserted_at", 0)
	rawFragments, present := object["fragments"]
	if list, ok := v.array(rawFragments, present); ok {
		for _, raw := range list {
			fragment, ok := v.object(raw, true)
			if !ok {
				continue
			}
			kind, ok := v.str(fragment, "type", 0)
			if ok {
				message.Fragments = append(message.Fragments, ExportFragmentEnvelope{Type: kind, Fields: fragment})
			}
		}
	}
	return message, len(v.issues) == before
}

// knownFragmentTypes are the fragment types the importer maps.
var knownFragmentTypes = map[string]bool{
	"REQUEST": true, "RESPONSE": true, "THINK": true, "TEMPLATE_RESPONSE": true, "TOOL_SEARCH": true,
	"TOOL_OPEN": true, "TOOL_FIND": true, "READ_LINK": true, "TOOL_IMAGE_SEARCH": true,
	"PARTIAL_FILE_READ": true, "TIP": true, "FILE": true,
}

// errMalformedFragment reports a mapped fragment type that lacks a required
// field (DSH: the zod error).
type errMalformedFragment struct{ issues []string }

func (e *errMalformedFragment) Error() string { return strings.Join(e.issues, "; ") }

// ParseKnownFragment validates one fragment whose type the importer maps; it
// reports nil for a type the importer ignores and an error when a mapped
// fragment type lacks a required field.
func ParseKnownFragment(envelope ExportFragmentEnvelope) (*KnownFragment, error) {
	if !knownFragmentTypes[envelope.Type] {
		return nil, nil
	}
	var v validator
	fields := envelope.Fields
	fragment := &KnownFragment{Type: envelope.Type}
	switch envelope.Type {
	case "REQUEST", "RESPONSE", "TEMPLATE_RESPONSE", "TIP":
		fragment.Content, _ = v.str(fields, "content", 0)
	case "THINK":
		fragment.Content, _ = v.str(fields, "content", 0)
		value, present := fields["elapsed_secs"]
		if present && value != nil {
			number, ok := value.(float64)
			switch {
			case !ok:
				v.invalidType("number", value, present)
			case number < 0:
				v.fail("Too small: expected number to be >=0")
			default:
				fragment.ElapsedSecs = &number
			}
		}
	case "TOOL_SEARCH":
		value, present := fields["queries"]
		if list, ok := v.array(value, present); ok {
			for _, item := range list {
				if text, ok := item.(string); ok {
					fragment.Queries = append(fragment.Queries, text)
				} else {
					v.invalidType("string", item, true)
				}
			}
		}
		value, present = fields["results"]
		if list, ok := v.array(value, present); ok {
			for _, item := range list {
				result, ok := v.object(item, true)
				if !ok {
					continue
				}
				var entry ExportSearchResult
				entry.URL, _ = v.str(result, "url", 0)
				entry.Title, _ = v.nullableString(result, "title", true)
				entry.Snippet, _ = v.nullableString(result, "snippet", true)
				entry.PublishedAt, _ = v.nullableString(result, "published_at", true)
				fragment.SearchResults = append(fragment.SearchResults, entry)
			}
		}
		if _, present := fields["status"]; present {
			fragment.Status, fragment.HasStatus = v.str(fields, "status", 0)
		}
		fragment.StageID, _ = v.nullableInteger(fields, "stage_id", false, true)
	case "TOOL_OPEN":
		fragment.Status, fragment.HasStatus = v.str(fields, "status", 0)
		fragment.URL, _ = v.nullableString(fields, "url", false)
		fragment.Title, _ = v.nullableString(fields, "title", true)
		fragment.StageID, _ = v.nullableInteger(fields, "stage_id", false, true)
	case "TOOL_FIND":
		fragment.Status, fragment.HasStatus = v.str(fields, "status", 0)
		if _, present := fields["pattern"]; present {
			_, _ = v.str(fields, "pattern", 0)
		}
		fragment.StageID, _ = v.nullableInteger(fields, "stage_id", false, true)
	case "READ_LINK":
		value, present := fields["results"]
		if list, ok := v.array(value, present); ok {
			for _, item := range list {
				result, ok := v.object(item, true)
				if !ok {
					continue
				}
				var entry ExportReadLinkResult
				entry.URL, _ = v.nullableString(result, "url", true)
				entry.Title, _ = v.nullableString(result, "title", true)
				fragment.LinkResults = append(fragment.LinkResults, entry)
			}
		}
	case "TOOL_IMAGE_SEARCH":
		fragment.Status, fragment.HasStatus = v.str(fields, "status", 0)
		value, present := fields["results"]
		_, _ = v.array(value, present)
		fragment.StageID, _ = v.nullableInteger(fields, "stage_id", false, true)
	case "PARTIAL_FILE_READ":
		value, present := fields["ratio"]
		if _, ok := value.(float64); !ok {
			v.invalidType("number", value, present)
		}
	case "FILE":
		value, present := fields["files"]
		if list, ok := v.array(value, present); ok {
			for _, item := range list {
				if entry, ok := v.fileEntry(item); ok {
					fragment.Files = append(fragment.Files, entry)
				}
			}
		}
	}
	if len(v.issues) > 0 {
		return nil, &errMalformedFragment{v.issues}
	}
	return fragment, nil
}

func (v *validator) fileEntry(item any) (ExportFileEntry, bool) {
	before := len(v.issues)
	object, ok := v.object(item, true)
	if !ok {
		return ExportFileEntry{}, false
	}
	var entry ExportFileEntry
	entry.ID, _ = v.str(object, "id", 0)
	entry.FileName, _ = v.str(object, "file_name", 0)
	if value, present := object["file_size"]; present {
		entry.FileSize, _ = v.integer(value, present, true)
	}
	image, present := object["is_image"]
	if flag, ok := image.(bool); ok {
		entry.IsImage = flag
	} else {
		v.invalidType("boolean", image, present)
	}
	entry.ExportPath, _ = v.nullableString(object, "export_path", false)
	return entry, len(v.issues) == before
}

// isoDate is the ECMAScript date time string format Date.parse reads first.
var isoDate = regexp.MustCompile(`^([+-]\d{6}|\d{4})(?:-(\d{2})(?:-(\d{2}))?)?(?:T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|[+-]\d{2}:\d{2})?)?$`)

// ParseExportTime parses an export timestamp, an RFC 3339 UTC string with
// 0, 3, 6, or 9 fractional digits, as `Date.parse` does, and reports epoch
// milliseconds; ok is false when the text is not a valid timestamp or lies
// before the epoch.
func ParseExportTime(value string) (int64, bool) {
	ms, ok := dateParse(value)
	if !ok || ms < 0 || ms > 1<<53-1 {
		return 0, false
	}
	return ms, true
}

// dateParse is the ECMAScript date time string format of `Date.parse`: a
// date-only form is UTC, a date-time form without an offset is local time,
// and the fraction keeps millisecond precision.
func dateParse(value string) (int64, bool) {
	match := isoDate.FindStringSubmatch(value)
	if match == nil || match[1] == "-000000" {
		return 0, false
	}
	number := func(text string, fallback int) int {
		if text == "" {
			return fallback
		}
		parsed, _ := strconv.Atoi(text)
		return parsed
	}
	year := number(strings.TrimPrefix(match[1], "+"), 0)
	month, day := number(match[2], 1), number(match[3], 1)
	hour, minute, second := number(match[4], 0), number(match[5], 0), number(match[6], 0)
	millisecond := 0
	if fraction := match[7]; fraction != "" {
		millisecond = number((fraction + "00")[:3], 0)
	}
	if month < 1 || month > 12 || day < 1 || day > 31 || minute > 59 || second > 59 {
		return 0, false
	}
	if hour > 24 || (hour == 24 && (minute != 0 || second != 0 || millisecond != 0)) {
		return 0, false
	}
	location := time.UTC
	dateTime := match[4] != ""
	if zone := match[8]; zone != "" && zone != "Z" {
		offset := (number(zone[1:3], 0)*60 + number(zone[4:6], 0)) * 60
		if zone[0] == '-' {
			offset = -offset
		}
		location = time.FixedZone("", offset)
	} else if dateTime && zone == "" {
		location = time.Local
	}
	at := time.Date(year, time.Month(month), day, hour, minute, second, millisecond*int(time.Millisecond), location)
	ms := at.UnixMilli()
	if math.Abs(float64(ms)) > 8.64e15 {
		return 0, false
	}
	return ms, true
}
