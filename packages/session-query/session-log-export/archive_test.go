// Port of DSH packages/session-query/session-log-export/tests/archive.host.spec.ts,
// route.host.spec.ts, markdown-route.host.spec.ts and command.host.spec.ts
// (selected cases; see PARITY.md).

package sessionlogexport

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	persistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

type storedLog struct {
	header session.SessionHeader
	events []session.SessionEvent
}

func header(id string, parent string) session.SessionHeader {
	depth := 0
	if parent != "" {
		depth = 1
	}
	return session.SessionHeader{Version: session.SessionFormatVersion, ID: session.SessionID(id), CreatedAt: 1000, Cwd: "/proj", ParentSession: session.SessionID(parent), DelegationDepth: &depth}
}

func turnStart(t *testing.T) session.SessionEvent {
	return ev(t, `{"type":"turn/start","seq":0,"time":2000,"data":{"turn":1}}`)
}

func logOf(t *testing.T, id, parent string, events ...session.SessionEvent) storedLog {
	if len(events) == 0 {
		events = []session.SessionEvent{turnStart(t)}
	}
	return storedLog{header: header(id, parent), events: events}
}

func logText(stored storedLog) string { return SerializeSessionLog(stored.header, stored.events) }

func lineage(id string, descendants ...SessionLineageNode) SessionLineageNode {
	h := header(id, "session-root")
	h.Origin = session.OriginSubagent
	return SessionLineageNode{Header: h, Descendants: descendants}
}

func imageEvent(t *testing.T, id, mediaType string) session.SessionEvent {
	return ev(t, `{"type":"user/message","seq":1,"time":1000,"data":{"content":[{"type":"image","attachment":{"attachmentId":"`+id+`","mediaType":"`+mediaType+`","bytes":4,"width":2,"height":2}}]}}`)
}

func fileEvent(t *testing.T, id, name string) session.SessionEvent {
	return ev(t, `{"type":"user/message","seq":1,"time":1000,"data":{"content":[{"type":"file","attachment":{"attachmentId":"`+id+`","name":`+js(name)+`,"bytes":5}}]}}`)
}

// fakeHandle is a read handle over one stored log.
type fakeHandle struct {
	persistence.SessionHandle
	stored storedLog
}

func (h *fakeHandle) Header() session.SessionHeader { return h.stored.header }
func (h *fakeHandle) Read(context.Context, int, int) (persistence.SessionHandleReadResult, error) {
	return persistence.SessionHandleReadResult{Events: append([]session.SessionEvent{}, h.stored.events...)}, nil
}
func (h *fakeHandle) Close() error { return nil }

type fakePersistence struct {
	persistence.SessionPersistence
	logs map[string]storedLog
	open func(id session.SessionID) (persistence.SessionHandle, error)
	stat func(ctx context.Context, id session.SessionID) (*persistence.SessionPersistenceSnapshot, error)
}

func (p *fakePersistence) Open(_ context.Context, id session.SessionID, _ persistence.SessionAccess) (persistence.SessionHandle, error) {
	if p.open != nil {
		return p.open(id)
	}
	stored, ok := p.logs[string(id)]
	if !ok {
		return nil, &persistence.SessionPersistenceNotFoundError{SessionID: id}
	}
	return &fakeHandle{stored: stored}, nil
}

func (p *fakePersistence) Stat(ctx context.Context, id session.SessionID) (*persistence.SessionPersistenceSnapshot, error) {
	if p.stat != nil {
		return p.stat(ctx, id)
	}
	return nil, nil
}

type fakeQuery struct {
	descendants []SessionLineageNode
	read        func(id session.SessionID) ([]session.SessionEvent, error)
	reads       int
	// trace, when set, records the cancellation context of each lineage read.
	trace func(signal context.Context)
}

func (q *fakeQuery) ReadSessionEvents(id session.SessionID) ([]session.SessionEvent, error) {
	q.reads++
	return q.read(id)
}

func (q *fakeQuery) TraceSessionDescendants(signal context.Context, _ session.SessionID) ([]SessionLineageNode, error) {
	if q.trace != nil {
		q.trace(signal)
	}
	return q.descendants, nil
}

type fakeAttachments struct {
	attachment.AttachmentStore
	readImage func(ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error)
	// readImageCtx, when set, replaces readImage and sees the cancellation context.
	readImageCtx func(ctx context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error)
	readFile     func(ref attachment.FileAttachmentRef) (io.ReadCloser, error)
}

func (a *fakeAttachments) ReadImage(ctx context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	if a.readImageCtx != nil {
		return a.readImageCtx(ctx, ref)
	}
	if a.readImage != nil {
		return a.readImage(ref)
	}
	return attachment.StoredImageAttachment{Ref: ref, Data: []byte{1, 2, 3, 4}}, nil
}

func (a *fakeAttachments) ReadFileStream(_ context.Context, ref attachment.FileAttachmentRef) (io.ReadCloser, error) {
	if a.readFile != nil {
		return a.readFile(ref)
	}
	return nil, errors.New("fixture has no files")
}

type services struct {
	noQuery, noPersistence, noAttachments bool
	persistence                           *fakePersistence
	query                                 *fakeQuery
	attachments                           *fakeAttachments
	config                                cordis.Value
}

type funcPlugin struct {
	inject []string
	apply  func(cordis.Context) error
}

func (funcPlugin) Name() string                                        { return "fixture" }
func (p funcPlugin) Inject() []string                                  { return p.inject }
func (p funcPlugin) Activate(ctx cordis.Context, _ cordis.Value) error { return p.apply(ctx) }

type api struct {
	root   cordis.Context
	shared connection.ConnectionFetchHandler
	conn   *connection.HostConnectionService
	fiber  *cordis.Fiber
}

func mountAPI(t *testing.T, logs map[string]storedLog, s services) *api {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if s.persistence == nil {
		s.persistence = &fakePersistence{}
	}
	if s.persistence.logs == nil {
		s.persistence.logs = logs
	}
	if s.query == nil {
		s.query = &fakeQuery{}
	}
	if s.attachments == nil {
		s.attachments = &fakeAttachments{}
	}
	var conn *connection.HostConnectionService
	if _, err := root.Plugin(funcPlugin{apply: func(ctx cordis.Context) error {
		if !s.noQuery {
			if _, err := ctx.Provide(SessionQueryKey, SessionQuery(s.query)); err != nil {
				return err
			}
		}
		if !s.noPersistence {
			if _, err := ctx.Provide(persistence.Key, persistence.SessionPersistence(s.persistence)); err != nil {
				return err
			}
		}
		if !s.noAttachments {
			if _, err := ctx.Provide(attachment.Key, attachment.AttachmentStore(s.attachments)); err != nil {
				return err
			}
		}
		// The plugin injects `commands`, so the fixture provides the runtime the
		// same way the commands Loader row does (minus the gateway registration,
		// which needs a gateway service this fixture does not mount).
		runtime, runtimeErr := commands.NewCommandRuntime(ctx)
		if runtimeErr != nil {
			return runtimeErr
		}
		if _, provideErr := ctx.Provide(commands.Key, runtime); provideErr != nil {
			return provideErr
		}
		if _, err := connection.NewConnectionAuthentication(ctx); err != nil {
			return err
		}
		var err error
		conn, err = connection.NewHostConnectionService(ctx, nil)
		return err
	}}, nil); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(Plugin{}, s.config)
	if err == nil && fiber.State() != cordis.Active {
		err = fiber.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	return &api{root: root, shared: conn.CreateSharedFetchHandler(connection.APIPath), conn: conn, fiber: fiber}
}

func (a *api) fetch(t *testing.T, method, target string) *connection.Response {
	t.Helper()
	request, err := http.NewRequest(method, "http://host"+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := a.shared.Fetch(request, a.conn.BrowserPeer())
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func body(t *testing.T, response *connection.Response) ([]byte, error) {
	t.Helper()
	if response.Body == nil {
		return nil, nil
	}
	return io.ReadAll(response.Body)
}

func unzipFiles(t *testing.T, data []byte) ([]string, map[string]string) {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	files := map[string]string{}
	for _, file := range reader.File {
		opened, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(opened)
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, file.Name)
		files[file.Name] = string(content)
	}
	return names, files
}

func download(t *testing.T, a *api, query string) ([]string, map[string]string) {
	t.Helper()
	response := a.fetch(t, "GET", SessionLogExportPath+query)
	if response.Status != 200 {
		data, _ := body(t, response)
		t.Fatalf("%d %s", response.Status, data)
	}
	data, err := body(t, response)
	if err != nil {
		t.Fatal(err)
	}
	return unzipFiles(t, data)
}

func TestCompressionConfig(t *testing.T) {
	parse := func(value map[string]any) (Config, error) { return schemastery.Parse[Config](ConfigSchema, value) }
	if config, err := parse(map[string]any{}); err != nil || config.CompressionLevel != 6 {
		t.Fatal(config, err)
	}
	for _, level := range []float64{0, 9} {
		if config, err := parse(map[string]any{"compressionLevel": level}); err != nil || config.CompressionLevel != level {
			t.Fatal(config, err)
		}
	}
	for _, level := range []float64{-1, 10, 1.5} {
		if _, err := parse(map[string]any{"compressionLevel": level}); err == nil {
			t.Fatal(level)
		}
	}
}

func TestSerializeSessionLog(t *testing.T) {
	if SessionLogFilename != "session.v4.jsonl" {
		t.Fatal(SessionLogFilename)
	}
	stored := logOf(t, "session-root", "")
	if got := logText(stored); got != `{"type":"session","version":4,"id":"session-root","createdAt":1000,"cwd":"/proj","isSeeded":false,"delegationDepth":0}`+"\n"+`{"type":"turn/start","seq":0,"time":2000,"data":{"turn":1}}`+"\n" {
		t.Fatal(got)
	}
	seeded := session.SessionHeader{Version: 4, ID: "seeded", CreatedAt: 1000, IsSeeded: true, ParentSession: "parent", Origin: session.OriginSubagent, AgentPreset: "minimal"}
	events := []session.SessionEvent{
		ev(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}`),
		ev(t, `{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
		ev(t, `{"type":"session/end-seed","seq":2,"time":2,"data":{"inherited":true}}`),
	}
	want := `{"type":"session","version":4,"id":"seeded","createdAt":1000,"parentSession":"parent","isSeeded":true,"origin":"subagent","delegationDepth":0,"agentPreset":"minimal"}` + "\n" +
		`{"type":"turn/start","seq":0,"time":1,"data":{"turn":1}}` + "\n" +
		`{"type":"turn/end","seq":1,"time":2,"data":{"turn":1,"reason":{"kind":"completed"}}}` + "\n" +
		`{"type":"session/end-seed","seq":2,"time":2,"data":{"inherited":true}}` + "\n"
	if got := SerializeSessionLog(seeded, events); got != want {
		t.Fatal(got)
	}
}

func TestReadSessionLogText(t *testing.T) {
	stored := logOf(t, "session-root", "")
	store := &fakePersistence{logs: map[string]storedLog{"session-root": stored}}
	if text, ok, err := ReadSessionLogText(nil, store, "session-root"); err != nil || !ok || text != logText(stored) {
		t.Fatal(text, ok, err)
	}
	if _, ok, err := ReadSessionLogText(nil, store, "absent"); err != nil || ok {
		t.Fatal(ok, err)
	}
	failing := &fakePersistence{open: func(session.SessionID) (persistence.SessionHandle, error) {
		return nil, errors.New("EACCES: permission denied")
	}}
	if _, _, err := ReadSessionLogText(nil, failing, "session-root"); err == nil || err.Error() != "EACCES: permission denied" {
		t.Fatal(err)
	}
}

func TestExportStreamsRootZip(t *testing.T) {
	stored := logOf(t, "session-root", "")
	a := mountAPI(t, map[string]storedLog{"session-root": stored}, services{})
	response := a.fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root")
	if response.Status != 200 || response.Header.Get("Content-Type") != "application/zip" ||
		response.Header.Get("Content-Disposition") != `attachment; filename="dsh-session-session-root.zip"` {
		t.Fatal(response.Status, response.Header)
	}
	data, err := body(t, response)
	if err != nil {
		t.Fatal(err)
	}
	names, files := unzipFiles(t, data)
	if !reflect.DeepEqual(names, []string{SessionLogFilename}) || files[SessionLogFilename] != logText(stored) {
		t.Fatal(names, files)
	}
}

func TestExportHeadPreflight(t *testing.T) {
	opens := 0
	a := mountAPI(t, nil, services{persistence: &fakePersistence{open: func(session.SessionID) (persistence.SessionHandle, error) {
		opens++
		return &fakeHandle{stored: logOf(t, "session-root", "")}, nil
	}}})
	response := a.fetch(t, "HEAD", SessionLogExportPath+"?sessionId=session-root")
	if response.Status != 200 || response.Body != nil || response.Header.Get("Content-Type") != "application/zip" || opens != 1 {
		t.Fatal(response.Status, response.Body, opens)
	}
	failing := mountAPI(t, nil, services{persistence: &fakePersistence{open: func(session.SessionID) (persistence.SessionHandle, error) {
		return nil, errors.New("/host/private/session.jsonl")
	}}})
	response = failing.fetch(t, "HEAD", SessionLogExportPath+"?sessionId=session-root")
	if response.Status != 500 || response.Body != nil {
		t.Fatal(response.Status)
	}
}

func TestExportCompressionLevel(t *testing.T) {
	text := strings.Repeat("compressible ", 2000)
	stored := logOf(t, "session-root", "", ev(t, `{"type":"turn/start","seq":0,"time":1,"data":{"turn":1,"pad":`+js(text)+`}}`))
	sizes := map[float64]int{}
	for _, level := range []float64{0, 9} {
		a := mountAPI(t, map[string]storedLog{"session-root": stored}, services{config: map[string]any{"compressionLevel": level}})
		data, err := body(t, a.fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root"))
		if err != nil {
			t.Fatal(err)
		}
		reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		sizes[level] = int(reader.File[0].CompressedSize64)
	}
	if sizes[0] <= len(text) || sizes[9] >= sizes[0]/10 {
		t.Fatal(sizes)
	}
}

func TestExportIncludesSubagentDescendantsOnly(t *testing.T) {
	side := lineage("side-1")
	side.Header.Origin = session.OriginSide
	fork := lineage("fork-1", lineage("fork-child"))
	fork.Header.Origin = ""
	logs := map[string]storedLog{
		"session-root": logOf(t, "session-root", ""),
		"child-a":      logOf(t, "child-a", "session-root"),
		"grandchild":   logOf(t, "grandchild", "child-a"),
		"side-1":       logOf(t, "side-1", "session-root"),
		"fork-1":       logOf(t, "fork-1", "session-root"),
		"fork-child":   logOf(t, "fork-child", "fork-1"),
	}
	query := &fakeQuery{descendants: []SessionLineageNode{lineage("child-a", lineage("grandchild"), lineage("child-a")), side, fork}}
	a := mountAPI(t, logs, services{query: query})
	names, files := download(t, a, "?sessionId=session-root&includeDescendants=true")
	want := []string{SessionLogFilename, "subagents/child-a/" + SessionLogFilename, "subagents/grandchild/" + SessionLogFilename}
	if !reflect.DeepEqual(names, want) || files[want[2]] != logText(logs["grandchild"]) {
		t.Fatal(names)
	}
	if names, _ := download(t, a, "?sessionId=session-root&includeDescendants=false"); len(names) != 1 {
		t.Fatal(names)
	}
}

func TestExportQueryAndServiceErrors(t *testing.T) {
	a := mountAPI(t, map[string]storedLog{}, services{})
	for query, status := range map[string]int{
		"":                                  400,
		"?sessionId=":                       400,
		"?sessionId=s&includeDescendants=1": 400,
		"?sessionId=absent":                 404,
	} {
		if response := a.fetch(t, "GET", SessionLogExportPath+query); response.Status != status {
			t.Fatal(query, response.Status)
		}
	}
	for _, s := range []services{{noQuery: true}, {noPersistence: true}, {noAttachments: true}} {
		response := mountAPI(t, nil, s).fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root")
		data, _ := body(t, response)
		if response.Status != 500 || string(data) != "session log export is unavailable: missing session-query, session-persistence, or attachments service" {
			t.Fatal(response.Status, string(data))
		}
	}
	failing := mountAPI(t, nil, services{persistence: &fakePersistence{open: func(session.SessionID) (persistence.SessionHandle, error) {
		return nil, errors.New("/host/private/session.jsonl")
	}}})
	response := failing.fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root")
	if data, _ := body(t, response); response.Status != 500 || string(data) != "session log export failed to read the stored log" {
		t.Fatal(response.Status, string(data))
	}
}

func TestExportFailsWhenDescendantMissing(t *testing.T) {
	a := mountAPI(t, map[string]storedLog{"session-root": logOf(t, "session-root", "")}, services{query: &fakeQuery{descendants: []SessionLineageNode{lineage("gone")}}})
	response := a.fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root&includeDescendants=true")
	if response.Status != 200 {
		t.Fatal(response.Status)
	}
	if _, err := body(t, response); err == nil || err.Error() != `subagent "gone" has no stored log` {
		t.Fatal(err)
	}
}

func TestExportAttachments(t *testing.T) {
	root := logOf(t, "session-root", "",
		imageEvent(t, "img-1", "image/png"), imageEvent(t, "img-gone", "image/jpeg"), imageEvent(t, "img-1", "image/png"),
		fileEvent(t, "sha256:abcdef", "../notes.txt"), fileEvent(t, "sha256:bad", "x.txt"), fileEvent(t, "sha256:empty", "."))
	child := logOf(t, "child-a", "session-root", imageEvent(t, "img-1", "image/png"), imageEvent(t, "img-child", "image/webp"))
	var closed atomic.Int32
	done := func() { closed.Add(1) }
	attachments := &fakeAttachments{
		readImage: func(ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
			if ref.AttachmentID == "img-gone" {
				return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("image gone", "ATTACHMENT_NOT_FOUND", nil)
			}
			return attachment.StoredImageAttachment{Ref: ref, Data: []byte(string(ref.AttachmentID))}, nil
		},
		readFile: func(ref attachment.FileAttachmentRef) (io.ReadCloser, error) {
			switch ref.AttachmentID {
			case "sha256:bad":
				return nil, attachment.NewAttachmentError("bad ref", "INVALID_ATTACHMENT_REF", nil)
			case "sha256:empty":
				return &closer{Reader: strings.NewReader(""), done: done}, nil
			}
			return &closer{Reader: strings.NewReader("hello"), done: done}, nil
		},
	}
	a := mountAPI(t, map[string]storedLog{"session-root": root, "child-a": child}, services{attachments: attachments, query: &fakeQuery{descendants: []SessionLineageNode{lineage("child-a")}}})
	names, files := download(t, a, "?sessionId=session-root&includeDescendants=true")
	want := []string{SessionLogFilename, "subagents/child-a/" + SessionLogFilename, "media/img-1.png", "media/img-child.webp",
		"files/ab/abcdef/.._notes.txt", "files/em/empty/file", missingAttachmentsFilename}
	if !reflect.DeepEqual(names, want) {
		t.Fatal(names)
	}
	if files["media/img-1.png"] != "img-1" || files["files/ab/abcdef/.._notes.txt"] != "hello" || files["files/em/empty/file"] != "" ||
		files[missingAttachmentsFilename] != "media/img-gone.jpg\timage gone\nfiles/ba/bad/x.txt\tbad ref\n" {
		t.Fatal(files)
	}
	if closed.Load() != 2 {
		t.Fatal("file streams not closed", closed.Load())
	}
	// Descendant media only when requested.
	names, _ = download(t, a, "?sessionId=session-root")
	if reflect.DeepEqual(names, want) || strings.Contains(strings.Join(names, ","), "img-child") {
		t.Fatal(names)
	}
}

type closer struct {
	io.Reader
	done func()
}

func (c *closer) Close() error {
	if c.done != nil {
		c.done()
		c.done = nil
	}
	return nil
}

func TestExportFailsOnRealAttachmentFailure(t *testing.T) {
	root := logOf(t, "session-root", "", imageEvent(t, "img-1", "image/png"))
	a := mountAPI(t, map[string]storedLog{"session-root": root}, services{attachments: &fakeAttachments{readImage: func(attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
		return attachment.StoredImageAttachment{}, attachment.NewAttachmentError("disk", "ATTACHMENT_READ_FAILED", nil)
	}}})
	if _, err := body(t, a.fetch(t, "GET", SessionLogExportPath+"?sessionId=session-root")); err == nil || err.Error() != "disk" {
		t.Fatal(err)
	}
}

// blockingReader blocks until its context ends.
type blockingQuery struct {
	fakeQuery
	started, finished chan struct{}
}

func (q *blockingQuery) TraceSessionDescendants(signal context.Context, _ session.SessionID) ([]SessionLineageNode, error) {
	close(q.started)
	<-signal.Done()
	close(q.finished)
	return nil, context.Cause(signal)
}

func TestExportConsumerCancellationAbortsProduction(t *testing.T) {
	query := &blockingQuery{started: make(chan struct{}), finished: make(chan struct{})}
	deps := SessionLogExportDeps{SessionQuery: query, SessionPersistence: &fakePersistence{}, Attachments: &fakeAttachments{}}
	stream := StreamSessionLogZip(context.Background(), deps, "root\n", "session-root", true, 6)
	go func() { _, _ = io.Copy(io.Discard, stream) }()
	<-query.started
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	<-query.finished
}

func TestExportPreservesRequestCancellation(t *testing.T) {
	a := mountAPI(t, map[string]storedLog{"session-root": logOf(t, "session-root", "")}, services{})
	signal, cancel := context.WithCancel(context.Background())
	cancel()
	request, _ := http.NewRequestWithContext(signal, "GET", "http://host"+SessionLogExportPath+"?sessionId=session-root", nil)
	if _, err := a.shared.Fetch(request, a.conn.BrowserPeer()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestEmptyRootAndOpaqueLines(t *testing.T) {
	deps := SessionLogExportDeps{SessionQuery: &fakeQuery{}, SessionPersistence: &fakePersistence{}, Attachments: &fakeAttachments{}}
	for _, root := range []string{"", "not json\n[1,2]\n{\"type\":\"user/message\",\"data\":{\"extra\":{\"type\":\"image\",\"attachment\":{\"attachmentId\":\"x\"}}}}\n"} {
		data, err := io.ReadAll(StreamSessionLogZip(context.Background(), deps, root, "session-root", false, 6))
		if err != nil {
			t.Fatal(err)
		}
		names, files := unzipFiles(t, data)
		if !reflect.DeepEqual(names, []string{SessionLogFilename}) || files[SessionLogFilename] != root {
			t.Fatal(names, files)
		}
	}
}

func TestAttachmentCarriers(t *testing.T) {
	refs := newAttachmentRefs()
	image := func(id string) string {
		return `{"type":"image","attachment":{"attachmentId":"` + id + `","mediaType":"image/png","bytes":4,"width":2,"height":2}}`
	}
	refs.remember(strings.Join([]string{
		`{"type":"tool/result","data":{"message":{"content":[` + image("tool") + `]}}}`,
		`{"type":"agent/inbox/spliced","data":{"inserted":[null,{"content":[` + image("inbox") + `]}]}}`,
		`{"type":"compaction/summary","data":{"summary":[` + image("summary") + `],"rawOutput":[` + image("raw") + `]}}`,
		`{"type":"assistant/attempt","data":{"stream":[{"type":"chunk","chunk":{"type":"block-end","block":` + image("attempt") + `}}]}}`,
		`{"type":"assistant/message","data":{"message":{"content":[7,` + image("assistant") + `]},"stream":[]}}`,
		`{"type":"plugin:vendor/x","data":{"content":[` + image("vendor") + `]}}`,
		`{"type":"user/message","data":{"content":[{"type":"image","attachment":{"attachmentId":"ext"},"content":[` + image("nested") + `]}]}}`,
	}, "\n"))
	if !reflect.DeepEqual(refs.images.keys, []string{"tool", "inbox", "summary", "raw", "attempt", "assistant", "ext"}) {
		t.Fatal(refs.images.keys)
	}
}

func TestSafeNames(t *testing.T) {
	if got := SessionLogZipFilename("../a b/😀"); got != "dsh-session-___a_b___.zip" {
		t.Fatal(got)
	}
}

func TestMarkdownRoute(t *testing.T) {
	events := []session.SessionEvent{
		ev(t, `{"type":"turn/start","seq":1,"time":1,"data":{"turn":1}}`),
		ev(t, `{"type":"user/message","seq":2,"time":2,"data":{"role":"user","id":"message-1","source":{"kind":"user"},"content":[{"type":"text","text":"Route question"}]},"surfaceOp":"append"}`),
		ev(t, `{"type":"session/title","seq":3,"time":3,"data":{"title":"Route title from events","messageSeqs":[2],"source":{"kind":"fallback"}}}`),
		ev(t, `{"type":"assistant/message","seq":4,"time":4,"data":{"turn":1,"step":1,"message":{"role":"assistant","id":"message-2","source":{"kind":"model","provider":"test","model":"test"},"content":[{"type":"text","text":"Route answer"}]},"stream":[]},"surfaceOp":"append"}`),
		ev(t, `{"type":"turn/end","seq":5,"time":5,"data":{"turn":1,"reason":{"kind":"completed"}}}`),
	}
	read := func(session.SessionID) ([]session.SessionEvent, error) { return events, nil }
	path := SessionMarkdownExportPath + "?sessionId=session-markdown-route"

	query := &fakeQuery{read: read}
	a := mountAPI(t, nil, services{query: query})
	response := a.fetch(t, "GET", path)
	data, _ := body(t, response)
	markdown := string(data)
	if response.Status != 200 || response.Header.Get("Content-Type") != "text/markdown; charset=utf-8" || query.reads != 1 {
		t.Fatal(response.Status, response.Header)
	}
	expectContains(t, markdown, "# Route title from events", "> Route question", "Route answer")
	expectMissing(t, markdown, "Session file:")
	head := a.fetch(t, "HEAD", path)
	if head.Status != 200 || head.Body != nil || head.Header.Get("Content-Type") != "text/markdown; charset=utf-8" {
		t.Fatal(head.Status)
	}
	if err := a.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if response := a.fetch(t, "GET", path); response.Status != 404 {
		t.Fatal(response.Status)
	}

	var statSignal context.Context
	located := mountAPI(t, nil, services{query: &fakeQuery{read: read}, persistence: &fakePersistence{stat: func(ctx context.Context, id session.SessionID) (*persistence.SessionPersistenceSnapshot, error) {
		statSignal = ctx
		return &persistence.SessionPersistenceSnapshot{Location: &persistence.SessionLocation{Kind: "jsonl", Path: "/tmp/project/session.v4.jsonl"}}, nil
	}}})
	data, _ = body(t, located.fetch(t, "GET", path))
	expectContains(t, string(data), "Session file:\n\n```text\n/tmp/project/session.v4.jsonl\n```")
	if statSignal == nil {
		t.Fatal("stat signal")
	}

	for name, s := range map[string]services{
		"stat": {query: &fakeQuery{read: read}, persistence: &fakePersistence{stat: func(context.Context, session.SessionID) (*persistence.SessionPersistenceSnapshot, error) {
			return nil, errors.New("metadata failed at /private/host/session.v4.jsonl")
		}}},
		"read": {query: &fakeQuery{read: func(session.SessionID) ([]session.SessionEvent, error) {
			return nil, errors.New("failed at /private/host/session.jsonl")
		}}},
	} {
		response := mountAPI(t, nil, s).fetch(t, "GET", path)
		if data, _ := body(t, response); response.Status != 500 || string(data) != "session markdown export failed to read the stored log" {
			t.Fatal(name, response.Status, string(data))
		}
	}
	missing := mountAPI(t, nil, services{query: &fakeQuery{read: func(session.SessionID) ([]session.SessionEvent, error) {
		return nil, harnesserror.New("not found", "SESSION_QUERY_SESSION_NOT_FOUND", nil)
	}}})
	response = missing.fetch(t, "GET", path)
	if data, _ := body(t, response); response.Status != 404 || string(data) != "session not found" {
		t.Fatal(response.Status, string(data))
	}
	unmounted := mountAPI(t, nil, services{noQuery: true})
	for target, status := range map[string]int{SessionMarkdownExportPath: 400, SessionMarkdownExportPath + "?sessionId=": 400, path: 500} {
		if response := unmounted.fetch(t, "GET", target); response.Status != status {
			t.Fatal(target, response.Status)
		}
	}
}

// sameCommandResult compares two command outcomes by kind and text.
func sameCommandResult(left, right commands.CommandResult) bool {
	text := func(result commands.CommandResult) string {
		if result.Text == nil {
			return ""
		}
		return *result.Text
	}
	return left.Kind == right.Kind && text(left) == text(right)
}

func TestExportCommand(t *testing.T) {
	a := mountAPI(t, nil, services{})
	runtime, ok := a.root.Get(commands.Key)
	if !ok || runtime == nil {
		t.Fatal("the commands service is unavailable")
	}
	definition, ok := runtime.Find(nil, "export")
	if !ok || string(definition.DefinitionID) != PackageName || definition.Description != "Download this Session log as a ZIP archive" {
		t.Fatalf("command = %#v, %v", definition, ok)
	}
	want := commands.Success("Session log download requested.")
	if result, err := definition.Handler(commands.CommandInvocation{RawInput: ""}); err != nil || !sameCommandResult(result, want) {
		t.Fatal(result, err)
	}
	if result, _ := definition.Handler(commands.CommandInvocation{RawInput: " output.zip"}); !sameCommandResult(result, commands.Failure("The Web /export command does not accept a path.")) {
		t.Fatal(result)
	}
	if err := a.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := runtime.Find(nil, "export"); ok {
		t.Fatal("command not removed")
	}
}
