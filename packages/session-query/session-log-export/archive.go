// Port of DSH packages/session-query/session-log-export/src/archive.ts.
//
// Host-side session-log download: streams one ZIP archive whose files are the
// sessions' logical session logs plus every referenced attachment. Each log is
// read through a persistence read handle and serialized here as canonical
// JSONL — one header line, then one line per validated event — so every
// backend exports identically. The root log uses the current generation's
// canonical `session[.vN].jsonl` name; each subagent descendant uses
// `subagents/<id>/session[.vN].jsonl`; each image referenced by any included
// log sits under `media/<attachmentId>.<ext>` (content-addressed); each
// generic file under `files/<prefix>/<digest>/<name>`, streamed from the
// attachment store. No manifest is written. Before each live session's log
// read, the SessionStore flush barrier makes the in-memory log durable.
// Request abort and response-consumer cancellation share one producer
// context and terminate the active compressor. The archive is produced
// incrementally into a pipe, so a slow consumer bounds accumulation (Go:
// archive/zip + compress/flate in place of fflate; see PARITY.md).

package sessionlogexport

import (
	"archive/zip"
	"compress/flate"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SessionLogCompressionLevel is a valid DEFLATE level (0–9).
type SessionLogCompressionLevel = int

// DefaultSessionLogCompressionLevel is the balanced default used when Session
// export configuration omits a compression level.
const DefaultSessionLogCompressionLevel SessionLogCompressionLevel = 6

// SessionLineageNode is one detached lineage record (DSH SessionLineageNode,
// narrowed to what export reads): the node's stored header and its direct
// children, each carrying its own recursive descendants.
type SessionLineageNode struct {
	Header      session.SessionHeader
	Descendants []SessionLineageNode
}

// SessionQuery is the part of DSH's `sessionQuery` service this package reads
// (DSH `readSession(id).events` and `traceSession(id, signal).descendants`).
type SessionQuery interface {
	// ReadSessionEvents returns one Session's complete logical event snapshot.
	// A missing Session fails with code SESSION_QUERY_SESSION_NOT_FOUND.
	ReadSessionEvents(id session.SessionID) ([]session.SessionEvent, error)
	// TraceSessionDescendants returns the target's descendant lineage nodes.
	TraceSessionDescendants(signal context.Context, id session.SessionID) ([]SessionLineageNode, error)
}

// SessionQueryKey is the `sessionQuery` service as this package consumes it.
var SessionQueryKey = cordis.NewServiceKey[SessionQuery]("sessionQuery")

// SessionLogExportDeps are the services a session-log export needs (nil =
// not mounted; the live-session store is optional).
type SessionLogExportDeps struct {
	SessionQuery       SessionQuery
	SessionPersistence persistence.SessionPersistence
	Attachments        attachment.AttachmentStore
	Sessions           *session.SessionStore
}

// SessionLogExportDepsOf resolves the persistence, session-query, attachment,
// and live-session services a log export needs.
func SessionLogExportDepsOf(ctx cordis.Context) SessionLogExportDeps {
	var deps SessionLogExportDeps
	deps.SessionQuery, _ = sessionQueryOf(ctx)
	deps.SessionPersistence, _ = ctx.Get(persistence.Key)
	deps.Attachments, _ = ctx.Get(attachment.Key)
	deps.Sessions, _ = ctx.Get(session.Key)
	return deps
}

func aborted(signal context.Context) error {
	if signal != nil && signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// FlushLiveSessionLog flushes one currently live session through the store's
// authoritative durability barrier immediately before its logical log is
// read. A cold or absent id has no in-memory work to flush.
func FlushLiveSessionLog(signal context.Context, sessions *session.SessionStore, id session.SessionID) error {
	if err := aborted(signal); err != nil {
		return err
	}
	if sessions == nil {
		return nil
	}
	live, ok := sessions.Get(id)
	if !ok {
		return nil
	}
	if _, err := sessions.Flush(orBackground(signal), live); err != nil {
		return err
	}
	return aborted(signal)
}

func orBackground(signal context.Context) context.Context {
	if signal == nil {
		return context.Background()
	}
	return signal
}

// SessionLogFilename is the current generation's canonical base filename for
// every exported session log.
var SessionLogFilename = func() string {
	name, err := sf.SessionFormatLogFilename(float64(session.SessionFormatVersion))
	if err != nil {
		panic(err)
	}
	return name
}()

// SerializeSessionLog serializes one session's logical log as canonical JSONL
// text: the physical header line, then one line per event, with a trailing
// newline.
func SerializeSessionLog(header session.SessionHeader, events []session.SessionEvent) string {
	// Match the current physical header. The inherited cut is represented by
	// the tagged session/end-seed event; delegationDepth is required on disk,
	// so an omitted top-level depth is 0.
	line := sf.NewObject("type", "session", "version", float64(header.Version), "id", string(header.ID), "createdAt", float64(header.CreatedAt))
	if header.Cwd != "" {
		line.Set("cwd", header.Cwd)
	}
	if header.ParentSession != "" {
		line.Set("parentSession", string(header.ParentSession))
	}
	line.Set("isSeeded", header.IsSeeded)
	if header.Origin != "" {
		line.Set("origin", string(header.Origin))
	}
	depth := 0
	if header.DelegationDepth != nil {
		depth = *header.DelegationDepth
	}
	line.Set("delegationDepth", float64(depth))
	if header.AgentPreset != "" {
		line.Set("agentPreset", header.AgentPreset)
	}
	var b strings.Builder
	b.WriteString(sf.Stringify(line))
	for _, event := range events {
		b.WriteByte('\n')
		b.WriteString(sf.Stringify(event.ToObject()))
	}
	b.WriteByte('\n')
	return b.String()
}

// ReadSessionLogText reads one session's complete logical log through a read
// handle and serializes it; ok is false when the session does not exist.
// Absence is Open's decision; every other failure stays fail-loud.
func ReadSessionLogText(signal context.Context, store persistence.SessionPersistence, id session.SessionID) (text string, ok bool, err error) {
	signal = orBackground(signal)
	handle, err := store.Open(signal, id, persistence.AccessRead)
	if err != nil {
		var notFound *persistence.SessionPersistenceNotFoundError
		if errors.As(err, &notFound) {
			return "", false, nil
		}
		return "", false, err
	}
	defer func() {
		if closeErr := handle.Close(); err == nil && closeErr != nil {
			text, ok, err = "", false, closeErr
		}
	}()
	result, err := handle.Read(signal, 0, persistence.ReadAll)
	if err != nil {
		return "", false, err
	}
	return SerializeSessionLog(handle.Header(), result.Events), true, nil
}

// mediaTypeExtensions is the zip extension for each accepted raster media type.
var mediaTypeExtensions = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/webp": "webp",
	"image/gif":  "gif",
}

func mediaEntryPath(ref attachment.ImageAttachmentRef) string {
	extension, ok := mediaTypeExtensions[string(ref.MediaType)]
	if !ok {
		extension = "undefined"
	}
	return "media/" + string(ref.AttachmentID) + "." + extension
}

var unsafeFileName = regexp.MustCompile(`[\\/\x00-\x1f\x7f]`)

// fileEntryPath is the archive path that preserves one stored file
// reference's digest and name.
func fileEntryPath(ref attachment.FileAttachmentRef) string {
	digest := strings.TrimPrefix(string(ref.AttachmentID), "sha256:")
	name := unsafeFileName.ReplaceAllString(ref.Name, "_")
	if name == "." || name == ".." || name == "" {
		name = "file"
	}
	prefix := digest
	if len(prefix) > 2 {
		prefix = prefix[:2]
	}
	return "files/" + prefix + "/" + digest + "/" + name
}

// orderedRefs is a JS Map: insertion-ordered, a re-set keeps the position.
type orderedRefs[T any] struct {
	keys   []string
	values map[string]T
}

func newOrderedRefs[T any]() *orderedRefs[T] {
	return &orderedRefs[T]{values: map[string]T{}}
}

func (m *orderedRefs[T]) set(key string, value T) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

type attachmentRefs struct {
	images *orderedRefs[attachment.ImageAttachmentRef]
	files  *orderedRefs[attachment.FileAttachmentRef]
}

func newAttachmentRefs() attachmentRefs {
	return attachmentRefs{images: newOrderedRefs[attachment.ImageAttachmentRef](), files: newOrderedRefs[attachment.FileAttachmentRef]()}
}

func decodeRef[T any](value sf.Value) (T, bool) {
	var out T
	encoded, err := sf.MarshalJS(value)
	if err != nil {
		return out, false
	}
	if err := jsonUnmarshal(encoded, &out); err != nil {
		return out, false
	}
	return out, true
}

// collectAttachmentRefs collects direct attachment blocks from one declared
// content array.
func (refs attachmentRefs) collect(content sf.Value) {
	blocks, ok := sf.AsArray(content)
	if !ok {
		return
	}
	for _, value := range blocks {
		block, ok := sf.AsObject(value)
		if !ok {
			continue
		}
		kind, _ := sf.AsString(block.At("type"))
		ref, ok := sf.AsObject(block.At("attachment"))
		if !ok {
			continue
		}
		switch kind {
		case "image":
			if image, ok := decodeRef[attachment.ImageAttachmentRef](ref); ok {
				refs.images.set(jsString(ref.At("attachmentId")), image)
			}
		case "file":
			if file, ok := decodeRef[attachment.FileAttachmentRef](ref); ok {
				refs.files.set(jsString(ref.At("attachmentId"))+"\x00"+jsString(ref.At("name")), file)
			}
		}
	}
}

// collectEvent collects references only from declared first-party content
// fields and completed Assistant blocks. Unknown events and unrelated payload
// fields remain opaque.
func (refs attachmentRefs) collectEvent(event sf.Value) {
	row, ok := sf.AsObject(event)
	if !ok {
		return
	}
	data := row.At("data")
	if _, ok := sf.AsObject(data); !ok {
		if _, isArray := sf.AsArray(data); !isArray {
			return
		}
	}
	kind, _ := sf.AsString(row.At("type"))
	switch kind {
	case "user/message", "tool/ptc-dispatch":
		refs.collect(member(data, "content"))
		return
	case "system/message", "developer/message", "tool/result", "team/message/queued":
		refs.collect(member(member(data, "message"), "content"))
		return
	case "agent/inbox/spliced":
		messages, ok := sf.AsArray(member(data, "inserted"))
		if !ok {
			return
		}
		for _, message := range messages {
			if _, ok := sf.AsObject(message); ok {
				refs.collect(member(message, "content"))
			}
		}
		return
	case "compaction/summary":
		refs.collect(member(data, "summary"))
		refs.collect(member(data, "rawOutput"))
		return
	case "assistant/message":
		refs.collect(member(member(data, "message"), "content"))
	case "assistant/attempt":
	default:
		return
	}
	stream, ok := sf.AsArray(member(data, "stream"))
	if !ok {
		return
	}
	for _, record := range stream {
		chunk := member(record, "chunk")
		if stringMember(record, "type") == "chunk" && stringMember(chunk, "type") == "block-end" {
			refs.collect([]sf.Value{member(chunk, "block")})
		}
	}
}

// remember collects the distinct attachment references one stored artifact
// text names. Lines that fail to parse cannot reference attachments.
func (refs attachmentRefs) remember(content string) {
	for _, line := range strings.Split(content, "\n") {
		if line == "" {
			continue
		}
		event, err := sf.ParseJSON([]byte(line))
		if err != nil {
			continue
		}
		refs.collectEvent(event)
	}
}

// safeSessionIDSegment is one safe zip path segment from an untrusted
// session id: `../`, dot segments, and separators are neutralized.
var unsafeSegment = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func safeSessionIDSegment(id string) string {
	// JS replaces per UTF-16 code unit: an astral character becomes "__".
	var b strings.Builder
	for _, r := range id {
		if unsafeSegment.MatchString(string(r)) {
			if r > 0xFFFF {
				b.WriteString("__")
			} else {
				b.WriteByte('_')
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SessionLogZipFilename is the export archive filename for one root session.
func SessionLogZipFilename(sessionID string) string {
	return "dsh-session-" + safeSessionIDSegment(sessionID) + ".zip"
}

// missingAttachmentsFilename names the attachment objects this export could
// not include.
const missingAttachmentsFilename = "attachments-missing.txt"

// isUnreadableReference reports whether an attachment read failed because
// the reference names nothing this backend can read.
func isUnreadableReference(err error) bool {
	code, ok := harnesserror.CodeOf(err)
	return ok && (code == "ATTACHMENT_NOT_FOUND" || code == "INVALID_ATTACHMENT_REF")
}

// SessionLogZipEntry is one exported file: exactly one of Content (a
// serialized session log), Data (an image), or Chunks (a streamed file).
type SessionLogZipEntry struct {
	Path    string
	Content *string
	Data    []byte
	Chunks  io.Reader
}

// pushChunkBytes is how many bytes one zip write carries.
const pushChunkBytes = 1 << 16

// SessionLogZipEntries yields the export entries in zip order: the preloaded
// root log first, then every subagent descendant in lineage order (each
// flushed when live and read right before it is yielded), then every
// distinct attachment referenced by the included logs, then the missing
// attachments report. yield returning an error stops the walk with it.
func SessionLogZipEntries(signal context.Context, deps SessionLogExportDeps, rootContent string, sessionID session.SessionID, includeDescendants bool, yield func(SessionLogZipEntry) error) error {
	signal = orBackground(signal)
	refs := newAttachmentRefs()
	refs.remember(rootContent)
	if err := yield(SessionLogZipEntry{Path: SessionLogFilename, Content: &rootContent}); err != nil {
		return err
	}
	if includeDescendants {
		seen := map[session.SessionID]bool{sessionID: true}
		var collect func(nodes []SessionLineageNode) error
		collect = func(nodes []SessionLineageNode) error {
			for _, node := range nodes {
				if err := aborted(signal); err != nil {
					return err
				}
				id := node.Header.ID
				// Only delegated subagents are descendant logs; a side
				// conversation or an ordinary fork is a separate conversation.
				if node.Header.Origin != session.OriginSubagent || seen[id] {
					continue
				}
				seen[id] = true
				if err := FlushLiveSessionLog(signal, deps.Sessions, id); err != nil {
					return err
				}
				content, ok, err := ReadSessionLogText(signal, deps.SessionPersistence, id)
				if err != nil {
					return err
				}
				if err := aborted(signal); err != nil {
					return err
				}
				if !ok {
					return fmt.Errorf("subagent %q has no stored log", string(id))
				}
				refs.remember(content)
				if err := yield(SessionLogZipEntry{Path: "subagents/" + safeSessionIDSegment(string(id)) + "/" + SessionLogFilename, Content: &content}); err != nil {
					return err
				}
				if err := collect(node.Descendants); err != nil {
					return err
				}
			}
			return nil
		}
		descendants, err := deps.SessionQuery.TraceSessionDescendants(signal, sessionID)
		if err != nil {
			return err
		}
		if err := aborted(signal); err != nil {
			return err
		}
		if err := collect(descendants); err != nil {
			return err
		}
	}
	missing := []string{}
	for _, key := range refs.images.keys {
		ref := refs.images.values[key]
		if err := aborted(signal); err != nil {
			return err
		}
		stored, err := deps.Attachments.ReadImage(signal, ref)
		if err != nil {
			if !isUnreadableReference(err) {
				return err
			}
			missing = append(missing, mediaEntryPath(ref)+"\t"+err.Error())
			continue
		}
		if err := aborted(signal); err != nil {
			return err
		}
		if err := yield(SessionLogZipEntry{Path: mediaEntryPath(ref), Data: stored.Data}); err != nil {
			return err
		}
	}
	for _, key := range refs.files.keys {
		ref := refs.files.values[key]
		if err := aborted(signal); err != nil {
			return err
		}
		chunks, closeStream, err := headOf(signal, deps.Attachments, ref)
		if err != nil {
			if !isUnreadableReference(err) {
				return err
			}
			missing = append(missing, fileEntryPath(ref)+"\t"+err.Error())
			continue
		}
		err = yield(SessionLogZipEntry{Path: fileEntryPath(ref), Chunks: chunks})
		closeStream()
		if err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		report := strings.Join(missing, "\n") + "\n"
		return yield(SessionLogZipEntry{Path: missingAttachmentsFilename, Content: &report})
	}
	return nil
}

// headOf opens one file stream and pulls its first chunk before the ZIP
// entry is created, so an unreadable reference surfaces before part of the
// archive is written; the returned reader replays that chunk then the rest.
func headOf(signal context.Context, store attachment.AttachmentStore, ref attachment.FileAttachmentRef) (io.Reader, func(), error) {
	stream, err := store.ReadFileStream(signal, ref)
	if err != nil {
		return nil, nil, err
	}
	var once sync.Once
	closeStream := func() { once.Do(func() { _ = stream.Close() }) }
	head := make([]byte, pushChunkBytes)
	n, err := io.ReadAtLeast(stream, head, 1)
	if err != nil && !errors.Is(err, io.EOF) {
		closeStream()
		return nil, nil, err
	}
	return io.MultiReader(strings.NewReader(string(head[:n])), stream), closeStream, nil
}

// zipBody is the streaming response body: closing it (consumer
// cancellation) cancels production and terminates the compressor.
type zipBody struct {
	*io.PipeReader
	cancel context.CancelCauseFunc
}

// Close implements io.Closer.
func (b *zipBody) Close() error {
	b.cancel(errors.New("session log export stream cancelled"))
	return b.PipeReader.Close()
}

// StreamSessionLogZip streams one session-log ZIP. The root log is read and
// serialized by the caller (a missing root or missing services answer cleanly
// before any byte is produced); each entry is deflated as it is produced. A
// failure mid-stream (missing descendant, cancellation, read error) errors
// the stream rather than shipping a truncated archive.
func StreamSessionLogZip(signal context.Context, deps SessionLogExportDeps, rootContent string, sessionID session.SessionID, includeDescendants bool, compressionLevel SessionLogCompressionLevel) io.ReadCloser {
	producer, cancel := context.WithCancelCause(orBackground(signal))
	reader, writer := io.Pipe()
	go func() {
		defer cancel(nil)
		archive := zip.NewWriter(writer)
		archive.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
			return flate.NewWriter(out, compressionLevel)
		})
		modified := time.Now()
		err := SessionLogZipEntries(producer, deps, rootContent, sessionID, includeDescendants, func(entry SessionLogZipEntry) error {
			target, err := archive.CreateHeader(&zip.FileHeader{Name: entry.Path, Method: zip.Deflate, Modified: modified})
			if err != nil {
				return err
			}
			var source io.Reader
			switch {
			case entry.Content != nil:
				source = strings.NewReader(*entry.Content)
			case entry.Chunks != nil:
				source = entry.Chunks
			default:
				source = strings.NewReader(string(entry.Data))
			}
			return copyChunks(producer, target, source)
		})
		if err == nil {
			err = archive.Close()
		}
		if err != nil {
			writer.CloseWithError(err)
			return
		}
		writer.Close()
	}()
	return &zipBody{PipeReader: reader, cancel: cancel}
}

// copyChunks copies in bounded chunks, observing cancellation between them.
func copyChunks(signal context.Context, target io.Writer, source io.Reader) error {
	buffer := make([]byte, pushChunkBytes)
	for {
		if err := aborted(signal); err != nil {
			return err
		}
		n, err := source.Read(buffer)
		if n > 0 {
			if _, writeErr := target.Write(buffer[:n]); writeErr != nil {
				return writeErr
			}
		}
		if errors.Is(err, io.EOF) {
			return aborted(signal)
		}
		if err != nil {
			return err
		}
	}
}
