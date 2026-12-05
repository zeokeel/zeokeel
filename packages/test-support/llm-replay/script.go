// Port of DSH packages/test-support/llm-replay/src/index.ts (script half):
// per-call replay entries, derivation from recorded Session events, the
// override sidecar, and scripted placeholder resolution.

package llmreplay

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// eventCompactionSummary is the `compaction/summary` Session event type
// (DSH @deepseek-ai/dsh-compaction EventSummary); it is inlined so this test
// support package does not depend on the compaction product package.
const eventCompactionSummary = "compaction/summary"

// Replay entry kinds.
const (
	// EntryChunks is a recorded successful stream.
	EntryChunks = "chunks"
	// EntryThrow replays prefix chunks then fails with the recorded error.
	EntryThrow = "throw"
	// EntryHang stalls until cancellation.
	EntryHang = "hang"
)

// ReplayEntry is one recorded model call. Throw may replay prefix chunks
// before failing; hang models cancellation.
type ReplayEntry struct {
	Kind string
	// Chunks are the recorded stream chunks.
	Chunks []llm.StreamChunk
	// Message and Code describe a throw entry's failure.
	Message string
	Code    string
	// Accepted is whether a throw reached the adapter's post-2xx commit
	// point (nil = derive from the chunk count).
	Accepted *bool
	// ReadyFile is a marker a hang entry writes before waiting for
	// cancellation.
	ReadyFile string
}

// ReplayModelConfig is one model exposed by a replay-only provider catalog.
type ReplayModelConfig struct {
	ID                  string
	Name                string
	Description         string
	ContextWindow       *int
	InputModalities     []llm.ModelModality
	DefaultMaxTokens    *int
	ImageRequestTokens  *int
	ReasoningEfforts    []string
	DefaultReasoningEff string
	SystemPromptUpdate  string
	ToolUpdate          string
	Badge               *llm.LlmModelBadge
}

// ReplayProviderConfig is one provider route exposed by the replay adapter.
type ReplayProviderConfig struct {
	ID          string
	Name        string
	Models      []ReplayModelConfig
	RetryPolicy map[string]any
}

// ReplayConfig is the resolved plugin configuration.
type ReplayConfig struct {
	// File is the selected PRIMARY fixture (`session.jsonl` for v0 or
	// `session.vN.jsonl` for vN).
	File string
	// OverrideFile is the optional sidecar for the primary session.
	OverrideFile string
	// ChildFiles are the recorded child-session logs of a nested scenario.
	ChildFiles []string
	// Providers is the optional replay-only provider catalog; empty selects
	// the catch-all `llm/stream` waterfall.
	Providers []ReplayProviderConfig
	// PaceMs is an optional per-chunk pacing delay in milliseconds.
	PaceMs int
}

// SessionScript is one recorded session's calls plus the ordering facts.
type SessionScript struct {
	// RecordedID is the recorded session id (diagnostics only).
	RecordedID string
	// CreatedAt is the deterministic ordering key (parent < child).
	CreatedAt float64
	// Entries are the per-call replay entries in recorded call order.
	Entries []ReplayEntry
	// Primary marks the parent session (breaks a createdAt tie).
	Primary bool
}

// DeriveReplayScript reconstructs the per-model-call replay script from one
// recorded session log: one `chunks` entry per Assistant settlement, plus one
// canonical successful stream for each `compaction/summary` explicitly marked
// as a local LLM-stream call.
func DeriveReplayScript(events []session.SessionEvent) ([]ReplayEntry, error) {
	script := make([]ReplayEntry, 0, len(events))
	closeCall := func(key string, chunks []llm.StreamChunk) error {
		if len(chunks) == 0 {
			return nil
		}
		if chunks[len(chunks)-1].Type != llm.ChunkFinish {
			return fmt.Errorf(
				"llm-replay: model call %s ended without a finish chunk (a thrown stream); "+
					"this scenario needs a replay.override.json sidecar", key)
		}
		script = append(script, ReplayEntry{Kind: EntryChunks, Chunks: chunks})
		return nil
	}
	for _, event := range events {
		switch event.Type {
		case eventCompactionSummary:
			fields, err := decodeCompactionReplayFields(event)
			if err != nil {
				return nil, err
			}
			if !fields.llmStreamCall {
				continue
			}
			if !fields.hasRawOutput {
				return nil, errors.New("llm-replay: compaction/summary marks an LLM stream call without rawOutput")
			}
			chunks := make([]llm.StreamChunk, 0, len(fields.rawOutput)*2+2)
			for index, block := range fields.rawOutput {
				chunks = append(chunks, llm.BlockStartChunk(index, block.Type))
				chunks = append(chunks, llm.BlockEndChunk(index, block))
			}
			if fields.usage != nil {
				chunks = append(chunks, llm.UsageChunk(*fields.usage))
			}
			chunks = append(chunks, llm.FinishChunk(llm.FinishReason{Kind: llm.FinishStop}, nil))
			script = append(script, ReplayEntry{Kind: EntryChunks, Chunks: chunks})
		case session.EventAssistantMessage, session.EventAssistantAttempt:
			stream, err := decodeAssistantStream(event)
			if err != nil {
				return nil, err
			}
			records, err := llm.ExpandAssistantStream(stream)
			if err != nil {
				return nil, err
			}
			chunks := make([]llm.StreamChunk, 0, len(records))
			for _, record := range records {
				chunks = append(chunks, record.Chunk)
			}
			turn, step := assistantTurnStep(event)
			if err := closeCall(fmt.Sprintf("%d/%d", turn, step), chunks); err != nil {
				return nil, err
			}
		}
	}
	return script, nil
}

// compactionReplayFields is the replay-relevant slice of a
// `compaction/summary` payload.
type compactionReplayFields struct {
	llmStreamCall bool
	hasRawOutput  bool
	rawOutput     []llm.ContentBlock
	usage         *llm.TokenUsage
}

// decodeCompactionReplayFields reads the marked local compaction call fields.
func decodeCompactionReplayFields(event session.SessionEvent) (compactionReplayFields, error) {
	object, err := valueObject(event)
	if err != nil {
		return compactionReplayFields{}, err
	}
	fields := compactionReplayFields{llmStreamCall: object.At("llmStreamCall") == true}
	if raw, ok := object.Get("rawOutput"); ok {
		fields.hasRawOutput = true
		encoded, err := json.Marshal(raw)
		if err != nil {
			return compactionReplayFields{}, err
		}
		if err := json.Unmarshal(encoded, &fields.rawOutput); err != nil {
			return compactionReplayFields{}, err
		}
	}
	if raw, ok := object.Get("usage"); ok {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return compactionReplayFields{}, err
		}
		var usage llm.TokenUsage
		if err := json.Unmarshal(encoded, &usage); err != nil {
			return compactionReplayFields{}, err
		}
		fields.usage = &usage
	}
	return fields, nil
}

// decodeAssistantStream reads one Assistant event's embedded stream.
func decodeAssistantStream(event session.SessionEvent) ([]llm.AssistantStreamRecord, error) {
	object, err := valueObject(event)
	if err != nil {
		return nil, err
	}
	raw, ok := object.Get("stream")
	if !ok {
		return nil, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var stream []llm.AssistantStreamRecord
	if err := json.Unmarshal(encoded, &stream); err != nil {
		return nil, err
	}
	return stream, nil
}

// assistantTurnStep reads an Assistant event's turn and step.
func assistantTurnStep(event session.SessionEvent) (int, int) {
	object, err := valueObject(event)
	if err != nil {
		return 0, 0
	}
	return int(numberOrZero(object.At("turn"))), int(numberOrZero(object.At("step")))
}

// valueObject returns the event payload as a JSON object.
func valueObject(event session.SessionEvent) (jsonObject, error) {
	switch typed := event.Data.(type) {
	case jsonObject:
		return typed, nil
	case map[string]any:
		return mapObject(typed), nil
	}
	return nil, fmt.Errorf("llm-replay: %s payload is not a JSON object", event.Type)
}

// jsonObject is the minimal member access the script helpers need.
type jsonObject interface {
	At(key string) any
	Get(key string) (any, bool)
}

// mapObject adapts a plain map to jsonObject.
type mapObject map[string]any

// At implements jsonObject.
func (m mapObject) At(key string) any {
	value, _ := m[key]
	return value
}

// Get implements jsonObject.
func (m mapObject) Get(key string) (any, bool) {
	value, ok := m[key]
	return value, ok
}

// ReplayOverridePatch replaces the derived entry at call index At.
type ReplayOverridePatch struct {
	At    int
	Entry ReplayEntry
}

// ReplayOverrideDoc is either a whole-script replacement or an augmentation.
type ReplayOverrideDoc struct {
	// Replacement is the whole-script form (nil = augmentation).
	Replacement []ReplayEntry
	// Patches are the augmentation form.
	Patches []ReplayOverridePatch
}

// LoadReplayScript loads the PRIMARY session's replay script.
func LoadReplayScript(config ReplayConfig) ([]ReplayEntry, error) {
	fixture, err := readPrimaryFixture(config)
	if err != nil {
		return nil, err
	}
	return resolveReplayScript(config, fixture)
}

// readPrimaryFixture reads a primary JSONL unless a whole-script sidecar
// intentionally occupies the same path.
func readPrimaryFixture(config ReplayConfig) (*parsedSessionFixture, error) {
	if _, err := os.Stat(config.File); err != nil || config.File == config.OverrideFile {
		return nil, nil
	}
	text, err := os.ReadFile(config.File)
	if err != nil {
		return nil, err
	}
	return parseSessionFixture(string(text))
}

// resolveReplayScript resolves an override or derives from one validated
// fixture.
func resolveReplayScript(config ReplayConfig, fixture *parsedSessionFixture) ([]ReplayEntry, error) {
	if config.OverrideFile != "" {
		if _, err := os.Stat(config.OverrideFile); err == nil {
			text, err := os.ReadFile(config.OverrideFile)
			if err != nil {
				return nil, err
			}
			doc, err := ParseOverrideDoc(text, config.OverrideFile)
			if err != nil {
				return nil, err
			}
			if doc.Replacement != nil {
				return doc.Replacement, nil
			}
			script, err := deriveScriptFromFixture(config.File, fixture)
			if err != nil {
				return nil, err
			}
			derivedLength := len(script)
			seen := map[int]bool{}
			for _, patch := range doc.Patches {
				if patch.At > derivedLength {
					return nil, fmt.Errorf(
						"llm-replay: override patch index %d out of range (derived script has %d call(s); == length appends): %s",
						patch.At, derivedLength, config.OverrideFile)
				}
				if seen[patch.At] {
					return nil, fmt.Errorf("llm-replay: duplicate override patch index %d: %s", patch.At, config.OverrideFile)
				}
				seen[patch.At] = true
				if patch.At == derivedLength {
					script = append(script, patch.Entry)
				} else {
					script[patch.At] = patch.Entry
				}
			}
			return script, nil
		}
	}
	return deriveScriptFromFixture(config.File, fixture)
}

// deriveScriptFromFixture derives a script from an already migrated fixture.
func deriveScriptFromFixture(file string, fixture *parsedSessionFixture) ([]ReplayEntry, error) {
	if fixture == nil {
		return nil, fmt.Errorf("llm-replay: fixture not found: %s — run `pnpm run test:snapshot:record` first", file)
	}
	return DeriveReplayScript(fixture.events)
}

// LoadSessionScripts loads the primary and child scripts in bind order.
func LoadSessionScripts(config ReplayConfig) ([]SessionScript, error) {
	primaryFixture, err := readPrimaryFixture(config)
	if err != nil {
		return nil, err
	}
	primaryEntries, err := resolveReplayScript(config, primaryFixture)
	if err != nil {
		return nil, err
	}
	primary := SessionScript{Entries: primaryEntries, Primary: true}
	if primaryFixture != nil {
		primary.RecordedID = primaryFixture.id
		primary.CreatedAt = primaryFixture.createdAt
	}
	children := make([]SessionScript, 0, len(config.ChildFiles))
	for _, childFile := range config.ChildFiles {
		text, err := os.ReadFile(childFile)
		if err != nil {
			return nil, fmt.Errorf("llm-replay: child fixture not found: %s — re-record the scenario", childFile)
		}
		fixture, err := parseSessionFixture(string(text))
		if err != nil {
			return nil, err
		}
		// Derive the child's script from its own events only — events at or
		// after the seed boundary.
		own := fixture.events
		if fixture.inheritedEventCount < len(own) {
			own = own[fixture.inheritedEventCount:]
		} else {
			own = nil
		}
		entries, err := DeriveReplayScript(own)
		if err != nil {
			return nil, err
		}
		children = append(children, SessionScript{
			RecordedID: fixture.id, CreatedAt: fixture.createdAt, Entries: entries,
		})
	}
	// Synchronous children start in creation order; the id only stabilizes
	// timestamp ties.
	sortScripts(children)
	return append([]SessionScript{primary}, children...), nil
}

// sortScripts orders children by createdAt then recorded id.
func sortScripts(scripts []SessionScript) {
	for i := 1; i < len(scripts); i++ {
		for j := i; j > 0; j-- {
			left, right := scripts[j-1], scripts[j]
			if left.CreatedAt < right.CreatedAt ||
				(left.CreatedAt == right.CreatedAt && left.RecordedID <= right.RecordedID) {
				break
			}
			scripts[j-1], scripts[j] = scripts[j], scripts[j-1]
		}
	}
}

// fromRequestOpen and fromRequestClose delimit a request placeholder.
const (
	fromRequestOpen  = "{{fromRequest:"
	fromRequestClose = "}}"
)

// ResolveScriptedEntry resolves every `{{fromRequest:<regex>}}` placeholder in
// one scripted entry against the live request messages. The pattern's LAST
// corpus match wins and its first capture group (or the whole match)
// substitutes in place.
func ResolveScriptedEntry(entry ReplayEntry, messages []llm.Message) (ReplayEntry, error) {
	encoded, err := json.Marshal(entryToJSON(entry))
	if err != nil {
		return entry, err
	}
	if !strings.Contains(string(encoded), fromRequestOpen) {
		return entry, nil
	}
	leaves := make([]string, 0, len(messages))
	collectStrings(messages, &leaves)
	corpus := strings.Join(leaves, "\n")
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return entry, err
	}
	substituted, err := substituteValue(decoded, corpus)
	if err != nil {
		return entry, err
	}
	return entryFromJSON(substituted)
}

// collectStrings collects every string leaf of one JSON-compatible value in
// traversal order.
func collectStrings(value any, out *[]string) {
	switch typed := value.(type) {
	case string:
		*out = append(*out, typed)
	case []any:
		for _, item := range typed {
			collectStrings(item, out)
		}
	case map[string]any:
		for _, item := range typed {
			collectStrings(item, out)
		}
	case llm.Message:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return
		}
		var decoded any
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			return
		}
		collectStrings(decoded, out)
	case []llm.Message:
		for _, item := range typed {
			collectStrings(item, out)
		}
	case []llm.ContentBlock:
		for _, item := range typed {
			collectStrings(item, out)
		}
	}
}

// resolveFromRequest resolves one placeholder pattern; the LAST match wins.
func resolveFromRequest(pattern, corpus string) (string, error) {
	regex, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("llm-replay: fromRequest has an invalid pattern %q: %v", pattern, err)
	}
	matches := regex.FindAllStringSubmatch(corpus, -1)
	if matches == nil {
		return "", fmt.Errorf("llm-replay: fromRequest pattern %q matched nothing in the request", pattern)
	}
	last := matches[len(matches)-1]
	if len(last) > 1 {
		return last[1], nil
	}
	return last[0], nil
}

// substituteString replaces every placeholder occurrence in one string.
func substituteString(text, corpus string) (string, error) {
	var result strings.Builder
	cursor := 0
	for {
		open := strings.Index(text[cursor:], fromRequestOpen)
		if open == -1 {
			result.WriteString(text[cursor:])
			return result.String(), nil
		}
		open += cursor
		closeIndex := strings.Index(text[open+len(fromRequestOpen):], fromRequestClose)
		if closeIndex == -1 {
			return "", fmt.Errorf("llm-replay: fromRequest placeholder is unterminated in %q", text)
		}
		closeIndex += open + len(fromRequestOpen)
		// The last two braces of a consecutive `}` run terminate the
		// placeholder, so a pattern may end with a brace quantifier.
		for closeIndex+len(fromRequestClose) < len(text) && text[closeIndex+len(fromRequestClose)] == '}' {
			closeIndex++
		}
		pattern := text[open+len(fromRequestOpen) : closeIndex]
		resolved, err := resolveFromRequest(pattern, corpus)
		if err != nil {
			return "", err
		}
		result.WriteString(text[cursor:open])
		result.WriteString(resolved)
		cursor = closeIndex + len(fromRequestClose)
	}
}

// substituteValue deep-copies one JSON-compatible value with placeholders
// resolved.
func substituteValue(value any, corpus string) (any, error) {
	switch typed := value.(type) {
	case string:
		if !strings.Contains(typed, fromRequestOpen) {
			return typed, nil
		}
		return substituteString(typed, corpus)
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			resolved, err := substituteValue(item, corpus)
			if err != nil {
				return nil, err
			}
			out = append(out, resolved)
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			resolved, err := substituteValue(item, corpus)
			if err != nil {
				return nil, err
			}
			out[key] = resolved
		}
		return out, nil
	}
	return value, nil
}

// sessionToken matches one `{{session:N}}` token.
var sessionToken = regexp.MustCompile(`\{\{session:([1-9]\d*)\}\}`)

// MaterializeSessionTokens replaces typed recorded-session tokens with the
// live sessions bound at the same corpus indexes.
func MaterializeSessionTokens(entry ReplayEntry, liveSessionIDs []string) (ReplayEntry, error) {
	encoded, err := json.Marshal(entryToJSON(entry))
	if err != nil {
		return entry, err
	}
	if !strings.Contains(string(encoded), "{{session:") {
		return entry, nil
	}
	var resolveErr error
	var replace func(value any) any
	replace = func(value any) any {
		switch typed := value.(type) {
		case string:
			return sessionToken.ReplaceAllStringFunc(typed, func(token string) string {
				if resolveErr != nil {
					return token
				}
				ordinal, err := strconv.Atoi(sessionToken.FindStringSubmatch(token)[1])
				if err != nil {
					resolveErr = err
					return token
				}
				if ordinal-1 >= len(liveSessionIDs) || liveSessionIDs[ordinal-1] == "" {
					resolveErr = fmt.Errorf("llm-replay: session token {{session:%d}} was used before that recorded session bound", ordinal)
					return token
				}
				return liveSessionIDs[ordinal-1]
			})
		case []any:
			out := make([]any, 0, len(typed))
			for _, item := range typed {
				out = append(out, replace(item))
			}
			return out
		case map[string]any:
			out := make(map[string]any, len(typed))
			for key, item := range typed {
				out[key] = replace(item)
			}
			return out
		}
		return value
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return entry, err
	}
	resolved := replace(decoded)
	if resolveErr != nil {
		return entry, resolveErr
	}
	return entryFromJSON(resolved)
}

// entryToJSON is the decoded JSON form of one entry.
func entryToJSON(entry ReplayEntry) any {
	object := map[string]any{"kind": entry.Kind}
	switch entry.Kind {
	case EntryChunks:
		object["chunks"] = entry.Chunks
	case EntryThrow:
		object["chunks"] = entry.Chunks
		object["message"] = entry.Message
		object["code"] = entry.Code
		if entry.Accepted != nil {
			object["accepted"] = *entry.Accepted
		}
	case EntryHang:
		if entry.ReadyFile != "" {
			object["readyFile"] = entry.ReadyFile
		}
	}
	return object
}

// entryFromJSON rebuilds one entry from its resolved JSON form.
func entryFromJSON(value any) (ReplayEntry, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return ReplayEntry{}, errors.New("llm-replay: scripted entry is not an object")
	}
	kind, _ := object["kind"].(string)
	entry := ReplayEntry{Kind: kind}
	if raw, ok := object["chunks"]; ok && raw != nil {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return entry, err
		}
		if err := json.Unmarshal(encoded, &entry.Chunks); err != nil {
			return entry, err
		}
	}
	if message, ok := object["message"].(string); ok {
		entry.Message = message
	}
	if code, ok := object["code"].(string); ok {
		entry.Code = code
	}
	if accepted, ok := object["accepted"].(bool); ok {
		entry.Accepted = &accepted
	}
	if readyFile, ok := object["readyFile"].(string); ok {
		entry.ReadyFile = readyFile
	}
	return entry, nil
}

// replayChunkTypes are the chunk types an override sidecar may name.
var replayChunkTypes = map[string]bool{
	llm.ChunkBlockStart: true, llm.ChunkTextDelta: true, llm.ChunkReasoningDelta: true,
	llm.ChunkToolCallDelta: true, llm.ChunkBlockEnd: true, llm.ChunkUsage: true, llm.ChunkFinish: true,
}

// ParseOverrideDoc parses one override sidecar document.
func ParseOverrideDoc(text []byte, file string) (ReplayOverrideDoc, error) {
	var value any
	if err := json.Unmarshal(text, &value); err != nil {
		return ReplayOverrideDoc{}, fmt.Errorf("llm-replay: invalid override %s: document is not valid JSON: %v", file, err)
	}
	if list, ok := value.([]any); ok {
		doc := ReplayOverrideDoc{Replacement: make([]ReplayEntry, 0, len(list))}
		for index, item := range list {
			entry, err := readReplayEntry(item, file, fmt.Sprintf("entry %d", index))
			if err != nil {
				return ReplayOverrideDoc{}, err
			}
			doc.Replacement = append(doc.Replacement, entry)
		}
		return doc, nil
	}
	object, ok := value.(map[string]any)
	if !ok || len(object) != 1 {
		return ReplayOverrideDoc{}, invalidOverride(file, "document", "must be a ReplayEntry[] or { patches: [...] }")
	}
	patches, ok := object["patches"].([]any)
	if !ok {
		return ReplayOverrideDoc{}, invalidOverride(file, "document", "must be a ReplayEntry[] or { patches: [...] }")
	}
	doc := ReplayOverrideDoc{Patches: make([]ReplayOverridePatch, 0, len(patches))}
	seen := map[int]bool{}
	for index, item := range patches {
		location := fmt.Sprintf("patch %d", index)
		patchObject, ok := item.(map[string]any)
		if !ok || len(patchObject) != 2 || patchObject["at"] == nil || patchObject["entry"] == nil {
			return ReplayOverrideDoc{}, invalidOverride(file, location, "must contain exactly at and entry")
		}
		at, ok := patchObject["at"].(float64)
		if !ok || at < 0 || at != float64(int(at)) {
			return ReplayOverrideDoc{}, invalidOverride(file, location, "at must be a non-negative safe integer")
		}
		entry, err := readReplayEntry(patchObject["entry"], file, location+".entry")
		if err != nil {
			return ReplayOverrideDoc{}, err
		}
		_ = seen
		doc.Patches = append(doc.Patches, ReplayOverridePatch{At: int(at), Entry: entry})
	}
	return doc, nil
}

// invalidOverride builds DSH's override document error.
func invalidOverride(file, location, detail string) error {
	return fmt.Errorf("llm-replay: invalid override %s: %s %s", file, location, detail)
}

// exactKeys reports whether value has exactly the named own members.
func exactKeys(value map[string]any, keys ...string) bool {
	if len(value) != len(keys) {
		return false
	}
	for _, key := range keys {
		if _, ok := value[key]; !ok {
			return false
		}
	}
	return true
}

// readChunks validates one chunk array.
func readChunks(value any, file, location string) ([]llm.StreamChunk, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, invalidOverride(file, location, "chunks must be an array")
	}
	for index, item := range list {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, invalidOverride(file, fmt.Sprintf("%s.chunks[%d]", location, index), "must have a known StreamChunk type")
		}
		chunkType, _ := object["type"].(string)
		if !replayChunkTypes[chunkType] {
			return nil, invalidOverride(file, fmt.Sprintf("%s.chunks[%d]", location, index), "must have a known StreamChunk type")
		}
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	var chunks []llm.StreamChunk
	if err := json.Unmarshal(encoded, &chunks); err != nil {
		return nil, err
	}
	return chunks, nil
}

// readReplayEntry validates one scripted entry.
func readReplayEntry(value any, file, location string) (ReplayEntry, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return ReplayEntry{}, invalidOverride(file, location, "must be an object")
	}
	kind, _ := object["kind"].(string)
	switch kind {
	case EntryChunks:
		if !exactKeys(object, "kind", "chunks") {
			return ReplayEntry{}, invalidOverride(file, location, "has invalid chunks-entry fields")
		}
		chunks, err := readChunks(object["chunks"], file, location)
		if err != nil {
			return ReplayEntry{}, err
		}
		return ReplayEntry{Kind: EntryChunks, Chunks: chunks}, nil
	case EntryThrow:
		accepted, hasAccepted := object["accepted"]
		keys := []string{"kind", "chunks", "message", "code"}
		if hasAccepted {
			keys = append(keys, "accepted")
		}
		if !exactKeys(object, keys...) {
			return ReplayEntry{}, invalidOverride(file, location, "has invalid throw-entry fields")
		}
		message, _ := object["message"].(string)
		if message == "" {
			return ReplayEntry{}, invalidOverride(file, location, "message must be a non-empty string")
		}
		code, _ := object["code"].(string)
		if code == "" {
			return ReplayEntry{}, invalidOverride(file, location, "code must be a non-empty string")
		}
		entry := ReplayEntry{Kind: EntryThrow, Message: message, Code: code}
		if hasAccepted {
			flag, ok := accepted.(bool)
			if !ok {
				return ReplayEntry{}, invalidOverride(file, location, "accepted must be a boolean")
			}
			entry.Accepted = &flag
		}
		chunks, err := readChunks(object["chunks"], file, location)
		if err != nil {
			return ReplayEntry{}, err
		}
		entry.Chunks = chunks
		return entry, nil
	case EntryHang:
		readyFile, hasReadyFile := object["readyFile"]
		keys := []string{"kind"}
		if hasReadyFile {
			keys = append(keys, "readyFile")
		}
		if !exactKeys(object, keys...) {
			return ReplayEntry{}, invalidOverride(file, location, "has invalid hang-entry fields")
		}
		entry := ReplayEntry{Kind: EntryHang}
		if hasReadyFile {
			path, ok := readyFile.(string)
			if !ok || path == "" {
				return ReplayEntry{}, invalidOverride(file, location, "readyFile must be a non-empty string")
			}
			entry.ReadyFile = path
		}
		return entry, nil
	}
	return ReplayEntry{}, invalidOverride(file, location, fmt.Sprintf("has unknown kind %q", kind))
}
