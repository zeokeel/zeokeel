// Port of DSH packages/session/session-persistence-sqlite/src/cold.ts.
//
// Durable whole-Session JSONL archives owned by the SQLite store.

package sessionpersistencesqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/klauspost/compress/zstd"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	v3tov4 "github.com/zeokeel/zeokeel/packages/session/session-format-v3-to-v4"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// EventCodecCold is the codec reserved for an indexed event whose payload is
// in a cold archive.
const EventCodecCold = 254

// Uncompressed JSONL cap per archived Session; compressed frames allow
// Zstandard framing headroom.
const (
	maxArchiveBytes    = 256 * 1024 * 1024
	maxCompressedBytes = maxArchiveBytes + 1024*1024
)

var (
	uuidRE   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// coldArchive is the file identity and checksum pinned by the database.
type coldArchive struct {
	SegmentID int64
	Archive   string
	SHA256    string
	Bytes     int64
}

// parseArchiveRow validates a database locator before using it as a path.
func parseArchiveRow(r row) (coldArchive, error) {
	segment, ok1 := r.int("segment_id")
	archive, ok2 := r["archive"].(string)
	sum, ok3 := r["sha256"].(string)
	size, ok4 := r.int("bytes")
	if !ok1 || !ok2 || !uuidRE.MatchString(archive) || !ok3 || !sha256RE.MatchString(sum) || !ok4 || size <= 0 || size > maxCompressedBytes {
		return coldArchive{}, &zodIssue{"archive", "invalid cold archive locator"}
	}
	return coldArchive{SegmentID: segment, Archive: archive, SHA256: sum, Bytes: size}, nil
}

// coldSnapshot is the validated header, cut and events of an archive.
type coldSnapshot struct {
	meta                session.SessionHeader
	inheritedEventCount session.SessionLogOffset
	events              []session.SessionEvent
}

var (
	archiveEncoderOnce sync.Once
	archiveEncoder     *zstd.Encoder
)

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// archiveSession publishes a synced archive before the database can refer to
// it; nil when the history ends early or exceeds the byte cap.
func archiveSession(ctx context.Context, directory string, header session.SessionHeader, inheritedCount session.SessionLogOffset,
	history func(yield func(session.SessionEvent) error) error, eventCount int) (*coldArchive, error) {
	stored, err := materializeHeader(header, &inheritedCount)
	if err != nil {
		return nil, err
	}
	first := headerObject(stored)
	if stored.IsSeeded {
		first.Set("inheritedEventCount", float64(inheritedCount))
	}
	var text bytes.Buffer
	text.WriteString(sf.Stringify(first))
	text.WriteByte('\n')
	count := 0
	tooLarge := errors.New("too large")
	err = history(func(event session.SessionEvent) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := event.MarshalJSON()
		if err != nil {
			return err
		}
		if text.Len()+len(line)+1 > maxArchiveBytes {
			return tooLarge
		}
		text.Write(line)
		text.WriteByte('\n')
		count++
		return nil
	})
	if err == tooLarge {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if count != eventCount {
		return nil, nil
	}
	archiveEncoderOnce.Do(func() {
		archiveEncoder, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(12)), zstd.WithEncoderCRC(true))
	})
	compressed := archiveEncoder.EncodeAll(text.Bytes(), nil)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	archive := randomUUID()
	destination := filepath.Join(directory, archive+".jsonl.zst")
	staging := filepath.Join(directory, archive+".tmp")
	if err := publishNewFile(staging, destination, compressed); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(compressed)
	return &coldArchive{Archive: archive, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(compressed))}, nil
}

// publishNewFile writes a synced staging file and publishes it under a new
// name without replacing (link + directory fsync on POSIX, rename on Windows).
func publishNewFile(staging, destination string, content []byte) error {
	file, err := os.OpenFile(staging, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(staging)
	if _, err := file.Write(content); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return publishNew(staging, destination)
}

// readArchive verifies and decodes the complete archive.
func readArchive(ctx context.Context, directory string, locator coldArchive) (coldSnapshot, error) {
	file, err := os.Open(filepath.Join(directory, locator.Archive+".jsonl.zst"))
	if err != nil {
		return coldSnapshot{}, err
	}
	body, err := io.ReadAll(io.LimitReader(file, locator.Bytes+1))
	file.Close()
	if err != nil {
		return coldSnapshot{}, err
	}
	sum := sha256.Sum256(body)
	if int64(len(body)) != locator.Bytes || hex.EncodeToString(sum[:]) != locator.SHA256 {
		return coldSnapshot{}, errors.New("Cold Session archive does not match its recorded length and checksum")
	}
	decoder, err := zstd.NewReader(bytes.NewReader(body), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return coldSnapshot{}, err
	}
	defer decoder.Close()
	text, err := io.ReadAll(io.LimitReader(decoder, maxArchiveBytes+1))
	if err != nil {
		return coldSnapshot{}, err
	}
	if len(text) > maxArchiveBytes {
		return coldSnapshot{}, errors.New("Cold Session archive exceeds its decompressed size limit")
	}
	return scanArchive(ctx, text)
}

func scanArchive(ctx context.Context, text []byte) (coldSnapshot, error) {
	if len(text) == 0 || text[len(text)-1] != '\n' {
		return coldSnapshot{}, errors.New("Cold Session archive is not a complete JSONL log")
	}
	firstEnd := bytes.IndexByte(text, '\n')
	parsed, err := sf.ParseJSON(text[:firstEnd])
	if err != nil {
		return coldSnapshot{}, err
	}
	header, ok := sf.AsObject(parsed)
	if !ok || !sf.IsSafeInteger(header.At("version")) {
		return coldSnapshot{}, &zodIssue{"version", "expected integer"}
	}
	if version, _ := sf.AsNumber(header.At("version")); int(version) != session.SessionFormatVersion {
		return coldSnapshot{}, &sessionpersistence.SessionFormatUnsupportedError{Message: sessionpersistence.SessionFormatVersionRefusal(jsString(header.At("id")), int(version))}
	}
	var cut session.SessionLogOffset
	if raw := header.At("inheritedEventCount"); !sf.IsUndefined(raw) {
		n, ok := nonNegInt(raw)
		if !ok {
			return coldSnapshot{}, &zodIssue{"inheritedEventCount", "expected non-negative integer"}
		}
		cut = session.SessionLogOffset(n)
	}
	decoded, err := decodeHeader(header.Without("inheritedEventCount"))
	if err != nil {
		return coldSnapshot{}, err
	}
	meta, err := materializeHeader(decoded, &cut)
	if err != nil {
		return coldSnapshot{}, err
	}
	var events []session.SessionEvent
	for pos := firstEnd + 1; pos < len(text); {
		if err := ctx.Err(); err != nil {
			return coldSnapshot{}, err
		}
		end := pos + bytes.IndexByte(text[pos:], '\n')
		value, err := sf.ParseJSON(text[pos:end])
		if err != nil {
			return coldSnapshot{}, err
		}
		event, err := decodeEvent(value)
		if err != nil {
			return coldSnapshot{}, unsupportedOr(err)
		}
		events = append(events, event)
		pos = end + 1
	}
	if err := restoreV4(meta, cut, events); err != nil {
		return coldSnapshot{}, unsupportedOr(err)
	}
	return coldSnapshot{meta: meta, inheritedEventCount: cut, events: events}, nil
}

// unsupportedOr maps a format migration refusal to SessionFormatUnsupportedError.
func unsupportedOr(err error) error {
	if sf.IsUnsupportedMigration(err) {
		return &sessionpersistence.SessionFormatUnsupportedError{Message: err.Error()}
	}
	return err
}

// restoreV4 runs restoreReleasedV4Artifact over a complete decoded log.
func restoreV4(header session.SessionHeader, cut session.SessionLogOffset, events []session.SessionEvent) error {
	values := make([]sf.Event, len(events))
	for i, event := range events {
		values[i] = event.ToObject()
	}
	_, err := v3tov4.RestoreReleasedV4Artifact(&sf.Artifact{Header: headerObject(header), InheritedEventCount: int(cut), Events: values}, session.KnownSessionEventTypes)
	return err
}

func jsString(v sf.Value) string {
	if s, ok := v.(string); ok {
		return s
	}
	if sf.IsUndefined(v) {
		return "undefined"
	}
	return fmt.Sprint(sf.Stringify(v))
}
