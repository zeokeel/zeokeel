// Port of DSH packages/experimental/deepseek-chat-import/src/archive.ts.
//
// In-memory view of one DeepSeek chat export ZIP archive. Opening reads the
// central directory; a streaming pass walks the local file records in archive
// order and inflates only the entries it is asked for, and a by-name read
// serves a targeted fetch of one entry. DSH reads the archive with fflate
// (`unzip` for the directory and by-name reads, `Unzip` for the streaming
// pass); Go reads the directory with archive/zip and walks the local records
// itself, with the same checks and messages.

package deepseekchatimport

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// ExportEntryInfo is one entry the archive directory lists.
type ExportEntryInfo struct {
	// Name is the entry name, such as `manifest.json` or
	// `chat_sessions/{id}.json`.
	Name string
	// Size is the compressed size, in bytes.
	Size int64
	// OriginalSize is the declared uncompressed size, in bytes.
	OriginalSize int64
	// Compression is the ZIP compression method: 0 is stored, 8 is deflated.
	Compression uint16
}

// ExportStreamHandler is how one streaming pass handles each entry it is
// shown.
type ExportStreamHandler struct {
	// Select decides whether one entry's bytes are needed, before it is
	// inflated: true delivers them to Entry, false skips the entry.
	Select func(entry ExportEntryInfo) bool
	// Entry consumes one entry Select accepted, with its complete uncompressed
	// bytes; the pass waits for it before delivering the next entry.
	Entry func(entry ExportEntryInfo, data []byte) error
	// Reject reports one entry the pass could not deliver (the failed size
	// check or the inflation failure); the pass continues with the next entry.
	Reject func(entry ExportEntryInfo, err *ExportEntryError)
}

// ExportSourceError is an upload that cannot be imported as a whole; Reason
// selects the user-facing explanation.
type ExportSourceError struct {
	Reason  DeepseekChatImportFailureReason
	Message string
	Cause   error
}

// Error implements error.
func (e *ExportSourceError) Error() string { return e.Message }

// Unwrap returns the underlying cause.
func (e *ExportSourceError) Unwrap() error { return e.Cause }

// Name is DSH's `error.name`.
func (e *ExportSourceError) Name() string { return "ExportSourceError" }

// ExportEntryError is one entry that cannot be read: it exceeds the
// per-entry byte limit (Oversized), or its data is damaged.
type ExportEntryError struct {
	Message   string
	Oversized bool
	Cause     error
}

// Error implements error.
func (e *ExportEntryError) Error() string { return e.Message }

// Unwrap returns the underlying cause.
func (e *ExportEntryError) Unwrap() error { return e.Cause }

// Name is DSH's `error.name`.
func (e *ExportEntryError) Name() string { return "ExportEntryError" }

// ExportArchive is the read-only view of one export archive.
type ExportArchive interface {
	// Stream runs one streaming pass over the archive in entry order. Only the
	// entries handler.Select accepts are inflated, one at a time; the pass
	// waits for each accepted entry to be handled. An entry that declares a
	// small size but inflates past the per-entry limit keeps inflating until
	// the entry ends: the limit then stops the bytes being kept, not the work
	// being done. It fails with ExportSourceError `unreadable-archive` when a
	// data record is not in the directory or the bytes cannot be read as a ZIP
	// archive, and with the cancellation cause.
	Stream(ctx context.Context, handler ExportStreamHandler) error
	// Read decompresses one entry by name; found is false when the archive
	// has no such entry. It returns at most the size the entry declares: an
	// entry that inflates to more is truncated to that size, while Stream
	// reports the same condition as a size failure. It fails with
	// *ExportEntryError when the entry declares or stores more than the
	// per-entry byte limit, declares a stored size other than the bytes it
	// holds, or cannot be inflated, and with the cancellation cause.
	Read(ctx context.Context, entry string) (data []byte, found bool, err error)
}

// unreadableArchive is the archive-level failure of bytes that are not a
// readable ZIP archive.
func unreadableArchive(cause error) *ExportSourceError {
	return &ExportSourceError{Reason: ReasonUnreadableArchive, Message: "the uploaded file is not a readable ZIP archive", Cause: cause}
}

// cancelled reports the cancellation cause of ctx, or nil.
func cancelled(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return nil
}

type exportArchive struct {
	data          []byte
	maxEntryBytes int64
	directory     map[string]*zip.File
	// byDataOffset finds the directory record of a local record whose sizes
	// follow its data in a data descriptor.
	byDataOffset map[int64]*zip.File
}

// OpenExportArchive opens an export archive held in memory. Opening reads
// only the ZIP central directory; entries are inflated when a pass or a read
// asks for them. It fails with ExportSourceError `unreadable-archive` when
// the bytes are not a readable ZIP archive or carry more than one entry with
// the same name.
func OpenExportArchive(ctx context.Context, archive []byte, maxEntryBytes int64) (ExportArchive, error) {
	if err := cancelled(ctx); err != nil {
		return nil, err
	}
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		if cause := cancelled(ctx); cause != nil {
			return nil, cause
		}
		return nil, unreadableArchive(err)
	}
	opened := &exportArchive{
		data: archive, maxEntryBytes: maxEntryBytes,
		directory: map[string]*zip.File{}, byDataOffset: map[int64]*zip.File{},
	}
	// Read selects by name, so duplicate names would inflate every match and
	// bypass the per-entry limit; the streaming pass relies on unique names too.
	for _, file := range reader.File {
		if _, seen := opened.directory[file.Name]; seen {
			return nil, &ExportSourceError{Reason: ReasonUnreadableArchive, Message: "the archive has more than one entry named " + file.Name}
		}
		opened.directory[file.Name] = file
		if offset, err := file.DataOffset(); err == nil {
			opened.byDataOffset[offset] = file
		}
	}
	return opened, nil
}

func infoOf(file *zip.File) ExportEntryInfo {
	return ExportEntryInfo{
		Name: file.Name, Size: int64(file.CompressedSize64), OriginalSize: int64(file.UncompressedSize64), Compression: file.Method,
	}
}

// Read implements ExportArchive.
func (a *exportArchive) Read(ctx context.Context, entry string) ([]byte, bool, error) {
	if err := cancelled(ctx); err != nil {
		return nil, false, err
	}
	file, found := a.directory[entry]
	if !found {
		return nil, false, nil
	}
	info := infoOf(file)
	if rejected := entrySizeError(info, a.maxEntryBytes); rejected != nil {
		return nil, true, rejected
	}
	damaged := func(cause error) (*ExportEntryError, error) {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		return &ExportEntryError{Message: entry + " cannot be decompressed", Cause: cause}, nil
	}
	raw, err := file.OpenRaw()
	if err != nil {
		entryErr, cause := damaged(err)
		if cause != nil {
			return nil, true, cause
		}
		return nil, true, entryErr
	}
	var source io.Reader
	switch file.Method {
	case zip.Store:
		source = raw
	case zip.Deflate:
		inflater := flate.NewReader(raw)
		defer inflater.Close()
		source = inflater
	default:
		entryErr, cause := damaged(fmt.Errorf("unknown compression type %d", file.Method))
		if cause != nil {
			return nil, true, cause
		}
		return nil, true, entryErr
	}
	data, err := io.ReadAll(io.LimitReader(&contextReader{ctx: ctx, reader: source}, info.OriginalSize))
	if err != nil {
		entryErr, cause := damaged(err)
		if cause != nil {
			return nil, true, cause
		}
		return nil, true, entryErr
	}
	if err := cancelled(ctx); err != nil {
		return nil, true, err
	}
	return data, true, nil
}

// contextReader ends a read once ctx is cancelled.
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := cancelled(r.ctx); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

const (
	localFileSignature      = 0x04034b50
	dataDescriptorSignature = 0x08074b50
	localHeaderBytes        = 30
)

// Stream implements ExportArchive: the local file records are walked in
// archive order; the central directory supplies each entry's declared sizes
// before its data is inflated.
func (a *exportArchive) Stream(ctx context.Context, handler ExportStreamHandler) error {
	if err := cancelled(ctx); err != nil {
		return err
	}
	data := a.data
	size := int64(len(data))
	for position := int64(0); position+4 <= size && binary.LittleEndian.Uint32(data[position:]) == localFileSignature; {
		if position+localHeaderBytes > size {
			return unreadableArchive(errors.New("truncated local file header"))
		}
		header := data[position : position+localHeaderBytes]
		flags := binary.LittleEndian.Uint16(header[6:])
		method := binary.LittleEndian.Uint16(header[8:])
		compressed := int64(binary.LittleEndian.Uint32(header[18:]))
		nameLength := int64(binary.LittleEndian.Uint16(header[26:]))
		extraLength := int64(binary.LittleEndian.Uint16(header[28:]))
		start := position + localHeaderBytes + nameLength + extraLength
		if start > size {
			return unreadableArchive(errors.New("truncated local file header"))
		}
		name := string(data[position+localHeaderBytes : position+localHeaderBytes+nameLength])
		info, listed := a.directory[name]
		if !listed {
			return &ExportSourceError{Reason: ReasonUnreadableArchive, Message: "the archive contains " + name + ", which its directory does not list"}
		}
		descriptor := flags&0x8 != 0
		if descriptor || compressed == 0xffffffff {
			record, ok := a.byDataOffset[start]
			if !ok {
				return unreadableArchive(errors.New("a data record has no directory record"))
			}
			compressed = int64(record.CompressedSize64)
		}
		end := start + compressed
		if end > size {
			return unreadableArchive(errors.New("a data record exceeds the archive"))
		}
		entry := infoOf(info)
		if rejected := entrySizeError(entry, a.maxEntryBytes); rejected != nil {
			handler.Reject(entry, rejected)
		} else if handler.Select(entry) {
			kept, failure, err := a.inflate(entry, method, data[start:end])
			if err != nil {
				return err
			}
			if failure != nil {
				handler.Reject(entry, failure)
			} else if err := handler.Entry(entry, kept); err != nil {
				return err
			}
		}
		if err := cancelled(ctx); err != nil {
			return err
		}
		position = end
		if descriptor {
			if end+4 <= size && binary.LittleEndian.Uint32(data[end:]) == dataDescriptorSignature {
				position += 4
			}
			position += 12
		}
	}
	return cancelled(ctx)
}

// inflate decodes one accepted entry. Bytes past the limit are counted but
// not kept; the entry is then reported as oversized instead of being
// delivered. A decoder failure outranks a size failure.
func (a *exportArchive) inflate(entry ExportEntryInfo, method uint16, raw []byte) ([]byte, *ExportEntryError, error) {
	var source io.Reader
	switch method {
	case zip.Store:
		source = bytes.NewReader(raw)
	case zip.Deflate:
		inflater := flate.NewReader(bytes.NewReader(raw))
		defer inflater.Close()
		source = inflater
	default:
		return nil, nil, unreadableArchive(fmt.Errorf("unknown compression type %d", method))
	}
	var kept bytes.Buffer
	received, err := io.Copy(&kept, io.LimitReader(source, a.maxEntryBytes))
	if err == nil {
		var rest int64
		rest, err = io.Copy(io.Discard, source)
		received += rest
	}
	if err != nil {
		return nil, &ExportEntryError{Message: entry.Name + " cannot be decompressed", Cause: err}, nil
	}
	if failure := sizeFailure(entry, received, a.maxEntryBytes); failure != nil {
		return nil, failure, nil
	}
	return append([]byte{}, kept.Bytes()...), nil, nil
}

// sizeFailure reports why an inflated entry exceeds the per-entry limit or
// the size it declared; nil when the entry yielded at most what it promised.
func sizeFailure(entry ExportEntryInfo, received, maxEntryBytes int64) *ExportEntryError {
	if received > maxEntryBytes {
		return &ExportEntryError{Message: fmt.Sprintf("%s yields more than the %d-byte entry limit", entry.Name, maxEntryBytes), Oversized: true}
	}
	if received > entry.OriginalSize {
		return &ExportEntryError{Message: fmt.Sprintf("%s yields more bytes than the %d bytes it declares", entry.Name, entry.OriginalSize)}
	}
	return nil
}

// entrySizeError reports why one entry exceeds the per-entry limit or
// disagrees with its declared size; nil when the entry is acceptable.
func entrySizeError(entry ExportEntryInfo, maxEntryBytes int64) *ExportEntryError {
	if entry.OriginalSize > maxEntryBytes {
		return &ExportEntryError{Message: fmt.Sprintf("%s declares %d uncompressed bytes, more than the %d-byte entry limit", entry.Name, entry.OriginalSize, maxEntryBytes), Oversized: true}
	}
	if entry.Size > maxEntryBytes {
		return &ExportEntryError{Message: fmt.Sprintf("%s stores %d bytes, more than the %d-byte entry limit", entry.Name, entry.Size, maxEntryBytes), Oversized: true}
	}
	// A ZIP_STORED entry is copied by its compressed size; the declared and
	// stored sizes must therefore agree.
	if entry.Compression == zip.Store && entry.Size != entry.OriginalSize {
		return &ExportEntryError{Message: fmt.Sprintf("%s declares %d uncompressed bytes but stores %d bytes", entry.Name, entry.OriginalSize, entry.Size)}
	}
	return nil
}
