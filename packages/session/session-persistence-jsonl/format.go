// Port of DSH packages/session/session-persistence-jsonl/src/format.ts.
//
// JSONL on-disk format: path layout (project key + encoded session segment),
// the header line, current event lines through the session-format catalog,
// and the committed-prefix scanner with torn-tail recovery.

package sessionpersistencejsonl

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	catalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
	v3tov4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// JsonlCompression is the physical encoding of a log: one zstd frame per
// write ('zstd') or plain JSONL ('none').
type JsonlCompression string

const (
	// CompressionZstd writes checksummed Zstandard frames.
	CompressionZstd JsonlCompression = "zstd"
	// CompressionNone writes plain JSONL.
	CompressionNone JsonlCompression = "none"
)

func compressionSuffix(compression JsonlCompression) string {
	if compression == CompressionZstd {
		return ".zstd"
	}
	return ""
}

// LogSuffix returns the extension of a log in this compression mode.
func LogSuffix(compression JsonlCompression) string {
	return ".jsonl" + compressionSuffix(compression)
}

// GenerationLogFilename names one canonical generation file.
func GenerationLogFilename(version int, compression JsonlCompression) string {
	name, err := sf.SessionFormatLogFilename(float64(version))
	if err != nil {
		panic(err)
	}
	return name + compressionSuffix(compression)
}

// ParseGenerationLogFilename parses a canonical generation filename for one
// compression mode.
func ParseGenerationLogFilename(filename string, compression JsonlCompression) (int, bool) {
	suffix := compressionSuffix(compression)
	if !strings.HasSuffix(filename, suffix) {
		return 0, false
	}
	return sf.ParseSessionFormatLogFilename(filename[:len(filename)-len(suffix)])
}

var (
	headerRequiredKeys = []string{"type", "version", "id", "createdAt", "isSeeded", "delegationDepth"}
	headerKeys         = map[string]bool{
		"type": true, "version": true, "id": true, "createdAt": true, "isSeeded": true, "delegationDepth": true,
		"cwd": true, "parentSession": true, "origin": true, "agentPreset": true,
	}
)

// AssertNoRetiredHeaderFields refuses pre-release policy baseline fields.
func AssertNoRetiredHeaderFields(value sf.Value) error {
	o, ok := value.(*sf.Object)
	if !ok || o == nil {
		return nil
	}
	if o.Has("sandboxMode") || o.Has("approvalPolicy") {
		return errors.New("session header uses retired policy baseline fields")
	}
	return nil
}

// headerObject is the logical header with delegationDepth defaulted to 0.
func headerObject(header session.SessionHeader) *sf.Object {
	o := header.ToObject()
	if header.DelegationDepth == nil {
		o.Set("delegationDepth", float64(0))
	}
	return o
}

// ToHeaderLine encodes the physical header line object. inheritedEventCount
// is nil when not supplied.
func ToHeaderLine(header session.SessionHeader, inheritedEventCount *session.SessionLogOffset) (*sf.Object, error) {
	if header.IsSeeded && inheritedEventCount == nil {
		return nil, errors.New("seeded session header requires an inherited event count")
	}
	cut := 0
	if inheritedEventCount != nil {
		cut = int(*inheritedEventCount)
	}
	if !header.IsSeeded && cut != 0 {
		return nil, errors.New("unseeded session header inherited event count must be 0")
	}
	return catalog.SessionFormatCatalog.EncodeCurrentHeader(headerObject(header), cut)
}

func isHeaderLine(value sf.Value) bool {
	o, ok := value.(*sf.Object)
	if !ok || o == nil {
		return false
	}
	for _, key := range headerRequiredKeys {
		if !o.Has(key) {
			return false
		}
	}
	for _, key := range o.Keys() {
		if !headerKeys[key] {
			return false
		}
	}
	if o.At("type") != "session" {
		return false
	}
	if _, ok := isNum(o.At("version")); !ok {
		return false
	}
	if _, ok := o.At("id").(string); !ok {
		return false
	}
	if !isCount(o.At("createdAt")) || !isCount(o.At("delegationDepth")) {
		return false
	}
	if o.Has("cwd") {
		cwd, ok := o.At("cwd").(string)
		if !ok || !isAbsolutePath(cwd) {
			return false
		}
	}
	if o.Has("parentSession") {
		if _, ok := o.At("parentSession").(string); !ok {
			return false
		}
	}
	if _, ok := o.At("isSeeded").(bool); !ok {
		return false
	}
	if o.Has("origin") {
		if origin := o.At("origin"); origin != "subagent" && origin != "side" {
			return false
		}
	}
	if o.Has("agentPreset") {
		if _, ok := o.At("agentPreset").(string); !ok {
			return false
		}
	}
	return true
}

func isNum(v sf.Value) (float64, bool) {
	switch v.(type) {
	case float64, int, int64:
		return sf.AsNumber(v)
	}
	return 0, false
}

// isCount: a non-negative safe integer that is not -0.
func isCount(v sf.Value) bool {
	n, ok := isNum(v)
	return ok && sf.IsSafeInteger(v) && n >= 0 && !sf.IsNegativeZero(v)
}

// HeaderFromLogical converts a current logical catalog header into the typed
// SessionHeader (DSH currentHeader / fromHeaderLine).
func HeaderFromLogical(header sf.Header) (session.SessionHeader, error) {
	version := sf.HeaderVersion(header)
	if version != session.SessionFormatVersion {
		return session.SessionHeader{}, fmt.Errorf("format catalog returned non-current logical header v%d", version)
	}
	createdAt, _ := sf.AsNumber(header.At("createdAt"))
	out := session.SessionHeader{
		Version:   session.SessionFormatVersion,
		ID:        session.SessionID(sf.HeaderID(header)),
		CreatedAt: int64(createdAt),
	}
	if cwd, ok := header.At("cwd").(string); ok {
		out.Cwd = cwd
	}
	if parent, ok := header.At("parentSession").(string); ok {
		out.ParentSession = session.SessionID(parent)
	}
	out.IsSeeded, _ = header.At("isSeeded").(bool)
	if origin, ok := header.At("origin").(string); ok {
		out.Origin = session.SessionOrigin(origin)
	}
	depth := 0
	if n, ok := sf.AsNumber(header.At("delegationDepth")); ok {
		depth = int(n)
	}
	out.DelegationDepth = &depth
	if preset, ok := header.At("agentPreset").(string); ok {
		out.AgentPreset = preset
	}
	return out, nil
}

// jsUnits returns the UTF-16 code units of s (JS charCodeAt iteration).
func jsUnits(s string) []uint16 { return utf16.Encode([]rune(s)) }

func isSafeSegmentUnit(code uint16) bool {
	return code < 0x80 && code != '~' && (code >= 'A' && code <= 'Z' || code >= 'a' && code <= 'z' ||
		code >= '0' && code <= '9' || code == '.' || code == '_' || code == '-')
}

// EncodeSegment encodes one session id as a reversible portable path segment.
func EncodeSegment(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("cannot encode an empty path segment")
	}
	if raw == "." {
		return "~002E", nil
	}
	if raw == ".." {
		return "~002E~002E", nil
	}
	var out strings.Builder
	for _, code := range jsUnits(raw) {
		if isSafeSegmentUnit(code) {
			out.WriteByte(byte(code))
		} else {
			fmt.Fprintf(&out, "~%04X", code)
		}
	}
	return out.String(), nil
}

// ProjectKey encodes a working directory as a readable project directory name.
func ProjectKey(cwd string) (string, error) {
	if cwd == "" {
		return "", errors.New("cannot encode an empty project path")
	}
	var readable strings.Builder
	separatorRun := false
	for _, code := range jsUnits(cwd) {
		switch {
		case code == '/' || code == '\\' || code == ':':
			if !separatorRun {
				readable.WriteByte('-')
			}
			separatorRun = true
		case isSafeSegmentUnit(code):
			readable.WriteByte(byte(code))
			separatorRun = false
		default:
			fmt.Fprintf(&readable, "~%04X", code)
			separatorRun = false
		}
	}
	slug := strings.TrimLeft(readable.String(), "-")
	if slug == "" {
		slug = "root"
	}
	if len(slug) > 251 {
		slug = slug[:251]
	}
	return "--" + slug + "--", nil
}

// ProjectDir returns the project directory of cwd ("" = _no-cwd).
func ProjectDir(root, cwd string) (string, error) {
	if cwd == "" {
		return filepath.Join(root, "_no-cwd"), nil
	}
	key, err := ProjectKey(cwd)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, key), nil
}

// SessionDir returns the per-session directory.
func SessionDir(root, cwd string, id session.SessionID) (string, error) {
	project, err := ProjectDir(root, cwd)
	if err != nil {
		return "", err
	}
	segment, err := EncodeSegment(string(id))
	if err != nil {
		return "", err
	}
	return filepath.Join(project, segment), nil
}

// GenerationLogPath returns one generation file path.
func GenerationLogPath(root, cwd string, id session.SessionID, version int, compression JsonlCompression) (string, error) {
	dir, err := SessionDir(root, cwd, id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, GenerationLogFilename(version, compression)), nil
}

// LogPath returns the current generation file path.
func LogPath(root, cwd string, id session.SessionID, compression JsonlCompression) (string, error) {
	return GenerationLogPath(root, cwd, id, session.SessionFormatVersion, compression)
}

// EventLine encodes one current event as its JSONL line (no newline).
func EventLine(event session.SessionEvent) ([]byte, error) {
	encoded, err := catalog.SessionFormatCatalog.EncodeCurrentEvent(event.ToObject())
	if err != nil {
		return nil, err
	}
	return sf.MarshalJS(encoded)
}

// EventLines encodes events joined by newlines (no trailing newline).
func EventLines(events []session.SessionEvent) ([]byte, error) {
	var out bytes.Buffer
	for i, event := range events {
		if i > 0 {
			out.WriteByte('\n')
		}
		line, err := EventLine(event)
		if err != nil {
			return nil, err
		}
		out.Write(line)
	}
	return out.Bytes(), nil
}

// SessionLogScan is one decoded current log prefix.
type SessionLogScan struct {
	Meta                session.SessionHeader
	InheritedEventCount session.SessionLogOffset
	Events              []session.SessionEvent
	CommittedBytes      int
}

func refuseForeignFormatVersion(parsed *sf.Object) error {
	version, ok := isNum(parsed.At("version"))
	if !ok || int(version) == session.SessionFormatVersion && version == float64(int(version)) {
		return nil
	}
	id, isString := parsed.At("id").(string)
	if !isString {
		id = jsString(parsed.At("id"))
	}
	return &sessionpersistence.SessionFormatUnsupportedError{
		Message: sessionpersistence.SessionFormatVersionRefusal(id, int(version)),
	}
}

// jsString approximates JS String(value) for diagnostics.
func jsString(v sf.Value) string {
	switch x := v.(type) {
	case string:
		return x
	case *sf.Object:
		return "[object Object]"
	case nil:
		return "null"
	}
	if sf.IsUndefined(v) {
		return "undefined"
	}
	return sf.Stringify(v)
}

func parseHeaderRecord(record []byte) (session.SessionHeader, sf.Restore, error) {
	if len(record) == 0 || record[len(record)-1] != '\n' || bytes.IndexByte(record, '\n') != len(record)-1 {
		return session.SessionHeader{}, nil, errors.New("empty or header-less session log")
	}
	parsed, err := sf.ParseJSON(record[:len(record)-1])
	if err != nil {
		return session.SessionHeader{}, nil, errors.New("corrupt session log: header line is not valid JSON")
	}
	object, ok := parsed.(*sf.Object)
	if !ok || object == nil {
		return session.SessionHeader{}, nil, errors.New("corrupt session log: first line is not a JSON object")
	}
	if err := refuseForeignFormatVersion(object); err != nil {
		return session.SessionHeader{}, nil, err
	}
	if err := AssertNoRetiredHeaderFields(object); err != nil {
		return session.SessionHeader{}, nil, err
	}
	if !isHeaderLine(object) {
		return session.SessionHeader{}, nil, errors.New("corrupt session log: first line is not a session header")
	}
	restore, err := catalog.SessionFormatCatalog.CreateRestore(object, sf.RestoreOptions{
		Recovery: sf.RecoveryStrict, Validation: sf.ValidationTransformed,
	})
	if err != nil {
		return session.SessionHeader{}, nil, errors.New("corrupt session log: first line is not a session header")
	}
	meta, err := HeaderFromLogical(headerLineLogical(object))
	if err != nil {
		return session.SessionHeader{}, nil, err
	}
	return meta, restore, nil
}

// headerLineLogical is fromHeaderLine: the physical v4 line's logical members.
func headerLineLogical(line *sf.Object) sf.Header {
	return line.Without("type").With("version", float64(session.SessionFormatVersion))
}

// ScanCheckpoint is the scanner's byte/event accounting.
type ScanCheckpoint struct {
	InputBytes     int
	CommittedBytes int
	EventCount     int
}

// SessionLogScanner incrementally decodes a current log body after its header
// record, tracking the committed byte prefix.
type SessionLogScanner struct {
	meta           session.SessionHeader
	restore        sf.Restore
	recovery       sf.Recovery
	eventCount     int
	fragment       []byte
	inputBytes     int
	committedBytes int
	eventLine      int
	issue          error
	finished       bool
}

// NewSessionLogScanner parses headerRecord (the header line including its
// newline). recovery defaults to recoverable.
func NewSessionLogScanner(headerRecord []byte, recovery sf.Recovery) (*SessionLogScanner, error) {
	if recovery == "" {
		recovery = sf.RecoveryRecoverable
	}
	meta, restore, err := parseHeaderRecord(headerRecord)
	if err != nil {
		return nil, err
	}
	return &SessionLogScanner{
		meta: meta, restore: restore, recovery: recovery,
		inputBytes: len(headerRecord), committedBytes: len(headerRecord),
	}, nil
}

// Write feeds the next body bytes.
func (s *SessionLogScanner) Write(chunk []byte) error {
	if s.finished {
		return errors.New("cannot write to a finished session log scanner")
	}
	chunkStart := s.inputBytes
	s.inputBytes += len(chunk)
	lineStart := 0
	for {
		rel := bytes.IndexByte(chunk[lineStart:], '\n')
		if rel == -1 {
			break
		}
		newline := lineStart + rel
		line := chunk[lineStart:newline]
		if len(s.fragment) > 0 {
			line = append(s.fragment, line...)
			s.fragment = nil
		}
		if err := s.consumeEventLine(line, chunkStart+newline+1); err != nil {
			return err
		}
		lineStart = newline + 1
	}
	if lineStart < len(chunk) {
		s.fragment = append(s.fragment, chunk[lineStart:]...)
	}
	return nil
}

// Checkpoint reports the input/committed byte counts and accepted events.
func (s *SessionLogScanner) Checkpoint() ScanCheckpoint {
	return ScanCheckpoint{InputBytes: s.inputBytes, CommittedBytes: s.committedBytes, EventCount: s.eventCount}
}

// Finish completes the restore and returns the committed prefix.
func (s *SessionLogScanner) Finish() (SessionLogScan, error) {
	s.finished = true
	artifact, err := s.restore.Finish()
	if err != nil {
		return SessionLogScan{}, err
	}
	if err := v3tov4.AssertReleasedV4Relationships(artifact, session.KnownSessionEventTypes); err != nil {
		return SessionLogScan{}, err
	}
	events := make([]session.SessionEvent, len(artifact.Events))
	for i, value := range artifact.Events {
		event, err := session.EventFromValue(value)
		if err != nil {
			return SessionLogScan{}, err
		}
		events[i] = event
	}
	return SessionLogScan{
		Meta:                s.meta,
		InheritedEventCount: session.SessionLogOffset(artifact.InheritedEventCount),
		Events:              events,
		CommittedBytes:      s.committedBytes,
	}, nil
}

func rowType(row sf.Value) sf.Value {
	if o, ok := row.(*sf.Object); ok && o != nil {
		return o.At("type")
	}
	return sf.Undefined
}

func (s *SessionLogScanner) consumeEventLine(line []byte, endByte int) error {
	s.eventLine++
	decoded, err := sf.ParseJSON(line)
	if err != nil {
		issue := fmt.Errorf("corrupt session log: unparsable committed event at line %d", s.eventLine)
		if s.recovery == sf.RecoveryStrict {
			return issue
		}
		if s.issue == nil {
			s.issue = issue
		}
		return nil
	}
	if err := v3tov4.AssertV4RowAdmission(decoded, session.KnownSessionEventTypes); err != nil {
		if sf.IsUnsupportedMigration(err) {
			return &sessionpersistence.SessionFormatUnsupportedError{Message: err.Error()}
		}
		return err
	}
	if s.issue != nil {
		if rowType(decoded) == "turn/end" {
			return s.issue
		}
		return nil
	}
	if err := s.restore.DecodeRow(decoded); err != nil {
		issue := &wrappedError{msg: fmt.Sprintf("corrupt session log: invalid committed event at line %d: %s", s.eventLine, err.Error()), cause: err}
		if s.recovery == sf.RecoveryStrict {
			return issue
		}
		s.issue = issue
		if rowType(decoded) == "turn/end" {
			return issue
		}
		return nil
	}
	s.eventCount++
	s.committedBytes = endByte
	return nil
}

// wrappedError is an Error with a cause (DSH `new Error(msg, { cause })`).
type wrappedError struct {
	msg   string
	cause error
}

func (e *wrappedError) Error() string { return e.msg }
func (e *wrappedError) Unwrap() error { return e.cause }

// ScanLog scans a whole uncompressed log buffer.
func ScanLog(buffer []byte) (SessionLogScan, error) {
	headerEnd := bytes.IndexByte(buffer, '\n')
	if headerEnd == -1 {
		return SessionLogScan{}, errors.New("empty or header-less session log")
	}
	scanner, err := NewSessionLogScanner(buffer[:headerEnd+1], "")
	if err != nil {
		return SessionLogScan{}, err
	}
	if err := scanner.Write(buffer[headerEnd+1:]); err != nil {
		return SessionLogScan{}, err
	}
	return scanner.Finish()
}

// isAbsolutePath is node:path isAbsolute for the host platform.
func isAbsolutePath(path string) bool { return filepath.IsAbs(path) }
