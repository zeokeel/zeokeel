// Port of DSH packages/session/session-persistence-jsonl/src/generation.ts.
//
// Historical generation migration: read a stable source snapshot, stream it
// through the session-format catalog into the current artifact, stage the
// current generation in a synced temporary, verify it, and publish it with a
// no-overwrite link (MoveFileExW on Windows). A concurrent publisher that won
// the race is accepted only when its bytes equal ours.

package sessionpersistencejsonl

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	catalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// JsonlPhysicalIdentity is the bigint stat identity of one file.
type JsonlPhysicalIdentity struct {
	Dev, Ino         uint64
	Size             int64
	MtimeNs, CtimeNs int64
}

// String is DSH's `dev:ino:size:mtimeNs:ctimeNs` revision text.
func (i JsonlPhysicalIdentity) String() string {
	return fmt.Sprintf("%d:%d:%d:%d:%d", i.Dev, i.Ino, i.Size, i.MtimeNs, i.CtimeNs)
}

func statIdentity(path string) (JsonlPhysicalIdentity, error) {
	if hook := generationSeams.stat; hook != nil {
		return hook(path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return JsonlPhysicalIdentity{}, err
	}
	return physicalIdentityOf(info), nil
}

// JsonlVerifiedGeneration is a verified current generation file.
type JsonlVerifiedGeneration struct {
	Identity JsonlPhysicalIdentity
	Bytes    int
	Digest   string
}

// JsonlExpectedPrefix is the staged bytes a winning publisher must begin with.
type JsonlExpectedPrefix struct {
	Bytes  int
	Digest string
}

// JsonlGenerationSourceChangedError: a historical source changed while being
// migrated.
type JsonlGenerationSourceChangedError struct{ Path string }

func (e *JsonlGenerationSourceChangedError) Error() string {
	return fmt.Sprintf(`historical session generation changed during migration: "%s"`, e.Path)
}

// Name is the DSH error class name.
func (e *JsonlGenerationSourceChangedError) Name() string { return "JsonlGenerationSourceChangedError" }

// JsonlGenerationUnsupportedMigrationError: the catalog refused the migration.
type JsonlGenerationUnsupportedMigrationError struct {
	FromVersion int
	Reason      error
}

func (e *JsonlGenerationUnsupportedMigrationError) Error() string { return e.Reason.Error() }
func (e *JsonlGenerationUnsupportedMigrationError) Unwrap() error { return e.Reason }

// Name is the DSH error class name.
func (e *JsonlGenerationUnsupportedMigrationError) Name() string {
	return "JsonlGenerationUnsupportedMigrationError"
}

// JsonlGenerationTargetConflictError: a different current generation exists.
type JsonlGenerationTargetConflictError struct {
	Path   string
	Reason error
}

func (e *JsonlGenerationTargetConflictError) Error() string {
	return fmt.Sprintf(`current session generation already exists at "%s": %s`, e.Path, e.Reason.Error())
}
func (e *JsonlGenerationTargetConflictError) Unwrap() error { return e.Reason }

// Name is the DSH error class name.
func (e *JsonlGenerationTargetConflictError) Name() string {
	return "JsonlGenerationTargetConflictError"
}

// StablePhysicalFile is one byte snapshot with the identity it was read at.
type StablePhysicalFile struct {
	Bytes    []byte
	Identity JsonlPhysicalIdentity
}

// ReadStableJsonlFile reads path, retrying once when its identity changed
// during the read; a second change truncates to the first stat's size.
func ReadStableJsonlFile(ctx context.Context, path string) (StablePhysicalFile, error) {
	if err := ctxErr(ctx); err != nil {
		return StablePhysicalFile{}, err
	}
	before, err := statIdentity(path)
	if err != nil {
		return StablePhysicalFile{}, err
	}
	for attempt := 0; ; attempt++ {
		data, err := readGenerationFile(path)
		if err != nil {
			return StablePhysicalFile{}, err
		}
		if err := ctxErr(ctx); err != nil {
			return StablePhysicalFile{}, err
		}
		after, err := statIdentity(path)
		if err != nil {
			return StablePhysicalFile{}, err
		}
		if before == after {
			return StablePhysicalFile{Bytes: data, Identity: after}, nil
		}
		if attempt == 1 {
			if int64(len(data)) > before.Size {
				data = data[:before.Size]
			}
			return StablePhysicalFile{Bytes: data, Identity: before}, nil
		}
		before = after
	}
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func storedVersion(header sf.Value) (int, error) {
	o, ok := header.(*sf.Object)
	if !ok || o == nil {
		return 0, errors.New("corrupt session log: first line is not a JSON object")
	}
	if !isCount(o.At("version")) {
		return 0, errors.New("corrupt session log: header version is not a non-negative safe integer")
	}
	n, _ := sf.AsNumber(o.At("version"))
	return int(n), nil
}

func parseJSONSubject(text []byte, subject string) (sf.Value, error) {
	value, err := sf.ParseJSON(text)
	if err != nil {
		return nil, &wrappedError{msg: fmt.Sprintf("corrupt session log: %s is not valid JSON", subject), cause: err}
	}
	return value, nil
}

// migratingRows feeds historical rows into a catalog restore.
type migratingRows struct {
	restore  sf.Restore
	fragment []byte
	rowIndex int
	issue    error
}

func (m *migratingRows) write(chunk []byte) error {
	lineStart := 0
	for {
		rel := bytes.IndexByte(chunk[lineStart:], '\n')
		if rel == -1 {
			break
		}
		newline := lineStart + rel
		line := chunk[lineStart:newline]
		if len(m.fragment) > 0 {
			line = append(m.fragment, line...)
			m.fragment = nil
		}
		if err := m.consume(line); err != nil {
			return err
		}
		lineStart = newline + 1
	}
	if lineStart < len(chunk) {
		m.fragment = append(m.fragment, chunk[lineStart:]...)
	}
	return nil
}

func (m *migratingRows) assertCompleteFramesEndOnRecord() error {
	if len(m.fragment) > 0 {
		return errors.New("corrupt Zstandard session log: complete frame contains a torn JSONL record")
	}
	return nil
}

func (m *migratingRows) consume(line []byte) error {
	index := m.rowIndex
	m.rowIndex++
	row, err := parseJSONSubject(line, fmt.Sprintf("row %d", index+1))
	if err != nil {
		if m.issue == nil {
			m.issue = err
		}
		return nil
	}
	if m.issue != nil {
		if rowType(row) == "turn/end" {
			return m.issue
		}
		return nil
	}
	return m.restore.DecodeRow(row)
}

// RestoreFactory creates the catalog restore for one historical header.
type RestoreFactory func(header *sf.Object) (sf.Restore, error)

func startMigrationStream(headerRecord []byte, sourceVersion int, createRestore RestoreFactory, validateHistoricalHeader func(*sf.Object) error) (*migratingRows, error) {
	value, err := parseJSONSubject(headerRecord[:len(headerRecord)-1], "header line")
	if err != nil {
		return nil, err
	}
	version, err := storedVersion(value)
	if err != nil {
		return nil, err
	}
	if version != sourceVersion {
		return nil, fmt.Errorf("resolved JSONL source filename identifies v%d, but its header identifies v%d", sourceVersion, version)
	}
	header := value.(*sf.Object)
	if validateHistoricalHeader != nil {
		if err := validateHistoricalHeader(header); err != nil {
			return nil, err
		}
	}
	restore, err := createRestore(header)
	if err != nil {
		return nil, err
	}
	return &migratingRows{restore: restore}, nil
}

func assertIndependentHeaderFrame(plaintext []byte) error {
	if len(plaintext) == 0 || bytes.IndexByte(plaintext, '\n') != len(plaintext)-1 {
		return errors.New("corrupt Zstandard session log: first frame is not exactly one header line")
	}
	return nil
}

func decodeStreamingMigration(ctx context.Context, data []byte, compression JsonlCompression, sourceVersion int, createRestore RestoreFactory, validateHistoricalHeader func(*sf.Object) error) (*sf.Artifact, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if compression == CompressionNone {
		headerEnd := bytes.IndexByte(data, '\n')
		if headerEnd == -1 {
			return nil, errors.New("empty or header-less session log")
		}
		rows, err := startMigrationStream(data[:headerEnd+1], sourceVersion, createRestore, validateHistoricalHeader)
		if err != nil {
			return nil, err
		}
		if bodyEnd := bytes.LastIndexByte(data, '\n'); bodyEnd > headerEnd {
			if err := rows.write(data[headerEnd+1 : bodyEnd+1]); err != nil {
				return nil, err
			}
		}
		return rows.restore.Finish()
	}
	scan, err := ScanZstdFrames(data, 0)
	if err != nil {
		return nil, err
	}
	if len(scan.Frames) == 0 {
		return nil, errors.New("empty or header-less Zstandard session log")
	}
	var rows *migratingRows
	err = DecodeZstdFrames(data, scan.Frames, func(plaintext []byte) error {
		if rows == nil {
			if err := assertIndependentHeaderFrame(plaintext); err != nil {
				return err
			}
			started, err := startMigrationStream(plaintext, sourceVersion, createRestore, validateHistoricalHeader)
			if err != nil {
				return err
			}
			rows = started
			return ctxErr(ctx)
		}
		if err := ctxErr(ctx); err != nil {
			return err
		}
		return rows.write(plaintext)
	})
	if err != nil {
		return nil, err
	}
	if err := rows.assertCompleteFramesEndOnRecord(); err != nil {
		return nil, err
	}
	if scan.TornStart >= 0 {
		recovered, _ := DecompressZstdPrefix(data[scan.TornStart:])
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		if newline := bytes.LastIndexByte(recovered, '\n'); newline != -1 {
			if err := rows.write(recovered[:newline+1]); err != nil {
				return nil, err
			}
		}
	}
	return rows.restore.Finish()
}

// verifierSlots bounds concurrent verifications (DSH MAX_CONCURRENT_VERIFIERS;
// DSH runs each in a worker thread, Go in the calling goroutine).
var verifierSlots = make(chan struct{}, 2)

// VerifyJsonlCurrentGeneration fully validates a current generation file, or
// with expectedPrefix only checks that it begins with the staged bytes.
func VerifyJsonlCurrentGeneration(ctx context.Context, path string, compression JsonlCompression, expectedID string, expectedEventCount int, expectedPrefix *JsonlExpectedPrefix) (JsonlVerifiedGeneration, error) {
	select {
	case verifierSlots <- struct{}{}:
	case <-ctxDone(ctx):
		return JsonlVerifiedGeneration{}, ctx.Err()
	}
	defer func() { <-verifierSlots }()
	return verifyCurrentGeneration(path, compression, expectedID, expectedEventCount, expectedPrefix)
}

func ctxDone(ctx context.Context) <-chan struct{} {
	if ctx == nil {
		return nil
	}
	return ctx.Done()
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func verifyCurrentGeneration(path string, compression JsonlCompression, expectedID string, expectedEventCount int, expectedPrefix *JsonlExpectedPrefix) (JsonlVerifiedGeneration, error) {
	before, err := statIdentity(path)
	if err != nil {
		return JsonlVerifiedGeneration{}, err
	}
	data, err := readGenerationFile(path)
	if err != nil {
		return JsonlVerifiedGeneration{}, err
	}
	after, err := statIdentity(path)
	if err != nil {
		return JsonlVerifiedGeneration{}, err
	}
	if expectedPrefix != nil {
		if len(data) < expectedPrefix.Bytes {
			return JsonlVerifiedGeneration{}, errors.New("target bytes are shorter than the migrated generation")
		}
		digest := digestOf(data[:expectedPrefix.Bytes])
		if digest != expectedPrefix.Digest {
			return JsonlVerifiedGeneration{}, errors.New("target bytes do not begin with the migrated generation")
		}
		return JsonlVerifiedGeneration{Identity: after, Bytes: expectedPrefix.Bytes, Digest: digest}, nil
	}
	if before != after {
		return JsonlVerifiedGeneration{}, errors.New("current session generation changed during verification")
	}
	generation, err := decodeCurrentGeneration(data, compression)
	if err != nil {
		return JsonlVerifiedGeneration{}, err
	}
	if _, err := sessionpersistence.ValidateStoredEvents(generation.Meta, generation.Events, &sessionpersistence.SessionLocation{Kind: "jsonl", Path: path}); err != nil {
		return JsonlVerifiedGeneration{}, err
	}
	if string(generation.Meta.ID) != expectedID {
		return JsonlVerifiedGeneration{}, fmt.Errorf(`current session generation contains id "%s", expected "%s"`, string(generation.Meta.ID), expectedID)
	}
	if len(generation.Events) != expectedEventCount {
		return JsonlVerifiedGeneration{}, fmt.Errorf("current session generation contains %d events, expected %d", len(generation.Events), expectedEventCount)
	}
	cut := generation.InheritedEventCount
	if err := session.ValidateSessionLog(generation.Meta, generation.Events, session.ValidateSessionLogOptions{
		HasEvents:           true,
		InheritedEventCount: &cut,
		EventState:          session.SeedDetached,
		Projections:         catalog.CurrentSessionMessageProjections,
	}); err != nil {
		return JsonlVerifiedGeneration{}, err
	}
	if err := assertCurrentAssistantStreams(generation.Events); err != nil {
		return JsonlVerifiedGeneration{}, err
	}
	return JsonlVerifiedGeneration{Identity: after, Bytes: len(data), Digest: digestOf(data)}, nil
}

// jsonValue re-reads a typed llm value as a lossless JSON value.
func jsonValue(v any) sf.Value {
	raw, err := json.Marshal(v)
	if err != nil {
		return sf.Undefined
	}
	value, err := sf.ParseJSON(raw)
	if err != nil {
		return sf.Undefined
	}
	return value
}

func assertCurrentAssistantStreams(events []session.SessionEvent) error {
	for index, event := range events {
		if event.Type != session.EventAssistantMessage && event.Type != session.EventAssistantAttempt {
			continue
		}
		data, _ := event.Data.(*sf.Object)
		invalid := func(cause error) error {
			return &wrappedError{msg: fmt.Sprintf("seed %s at index %d has an invalid embedded stream", event.Type, index), cause: cause}
		}
		var records []llm.AssistantStreamRecord
		streamJSON, err := sf.MarshalJS(data.At("stream"))
		if err != nil {
			return invalid(err)
		}
		if err := json.Unmarshal(streamJSON, &records); err != nil {
			return invalid(err)
		}
		assembler := llm.NewBlockAssembler()
		timed, err := llm.ExpandAssistantStream(records)
		if err != nil {
			return invalid(err)
		}
		for _, member := range timed {
			if err := assembler.Push(member.Chunk); err != nil {
				return invalid(err)
			}
		}
		if event.Type == session.EventAssistantAttempt || len(timed) == 0 {
			continue
		}
		message, _ := data.At("message").(*sf.Object)
		var content any
		if data.At("interrupted") == true {
			content = assembler.InterruptedBlocks()
		} else {
			blocks, err := assembler.Blocks()
			if err != nil {
				return invalid(err)
			}
			content = blocks
		}
		if !sf.DeepEqual(message.At("content"), jsonValue(content)) {
			return fmt.Errorf("seed assistant/message at index %d content disagrees with its embedded stream", index)
		}
		usage := sf.Value(sf.Undefined)
		if u := assembler.Usage(); u != nil {
			usage = jsonValue(u)
		}
		if !sameOptional(data.At("usage"), usage) {
			return fmt.Errorf("seed assistant/message at index %d usage disagrees with its embedded stream", index)
		}
		replay := sf.Value(sf.Undefined)
		envelope, err := assembler.ReplayState()
		if err != nil {
			return invalid(err)
		}
		if envelope != nil {
			replay = jsonValue(envelope)
		}
		var stored sf.Value = sf.Undefined
		if source, ok := message.At("source").(*sf.Object); ok {
			stored = source.At("replayState")
		}
		if !sameOptional(stored, replay) {
			return fmt.Errorf("seed assistant/message at index %d replay state disagrees with its embedded stream", index)
		}
	}
	return nil
}

func sameOptional(a, b sf.Value) bool {
	if sf.IsUndefined(a) || sf.IsUndefined(b) {
		return sf.IsUndefined(a) && sf.IsUndefined(b)
	}
	return sf.DeepEqual(a, b)
}

func decodeCurrentGeneration(data []byte, compression JsonlCompression) (SessionLogScan, error) {
	if compression == CompressionNone {
		headerEnd := bytes.IndexByte(data, '\n')
		if headerEnd == -1 {
			return SessionLogScan{}, errors.New("empty or header-less session log")
		}
		scanner, err := NewSessionLogScanner(data[:headerEnd+1], sf.RecoveryStrict)
		if err != nil {
			return SessionLogScan{}, err
		}
		if err := scanner.Write(data[headerEnd+1:]); err != nil {
			return SessionLogScan{}, err
		}
		return finishCurrentGenerationScan(scanner)
	}
	scan, err := ScanZstdFrames(data, 0)
	if err != nil {
		return SessionLogScan{}, err
	}
	if len(scan.Frames) == 0 {
		return SessionLogScan{}, errors.New("empty or header-less Zstandard session log")
	}
	if scan.TornStart >= 0 {
		return SessionLogScan{}, errors.New("current session generation has a torn physical tail")
	}
	var scanner *SessionLogScanner
	err = DecodeZstdFrames(data, scan.Frames, func(plaintext []byte) error {
		if scanner == nil {
			if err := assertIndependentHeaderFrame(plaintext); err != nil {
				return err
			}
			created, err := NewSessionLogScanner(plaintext, sf.RecoveryStrict)
			scanner = created
			return err
		}
		return scanner.Write(plaintext)
	})
	if err != nil {
		return SessionLogScan{}, err
	}
	return finishCurrentGenerationScan(scanner)
}

func finishCurrentGenerationScan(scanner *SessionLogScanner) (SessionLogScan, error) {
	inputBytes := scanner.Checkpoint().InputBytes
	decoded, err := scanner.Finish()
	if err != nil {
		return SessionLogScan{}, err
	}
	if decoded.CommittedBytes != inputBytes {
		return SessionLogScan{}, errors.New("current session generation has a torn physical tail")
	}
	return decoded, nil
}

func assertGenerationPaths(sourcePath string, sourceVersion int, currentPath string, currentVersion int, compression JsonlCompression) (string, error) {
	expectedSource := GenerationLogFilename(sourceVersion, compression)
	expectedCurrent := GenerationLogFilename(currentVersion, compression)
	if filepath.Base(sourcePath) != expectedSource {
		return "", fmt.Errorf(`resolved JSONL source path must end with "%s": %s`, expectedSource, sourcePath)
	}
	if filepath.Base(currentPath) != expectedCurrent {
		return "", fmt.Errorf(`current JSONL generation path must end with "%s": %s`, expectedCurrent, currentPath)
	}
	if filepath.Dir(sourcePath) != filepath.Dir(currentPath) {
		return "", errors.New("source and current JSONL generations must share one Session directory")
	}
	return LogSuffix(compression), nil
}

type stagedGeneration struct {
	path   string
	bytes  int
	digest string
}

func randomToken(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// encodeArtifact renders the current generation bytes of a migrated artifact.
func encodeArtifact(artifact *sf.Artifact, compression JsonlCompression) ([]byte, error) {
	headerValue, err := catalog.SessionFormatCatalog.EncodeCurrentHeader(artifact.Header, artifact.InheritedEventCount)
	if err != nil {
		return nil, err
	}
	headerJSON, err := sf.MarshalJS(headerValue)
	if err != nil {
		return nil, &wrappedError{msg: "migrated session header is not lossless JSON", cause: err}
	}
	header := append(headerJSON, '\n')
	var out bytes.Buffer
	if compression == CompressionZstd {
		out.Write(CompressZstdFrame(header))
	} else {
		out.Write(header)
	}
	if len(artifact.Events) == 0 {
		return out.Bytes(), nil
	}
	var body bytes.Buffer
	for _, value := range artifact.Events {
		encoded, err := catalog.SessionFormatCatalog.EncodeCurrentEvent(value)
		if err != nil {
			return nil, err
		}
		line, err := sf.MarshalJS(encoded)
		if err != nil {
			return nil, &wrappedError{msg: fmt.Sprintf("migrated Session event %d is not lossless JSON", sf.EventSeq(value)), cause: err}
		}
		body.Write(line)
		body.WriteByte('\n')
	}
	if compression == CompressionZstd {
		out.Write(CompressZstdFrame(body.Bytes()))
	} else {
		out.Write(body.Bytes())
	}
	return out.Bytes(), nil
}

func writeSyncedTemp(currentPath, suffix string, compression JsonlCompression, artifact *sf.Artifact) (stagedGeneration, error) {
	content, err := encodeArtifact(artifact, compression)
	if err != nil {
		return stagedGeneration{}, err
	}
	var path string
	var file *os.File
	for {
		path = filepath.Join(filepath.Dir(currentPath), "session.migration."+stageToken(8)+suffix+".tmp")
		file, err = openGenerationFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return stagedGeneration{}, err
		}
	}
	// DSH aggregates a failed write with a failed close into one AggregateError
	// and removes the abandoned stage, preserving both failures.
	err = writeGenerationStage(file, content)
	if err == nil {
		err = syncStageFile(file, path)
	}
	if closeErr := closeGenerationStage(file); closeErr != nil {
		if err == nil {
			err = closeErr
		} else {
			err = &aggregateError{
				msg:  fmt.Sprintf(`failed to write and close migration stage "%s"`, path),
				errs: []error{err, closeErr},
			}
		}
	}
	if err != nil {
		if rmErr := removeIfExists(path); rmErr != nil {
			return stagedGeneration{}, &aggregateError{
				msg:  fmt.Sprintf(`failed to clean migration temporary "%s" after an earlier failure`, path),
				errs: []error{err, rmErr},
			}
		}
		return stagedGeneration{}, err
	}
	return stagedGeneration{path: path, bytes: len(content), digest: digestOf(content)}, nil
}

func removeIfExists(path string) error {
	if err := removeGenerationFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// publishCurrentExclusive publishes staged at currentPath; false when a
// current generation already exists.
func publishCurrentExclusive(staged, currentPath string) (bool, error) {
	if err := publishCurrentGeneration(staged, currentPath); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, err
	}
	// Windows publication is a write-through move; DSH therefore skips the
	// directory sync on that branch.
	if generationPlatform() != "win32" {
		if err := syncDirectory(filepath.Dir(currentPath)); err != nil {
			return true, err
		}
	}
	return true, nil
}

func isErrno(err error) bool {
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	return errors.As(err, &pathErr) || errors.As(err, &linkErr)
}

func inspectExpectedCurrent(currentPath string, inspect func() (JsonlVerifiedGeneration, error)) (JsonlVerifiedGeneration, error) {
	result, err := func() (JsonlVerifiedGeneration, error) {
		expectedName := filepath.Base(currentPath)
		entries, err := readGenerationDir(filepath.Dir(currentPath))
		if err != nil {
			return JsonlVerifiedGeneration{}, err
		}
		found := false
		noncanonical := ""
		for _, entry := range entries {
			if entry.Name() == expectedName {
				found = true
			} else if noncanonical == "" && strings.EqualFold(entry.Name(), expectedName) {
				noncanonical = entry.Name()
			}
		}
		if !found && noncanonical != "" {
			return JsonlVerifiedGeneration{}, fmt.Errorf(`target resolves to noncanonical directory entry "%s"`, noncanonical)
		}
		info, err := lstatGenerationTarget(currentPath)
		if err != nil {
			return JsonlVerifiedGeneration{}, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return JsonlVerifiedGeneration{}, errors.New("target is a symbolic link")
		}
		if !info.Mode().IsRegular() {
			return JsonlVerifiedGeneration{}, errors.New("target is a non-regular file")
		}
		return inspect()
	}()
	if err != nil {
		if isErrno(err) {
			return JsonlVerifiedGeneration{}, err
		}
		return JsonlVerifiedGeneration{}, &JsonlGenerationTargetConflictError{Path: currentPath, Reason: err}
	}
	return result, nil
}

// PrepareJsonlMigrationOptions configure PrepareJsonlMigration.
type PrepareJsonlMigrationOptions struct {
	SourcePath, CurrentPath  string
	SourceVersion            int
	Compression              JsonlCompression
	CreateRestore            RestoreFactory
	ValidateRelatedSources   func() error
	ValidateHistoricalHeader func(header *sf.Object) error
}

// PreparedJsonlMigration is a decoded migration awaiting publication.
type PreparedJsonlMigration struct {
	SourceIdentity JsonlPhysicalIdentity
	Artifact       *sf.Artifact

	options PrepareJsonlMigrationOptions
	suffix  string
	once    sync.Once
	result  JsonlPhysicalIdentity
	err     error
}

// Publish stages, verifies and publishes the current generation once.
func (p *PreparedJsonlMigration) Publish() (JsonlPhysicalIdentity, error) {
	p.once.Do(func() { p.result, p.err = p.publish() })
	return p.result, p.err
}

func (p *PreparedJsonlMigration) publish() (JsonlPhysicalIdentity, error) {
	options := p.options
	eventCount := len(p.Artifact.Events)
	id := sf.HeaderID(p.Artifact.Header)
	staged, err := writeSyncedTemp(options.CurrentPath, p.suffix, options.Compression, p.Artifact)
	if err != nil {
		return JsonlPhysicalIdentity{}, err
	}
	fail := func(err error) (JsonlPhysicalIdentity, error) {
		if staged.path != "" {
			if rmErr := removeIfExists(staged.path); rmErr != nil {
				return JsonlPhysicalIdentity{}, &aggregateError{
					msg:  fmt.Sprintf(`failed to clean migration temporary "%s" after an earlier failure`, staged.path),
					errs: []error{err, rmErr},
				}
			}
		}
		return JsonlPhysicalIdentity{}, err
	}
	verified, err := VerifyJsonlCurrentGeneration(context.Background(), staged.path, options.Compression, id, eventCount, nil)
	if err != nil {
		return fail(err)
	}
	if verified.Bytes != staged.bytes || verified.Digest != staged.digest {
		return fail(errors.New("staged session generation changed during verification"))
	}
	if options.ValidateRelatedSources != nil {
		if err := options.ValidateRelatedSources(); err != nil {
			return fail(err)
		}
	}
	beforePublish, err := statIdentity(options.SourcePath)
	if err != nil {
		return fail(err)
	}
	if beforePublish != p.SourceIdentity {
		return fail(&JsonlGenerationSourceChangedError{Path: options.SourcePath})
	}
	published, err := publishCurrentExclusive(staged.path, options.CurrentPath)
	if err != nil && !published {
		return fail(err)
	}
	if published {
		_ = removeIfExists(staged.path) // a redundant stage removal failure is harmless
		staged.path = ""
		if err != nil {
			return JsonlPhysicalIdentity{}, err
		}
		return statPublished(options.CurrentPath)
	}
	winner, err := inspectExpectedCurrent(options.CurrentPath, func() (JsonlVerifiedGeneration, error) {
		candidate, err := VerifyJsonlCurrentGeneration(context.Background(), options.CurrentPath, options.Compression, id, eventCount, &JsonlExpectedPrefix{Bytes: staged.bytes, Digest: staged.digest})
		if err != nil {
			return candidate, err
		}
		if candidate.Bytes != staged.bytes || candidate.Digest != staged.digest {
			return candidate, errors.New("target bytes differ from the migrated generation")
		}
		return candidate, nil
	})
	if err != nil {
		return fail(err)
	}
	_ = removeIfExists(staged.path)
	return winner.Identity, nil
}

// PrepareJsonlMigration decodes a historical source into the current artifact.
func PrepareJsonlMigration(ctx context.Context, options PrepareJsonlMigrationOptions) (*PreparedJsonlMigration, error) {
	currentVersion := catalog.SessionFormatCatalog.CurrentVersion()
	suffix, err := assertGenerationPaths(options.SourcePath, options.SourceVersion, options.CurrentPath, currentVersion, options.Compression)
	if err != nil {
		return nil, err
	}
	if options.SourceVersion >= currentVersion {
		return nil, fmt.Errorf("migration preparation requires a historical source, got v%d", options.SourceVersion)
	}
	source, err := ReadStableJsonlFile(ctx, options.SourcePath)
	if err != nil {
		return nil, err
	}
	artifact, err := decodeStreamingMigration(ctx, source.Bytes, options.Compression, options.SourceVersion, options.CreateRestore, options.ValidateHistoricalHeader)
	if err != nil {
		if sf.IsUnsupportedMigration(err) {
			return nil, &JsonlGenerationUnsupportedMigrationError{FromVersion: options.SourceVersion, Reason: err}
		}
		return nil, err
	}
	if version := sf.HeaderVersion(artifact.Header); version != currentVersion {
		return nil, fmt.Errorf("format migration returned v%d, expected v%d", version, currentVersion)
	}
	if options.ValidateRelatedSources != nil {
		if err := options.ValidateRelatedSources(); err != nil {
			return nil, err
		}
	}
	return &PreparedJsonlMigration{SourceIdentity: source.Identity, Artifact: artifact, options: options, suffix: suffix}, nil
}

// ReadDecodedJsonlSource decodes one generation through createRestore,
// classifying any failure as a SessionFormatError.
func ReadDecodedJsonlSource(ctx context.Context, path string, version int, compression JsonlCompression, createRestore RestoreFactory) (*sf.Artifact, JsonlPhysicalIdentity, error) {
	source, err := ReadStableJsonlFile(ctx, path)
	if err != nil {
		return nil, JsonlPhysicalIdentity{}, err
	}
	artifact, err := decodeStreamingMigration(ctx, source.Bytes, compression, version, createRestore, nil)
	if err != nil {
		if ctxErr(ctx) != nil || sf.IsSessionFormatError(err) {
			return nil, JsonlPhysicalIdentity{}, err
		}
		return nil, JsonlPhysicalIdentity{}, &sf.Error{Message: err.Error(), Cause: err}
	}
	return artifact, source.Identity, nil
}
