// Port of DSH packages/experimental/deepseek-chat-import/tests/archive.host.spec.ts.

package deepseekchatimport

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const archiveLimit = 1024

type rejection struct {
	name      string
	oversized bool
	message   string
}

// archiveRecord records what a streaming pass offered, accepted, and rejected.
type archiveRecord struct {
	handler   ExportStreamHandler
	offered   []string
	delivered map[string][]byte
	order     []string
	rejected  []rejection
}

func recorder(selectEntry func(ExportEntryInfo) bool) *archiveRecord {
	if selectEntry == nil {
		selectEntry = func(ExportEntryInfo) bool { return true }
	}
	record := &archiveRecord{delivered: map[string][]byte{}, rejected: []rejection{}, offered: []string{}}
	record.handler = ExportStreamHandler{
		Select: func(entry ExportEntryInfo) bool {
			record.offered = append(record.offered, entry.Name)
			return selectEntry(entry)
		},
		Entry: func(entry ExportEntryInfo, data []byte) error {
			record.delivered[entry.Name] = data
			record.order = append(record.order, entry.Name)
			return nil
		},
		Reject: func(entry ExportEntryInfo, err *ExportEntryError) {
			record.rejected = append(record.rejected, rejection{entry.Name, err.Oversized, err.Message})
		},
	}
	return record
}

// incompressible is bytes that deflate cannot shrink.
func incompressible(size int) []byte {
	data := make([]byte, size)
	state := uint32(123456789)
	for index := range data {
		state = state*1103515245 + 12345
		data[index] = byte(state)
	}
	return data
}

func conversationZip(t *testing.T) []byte {
	return zipSync(t,
		textEntry("manifest.json", `{"export_format_version":3}`),
		textEntry("chat_sessions/a.json", `{"id":"a"}`),
		textEntry("chat_sessions/b.json", `{"id":"b"}`),
		entry("chat_sessions/a_files/img-1-x.png", []byte{1, 2, 3}),
	)
}

func mustOpen(t *testing.T, data []byte, limit int64) ExportArchive {
	t.Helper()
	archive, err := OpenExportArchive(context.Background(), data, limit)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return archive
}

func pass(t *testing.T, archive ExportArchive, selectEntry func(ExportEntryInfo) bool) *archiveRecord {
	t.Helper()
	record := recorder(selectEntry)
	if err := archive.Stream(context.Background(), record.handler); err != nil {
		t.Fatalf("stream: %v", err)
	}
	return record
}

func expectSourceError(t *testing.T, err error, reason, message string) {
	t.Helper()
	var source *ExportSourceError
	if !errors.As(err, &source) || source.Reason != reason || source.Message != message {
		t.Fatalf("error = %#v, want ExportSourceError(%s, %q)", err, reason, message)
	}
}

func expectRejected(t *testing.T, got []rejection, want ...rejection) {
	t.Helper()
	if want == nil {
		want = []rejection{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rejected = %#v, want %#v", got, want)
	}
}

func TestOpenExportArchive(t *testing.T) {
	t.Run("rejects bytes that are not a ZIP archive", func(t *testing.T) {
		_, err := OpenExportArchive(context.Background(), []byte("plain text"), archiveLimit)
		expectSourceError(t, err, ReasonUnreadableArchive, "the uploaded file is not a readable ZIP archive")
	})

	t.Run("rejects an archive that lists two entries under one name before any pass starts", func(t *testing.T) {
		data := duplicateNameZip(t, []zipEntry{textEntry("chat_sessions/a.json", `{"id":"a"}`), textEntry("chat_sessions/b.json", `{"id":"b"}`)},
			"chat_sessions/a.json", "chat_sessions/b.json")
		_, err := OpenExportArchive(context.Background(), data, archiveLimit)
		expectSourceError(t, err, ReasonUnreadableArchive, "the archive has more than one entry named chat_sessions/a.json")
	})

	t.Run("reads one entry by name and reports a missing one", func(t *testing.T) {
		archive := mustOpen(t, conversationZip(t), archiveLimit)
		data, found, err := archive.Read(context.Background(), "manifest.json")
		if err != nil || !found || string(data) != `{"export_format_version":3}` {
			t.Fatalf("manifest = %q %v %v", data, found, err)
		}
		data, found, err = archive.Read(context.Background(), "chat_sessions/a_files/img-1-x.png")
		if err != nil || !found || !reflect.DeepEqual(data, []byte{1, 2, 3}) {
			t.Fatalf("image = %v %v %v", data, found, err)
		}
		if _, found, err := archive.Read(context.Background(), "missing.png"); found || err != nil {
			t.Fatalf("missing = %v %v", found, err)
		}
	})

	t.Run("never yields more bytes than an entry declares", func(t *testing.T) {
		archive := mustOpen(t, misdeclaredZip(t, []zipEntry{leveled("chat_sessions/a.json", make([]byte, archiveLimit*64), 9)}, "chat_sessions/a.json", 16), archiveLimit)
		data, _, err := archive.Read(context.Background(), "chat_sessions/a.json")
		if err != nil || len(data) != 16 {
			t.Fatalf("read = %d bytes, %v", len(data), err)
		}
	})

	t.Run("reports a damaged entry when it is read by name", func(t *testing.T) {
		archive := mustOpen(t, damagedZip(t, []zipEntry{textEntry("chat_sessions/a.json", `{"id":"a"}`)}, "chat_sessions/a.json"), archiveLimit)
		_, _, err := archive.Read(context.Background(), "chat_sessions/a.json")
		var entryErr *ExportEntryError
		if !errors.As(err, &entryErr) || entryErr.Name() != "ExportEntryError" || entryErr.Oversized || entryErr.Message != "chat_sessions/a.json cannot be decompressed" {
			t.Fatalf("error = %#v", err)
		}
	})

	t.Run("refuses an oversized entry before inflating it", func(t *testing.T) {
		bomb := zipSync(t, leveled("chat_sessions/bomb.json", make([]byte, archiveLimit*64), 9))
		if len(bomb) >= archiveLimit {
			t.Fatalf("bomb is %d bytes", len(bomb))
		}
		archive := mustOpen(t, bomb, archiveLimit)
		_, _, err := archive.Read(context.Background(), "chat_sessions/bomb.json")
		var entryErr *ExportEntryError
		want := fmt.Sprintf("chat_sessions/bomb.json declares %d uncompressed bytes, more than the %d-byte entry limit", archiveLimit*64, archiveLimit)
		if !errors.As(err, &entryErr) || !entryErr.Oversized || entryErr.Message != want {
			t.Fatalf("error = %#v", err)
		}
	})
}

func TestExportArchiveStream(t *testing.T) {
	t.Run("visits every entry in archive order and inflates only the selected ones", func(t *testing.T) {
		archive := mustOpen(t, conversationZip(t), archiveLimit)
		record := pass(t, archive, func(entry ExportEntryInfo) bool {
			return strings.HasPrefix(entry.Name, "chat_sessions/") && strings.HasSuffix(entry.Name, ".json")
		})
		if !reflect.DeepEqual(record.offered, []string{"manifest.json", "chat_sessions/a.json", "chat_sessions/b.json", "chat_sessions/a_files/img-1-x.png"}) {
			t.Fatalf("offered = %v", record.offered)
		}
		if !reflect.DeepEqual(record.order, []string{"chat_sessions/a.json", "chat_sessions/b.json"}) {
			t.Fatalf("delivered = %v", record.order)
		}
		if string(record.delivered["chat_sessions/b.json"]) != `{"id":"b"}` {
			t.Fatalf("b = %q", record.delivered["chat_sessions/b.json"])
		}
		expectRejected(t, record.rejected)
	})

	t.Run("reports an entry whose declared uncompressed size exceeds the limit without inflating it", func(t *testing.T) {
		archive := mustOpen(t, zipSync(t,
			textEntry("manifest.json", `{"export_format_version":3}`),
			leveled("chat_sessions/bomb.json", make([]byte, archiveLimit*64), 9),
		), archiveLimit)
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/bomb.json", true,
			fmt.Sprintf("chat_sessions/bomb.json declares %d uncompressed bytes, more than the %d-byte entry limit", archiveLimit*64, archiveLimit)})
		if !reflect.DeepEqual(record.order, []string{"manifest.json"}) {
			t.Fatalf("delivered = %v", record.order)
		}
	})

	t.Run("reports a stored entry whose declared size disagrees with the bytes it holds as damage, not as oversize", func(t *testing.T) {
		// A stored entry is copied by its compressed size: declaring 16 bytes would otherwise let 1 KiB through.
		archive := mustOpen(t, misdeclaredZip(t, []zipEntry{leveled("chat_sessions/a.json", make([]byte, archiveLimit), 0)}, "chat_sessions/a.json", 16), archiveLimit)
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/a.json", false,
			fmt.Sprintf("chat_sessions/a.json declares 16 uncompressed bytes but stores %d bytes", archiveLimit)})
		if _, ok := record.delivered["chat_sessions/a.json"]; ok {
			t.Fatal("the entry was delivered")
		}
	})

	t.Run("reports a stored entry whose bytes exceed the limit as oversized", func(t *testing.T) {
		archive := mustOpen(t, misdeclaredZip(t, []zipEntry{leveled("chat_sessions/a.json", make([]byte, archiveLimit*2), 0)}, "chat_sessions/a.json", 16), archiveLimit)
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/a.json", true,
			fmt.Sprintf("chat_sessions/a.json stores %d bytes, more than the %d-byte entry limit", archiveLimit*2, archiveLimit)})
	})

	t.Run("stops accumulating an entry that yields more than the entry limit", func(t *testing.T) {
		// The central directory declares 16 bytes; the deflated data inflates to 64 KiB.
		archive := mustOpen(t, misdeclaredZip(t, []zipEntry{leveled("chat_sessions/big.json", make([]byte, archiveLimit*64), 9)}, "chat_sessions/big.json", 16), archiveLimit)
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/big.json", true,
			fmt.Sprintf("chat_sessions/big.json yields more than the %d-byte entry limit", archiveLimit)})
	})

	t.Run("stops accumulating an entry that yields more bytes than it declares", func(t *testing.T) {
		declared := archiveLimit * 100
		archive := mustOpen(t, misdeclaredZip(t, []zipEntry{leveled("chat_sessions/big.json", incompressible(declared*3), 9)}, "chat_sessions/big.json", uint32(declared)), int64(declared*5))
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/big.json", false,
			fmt.Sprintf("chat_sessions/big.json yields more bytes than the %d bytes it declares", declared)})
	})

	t.Run("reports a damaged entry and keeps streaming the entries after it", func(t *testing.T) {
		archive := mustOpen(t, damagedZip(t, []zipEntry{
			textEntry("manifest.json", `{"export_format_version":3}`),
			textEntry("chat_sessions/a.json", `{"id":"a"}`),
			textEntry("chat_sessions/b.json", `{"id":"b"}`),
		}, "chat_sessions/a.json"), archiveLimit)
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/a.json", false, "chat_sessions/a.json cannot be decompressed"})
		if string(record.delivered["chat_sessions/b.json"]) != `{"id":"b"}` {
			t.Fatalf("b = %q", record.delivered["chat_sessions/b.json"])
		}
	})

	t.Run("reports a damaged entry the archive ends on", func(t *testing.T) {
		archive := mustOpen(t, damagedZip(t, []zipEntry{
			textEntry("manifest.json", `{"export_format_version":3}`),
			textEntry("chat_sessions/only.json", `{"id":"only"}`),
		}, "chat_sessions/only.json"), archiveLimit)
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/only.json", false, "chat_sessions/only.json cannot be decompressed"})
	})

	t.Run("rejects an archive whose data record its directory does not list", func(t *testing.T) {
		archive := mustOpen(t, localNameZip(t, []zipEntry{
			textEntry("manifest.json", `{"export_format_version":3}`),
			textEntry("chat_sessions/a.json", `{"id":"a"}`),
		}, "chat_sessions/a.json", "chat_sessions/z.json"), archiveLimit)
		err := archive.Stream(context.Background(), recorder(nil).handler)
		expectSourceError(t, err, ReasonUnreadableArchive, "the archive contains chat_sessions/z.json, which its directory does not list")
	})

	t.Run("rejects an archive whose data records do not fit the bytes it carries", func(t *testing.T) {
		archive := mustOpen(t, localCompressedSizeZip(t, []zipEntry{
			textEntry("manifest.json", `{"export_format_version":3}`),
			textEntry("chat_sessions/a.json", `{"id":"a"}`),
		}, "chat_sessions/a.json"), archiveLimit)
		err := archive.Stream(context.Background(), recorder(nil).handler)
		expectSourceError(t, err, ReasonUnreadableArchive, "the uploaded file is not a readable ZIP archive")
	})

	t.Run("delivers an empty entry as no bytes", func(t *testing.T) {
		archive := mustOpen(t, zipSync(t, entry("chat_sessions/empty.json", []byte{})), archiveLimit)
		record := pass(t, archive, nil)
		data, ok := record.delivered["chat_sessions/empty.json"]
		if !ok || len(data) != 0 {
			t.Fatalf("empty = %v %v", data, ok)
		}
	})

	t.Run("stops accumulating an entry that yields more than the limit", func(t *testing.T) {
		large := archiveLimit * 256
		archive := mustOpen(t, misdeclaredZip(t, []zipEntry{leveled("chat_sessions/big.json", make([]byte, large*4), 9)}, "chat_sessions/big.json", 16), int64(large))
		record := pass(t, archive, nil)
		expectRejected(t, record.rejected, rejection{"chat_sessions/big.json", true,
			fmt.Sprintf("chat_sessions/big.json yields more than the %d-byte entry limit", large)})
	})

	t.Run("stops at cancellation", func(t *testing.T) {
		closed := errors.New("closed")
		aborted := func() context.Context {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(closed)
			return ctx
		}
		if _, err := OpenExportArchive(aborted(), zipSync(t), archiveLimit); !errors.Is(err, closed) {
			t.Fatalf("open = %v", err)
		}
		archive := mustOpen(t, zipSync(t, textEntry("chat_sessions/a.json", `{"id":"a"}`)), archiveLimit)
		if err := archive.Stream(aborted(), recorder(nil).handler); !errors.Is(err, closed) {
			t.Fatalf("stream = %v", err)
		}
		if _, _, err := archive.Read(aborted(), "chat_sessions/a.json"); !errors.Is(err, closed) {
			t.Fatalf("read = %v", err)
		}
		// A read in flight is terminated when the signal aborts.
		large := mustOpen(t, zipSync(t, textEntry("chat_sessions/big.json", strings.Repeat("x", 600_000))), 1024*1024)
		if _, _, err := large.Read(&abortAfter{checks: 1, cause: closed}, "chat_sessions/big.json"); !errors.Is(err, closed) {
			t.Fatalf("read in flight = %v", err)
		}
		// Cancelling while an accepted entry is handled ends the pass before the next chunk.
		ctx, cancel := context.WithCancelCause(context.Background())
		record := recorder(nil)
		cancelling := record.handler
		cancelling.Entry = func(entry ExportEntryInfo, data []byte) error {
			cancel(closed)
			return record.handler.Entry(entry, data)
		}
		if err := archive.Stream(ctx, cancelling); !errors.Is(err, closed) {
			t.Fatalf("stream = %v", err)
		}
	})
}

// abortAfter is a context that becomes cancelled with cause after `checks`
// calls to Err: the cancellation lands while the read is in flight.
type abortAfter struct {
	checks int64
	calls  atomic.Int64
	cause  error
}

func (c *abortAfter) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *abortAfter) Done() <-chan struct{}       { return nil }
func (c *abortAfter) Value(any) any               { return nil }
func (c *abortAfter) Err() error {
	if c.calls.Add(1) > c.checks {
		return c.cause
	}
	return nil
}

func TestArchiveEntryChecks(t *testing.T) {
	t.Run("lists an archive with no entries without delivering anything", func(t *testing.T) {
		archive := mustOpen(t, zipSync(t), archiveLimit)
		record := pass(t, archive, nil)
		if len(record.offered) != 0 || len(record.rejected) != 0 {
			t.Fatalf("record = %+v", record)
		}
	})

	t.Run("keeps a ZIP that stores entries without compression readable", func(t *testing.T) {
		archive := mustOpen(t, zipSync(t, leveled("chat_sessions/a.json", []byte("stored"), 0)), archiveLimit)
		record := pass(t, archive, nil)
		if string(record.delivered["chat_sessions/a.json"]) != "stored" {
			t.Fatalf("stored = %q", record.delivered["chat_sessions/a.json"])
		}
	})
}
