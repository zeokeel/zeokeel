// Port of DSH packages/test-support/llm-replay/src/index.ts (fixture half):
// projected-session parsing, deterministic envelope completion, and the
// build-static format catalog migration.

package llmreplay

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionformatcatalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
)

// packedChunkRowTypes are the physical rows carrying one event per chunk.
var packedChunkRowTypes = map[string]bool{
	"text-chunks": true, "reasoning-chunks": true, "tool-call-chunks": true,
}

// parsedSessionFixture is one migrated projected artifact.
type parsedSessionFixture struct {
	id                  string
	createdAt           float64
	inheritedEventCount int
	events              []session.SessionEvent
	artifact            *sf.Artifact
	sourceHeader        *sf.Object
}

// ParseSessionLog parses a projected session `.jsonl` buffer into current
// events: the first non-empty line is the physical header, body rows either
// all carry complete persistence envelopes or all omit them, and projected
// rows receive deterministic dense sequences and zero timestamps.
func ParseSessionLog(text string) ([]session.SessionEvent, error) {
	parsed, err := parseSessionFixture(text)
	if err != nil {
		return nil, err
	}
	return parsed.events, nil
}

// ParseSessionHeader reads replay identity, ordering, and fork-seed facts from
// the JSONL header (the complete artifact is validated and migrated).
func ParseSessionHeader(text string) (id string, createdAt float64, inheritedEventCount int, err error) {
	parsed, err := parseSessionFixture(text)
	if err != nil {
		return "", 0, 0, err
	}
	return parsed.id, parsed.createdAt, parsed.inheritedEventCount, nil
}

// PrepareSessionSnapshotFixtureForComparison converts one persisted or
// projected snapshot fixture to the current physical format in memory for
// expected-output comparison. Projected cwd and request-tool tokens remain
// tokens; the input string and source file remain unchanged.
func PrepareSessionSnapshotFixtureForComparison(text string) (string, error) {
	parsed, err := parseSessionFixture(text)
	if err != nil {
		return "", err
	}
	return encodeCurrentSessionSnapshotFixture(text, parsed)
}

// parseSessionFixture parses, completes, decodes, and migrates one projected
// snapshot artifact without writing its source.
func parseSessionFixture(text string) (*parsedSessionFixture, error) {
	var (
		headerLineNumber int
		sourceHeader     *sf.Object
		restore          sf.Restore
		rowLines         []int
		eventLines       []int
		bodyKind         string
		nextSeq          int
	)
	lines := splitLines(text)
	for index, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lineNumber := index + 1
		value, err := sf.ParseJSON([]byte(line))
		if err != nil {
			return nil, fmt.Errorf("session snapshot line %d contains invalid JSON", lineNumber)
		}
		record, ok := value.(*sf.Object)
		if !ok || record == nil {
			return nil, fmt.Errorf("session snapshot line %d must be a JSON object", lineNumber)
		}
		if restore == nil {
			headerLineNumber = lineNumber
			sourceHeader = record
			normalized := normalizeProjectedHeader(record)
			catalog, catalogErr := sessionformatcatalog.CreateSessionFormatCatalogWithChildren(nil)
			if catalogErr != nil {
				return nil, fixtureFormatError(catalogErr, lineNumber, nil, nil, -1)
			}
			created, err := catalog.CreateRestore(normalized, sf.RestoreOptions{
				Recovery: sf.RecoveryStrict, Validation: sf.ValidationCurrent,
			})
			if err != nil {
				return nil, fixtureFormatError(err, lineNumber, nil, nil, -1)
			}
			restore = created
			continue
		}
		normalizedRecord := normalizeProjectedRow(record)
		packed := packedChunkRowTypes[stringOf(normalizedRecord.At("type"))]
		seqKey, timeKey := "seq", "time"
		if packed {
			seqKey, timeKey = "seq0", "time0"
		}
		hasSeq := normalizedRecord.Has(seqKey)
		hasTime := normalizedRecord.Has(timeKey)
		if hasSeq != hasTime {
			return nil, fmt.Errorf("session snapshot line %d must contain both %s and %s, or neither", lineNumber, seqKey, timeKey)
		}
		currentKind := "projected"
		if hasSeq {
			currentKind = "complete"
		}
		if bodyKind != "" && currentKind != bodyKind {
			return nil, fmt.Errorf("session snapshot line %d cannot mix projected and complete body rows", lineNumber)
		}
		bodyKind = currentKind
		if currentKind == "projected" {
			normalizedRecord.Set(seqKey, float64(nextSeq))
			normalizedRecord.Set(timeKey, float64(0))
		}
		cardinality := physicalRowCardinality(normalizedRecord)
		rowLines = append(rowLines, lineNumber)
		for count := 0; count < cardinality; count++ {
			eventLines = append(eventLines, lineNumber)
		}
		nextSeq += cardinality
		if err := restore.DecodeRow(normalizedRecord); err != nil {
			return nil, fixtureFormatError(err, headerLineNumber, rowLines, eventLines, len(rowLines)-1)
		}
	}
	if restore == nil || sourceHeader == nil || headerLineNumber == 0 {
		return nil, errors.New("session snapshot must start with a session header")
	}
	artifact, err := restore.Finish()
	if err != nil {
		return nil, fixtureFormatError(err, headerLineNumber, rowLines, eventLines, -1)
	}
	parsed, err := parsedSessionFixtureFrom(artifact, sourceHeader)
	if err != nil {
		return nil, fixtureFormatError(err, headerLineNumber, rowLines, eventLines, -1)
	}
	return parsed, nil
}

// parsedSessionFixtureFrom materializes the common replay view from a migrated
// artifact.
func parsedSessionFixtureFrom(artifact *sf.Artifact, sourceHeader *sf.Object) (*parsedSessionFixture, error) {
	if artifact == nil || artifact.Header == nil {
		return nil, errors.New("session snapshot artifact has no header")
	}
	events := make([]session.SessionEvent, len(artifact.Events))
	for index, value := range artifact.Events {
		event, err := session.EventFromValue(value)
		if err != nil {
			return nil, err
		}
		events[index] = event
	}
	return &parsedSessionFixture{
		id:                  sf.HeaderID(artifact.Header),
		createdAt:           numberOrZero(artifact.Header.At("createdAt")),
		inheritedEventCount: artifact.InheritedEventCount,
		events:              events,
		artifact:            artifact,
		sourceHeader:        sourceHeader,
	}, nil
}

// cwdToken matches a projected cwd token at the start of a path.
var cwdToken = regexp.MustCompile(`^\{\{cwd\}\}(?:/|$)`)

// normalizeProjectedHeader materializes fixture-only header omissions and
// tokens before physical validation.
func normalizeProjectedHeader(header *sf.Object) *sf.Object {
	normalized := header.With()
	if numberOrZero(header.At("version")) == 0 && !header.Has("delegationDepth") {
		normalized.Set("delegationDepth", float64(0))
	}
	if cwd, ok := header.At("cwd").(string); ok && cwdToken.MatchString(cwd) {
		normalized.Set("cwd", strings.Replace(cwd, "{{cwd}}", "/dsh-snapshot-cwd", 1))
	}
	return normalized
}

// normalizeProjectedRow omits exact request-tool sidecar tokens and
// materializes projected tool names for validation.
func normalizeProjectedRow(source *sf.Object) *sf.Object {
	record := source.With()
	if stringOf(record.At("type")) != "request/header" {
		return record
	}
	data, ok := record.At("data").(*sf.Object)
	if !ok || data == nil {
		return record
	}
	header, ok := data.At("header").(*sf.Object)
	if !ok || header == nil {
		return record
	}
	tools := header.At("tools")
	normalizedHeader := header.With()
	switch {
	case stringOf(tools) == "{{tools}}":
		normalizedHeader.Delete("tools")
	case isToolNameList(tools):
		names := toStrings(tools)
		replaced := make([]sf.Value, 0, len(names))
		for _, name := range names {
			replaced = append(replaced, sf.NewObject(
				"name", name, "description", "", "parameters", sf.NewObject(),
			))
		}
		normalizedHeader.Set("tools", replaced)
	default:
		return record
	}
	normalizedData := data.With()
	normalizedData.Set("header", normalizedHeader)
	record.Set("data", normalizedData)
	return record
}

// isToolNameList reports a non-empty list of non-empty strings.
func isToolNameList(value sf.Value) bool {
	list, ok := value.([]sf.Value)
	if !ok || len(list) == 0 {
		return false
	}
	for _, item := range list {
		name, ok := item.(string)
		if !ok || name == "" {
			return false
		}
	}
	return true
}

// toStrings projects a string list.
func toStrings(value sf.Value) []string {
	list, _ := value.([]sf.Value)
	out := make([]string, 0, len(list))
	for _, item := range list {
		text, _ := item.(string)
		out = append(out, text)
	}
	return out
}

// physicalRowCardinality returns how many logical events one physical row
// contributes for deterministic seq completion.
func physicalRowCardinality(row *sf.Object) int {
	rowType := stringOf(row.At("type"))
	if !packedChunkRowTypes[rowType] {
		return 1
	}
	data, ok := row.At("data").(*sf.Object)
	if !ok || data == nil {
		return 1
	}
	key := "texts"
	if rowType == "tool-call-chunks" {
		key = "args"
	}
	if list, ok := data.At(key).([]sf.Value); ok && len(list) > 0 {
		return len(list)
	}
	return 1
}

// fixtureFormatError attaches the nearest physical source line while
// preserving the unsupported-migration classification.
func fixtureFormatError(err error, headerLine int, rowLines, eventLines []int, physicalRow int) error {
	detail := err.Error()
	line := headerLine
	switch {
	case physicalRow >= 0 && physicalRow < len(rowLines):
		line = rowLines[physicalRow]
	case rowLines != nil:
		if storedRow := releasedRowLine(detail); storedRow >= 0 {
			if storedRow < len(rowLines) {
				line = rowLines[storedRow]
			}
		} else if eventIndex := sessionEventIndex(detail); eventIndex >= 0 {
			if eventIndex < len(eventLines) {
				line = eventLines[eventIndex]
			}
		}
	}
	message := fmt.Sprintf("session snapshot line %d: %s", line, detail)
	if sf.IsUnsupportedMigration(err) {
		return &sessionformatcatalog.SessionFormatUnsupportedMigrationError{Message: message, Cause: err}
	}
	return errors.New(message)
}

// releasedRowPattern matches the released-format row index in a decode error.
var releasedRowPattern = regexp.MustCompile(`^released Session row (\d+)`)

// eventIndexPatterns match the event or seq index in a decode error.
var eventIndexPatterns = []*regexp.Regexp{
	regexp.MustCompile(`Session event (\d+)`),
	regexp.MustCompile(` at seq (\d+)`),
	regexp.MustCompile(`inherited Session cut (\d+)`),
}

// releasedRowLine extracts a released-format row index.
func releasedRowLine(detail string) int {
	match := releasedRowPattern.FindStringSubmatch(detail)
	if match == nil {
		return -1
	}
	var index int
	if _, err := fmt.Sscanf(match[1], "%d", &index); err != nil {
		return -1
	}
	return index
}

// sessionEventIndex extracts an event index.
func sessionEventIndex(detail string) int {
	for _, pattern := range eventIndexPatterns {
		match := pattern.FindStringSubmatch(detail)
		if match == nil {
			continue
		}
		var index int
		if _, err := fmt.Sscanf(match[1], "%d", &index); err != nil {
			return -1
		}
		return index
	}
	return -1
}

// encodeCurrentSessionSnapshotFixture encodes one migrated fixture while
// retaining projected cwd and request-tool tokens.
func encodeCurrentSessionSnapshotFixture(text string, parsed *parsedSessionFixture) (string, error) {
	catalog, err := sessionformatcatalog.CreateSessionFormatCatalogWithChildren(nil)
	if err != nil {
		return "", err
	}
	header, err := catalog.EncodeCurrentHeader(parsed.artifact.Header, parsed.artifact.InheritedEventCount)
	if err != nil {
		return "", err
	}
	headerObject := header.With()
	if cwd, ok := parsed.sourceHeader.At("cwd").(string); ok && cwdToken.MatchString(cwd) {
		headerObject.Set("cwd", cwd)
	}
	// Collect the source request rows in order (skipping the header line).
	sourceRequests := make([]*sf.Object, 0)
	seenHeader := false
	for _, line := range splitLines(text) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !seenHeader {
			seenHeader = true
			continue
		}
		value, err := sf.ParseJSON([]byte(line))
		if err != nil {
			return "", err
		}
		if object, ok := value.(*sf.Object); ok && stringOf(object.At("type")) == "request/header" {
			sourceRequests = append(sourceRequests, object)
		}
	}
	requestIndex := 0
	encoded := make([]string, 0, len(parsed.artifact.Events)+1)
	headerBytes, err := json.Marshal(headerObject)
	if err != nil {
		return "", err
	}
	encoded = append(encoded, string(headerBytes))
	for _, event := range parsed.artifact.Events {
		object, err := catalog.EncodeCurrentEvent(event)
		if err != nil {
			return "", err
		}
		if stringOf(object.At("type")) != "request/header" {
			raw, err := json.Marshal(object)
			if err != nil {
				return "", err
			}
			encoded = append(encoded, string(raw))
			continue
		}
		var source *sf.Object
		if requestIndex < len(sourceRequests) {
			source = sourceRequests[requestIndex]
		}
		requestIndex++
		raw, err := json.Marshal(restoreProjectedRequestHeader(object, source))
		if err != nil {
			return "", err
		}
		encoded = append(encoded, string(raw))
	}
	output := strings.Join(encoded, "\n")
	if strings.HasSuffix(text, "\n") {
		output += "\n"
	}
	return output, nil
}

// restoreProjectedRequestHeader restores fixture tokens materialized only to
// satisfy released-format validation.
func restoreProjectedRequestHeader(target, source *sf.Object) *sf.Object {
	if source == nil || target == nil {
		return target
	}
	sourceData, ok := source.At("data").(*sf.Object)
	if !ok || sourceData == nil {
		return target
	}
	sourceHeader, ok := sourceData.At("header").(*sf.Object)
	if !ok || sourceHeader == nil {
		return target
	}
	if stringOf(sourceHeader.At("tools")) != "{{tools}}" {
		return target
	}
	targetData, ok := target.At("data").(*sf.Object)
	if !ok || targetData == nil {
		return target
	}
	targetHeader, _ := targetData.At("header").(*sf.Object)
	restoredHeader := targetHeader.With()
	restoredHeader.Set("tools", "{{tools}}")
	restoredData := targetData.With()
	restoredData.Set("header", restoredHeader)
	restored := target.With()
	restored.Set("data", restoredData)
	return restored
}

// splitLines splits on CRLF or LF, matching DSH's `text.split(/\r?\n/)`.
func splitLines(text string) []string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Split(normalized, "\n")
}

// stringOf returns a string value or "".
func stringOf(value sf.Value) string {
	text, _ := value.(string)
	return text
}

// numberOrZero returns a numeric value or 0.
func numberOrZero(value sf.Value) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0
		}
		return parsed
	case int:
		return float64(typed)
	}
	return 0
}
