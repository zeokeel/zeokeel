// Backfilled cases of DSH
// packages/session-query/session-log-export/tests/archive.host.spec.ts and
// markdown.host.spec.ts: lineage scope, live flush ordering, request-signal
// forwarding, and cancellation of attachment reads.

package sessionlogexport

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

func TestExportsSideConversationRootWithItsSubagents(t *testing.T) {
	side := header("side-a", "")
	side.Origin = session.OriginSide
	subagent := lineage("side-subagent")
	subagent.Header.ParentSession = "side-a"
	logs := map[string]storedLog{
		"side-a":        {header: side, events: []session.SessionEvent{turnStart(t)}},
		"side-subagent": {header: subagent.Header, events: []session.SessionEvent{turnStart(t)}},
	}
	a := mountAPI(t, logs, services{query: &fakeQuery{descendants: []SessionLineageNode{subagent}}})
	names, _ := download(t, a, "?sessionId=side-a&includeDescendants=true")
	want := []string{SessionLogFilename, "subagents/side-subagent/" + SessionLogFilename}
	if !reflect.DeepEqual(names, want) {
		t.Fatal(names)
	}
}

func TestFlushesEachLiveSessionImmediatelyBeforeReadingItsLog(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	store, _ := root.Get(session.Key)
	for _, id := range []session.SessionID{"session-root", "child-a"} {
		if _, err := store.Create(root, id, &session.CreateSessionOptions{Meta: &session.SessionHeaderMeta{Cwd: "/proj"}}); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	sequence := []string{}
	if _, err := session.OnFlush(root, func(_ context.Context, s *session.Session) error {
		mu.Lock()
		sequence = append(sequence, "flush:"+string(s.ID()))
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	recordRead := func(id session.SessionID) { mu.Lock(); sequence = append(sequence, "read:"+string(id)); mu.Unlock() }
	store2 := &recordingPersistence{logs: map[string]storedLog{
		"session-root": logOf(t, "session-root", ""),
		"child-a":      logOf(t, "child-a", "session-root"),
	}, record: recordRead}
	query := &fakeQuery{descendants: []SessionLineageNode{lineage("child-a")}}
	deps := SessionLogExportDeps{SessionQuery: query, SessionPersistence: store2, Attachments: &fakeAttachments{}, Sessions: store}
	// The route prepares the root log first, then enumerates descendants.
	if err := FlushLiveSessionLog(context.Background(), deps.Sessions, "session-root"); err != nil {
		t.Fatal(err)
	}
	rootContent, ok, err := ReadSessionLogText(context.Background(), deps.SessionPersistence, "session-root")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	entries := []SessionLogZipEntry{}
	if err := SessionLogZipEntries(context.Background(), deps, rootContent, "session-root", true, func(entry SessionLogZipEntry) error {
		entries = append(entries, entry)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := sequence; !reflect.DeepEqual(got, []string{"flush:session-root", "read:session-root", "flush:child-a", "read:child-a"}) {
		t.Fatal(got)
	}
	if len(entries) != 2 {
		t.Fatal(len(entries))
	}
	if err := root.DisposeAll(); err == nil {
		t.Log("disposed")
	}
}

// recordingPersistence records each read for ordering assertions.
type recordingPersistence struct {
	persistence.SessionPersistence
	logs   map[string]storedLog
	record func(session.SessionID)
}

func (p *recordingPersistence) Open(_ context.Context, id session.SessionID, _ persistence.SessionAccess) (persistence.SessionHandle, error) {
	if p.record != nil {
		p.record(id)
	}
	stored, ok := p.logs[string(id)]
	if !ok {
		return nil, &persistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return &fakeHandle{stored: stored}, nil
}

func TestColdLogDoesNotAskTheLiveStoreToFlush(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if _, err := root.Plugin(session.Plugin{}, nil); err != nil {
		t.Fatal(err)
	}
	store, _ := root.Get(session.Key)
	flushes := 0
	if _, err := session.OnFlush(root, func(context.Context, *session.Session) error {
		flushes++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stored := logOf(t, "session-root", "")
	deps := SessionLogExportDeps{SessionQuery: &fakeQuery{}, SessionPersistence: &fakePersistence{logs: map[string]storedLog{"session-root": stored}}, Attachments: &fakeAttachments{}, Sessions: store}
	content, ok, err := ReadSessionLogText(context.Background(), deps.SessionPersistence, "session-root")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := SessionLogZipEntries(context.Background(), deps, content, "session-root", false, func(SessionLogZipEntry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if flushes != 0 {
		t.Fatal("cold export flushed the live store")
	}
}

func TestForwardsOneRequestSignalThroughEveryRead(t *testing.T) {
	type readRecord struct {
		id     session.SessionID
		signal context.Context
	}
	var reads []readRecord
	var traces []context.Context
	logs := map[string]storedLog{
		"session-root": logOf(t, "session-root", ""),
		"child-a":      logOf(t, "child-a", "session-root"),
	}
	var mu sync.Mutex
	store := &fakePersistence{open: func(id session.SessionID) (persistence.SessionHandle, error) {
		return &contextHandle{stored: logs[string(id)], signal: func(ctx context.Context) {
			mu.Lock()
			reads = append(reads, readRecord{id: id, signal: ctx})
			mu.Unlock()
		}}, nil
	}}
	query := &fakeQuery{descendants: []SessionLineageNode{lineage("child-a")}}
	query.trace = func(signal context.Context) { mu.Lock(); traces = append(traces, signal); mu.Unlock() }
	a := mountAPI(t, nil, services{persistence: store, query: query})
	response := a.fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root&includeDescendants=true")
	if _, err := body(t, response); err != nil {
		t.Fatal(err)
	}
	if len(reads) != 2 || len(traces) != 1 {
		t.Fatalf("%d reads, %d traces", len(reads), len(traces))
	}
	// The root read sees the request signal; lineage and descendant reads
	// share the one producer signal (DSH reads[0] = request, reads[1] =
	// lineage signal).
	if reads[0].signal == nil || reads[0].signal != context.Background() {
		t.Fatalf("root read signal %v", reads[0].signal)
	}
	if reads[1].signal == nil || reads[1].signal != traces[0] {
		t.Fatalf("descendant read did not share the lineage signal: %v %v", reads[1].signal, traces[0])
	}
}

// contextHandle forwards each read's context to a recorder.
type contextHandle struct {
	stored storedLog
	signal func(context.Context)
}

func (h *contextHandle) ID() session.SessionID                         { return h.stored.header.ID }
func (h *contextHandle) Header() session.SessionHeader                 { return h.stored.header }
func (h *contextHandle) InheritedEventCount() session.SessionLogOffset { return 0 }
func (h *contextHandle) Access() persistence.SessionAccess             { return persistence.AccessRead }
func (h *contextHandle) Read(c context.Context, _ int, _ int) (persistence.SessionHandleReadResult, error) {
	h.signal(c)
	return persistence.SessionHandleReadResult{Events: append([]session.SessionEvent{}, h.stored.events...)}, nil
}
func (h *contextHandle) Append(context.Context, []session.SessionEvent) error {
	return errors.New("read-only")
}
func (h *contextHandle) Flush(context.Context) error { return nil }
func (h *contextHandle) Close() error                { return nil }

func TestAbortsAttachmentReadsWhenTheConsumerCancels(t *testing.T) {
	root := logOf(t, "session-root", "", imageEvent(t, "slow-img", "image/png"))
	started := make(chan context.Context, 1)
	attachments := &fakeAttachments{}
	attachments.readImageCtx = func(c context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
		started <- c
		<-c.Done()
		return attachment.StoredImageAttachment{}, context.Cause(c)
	}
	a := mountAPI(t, map[string]storedLog{"session-root": root}, services{attachments: attachments})
	response := a.fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root")
	attachmentCtx := <-started
	if closer, ok := response.Body.(io.Closer); ok {
		_ = closer.Close()
	}
	if attachmentCtx.Err() == nil {
		t.Fatal("attachment read was not aborted")
	}
	if cause := context.Cause(attachmentCtx); cause == nil || cause.Error() != "session log export stream cancelled" {
		t.Fatalf("%v", cause)
	}
}

func TestMarkdownDoesNotMutateTheEventSnapshot(t *testing.T) {
	events := []session.SessionEvent{
		ev(t, `{"type":"user/message","seq":0,"time":1,"data":{"role":"user","id":"m1","source":{"kind":"user"},"content":[{"type":"text","text":"question"}]},"surfaceOp":"append"}`),
		ev(t, `{"type":"session/title","seq":1,"time":2,"data":{"title":"T","messageSeqs":[],"source":{"kind":"user"}}}`),
	}
	before := make([]string, len(events))
	for i, event := range events {
		encoded, err := event.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		before[i] = string(encoded)
	}
	_ = FormatSessionMarkdown(events, "")
	for i, event := range events {
		encoded, err := event.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != before[i] {
			t.Fatal("formatting mutated the event snapshot")
		}
	}
}

func TestMalformedInboxEntriesStayOpaque(t *testing.T) {
	opaque := `{"type":"agent/inbox/spliced","data":{"inserted":[null,7,"text",{"content":"not-an-array"},{"content":[{"type":"image","attachment":{"attachmentId":"good-img","mediaType":"image/png","bytes":1,"width":1,"height":1}}]}]}}`
	root := `{"type":"session","version":4,"id":"session-root","createdAt":1000,"isSeeded":false,"delegationDepth":0}` + "\n" + opaque + "\n"
	var reads []string
	attachments := &fakeAttachments{readImage: func(ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
		reads = append(reads, string(ref.AttachmentID))
		return attachment.StoredImageAttachment{Ref: ref, Data: []byte{1}}, nil
	}}
	deps := SessionLogExportDeps{SessionQuery: &fakeQuery{}, SessionPersistence: &fakePersistence{}, Attachments: attachments}
	data, err := io.ReadAll(StreamSessionLogZip(context.Background(), deps, root, "session-root", false, 6))
	if err != nil {
		t.Fatal(err)
	}
	_, files := unzipFiles(t, data)
	if !reflect.DeepEqual(reads, []string{"good-img"}) {
		t.Fatal(reads)
	}
	if files[SessionLogFilename] != root || !strings.Contains(files[SessionLogFilename], `"inserted":[null,7,"text"`) {
		t.Fatal(files[SessionLogFilename])
	}
}
