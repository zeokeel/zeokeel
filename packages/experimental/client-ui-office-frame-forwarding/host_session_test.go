// Port of DSH packages/experimental/client-ui-office-frame-forwarding/tests/host-session.host.spec.ts:
// the Office Remote service opens Session files read-only and drives native
// documents through frame-forwarding channels.

package officeframeforwarding

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	officekit "github.com/zeokeel/zeokeel/packages/document/office-kit"
	frameforwarding "github.com/zeokeel/zeokeel/packages/experimental/frame-forwarding"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
)

const unavailable = "Native Office preview is unavailable."

var credential = regexp.MustCompile(`tx-\d`)

// expectNoCredential: producer credentials stay between the Host and its
// engines; no Remote reply, status, or event carries one.
func expectNoCredential(t *testing.T, value any) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if credential.Match(encoded) {
		t.Fatalf("credential leaked: %s", encoded)
	}
}

func remoteCode(err error) string {
	if remote := gateway.RemoteErrorOf(err); remote != nil {
		return remote.Code
	}
	return ""
}

func mustInfo(t *testing.T, f *fixture, id OfficeDocumentID) OfficeDocumentGeometry {
	t.Helper()
	geometry, err := f.service.Info(id)
	if err != nil {
		t.Fatal(err)
	}
	return geometry
}

func TestUnavailableEnginesLeaveNativePreviewUnavailableToTheRenderer(t *testing.T) {
	wasm := nativeRuntime()
	wasm["backend"], wasm["nativePreview"] = "wasm", false
	conversion := nativeRuntime()
	conversion["nativePreview"] = false
	for name, options := range map[string]fixtureOptions{
		"an absent officeKit service":     {noKit: true},
		"an unavailable runtime":          {nilRuntime: true},
		"a WASM engine":                   {runtime: wasm},
		"a conversion-only native engine": {runtime: conversion},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, options)
			if got, err := f.service.Availability(); err != nil || got.Local {
				t.Fatal(got, err)
			}
			_, err := f.open(source)
			expectError(t, err, unavailable)
		})
	}
}

func TestUnexpectedRuntimeDiscoveryFailuresPropagateWithoutCachingAndReprobeWhenOfficeKitReloads(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	f.kit.discoverOnce.push(func() (officekit.RuntimeInfo, error) { return nil, errors.New("broken discovery") })
	_, err := f.service.Availability()
	expectError(t, err, "broken discovery")
	if got, err := f.service.Availability(); err != nil || !got.Local {
		t.Fatal(got, err)
	}
	if f.kit.discoveryCount() != 2 {
		t.Fatal(f.kit.discoveryCount())
	}

	// Replacing officeKit while a discovery rejects on an earlier instance
	// must not clear the replacement's probe.
	pending := make(chan error)
	staleKit := &fakeKit{discover: func() (officekit.RuntimeInfo, error) { return nil, <-pending }, open: f.kit.open}
	freshKit := &fakeKit{discover: func() (officekit.RuntimeInfo, error) { return nativeRuntime(), nil }, open: f.kit.open}
	f.setKit(staleKit)
	failedProbe := make(chan error, 1)
	go func() {
		_, err := f.service.Availability()
		failedProbe <- err
	}()
	waitFor(t, func() bool { return staleKit.discoveryCount() == 1 })
	f.setKit(freshKit)
	if got, err := f.service.Availability(); err != nil || !got.Local {
		t.Fatal(got, err)
	}
	pending <- errors.New("stale kit failed")
	expectError(t, <-failedProbe, "stale kit failed")
	if got, err := f.service.Availability(); err != nil || !got.Local {
		t.Fatal(got, err)
	}
	if freshKit.discoveryCount() != 1 {
		t.Fatal(freshKit.discoveryCount())
	}
}

func TestDocumentOperationsArePublishedUnderTheOfficePreviewRemoteNamespace(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	published := [][2]string{}
	for _, descriptor := range typertregistry.Of(f.ctx).Local().List() {
		if descriptor.Namespace != ServiceName {
			continue
		}
		if descriptor.Service != ServiceName {
			t.Fatalf("%s belongs to service %s", descriptor.Method, descriptor.Service)
		}
		mode := "unary"
		switch descriptor.Mode {
		case gateway.ModeUnary:
		case gateway.ModeStream:
			mode = "stream"
		default:
			t.Fatalf("%s mode %q", descriptor.Method, descriptor.Mode)
		}
		published = append(published, [2]string{descriptor.Method, mode})
	}
	want := [][2]string{
		{"availability", "unary"}, {"open", "stream"}, {"events", "stream"}, {"retain", "stream"},
		{"info", "unary"}, {"viewport", "unary"}, {"part", "unary"}, {"paint", "unary"}, {"pagePreview", "unary"},
		{"values", "unary"}, {"presentation", "unary"}, {"selection", "unary"}, {"command", "unary"},
		{"input", "unary"}, {"reconnect", "unary"}, {"release", "unary"},
	}
	if !reflect.DeepEqual(published, want) {
		t.Fatalf("%v", published)
	}
}

func TestAvailabilityReportsLocalRenderingOnlyForALocalWorkspaceFilesystemWithFrameForwarding(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	if got, err := f.service.Availability(); err != nil || !got.Local {
		t.Fatal(got, err)
	}
	f.fs.mu.Lock()
	f.fs.hostPathOnce.push(false)
	f.fs.mu.Unlock()
	if got, err := f.service.Availability(); err != nil || got.Local {
		t.Fatal(got, err)
	}
	f.dispose()
	for _, entry := range [][2]string{
		{"unsupported", "unsupported-platform"}, {"unsupported-without-reason", "frame forwarding is unsupported"},
		{"unavailable", "Desktop frame forwarding is unavailable"}, {"unavailable-non-error", "channel closed"},
	} {
		u := newFixture(t, fixtureOptions{capabilities: entry[0]})
		if got, err := u.service.Availability(); err != nil || got.Local {
			t.Fatal(entry, got, err)
		}
		if !u.warned("Native Office preview is unavailable: " + entry[1]) {
			t.Fatal(entry, u.warnings())
		}
		_, err := u.open(source)
		expectError(t, err, unavailable)
		u.dispose()
	}
}

func TestAHostWithoutDesktopFrameForwardingReportsNativeRenderingUnavailableWithoutProbing(t *testing.T) {
	f := newFixture(t, fixtureOptions{capabilities: "absent"})
	if got, err := f.service.Availability(); err != nil || got.Local {
		t.Fatal(got, err)
	}
	if f.kit.discoveryCount() != 0 || f.frames.capabilityCount() != 0 {
		t.Fatal(f.kit.discoveryCount(), f.frames.capabilityCount())
	}
	_, err := f.open(source)
	expectError(t, err, unavailable)
}

func TestOpensAGraphiteDocumentAndPreservesItsBackendInReplies(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"renderBackend": "graphite"}})
	graphite := info
	graphite.RenderBackend = "graphite"
	f.kit.openOnce.push(func(officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
		return f.newDocument(graphite), nil
	})
	document := f.mustOpen(source)
	if document.Info.RenderBackend != "graphite" || f.kit.request(0).RenderBackend != "graphite" {
		t.Fatal(document.Info, f.kit.request(0).RenderBackend)
	}
}

func TestAStoppedServiceOpensNoFurtherDocuments(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	f.dispose()
	_, err := f.open(source)
	expectError(t, err, unavailable)
	if f.kit.openCount() != 0 {
		t.Fatal(f.kit.openCount())
	}
}

func TestAvailabilityAndOpeningReuseOneRuntimeProbePerOfficeKitInstanceAndDelegateOpeningToOfficeKit(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	if got, err := f.service.Availability(); err != nil || !got.Local {
		t.Fatal(got, err)
	}
	f.mustOpen(source)
	if f.kit.discoveryCount() != 1 || f.kit.openCount() != 1 {
		t.Fatal(f.kit.discoveryCount(), f.kit.openCount())
	}
	if options := f.kit.request(0).Options; options == nil || options.ResolveEnginePackage != nil {
		t.Fatal(options)
	}
}

func TestOpeningReportsLoadingStagesResolvesThePathInTheSessionWorkspaceAndConnectsTheEngineToANewChannel(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"renderBackend": "ganesh", "frameTimeoutMs": 1}})
	events := subscribe(f.service)
	waitFor(t, func() bool { f.service.mu.Lock(); defer f.service.mu.Unlock(); return len(f.service.subscribers) == 1 })
	f.kit.openOnce.push(func(request officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
		request.OnProgress("fonts")
		request.OnProgress("engine")
		return f.newDocument(info), nil
	})
	result, err := f.open(source)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.stages, []string{"fonts", "engine"}) {
		t.Fatal(result.stages)
	}
	document := result.document
	want := OfficeOpenedDocument{
		OfficeDocumentStatus: OfficeDocumentStatus{DocumentID: document.DocumentID, NativeView: &OfficeNativeView{Rx: rx(1), FrameTimeoutMs: 1}},
		Info:                 info, Format: "docx", Version: "v1",
		Rendering: OfficeRendering{OperationTimeoutMs: 30000, OverscanViewports: 0.5, ReanchorHysteresis: 0.25, ZoomSettleMs: 120,
			CreditRetryLimit: 3, MaxPagePreviewBytes: 32 * 1024 * 1024},
	}
	if document.DocumentID == "" || !reflect.DeepEqual(*document, want) {
		t.Fatalf("%+v", *document)
	}
	if !reflect.DeepEqual(f.fs.resolves, []string{"file.docx|/workspace"}) {
		t.Fatal(f.fs.resolves)
	}
	if request := f.kit.request(0); !reflect.DeepEqual(request.Data, []byte{1}) || request.Format != "docx" || request.RenderBackend != "ganesh" {
		t.Fatalf("%+v", request)
	}
	if f.frames.channelCount() != 1 {
		t.Fatal(f.frames.channelCount())
	}
	if got := f.document(0).attachCalls(); !reflect.DeepEqual(got, []attachCall{connect(1, 10000)}) {
		t.Fatal(got)
	}
	f.document(0).emit(EditorEvent{Kind: "callback", Type: 0, Payload: "0,0,1,1"})
	waitFor(t, func() bool { return len(events.events()) == 1 })
	expectNoCredential(t, []any{result.document, events.events(), mustInfo(t, f, document.DocumentID)})
	reattached := f.mustOpen(source)
	if reattached.DocumentID != document.DocumentID || f.documentCount() != 1 {
		t.Fatal(reattached.DocumentID, f.documentCount())
	}
	other := source
	other.Path = "other.docx"
	_, err = f.open(other)
	expectError(t, err, "Office view is already bound to another file.")
	_, err = f.openIn(context.Background(), &workspacefiles.WorkspaceFileScope{SessionID: "other", WorkspaceRoot: "/workspace"}, source)
	expectError(t, err, "already bound to another file")
	for range 2 {
		if err := f.service.Release(document.DocumentID); err != nil {
			t.Fatal(err)
		}
	}
	if f.closedCount() != 1 {
		t.Fatal(f.closedCount())
	}
	if again := f.mustOpen(other); again.DocumentID == document.DocumentID {
		t.Fatal(again.DocumentID)
	}
	events.stop()
}

func TestARestoredTabReplacesItsPreviousRevisionAndALateReleaseLeavesBothLiveViewsOfTheFileUsable(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	revision := func(owner string, revision float64) OfficeOpenRequest {
		request := withOwner(source, owner)
		request.Revision = revision
		return request
	}
	old := f.mustOpen(revision("pane:tab:7", 7))
	other := f.mustOpen(revision("pane:other:7", 7))
	restored := f.mustOpen(revision("pane:tab:7", 0))
	if restored.DocumentID == old.DocumentID || f.closedCount() != 1 {
		t.Fatal(restored.DocumentID, f.closedCount())
	}
	if got := f.frames.closeCalls(); !reflect.DeepEqual(got, []frameforwarding.FrameRxID{old.NativeView.Rx}) {
		t.Fatal(got)
	}
	_, err := f.service.Info(old.DocumentID)
	expectError(t, err, "closed")
	if err := f.service.Release(old.DocumentID); err != nil {
		t.Fatal(err)
	}
	for _, live := range []*OfficeOpenedDocument{other, restored} {
		geometry := mustInfo(t, f, live.DocumentID)
		if geometry.DocumentID != live.DocumentID || !reflect.DeepEqual(geometry.NativeView, live.NativeView) {
			t.Fatalf("%+v", geometry)
		}
	}
}

func TestReopeningAnOwnedViewDetachesItsEngineClosesTheOldChannelAndConnectsTheEngineToAFreshChannel(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	first := f.mustOpen(source)
	reopened := f.mustOpen(source)
	if reopened.DocumentID != first.DocumentID || reopened.NativeView.Rx != rx(2) {
		t.Fatalf("%+v", reopened)
	}
	expectNoCredential(t, reopened)
	if got := f.frames.closeCalls(); !reflect.DeepEqual(got, []frameforwarding.FrameRxID{rx(1)}) {
		t.Fatal(got)
	}
	if got := f.document(0).attachCalls(); !reflect.DeepEqual(got, []attachCall{connect(1, 10000), connect(2, 10000)}) {
		t.Fatal(got)
	}
	detached, closed, attached := f.order.index("doc0.detach", 0), f.order.index("frames.close", 0), f.order.index("doc0.attach", 1)
	if !(detached >= 0 && detached < closed && closed < attached) {
		t.Fatal(f.order.calls)
	}
	if geometry := mustInfo(t, f, first.DocumentID); geometry.NativeView.Rx != rx(2) {
		t.Fatalf("%+v", geometry)
	}
}

func TestReattachingAFailedEngineRejectsOpenAndClosesItsRecordWithoutAnotherChannel(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	first := f.mustOpen(source)
	crashed := f.document(0)
	crashed.emit(EditorEvent{Kind: "failure", Error: errors.New("renderer exited")})
	_, err := f.open(source)
	expectError(t, err, "renderer exited")
	if got := crashed.attachCalls(); !reflect.DeepEqual(got, []attachCall{connect(1, 10000)}) {
		t.Fatal(got)
	}
	if crashed.detachCount() != 0 || !reflect.DeepEqual(f.frames.closeCalls(), []frameforwarding.FrameRxID{rx(1)}) || f.frames.channelCount() != 1 {
		t.Fatal(crashed.detachCount(), f.frames.closeCalls(), f.frames.channelCount())
	}
	if err := f.service.Release(first.DocumentID); err != nil {
		t.Fatal(err)
	}
	if f.closedCount() != 1 {
		t.Fatal(f.closedCount())
	}
	_, err = f.service.Info(first.DocumentID)
	expectError(t, err, "Office document is closed.")
}

func TestAChannelConnectDeadlineNotShorterThanTheOperationDeadlineFailsThePluginLoad(t *testing.T) {
	for _, channelConnectTimeoutMs := range []int{1000, 1001} {
		ctx := cordis.Root()
		if _, err := cordis.Provide(ctx, fs.Key, fs.FileSystem(&fakeFS{})); err != nil {
			t.Fatal(err)
		}
		if _, err := cordis.Provide(ctx, sandboxpolicy.Key, &sandboxpolicy.SandboxPolicyService{}); err != nil {
			t.Fatal(err)
		}
		fiber, err := ctx.Plugin(Plugin{}, map[string]any{"operationTimeoutMs": 1000, "channelConnectTimeoutMs": channelConnectTimeoutMs})
		if err == nil {
			err = fiber.Error()
		}
		expectError(t, err, "Office channelConnectTimeoutMs must be shorter than operationTimeoutMs.")
		_ = ctx.DisposeAll()
	}
}

func TestEveryEngineConnectsToTheDocumentChannelWithinTheConfiguredConnectDeadline(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"operationTimeoutMs": 1000, "channelConnectTimeoutMs": 999}})
	f.mustOpen(source)
	if got := f.document(0).attachCalls(); !reflect.DeepEqual(got, []attachCall{connect(1, 999)}) {
		t.Fatal(got)
	}
}

func TestNativeBackendConfigurationDefaultsToGaneshAndAcceptsOnlyGPUBackends(t *testing.T) {
	if config, err := ResolveConfig(map[string]any{}); err != nil || config.RenderBackend != "ganesh" {
		t.Fatal(config, err)
	}
	for _, backend := range []string{"ganesh", "graphite"} {
		if config, err := ResolveConfig(map[string]any{"renderBackend": backend}); err != nil || config.RenderBackend != backend {
			t.Fatal(config, err)
		}
	}
	for _, backend := range []string{"auto", "raster"} {
		if _, err := ResolveConfig(map[string]any{"renderBackend": backend}); err == nil {
			t.Fatal(backend)
		}
	}
}

func TestAKitDocumentThatDidNotUseTheGPURejectsOpenAndClosesBeforeCreatingAChannel(t *testing.T) {
	raster := info
	raster.RenderBackend = "raster"
	f := newFixture(t, fixtureOptions{info: &raster})
	_, err := f.open(source)
	expectError(t, err, "Native Office requires GPU rendering.")
	if f.closedCount() != 1 || f.frames.channelCount() != 0 || len(f.document(0).attachCalls()) != 0 || f.frames.openCount() != 0 {
		t.Fatal(f.closedCount(), f.frames.channelCount(), f.frames.openCount())
	}
	f.dispose()
	if f.closedCount() != 1 {
		t.Fatal(f.closedCount())
	}
}

func TestOpeningRejectsInvalidRequestsBeforeReadingTheFile(t *testing.T) {
	for _, entry := range []struct {
		name    string
		change  func(*OfficeOpenRequest)
		message string
	}{
		{"a negative revision", func(r *OfficeOpenRequest) { r.Revision = -1 }, "coordinate"},
		{"an unsafe revision", func(r *OfficeOpenRequest) { r.Revision = maxSafeInteger + 1 }, "coordinate"},
		{"an empty path", func(r *OfficeOpenRequest) { r.Path = "" }, "explicit session file and view identity"},
		{"an empty address", func(r *OfficeOpenRequest) { r.Address = "" }, "explicit session file and view identity"},
		{"an empty owner", func(r *OfficeOpenRequest) { r.Owner = "" }, "explicit session file and view identity"},
		{"an unsupported format", func(r *OfficeOpenRequest) { r.Path = "file.txt" }, "Unsupported native Office format."},
	} {
		t.Run(entry.name, func(t *testing.T) {
			f := newFixture(t, fixtureOptions{})
			request := source
			entry.change(&request)
			_, err := f.open(request)
			expectError(t, err, entry.message)
			if f.fs.readCount() != 0 {
				t.Fatal(f.fs.readCount())
			}
		})
	}
}

func TestFileAdmissionRejectsRemotePathsMissingFilesAndChangingVersions(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	f.fs.mu.Lock()
	f.fs.hostPathOnce.push(false)
	f.fs.mu.Unlock()
	_, err := f.open(source)
	expectError(t, err, "Native Office requires a local filesystem.")
	f.fs.mu.Lock()
	f.fs.statMissing.push(true)
	f.fs.mu.Unlock()
	_, err = f.open(source)
	expectError(t, err, "Office file is missing or is not a regular file.")
	f.fs.mu.Lock()
	f.fs.statOnce.push(&fs.FsInfo{Type: "file", Version: "v1"})
	f.fs.statOnce.push(&fs.FsInfo{Type: "file", Version: "v2"})
	f.fs.mu.Unlock()
	_, err = f.open(source)
	expectError(t, err, "Office file changed while opening.")
	if f.kit.openCount() != 0 {
		t.Fatal(f.kit.openCount())
	}
}

func TestUnsupportedFrameForwardingAndAFailedChannelConnectionCloseTheDocumentBeforeThePDFFallback(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	if got, err := f.service.Availability(); err != nil || !got.Local {
		t.Fatal(got, err)
	}
	f.frames.mu.Lock()
	f.frames.capabilitiesOnce.push(frameforwarding.FrameForwardingCapabilities{Supported: false})
	f.frames.mu.Unlock()
	_, err := f.open(source)
	expectError(t, err, "Office FrameForwarding is unavailable.")
	if f.frames.channelCount() != 0 || f.closedCount() != 1 {
		t.Fatal(f.frames.channelCount(), f.closedCount())
	}
	f.frames.mu.Lock()
	f.frames.channelOnce.push(errors.New("channel unavailable"))
	f.frames.mu.Unlock()
	_, err = f.open(source)
	expectError(t, err, "channel unavailable")
	if f.closedCount() != 2 {
		t.Fatal(f.closedCount())
	}
	f.next(func(d *fakeDocument) { d.attachOnce.push(func() error { return errors.New("channel-busy") }) })
	f.frames.mu.Lock()
	f.frames.closeOnce.push(errors.New("channel close failed"))
	f.frames.mu.Unlock()
	_, err = f.open(source)
	expectError(t, err, "channel-busy")
	closes := f.frames.closeCalls()
	if f.document(-1).detachCount() != 0 || closes[len(closes)-1] != rx(1) || !f.warned("channel close failed") {
		t.Fatal(f.document(-1).detachCount(), closes, f.warnings())
	}
	f.next(func(d *fakeDocument) {
		d.attachOnce.push(func() error {
			d.emit(EditorEvent{Kind: "callback", Type: 0, Payload: "ignored before subscription"})
			d.emit(EditorEvent{Kind: "failure", Error: errors.New("renderer failed while attaching")})
			return nil
		})
	})
	_, err = f.open(source)
	expectError(t, err, "renderer failed while attaching")
	closes = f.frames.closeCalls()
	if f.document(-1).detachCount() != 1 || closes[len(closes)-1] != rx(2) || f.closedCount() != 4 {
		t.Fatal(f.document(-1).detachCount(), closes, f.closedCount())
	}
}

// closer is a Kit document whose only behaviour is Close.
type closer func() error

func (c closer) Close() error { return c() }

func TestTheOpenDeadlineClosesALateDocumentAndIgnoresLateProgressAndRejections(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"operationTimeoutMs": 1000, "channelConnectTimeoutMs": 999}})
	late := make(chan officekit.EditorDocument)
	progress := make(chan func(string), 1)
	f.kit.openOnce.push(func(request officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
		progress <- request.OnProgress
		return <-late, nil
	})
	opening := make(chan opened, 1)
	openErr := make(chan error, 1)
	go func() {
		result, err := f.open(source)
		opening <- result
		openErr <- err
	}()
	waitFor(t, func() bool { return f.kit.openCount() == 1 })
	f.clock.advance(1000 * time.Millisecond)
	if err := <-openErr; err == nil || err.Error() != "Office open exceeded 1000ms." {
		t.Fatal(err)
	}
	if result := <-opening; len(result.stages) != 0 {
		t.Fatal(result.stages)
	}
	(<-progress)("document")
	late <- closer(func() error { return errors.New("late close failed") })
	waitFor(t, func() bool { return f.warned("late close failed") })
	for _, same := range []bool{true, false} {
		failing := make(chan error)
		signals := make(chan context.Context, 1)
		f.kit.openOnce.push(func(request officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
			signals <- request.Signal
			return nil, <-failing
		})
		attempt := make(chan error, 1)
		go func() {
			_, err := f.open(source)
			attempt <- err
		}()
		signal := <-signals
		f.clock.advance(1000 * time.Millisecond)
		expectError(t, <-attempt, "exceeded")
		if same {
			failing <- context.Cause(signal)
		} else {
			failing <- errors.New("late engine failure")
		}
		waitFor(t, func() bool { f.service.mu.Lock(); defer f.service.mu.Unlock(); return len(f.service.pendingOpens) == 0 })
	}
	if !f.warned("late engine failure") || f.warned("Office open exceeded 1000ms.") {
		t.Fatal(f.warnings())
	}
	f.kit.openOnce.push(func(officekit.OfficeEditorRequest) (officekit.EditorDocument, error) {
		return nil, errors.New("engine could not open file")
	})
	_, err := f.open(source)
	expectError(t, err, "engine could not open file")
}

func TestPluginDisposalWaitsForATimedOutOpenToFinishClosingItsLateDocument(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"operationTimeoutMs": 1000, "channelConnectTimeoutMs": 999}})
	late := make(chan officekit.EditorDocument, 1)
	lateClose := make(chan struct{})
	closeCalls := make(chan struct{}, 1)
	f.kit.openOnce.push(func(officekit.OfficeEditorRequest) (officekit.EditorDocument, error) { return <-late, nil })
	rejected := make(chan error, 1)
	go func() {
		_, err := f.open(source)
		rejected <- err
	}()
	waitFor(t, func() bool { return f.kit.openCount() == 1 })
	f.clock.advance(1000 * time.Millisecond)
	expectError(t, <-rejected, "Office open exceeded 1000ms.")
	disposed := make(chan struct{})
	go func() {
		f.dispose()
		close(disposed)
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-disposed:
		t.Fatal("disposed before the late document opened")
	default:
	}
	late <- closer(func() error {
		closeCalls <- struct{}{}
		<-lateClose
		return nil
	})
	<-closeCalls
	time.Sleep(20 * time.Millisecond)
	select {
	case <-disposed:
		t.Fatal("disposed before the late document closed")
	default:
	}
	close(lateClose)
	<-disposed
}

func TestACancelledOpenStreamStillCompletesItsAdmittedDocumentForTheSameView(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := f.openIn(cancelled, scope, source)
	if err != nil || len(result.stages) != 0 || result.document != nil {
		t.Fatal(result, err)
	}
	waitFor(t, func() bool { return f.documentCount() == 1 })
	if document := f.mustOpen(source); document.DocumentID == "" {
		t.Fatal(document)
	}
	if f.documentCount() != 1 {
		t.Fatal(f.documentCount())
	}
}

func TestRenderWindowSettingsAdmitTheirBoundariesAndRejectInvalidFractionsDelaysAndRetryLimits(t *testing.T) {
	defaults, err := ResolveConfig(map[string]any{})
	if err != nil || defaults.OverscanViewports != 0.5 || defaults.ReanchorHysteresis != 0.25 || defaults.ZoomSettleMs != 120 ||
		defaults.CreditRetryLimit != 3 {
		t.Fatal(defaults, err)
	}
	schema := string(ConfigSchema.ToJSON())
	for _, key := range []string{"tilePixels", "maxTileBytes", "overscanTiles"} {
		if strings.Contains(schema, key) {
			t.Fatal(key)
		}
	}
	read := map[string]func(Config) float64{
		"overscanViewports":  func(c Config) float64 { return c.OverscanViewports },
		"reanchorHysteresis": func(c Config) float64 { return c.ReanchorHysteresis },
		"zoomSettleMs":       func(c Config) float64 { return float64(c.ZoomSettleMs) },
		"creditRetryLimit":   func(c Config) float64 { return float64(c.CreditRetryLimit) },
	}
	admit := func(key string, values ...float64) {
		for _, value := range values {
			config, err := ResolveConfig(map[string]any{key: value})
			if err != nil || read[key](config) != value {
				t.Fatal(key, value, config, err)
			}
		}
	}
	reject := func(key string, values ...float64) {
		for _, value := range values {
			if _, err := ResolveConfig(map[string]any{key: value}); err == nil {
				t.Fatal(key, value)
			}
		}
	}
	for _, key := range []string{"overscanViewports", "reanchorHysteresis"} {
		admit(key, 0, 0.25, 0.5, 1)
		reject(key, -0.01, 1.01, math.NaN(), math.Inf(1))
	}
	admit("zoomSettleMs", 0, 120, 2_147_483_646)
	reject("zoomSettleMs", -1, 0.5, 2_147_483_647, math.NaN(), math.Inf(1))
	admit("creditRetryLimit", 1, 3, 10)
	reject("creditRetryLimit", 0, -1, 1.5, math.NaN(), math.Inf(1), maxSafeInteger+1)
}

func TestOpeningForwardsCustomRenderWindowSettingsWithoutTileSettings(t *testing.T) {
	rendering := OfficeRendering{OperationTimeoutMs: 75000, OverscanViewports: 1, ReanchorHysteresis: 0, ZoomSettleMs: 0,
		CreditRetryLimit: 7, MaxPagePreviewBytes: 1024 * 1024}
	f := newFixture(t, fixtureOptions{config: map[string]any{"operationTimeoutMs": 75000, "overscanViewports": 1, "reanchorHysteresis": 0,
		"zoomSettleMs": 0, "creditRetryLimit": 7, "maxPagePreviewBytes": 1024 * 1024}})
	if document := f.mustOpen(source); document.Rendering != rendering {
		t.Fatalf("%+v", document.Rendering)
	}
}

func TestPagePreviewsReturnOwnedRGBABytesAndStatusWithoutUsingFrameForwarding(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	pixels := []byte{9, 0, 128, 255, 127, 1, 2, 3, 4, 9}[1:9]
	native.renderOnce.push(func() (RenderedPixels, error) { return RenderedPixels{Width: 2, Height: 1, Pixels: pixels}, nil })
	reply, err := f.service.PagePreview(id, previewRequest(2, 1))
	if err != nil {
		t.Fatal(err)
	}
	want := OfficePagePreviewReply{OfficeDocumentStatus: OfficeDocumentStatus{DocumentID: id, NativeView: &OfficeNativeView{Rx: rx(1), FrameTimeoutMs: 10000}},
		Width: 2, Height: 1, RGBA: pixels}
	if !reflect.DeepEqual(reply, want) || &reply.RGBA[0] != &pixels[0] || len(reply.RGBA) != reply.Width*reply.Height*4 {
		t.Fatalf("%+v", reply)
	}
	if got := native.renderCalls(); !reflect.DeepEqual(got, []renderCall{{editorArea, 2, 1}}) {
		t.Fatal(got)
	}
	if len(native.surfaceCalls()) != 0 || f.frames.channelCount() != 1 {
		t.Fatal(native.surfaceCalls(), f.frames.channelCount())
	}
	expectNoCredential(t, reply)
	f.frames.mu.Lock()
	f.frames.capabilitiesOnce.push(frameforwarding.FrameForwardingCapabilities{Supported: false})
	f.frames.mu.Unlock()
	_, err = f.open(source)
	expectError(t, err, "Office FrameForwarding is unavailable.")
	_, err = f.service.PagePreview(id, previewRequest(1, 1))
	expectError(t, err, "Office document is closed.")
}

func TestPagePreviewsRejectInvalidGeometryAndPixelSizesBeforeRendering(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	nan, inf := math.NaN(), math.Inf(1)
	for _, invalid := range []func(*OfficePagePreviewRequest){
		func(r *OfficePagePreviewRequest) { r.X = -1 }, func(r *OfficePagePreviewRequest) { r.X = nan },
		func(r *OfficePagePreviewRequest) { r.Y = inf }, func(r *OfficePagePreviewRequest) { r.Width = 0 },
		func(r *OfficePagePreviewRequest) { r.Height = 0.5 }, func(r *OfficePagePreviewRequest) { r.Part = ptr(-1.0) },
		func(r *OfficePagePreviewRequest) { r.Part = ptr(10001.0) }, func(r *OfficePagePreviewRequest) { r.PixelWidth = 0 },
		func(r *OfficePagePreviewRequest) { r.PixelWidth = 4097 }, func(r *OfficePagePreviewRequest) { r.PixelHeight = 4097 },
		func(r *OfficePagePreviewRequest) { r.PixelWidth = nan }, func(r *OfficePagePreviewRequest) { r.PixelHeight = inf },
		func(r *OfficePagePreviewRequest) { r.PixelHeight = 1.5 },
	} {
		request := previewRequest(1, 1)
		invalid(&request)
		_, err := f.service.PagePreview(id, request)
		expectError(t, err, "Invalid Office coordinate.")
	}
	if len(native.renderCalls()) != 0 {
		t.Fatal(native.renderCalls())
	}
	if _, err := f.service.PagePreview(id, previewRequest(4096, 1)); err != nil {
		t.Fatal(err)
	}
	if got := native.renderCalls(); !reflect.DeepEqual(got, []renderCall{{editorArea, 4096, 1}}) {
		t.Fatal(got)
	}
}

func TestPagePreviewRequestsAndReturnedBytesBothRespectTheConfiguredByteBudget(t *testing.T) {
	const maxPagePreviewBytes = 1024 * 1024
	f := newFixture(t, fixtureOptions{config: map[string]any{"maxPagePreviewBytes": maxPagePreviewBytes}})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	native.renderOnce.push(func() (RenderedPixels, error) {
		return RenderedPixels{Width: 512, Height: 512, Pixels: make([]byte, maxPagePreviewBytes)}, nil
	})
	if reply, err := f.service.PagePreview(id, previewRequest(512, 512)); err != nil || len(reply.RGBA) != maxPagePreviewBytes {
		t.Fatal(len(reply.RGBA), err)
	}
	_, err := f.service.PagePreview(id, previewRequest(513, 512))
	remote := gateway.RemoteErrorOf(err)
	if remote == nil || remote.Code != "gateway/bad-request" || !reflect.DeepEqual(remote.Details, map[string]any{
		"issues": []any{map[string]any{"pixelWidth": 513, "pixelHeight": 512, "maxPagePreviewBytes": int64(maxPagePreviewBytes)}},
	}) {
		t.Fatalf("%#v", err)
	}
	if len(native.renderCalls()) != 1 {
		t.Fatal(native.renderCalls())
	}
	native.renderOnce.push(func() (RenderedPixels, error) {
		return RenderedPixels{Width: 1024, Height: 512, Pixels: make([]byte, 2*maxPagePreviewBytes)}, nil
	})
	_, err = f.service.PagePreview(id, previewRequest(512, 512))
	if remoteCode(err) != "gateway/internal" {
		t.Fatal(err)
	}
}

func TestPagePreviewsSerializeWithTheirDocumentReleaseWhileAnotherDocumentStaysUsable(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	rendering := make(chan RenderedPixels)
	started := make(chan struct{})
	pixels := RenderedPixels{Width: 1, Height: 1, Pixels: []byte{0, 128, 255, 255}}
	id := f.mustOpen(source).DocumentID
	other := f.mustOpen(withOwner(source, "other-tab")).DocumentID
	native := f.document(0)
	native.renderOnce.push(func() (RenderedPixels, error) {
		close(started)
		return <-rendering, nil
	})
	preview := behind(f, sourceView, func() (OfficePagePreviewReply, error) { return f.service.PagePreview(id, previewRequest(1, 1)) })
	<-started
	release := behind(f, sourceView, func() (struct{}, error) { return struct{}{}, f.service.Release(id) })
	closed := behind(f, sourceView, func() (OfficePagePreviewReply, error) { return f.service.PagePreview(id, previewRequest(1, 1)) })
	if reply, err := f.service.PagePreview(other, previewRequest(1, 1)); err != nil || reply.DocumentID != other {
		t.Fatal(reply, err)
	}
	if f.closedCount() != 0 {
		t.Fatal(f.closedCount())
	}
	rendering <- pixels
	if reply, err := receive(t, preview); err != nil || !reflect.DeepEqual([]byte(reply.RGBA), pixels.Pixels) {
		t.Fatal(reply, err)
	}
	if _, err := receive(t, release); err != nil {
		t.Fatal(err)
	}
	_, err := receive(t, closed)
	expectError(t, err, "Office document is closed.")
	if len(native.renderCalls()) != 1 {
		t.Fatal(native.renderCalls())
	}
	_, err = f.service.PagePreview(id, previewRequest(1, 1))
	expectError(t, err, "Office document is closed.")
}

func TestKitFrameRejectionsBecomeAStructuredRemoteRetryReasonWithoutRetiringTheEngine(t *testing.T) {
	for _, entry := range [][2]string{{"Native frame viewport is stale", "stale"}, {"Native texture credit timed out", "credit-timeout"}} {
		t.Run(entry[1], func(t *testing.T) {
			message, reason := entry[0], entry[1]
			f := newFixture(t, fixtureOptions{})
			id := f.mustOpen(source).DocumentID
			native := f.document(0)
			cause := errors.New(message)
			native.surfaceOnce.push(func() (SharedFrame, error) { return SharedFrame{}, cause })
			_, err := f.service.Paint(id, paintRequest(1, 2))
			remote := gateway.RemoteErrorOf(err)
			if remote == nil || remote.Code != "office/frame-retry" || remote.Message != message ||
				!reflect.DeepEqual(remote.Details, map[string]any{"reason": reason}) || !errors.Is(err, cause) {
				t.Fatalf("%#v", err)
			}
			if geometry := mustInfo(t, f, id); geometry.Failed != nil {
				t.Fatal(*geometry.Failed)
			}
			request := paintRequest(1, 2)
			request.Frame.Generation = 2
			if reply, err := f.service.Paint(id, request); err != nil || reply.DocumentID != id || reply.NativeView.Rx != rx(1) {
				t.Fatal(reply, err)
			}
			calls := native.surfaceCalls()
			last := calls[len(calls)-1]
			if !reflect.DeepEqual(last.area, editorArea) || last.width != 1 || last.height != 2 || last.request.Generation != 2 || last.request.RequestID == "" {
				t.Fatalf("%+v", last)
			}
			if native.detachCount() != 0 || len(f.frames.closeCalls()) != 0 {
				t.Fatal(native.detachCount(), f.frames.closeCalls())
			}
		})
	}
}

func expectLastSurface(t *testing.T, native *fakeDocument, area RenderArea, width, height int, generation int64) {
	t.Helper()
	calls := native.surfaceCalls()
	if len(calls) == 0 {
		t.Fatal("no surface rendered")
	}
	last := calls[len(calls)-1]
	if !reflect.DeepEqual(last.area, area) || last.width != width || last.height != height || last.request.Generation != generation ||
		last.request.RequestID == "" {
		t.Fatalf("%+v", last)
	}
}

func TestTextAndSpreadsheetDocumentsPaintTheActiveViewAndRejectBackgroundPartsLikeKit(t *testing.T) {
	for _, documentType := range []string{"text", "spreadsheet"} {
		t.Run(documentType, func(t *testing.T) {
			documentInfo := info
			documentInfo.DocumentType = documentType
			documentInfo.Parts = []OfficePart{{Index: 0, Name: "First"}, {Index: 1, Name: "Second"}}
			f := newFixture(t, fixtureOptions{info: &documentInfo})
			id := f.mustOpen(source).DocumentID
			native := f.document(0)
			request := paintRequest(1, 2)
			if reply, err := f.service.Paint(id, request); err != nil || reply.Width != 1 || reply.Height != 2 {
				t.Fatal(reply, err)
			}
			expectLastSurface(t, native, editorArea, 1, 2, 1)
			if documentType == "spreadsheet" {
				for _, part := range []int{1, 0} {
					geometry, err := f.service.Part(id, float64(part))
					if err != nil || geometry.Info.DocumentType != documentType || geometry.Info.Part != part {
						t.Fatal(geometry, err)
					}
					if parts := native.partCalls(); parts[len(parts)-1] != part {
						t.Fatal(parts)
					}
					if reply, err := f.service.Paint(id, request); err != nil || reply.Width != 1 || reply.Height != 2 {
						t.Fatal(reply, err)
					}
					expectLastSurface(t, native, editorArea, 1, 2, 1)
					if geometry := mustInfo(t, f, id); geometry.Info.Part != part {
						t.Fatal(geometry.Info)
					}
				}
			}
			background := request
			background.Part = ptr(0.0)
			_, err := f.service.Paint(id, background)
			expectError(t, err, "A background part requires a presentation")
			preview := previewRequest(1, 1)
			preview.Part = ptr(0.0)
			_, err = f.service.PagePreview(id, preview)
			expectError(t, err, "A background part requires a presentation")
		})
	}
}

func TestPresentationPaintsTargetSlidesWithoutChangingTheActiveSlideAndFollowExplicitSlideSelection(t *testing.T) {
	f := newFixture(t, fixtureOptions{info: &slideInfo})
	id := f.mustOpen(slides).DocumentID
	native := f.document(0)
	preview := previewRequest(1, 1)
	preview.Part = ptr(1.0)
	if _, err := f.service.PagePreview(id, preview); err != nil {
		t.Fatal(err)
	}
	if renders := native.renderCalls(); !reflect.DeepEqual(renders[len(renders)-1], renderCall{partArea(1), 1, 1}) {
		t.Fatal(renders)
	}
	request := paintRequest(1, 2)
	request.Part = ptr(1.0)
	if _, err := f.service.Paint(id, request); err != nil {
		t.Fatal(err)
	}
	expectLastSurface(t, native, partArea(1), 1, 2, 1)
	if geometry := mustInfo(t, f, id); geometry.Info.Part != 0 || len(native.partCalls()) != 0 {
		t.Fatal(geometry.Info, native.partCalls())
	}
	for _, part := range []int{1, 0} {
		if geometry, err := f.service.Part(id, float64(part)); err != nil || geometry.Info.Part != part {
			t.Fatal(geometry, err)
		}
		if parts := native.partCalls(); parts[len(parts)-1] != part {
			t.Fatal(parts)
		}
		request.Part = ptr(float64(part))
		if _, err := f.service.Paint(id, request); err != nil {
			t.Fatal(err)
		}
		expectLastSurface(t, native, partArea(part), 1, 2, 1)
		if geometry := mustInfo(t, f, id); geometry.Info.Part != part {
			t.Fatal(geometry.Info)
		}
	}
}

func TestDocumentOperationsBoundNativeCoordinatesAndRenderThroughTheSharedView(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	if geometry := mustInfo(t, f, id); geometry.DocumentID != id || !reflect.DeepEqual(*geometry.Info, info) {
		t.Fatalf("%+v", geometry)
	}
	if status, err := f.service.Viewport(id, OfficeViewport{Rect: area, PixelSize: 1, TwipSize: 15}); err != nil || status.DocumentID != id {
		t.Fatal(status, err)
	}
	if got := snapshot(native, func() []EditorViewport { return native.viewports }); !reflect.DeepEqual(got,
		[]EditorViewport{{EditorRect: editorArea.EditorRect, PixelSize: 1, TwipSize: 15}}) {
		t.Fatal(got)
	}
	zeroWidth := area
	zeroWidth.Width = 0
	_, err := f.service.Viewport(id, OfficeViewport{Rect: zeroWidth, PixelSize: 1, TwipSize: 15})
	expectError(t, err, "Invalid Office coordinate.")
	fractional := area
	fractional.X = 0.5
	_, err = f.service.Viewport(id, OfficeViewport{Rect: fractional, PixelSize: 1, TwipSize: 15})
	expectError(t, err, "Invalid Office coordinate.")
	if geometry, err := f.service.Part(id, 0); err != nil || geometry.Info.Part != 0 {
		t.Fatal(geometry, err)
	}
	if reply, err := f.service.Paint(id, paintRequest(1, 2)); err != nil || reply.DocumentID != id || reply.Width != 1 || reply.Height != 2 {
		t.Fatal(reply, err)
	}
	expectLastSurface(t, native, editorArea, 1, 2, 1)
	if _, err := f.service.Paint(id, paintRequest(1, 1)); err != nil {
		t.Fatal(err)
	}
	expectLastSurface(t, native, editorArea, 1, 1, 1)
	if calls := native.surfaceCalls(); calls[0].request == calls[1].request {
		t.Fatal(calls)
	}
	if value, err := f.service.Values(id, OfficeHeaderQuery{Command: "ViewRowColumnHeaders", Area: area}); err != nil || value.Value != "metadata" {
		t.Fatal(value, err)
	}
	if text, err := f.service.Selection(id, "text/html"); err != nil || text.Text != "selected" {
		t.Fatal(text, err)
	}
	if got := snapshot(native, func() []string { return native.selections }); !reflect.DeepEqual(got, []string{"text/html"}) {
		t.Fatal(got)
	}
	arguments := map[string]UnoArgument{"ToPoint": {Type: "string", Value: "A1"}}
	if _, err := f.service.Command(id, OfficeSelectionCommand{Command: "GoToCell", Arguments: arguments}); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(native, func() []dispatchCall { return native.dispatches }); !reflect.DeepEqual(got, []dispatchCall{{"GoToCell", arguments}}) {
		t.Fatal(got)
	}
	_, err = f.service.Command(id, OfficeSelectionCommand{Command: "Bold", Arguments: map[string]UnoArgument{}})
	expectError(t, err, "Office document is read-only.")
	if _, err := f.service.Input(id, OfficeSelectionInput{Op: "mouse", Type: 0, X: 1, Y: 2, Count: 1, Buttons: 1, Modifiers: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Input(id, OfficeSelectionInput{Op: "key", Type: 0, Character: 0, Key: 1024 | 4096}); err != nil {
		t.Fatal(err)
	}
	if got := snapshot(native, func() int { return len(native.inputs) }); got != 2 {
		t.Fatal(got)
	}
	_, err = f.service.Input(id, OfficeSelectionInput{Op: "key", Type: 0, Character: 65, Key: 1024})
	expectError(t, err, "read-only")
	_, err = f.service.Input(id, OfficeSelectionInput{Op: "key", Type: 0, Character: 0, Key: 65})
	expectError(t, err, "read-only")
	_, err = f.service.Input(id, OfficeSelectionInput{Op: "mouse", Type: 0, X: 1, Y: 2, Count: 4, Buttons: 1, Modifiers: 0})
	expectError(t, err, "coordinate")
	if err := f.service.Release(id); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.Info(id)
	expectError(t, err, "Office document is closed.")
}

func TestADocumentViewWaitingForItsEngineDelaysOnlyItsOwnLaterOperations(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	first := f.mustOpen(source).DocumentID
	second := f.mustOpen(withOwner(source, "other-tab")).DocumentID
	waiting, other := f.document(0), f.document(1)
	rendered := make(chan SharedFrame)
	waiting.surfaceOnce.push(func() (SharedFrame, error) { return <-rendered, nil })
	paint := behind(f, sourceView, func() (OfficeFrameReply, error) { return f.service.Paint(first, paintRequest(1, 2)) })
	later := behind(f, sourceView, func() (OfficeDocumentGeometry, error) { return f.service.Info(first) })
	if reply, err := f.service.Paint(second, paintRequest(1, 2)); err != nil || reply.DocumentID != second {
		t.Fatal(reply, err)
	}
	if geometry := mustInfo(t, f, second); geometry.DocumentID != second || !reflect.DeepEqual(*geometry.Info, info) {
		t.Fatal(geometry)
	}
	if snapshot(other, func() int { return other.getInfos }) != 1 || snapshot(waiting, func() int { return waiting.getInfos }) != 0 {
		t.Fatal(other.getInfos, waiting.getInfos)
	}
	rendered <- SharedFrame{Width: 1, Height: 2, Shared: true, RequestID: "frame"}
	if reply, err := receive(t, paint); err != nil || reply.DocumentID != first || reply.Width != 1 || reply.Height != 2 {
		t.Fatal(reply, err)
	}
	if geometry, err := receive(t, later); err != nil || geometry.DocumentID != first || !reflect.DeepEqual(*geometry.Info, info) {
		t.Fatal(geometry, err)
	}
	if f.order.index("doc0.renderSurface", 0) >= f.order.index("doc0.getInfo", 0) {
		t.Fatal(f.order.calls)
	}
}

func TestOperationsQueuedBehindTheReleaseOfTheirDocumentFindItClosed(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	released := behind(f, sourceView, func() (struct{}, error) { return struct{}{}, f.service.Release(id) })
	again := behind(f, sourceView, func() (struct{}, error) { return struct{}{}, f.service.Release(id) })
	later := behind(f, sourceView, func() (OfficeDocumentGeometry, error) { return f.service.Info(id) })
	if _, err := receive(t, released); err != nil {
		t.Fatal(err)
	}
	if _, err := receive(t, again); err != nil {
		t.Fatal(err)
	}
	_, err := receive(t, later)
	expectError(t, err, "Office document is closed.")
	if f.closedCount() != 1 {
		t.Fatal(f.closedCount())
	}
	if err := f.service.Release(id); err != nil {
		t.Fatal(err)
	}
}

func TestSlideshowControlsBoundSizesAndAttachSharedStreamsToTheNativeView(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"presentationFrameRate": 30}})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	for _, control := range []OfficePresentationControl{
		startShow, {Action: "resize", PixelWidth: 2, PixelHeight: 2}, {Action: "pause", Paused: true}, {Action: "next"}, {Action: "previous"},
		{Action: "stream", Enabled: true, StreamID: "show", Generation: 1}, {Action: "stream", Enabled: false, StreamID: "show", Generation: 1},
		{Action: "stop"},
	} {
		if status, err := f.service.Presentation(id, control); err != nil || status.DocumentID != id {
			t.Fatal(control, status, err)
		}
	}
	want := []PresentationControl{
		nativeStartShow, {Action: "resize", PixelWidth: 2, PixelHeight: 2}, {Action: "pause", Paused: true}, {Action: "next"}, {Action: "previous"},
		{Action: "stream", Enabled: true, RequestID: "show", Generation: 1, FrameRate: 30},
		{Action: "stream", Enabled: false, RequestID: "show", Generation: 1}, {Action: "stop"},
	}
	if got := native.presentationCalls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	_, err := f.service.Presentation(id, OfficePresentationControl{Action: "start", PixelWidth: 5000, PixelHeight: 1, Part: 0})
	expectError(t, err, "coordinate")
	_, err = f.service.Presentation(id, OfficePresentationControl{Action: "goto", Part: 1})
	expectError(t, err, "Office presentation control")
}

func presentationEvent(part int, ended bool) *OfficeEngineEvent {
	return &OfficeEngineEvent{Kind: "presentation", Part: part, Ended: ended}
}

func TestEventObserversReceiveCallbacksIndependentlyOfDocumentLeasesAndEachOther(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	a, b := subscribe(f.service), subscribe(f.service)
	waitFor(t, func() bool { f.service.mu.Lock(); defer f.service.mu.Unlock(); return len(f.service.subscribers) == 2 })
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	held, first, err := hold(f.service, id, "renderer")
	if err != nil || first.Presentation != nil {
		t.Fatal(first, err)
	}
	if _, err := f.service.Presentation(id, startShow); err != nil {
		t.Fatal(err)
	}
	native.emit(EditorEvent{Kind: "revision", Revision: 1})
	native.emit(EditorEvent{Kind: "callback", Type: 0, Payload: "0,0,10,10"})
	native.emit(EditorEvent{Kind: "presentation", Part: 1, Ended: false})
	if next, ok := held.next(); !ok || !reflect.DeepEqual(next.Presentation, presentationEvent(1, false)) {
		t.Fatal(next, ok)
	}
	a.stop()
	b.stop()
	callback := OfficeEngineEvent{Kind: "callback", Type: 0, Payload: "0,0,10,10"}
	var kinds []OfficeEngineEvent
	for _, event := range a.events() {
		kinds = append(kinds, event.Event)
	}
	if !reflect.DeepEqual(kinds, []OfficeEngineEvent{callback}) || !reflect.DeepEqual(b.events(), a.events()) {
		t.Fatal(a.events(), b.events())
	}
	if len(native.presentationCalls()) != 1 {
		t.Fatal(native.presentationCalls())
	}
	held.stop()
}

func TestReattachingTheSameRendererObservesTheLastSlide(t *testing.T) {
	for _, ended := range []bool{false, true} {
		t.Run(map[bool]string{false: "ended=false", true: "ended=true"}[ended], func(t *testing.T) {
			f := newFixture(t, fixtureOptions{})
			id := f.mustOpen(source).DocumentID
			native := f.document(0)
			original, _, err := hold(f.service, id, "renderer")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.Presentation(id, startShow); err != nil {
				t.Fatal(err)
			}
			original.stop()
			native.emit(EditorEvent{Kind: "presentation", Part: 2, Ended: ended})
			resumed, first, err := hold(f.service, id, "renderer")
			if err != nil || !reflect.DeepEqual(first.Presentation, presentationEvent(2, ended)) {
				t.Fatal(first, err)
			}
			if len(native.presentationCalls()) != 1 {
				t.Fatal(native.presentationCalls())
			}
			next, first, err := hold(f.service, id, "replacement")
			if err != nil || first.Presentation != nil {
				t.Fatal(first, err)
			}
			if _, ok := resumed.next(); ok {
				t.Fatal("replaced lease still open")
			}
			calls := native.presentationCalls()
			if want := map[bool]int{true: 1, false: 2}[ended]; len(calls) != want {
				t.Fatal(calls)
			}
			if !ended && calls[len(calls)-1] != (PresentationControl{Action: "stop"}) {
				t.Fatal(calls)
			}
			next.stop()
		})
	}
}

func TestAFailedStopRefusesTakeoverAndAFailedStartPreservesAConcurrentNativeEnd(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	original, _, err := hold(f.service, id, "renderer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Presentation(id, startShow); err != nil {
		t.Fatal(err)
	}
	native.presentOnce.push(func() error { return errors.New("stop failed") })
	_, _, err = hold(f.service, id, "replacement")
	expectError(t, err, "stop failed")
	if _, err := f.service.Presentation(id, OfficePresentationControl{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	native.emit(EditorEvent{Kind: "presentation", Part: 4, Ended: true})
	native.presentOnce.push(func() error { return errors.New("start refused") })
	_, err = f.service.Presentation(id, startShow)
	expectError(t, err, "start refused")
	native.presentOnce.push(func() error {
		native.emit(EditorEvent{Kind: "presentation", Part: 1, Ended: true})
		return errors.New("start interrupted")
	})
	_, err = f.service.Presentation(id, startShow)
	expectError(t, err, "start interrupted")
	resumed, first, err := hold(f.service, id, "renderer")
	if err != nil || !reflect.DeepEqual(first.Presentation, presentationEvent(1, true)) {
		t.Fatal(first, err)
	}
	original.stop()
	resumed.stop()
}

func TestEachDisconnectedOrNeverAttachedDocumentExpiresAfterItsOwnGracePeriod(t *testing.T) {
	if config, _ := ResolveConfig(map[string]any{}); config.OrphanRetentionMs != 60_000 {
		t.Fatal(config.OrphanRetentionMs)
	}
	f := newFixture(t, fixtureOptions{config: map[string]any{"orphanRetentionMs": 100}})
	id := f.mustOpen(source).DocumentID
	live, _, err := hold(f.service, id, "renderer")
	if err != nil {
		t.Fatal(err)
	}
	orphan := f.mustOpen(withOwner(source, "other")).DocumentID
	f.clock.advance(100 * time.Millisecond)
	if _, _, err := hold(f.service, orphan, "renderer"); remoteCode(err) != "office/document-expired" {
		t.Fatal(err)
	}
	if geometry := mustInfo(t, f, id); geometry.DocumentID != id {
		t.Fatal(geometry)
	}
	live.stop()
	f.clock.advance(99 * time.Millisecond)
	resumed, _, err := hold(f.service, id, "renderer")
	if err != nil {
		t.Fatal(err)
	}
	f.clock.advance(100 * time.Millisecond)
	if f.closedCount() != 1 {
		t.Fatal(f.closedCount())
	}
	resumed.stop()
	f.clock.advance(99 * time.Millisecond)
	if geometry := mustInfo(t, f, id); geometry.DocumentID != id {
		t.Fatal(geometry)
	}
	f.clock.advance(1 * time.Millisecond)
	if _, err := f.service.Info(id); remoteCode(err) != "office/document-expired" {
		t.Fatal(err)
	}
	if f.closedCount() != 2 {
		t.Fatal(f.closedCount())
	}
}

func TestReattachingAheadOfAQueuedExpiryInvalidatesTheTimerAndAFailedOrphanCloseRetries(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"orphanRetentionMs": 50}})
	id := f.mustOpen(source).DocumentID
	gate := make(chan OfficeDocumentInfo)
	native := f.document(0)
	native.mu.Lock()
	native.getInfoOnce.push(func() (OfficeDocumentInfo, error) { return <-gate, nil })
	native.mu.Unlock()
	read := behind(f, sourceView, func() (OfficeDocumentGeometry, error) { return f.service.Info(id) })
	reattach := behind(f, sourceView, func() (opened, error) { return f.open(source) })
	f.clock.advanceSync(50 * time.Millisecond)
	gate <- info
	if _, err := receive(t, read); err != nil {
		t.Fatal(err)
	}
	if _, err := receive(t, reattach); err != nil {
		t.Fatal(err)
	}
	f.settle()
	if geometry := mustInfo(t, f, id); geometry.DocumentID != id || f.closedCount() != 0 {
		t.Fatal(geometry, f.closedCount())
	}
	f.onClose(func() error { return errors.New("close failed") })
	f.clock.advance(50 * time.Millisecond)
	if !f.warned("close failed") {
		t.Fatal(f.warnings())
	}
	f.clock.advance(50 * time.Millisecond)
	if f.closedCount() != 2 {
		t.Fatal(f.closedCount())
	}
	if _, _, err := hold(f.service, id, "renderer"); remoteCode(err) != "office/document-expired" {
		t.Fatal(err)
	}
}

func TestAnEngineFailureClosesTheChannelAndAdmitsOnlyStatusAndRelease(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	events := subscribe(f.service)
	waitFor(t, func() bool { f.service.mu.Lock(); defer f.service.mu.Unlock(); return len(f.service.subscribers) == 1 })
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	if _, err := f.service.Presentation(id, startShow); err != nil {
		t.Fatal(err)
	}
	native.emit(EditorEvent{Kind: "failure", Error: errors.New("renderer exited")})
	native.emit(EditorEvent{Kind: "failure", Error: errors.New("renderer still unavailable")})
	waitFor(t, func() bool { return len(events.events()) == 2 })
	first := events.events()[0]
	if first.Event != (OfficeEngineEvent{Kind: "failure", Error: "renderer exited"}) || first.Failed == nil || *first.Failed != "renderer exited" {
		t.Fatalf("%+v", first)
	}
	failed := "renderer still unavailable"
	if geometry := mustInfo(t, f, id); !reflect.DeepEqual(geometry, OfficeDocumentGeometry{OfficeDocumentStatus: OfficeDocumentStatus{DocumentID: id, Failed: &failed}}) {
		t.Fatalf("%+v", geometry)
	}
	_, err := f.service.Reconnect(id, "user")
	expectError(t, err, failed)
	_, err = f.service.Paint(id, paintRequest(1, 1))
	expectError(t, err, failed)
	_, err = f.service.PagePreview(id, previewRequest(1, 1))
	expectError(t, err, failed)
	if len(native.renderCalls()) != 0 || native.detachCount() != 0 || !reflect.DeepEqual(f.frames.closeCalls(), []frameforwarding.FrameRxID{rx(1)}) {
		t.Fatal(native.renderCalls(), native.detachCount(), f.frames.closeCalls())
	}
	events.stop()
	_, _, err = hold(f.service, id, "renderer")
	expectError(t, err, failed)
	mustInfo(t, f, id)
	if len(native.presentationCalls()) != 1 {
		t.Fatal(native.presentationCalls())
	}
	if err := f.service.Release(id); err != nil {
		t.Fatal(err)
	}
	if native.detachCount() != 0 || !reflect.DeepEqual(f.frames.closeCalls(), []frameforwarding.FrameRxID{rx(1)}) || f.closedCount() != 1 {
		t.Fatal(native.detachCount(), f.frames.closeCalls(), f.closedCount())
	}
}

func TestAFailedReattachmentClosesItsDocumentAndChannelBeforeTheFormatFallback(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	f.frames.mu.Lock()
	f.frames.capabilitiesOnce.push(frameforwarding.FrameForwardingCapabilities{Supported: false})
	f.frames.mu.Unlock()
	_, err := f.open(source)
	expectError(t, err, "Office FrameForwarding is unavailable.")
	_, err = f.service.Info(id)
	expectError(t, err, "Office document is closed.")
	if err := f.service.Release(id); err != nil {
		t.Fatal(err)
	}
	if f.closedCount() != 1 || f.frames.openCount() != 0 {
		t.Fatal(f.closedCount(), f.frames.openCount())
	}
}

func TestAnAutomaticReconnectConnectsTheRunningEngineToANewChannelOnlyAfterDesktopLostTheOpenOne(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	probes := f.frames.capabilityCount()
	result, err := f.service.Reconnect(id, "automatic")
	if err != nil || !reflect.DeepEqual(result, OfficeReconnectResult{Outcome: "reconnected", Status: mustInfo(t, f, id).OfficeDocumentStatus}) {
		t.Fatal(result, err)
	}
	if f.frames.capabilityCount() != probes || len(f.frames.closeCalls()) != 0 {
		t.Fatal(f.frames.capabilityCount(), f.frames.closeCalls())
	}
	if _, err := f.service.Presentation(id, startShow); err != nil {
		t.Fatal(err)
	}
	f.frames.invalidate(rx(1))
	reconnected, err := f.service.Reconnect(id, "automatic")
	want := OfficeReconnectResult{Outcome: "reconnected", Status: OfficeDocumentStatus{DocumentID: id,
		NativeView: &OfficeNativeView{Rx: rx(2), FrameTimeoutMs: 10000}}}
	if err != nil || !reflect.DeepEqual(reconnected, want) {
		t.Fatal(reconnected, err)
	}
	expectNoCredential(t, reconnected)
	// The same engine keeps its document; the slideshow stops before the
	// channel is replaced.
	calls := native.presentationCalls()
	if f.kit.openCount() != 1 || calls[len(calls)-1] != (PresentationControl{Action: "stop"}) {
		t.Fatal(f.kit.openCount(), calls)
	}
	if f.order.last("doc0.presentation") >= f.order.index("doc0.detach", 0) {
		t.Fatal(f.order.calls)
	}
	if !reflect.DeepEqual(f.frames.closeCalls(), []frameforwarding.FrameRxID{rx(1)}) ||
		!reflect.DeepEqual(native.attachCalls(), []attachCall{connect(1, 10000), connect(2, 10000)}) {
		t.Fatal(f.frames.closeCalls(), native.attachCalls())
	}
	if reply, err := f.service.Paint(id, paintRequest(1, 2)); err != nil || reply.Width != 1 || reply.Height != 2 {
		t.Fatal(reply, err)
	}
	if _, err := f.service.Presentation(id, startShow); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Presentation(id, OfficePresentationControl{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	if len(native.presentationCalls()) != 4 {
		t.Fatal(native.presentationCalls())
	}
}

func TestChannelLossRestoresTheLastShownSlideToTheNativePreview(t *testing.T) {
	for _, ended := range []bool{false, true} {
		t.Run(map[bool]string{false: "ended=false", true: "ended=true"}[ended], func(t *testing.T) {
			f := newFixture(t, fixtureOptions{info: &slideInfo})
			id := f.mustOpen(slides).DocumentID
			native := f.document(0)
			held, _, err := hold(f.service, id, "renderer")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.Presentation(id, startShow); err != nil {
				t.Fatal(err)
			}
			native.emit(EditorEvent{Kind: "presentation", Part: 1, Ended: ended})
			if next, ok := held.next(); !ok || !reflect.DeepEqual(next.Presentation, presentationEvent(1, ended)) {
				t.Fatal(next, ok)
			}
			if geometry := mustInfo(t, f, id); geometry.Info.Part != 0 {
				t.Fatal(geometry.Info)
			}
			native.presentOnce.push(func() error {
				native.emit(EditorEvent{Kind: "presentation", Part: 0, Ended: true})
				return nil
			})
			f.frames.invalidate(rx(1))
			if result, err := f.service.Reconnect(id, "automatic"); err != nil || result.Outcome != "reconnected" {
				t.Fatal(result, err)
			}
			if !reflect.DeepEqual(native.partCalls(), []int{1}) || f.order.index("doc0.setPart", 0) >= f.order.index("doc0.detach", 0) {
				t.Fatal(native.partCalls(), f.order.calls)
			}
			want := []PresentationControl{nativeStartShow, {Action: "stop"}}
			if ended {
				want = want[:1]
			}
			if got := native.presentationCalls(); !reflect.DeepEqual(got, want) {
				t.Fatal(got)
			}
			if geometry := mustInfo(t, f, id); geometry.Info.Part != 1 {
				t.Fatal(geometry.Info)
			}
			if err := f.service.Release(id); err != nil {
				t.Fatal(err)
			}
			if _, ok := held.next(); ok {
				t.Fatal("lease still open")
			}
		})
	}
}

func TestAFailedSlideshowStopOrSlideSelectionCanBeRetriedBeforeReplacingTheChannel(t *testing.T) {
	f := newFixture(t, fixtureOptions{info: &slideInfo})
	id := f.mustOpen(slides).DocumentID
	native := f.document(0)
	if _, err := f.service.Presentation(id, startShow); err != nil {
		t.Fatal(err)
	}
	native.emit(EditorEvent{Kind: "presentation", Part: 1, Ended: false})
	f.frames.invalidate(rx(1))
	native.presentOnce.push(func() error { return errors.New("stop refused") })
	native.setPartOnce.push(func() error { return errors.New("selection refused") })
	_, err := f.service.Reconnect(id, "automatic")
	expectError(t, err, "stop refused")
	_, err = f.service.Reconnect(id, "user")
	expectError(t, err, "selection refused")
	if native.detachCount() != 0 {
		t.Fatal(native.detachCount())
	}
	if result, err := f.service.Reconnect(id, "user"); err != nil || result.Outcome != "reconnected" {
		t.Fatal(result, err)
	}
	stop := PresentationControl{Action: "stop"}
	if got := native.presentationCalls(); !reflect.DeepEqual(got, []PresentationControl{nativeStartShow, stop, stop}) {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(native.partCalls(), []int{1, 1}) {
		t.Fatal(native.partCalls())
	}
	if geometry := mustInfo(t, f, id); geometry.Info.Part != 1 {
		t.Fatal(geometry.Info)
	}
}

func TestAutomaticReconnectsAreLimitedPerDocumentWithinTheirWindowWhileUserReconnectsAlwaysReplaceTheChannel(t *testing.T) {
	f := newFixture(t, fixtureOptions{config: map[string]any{"automaticReconnects": 1, "automaticReconnectWindowMs": 60_000}})
	f.clock.set(1000 * time.Millisecond)
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	expectReconnected := func(trigger string, channel int) {
		t.Helper()
		result, err := f.service.Reconnect(id, trigger)
		if err != nil || result.Outcome != "reconnected" || result.Status.NativeView.Rx != rx(channel) {
			t.Fatal(result, err)
		}
	}
	f.frames.invalidate(rx(1))
	expectReconnected("automatic", 2)
	f.frames.invalidate(rx(2))
	f.clock.set(60_999 * time.Millisecond)
	if result, err := f.service.Reconnect(id, "automatic"); err != nil || !reflect.DeepEqual(result, OfficeReconnectResult{Outcome: "limited"}) {
		t.Fatal(result, err)
	}
	if f.frames.channelCount() != 2 {
		t.Fatal(f.frames.channelCount())
	}
	expectReconnected("user", 3)
	expectReconnected("user", 4)
	f.frames.invalidate(rx(4))
	f.clock.set(61_000 * time.Millisecond)
	expectReconnected("automatic", 5)
	want := []attachCall{connect(1, 10000), connect(2, 10000), connect(3, 10000), connect(4, 10000), connect(5, 10000)}
	if got := native.attachCalls(); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	f.dispose()

	disabled := newFixture(t, fixtureOptions{config: map[string]any{"automaticReconnects": 0}})
	disabledID := disabled.mustOpen(source).DocumentID
	disabled.frames.invalidate(rx(1))
	if result, err := disabled.service.Reconnect(disabledID, "automatic"); err != nil || result.Outcome != "limited" {
		t.Fatal(result, err)
	}
}

func TestAReconnectReportsDesktopWithoutNativeFramesAsUnavailableWithoutSpendingTheAutomaticLimit(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	f.frames.invalidate(rx(1))
	f.frames.mu.Lock()
	f.frames.capabilitiesOnce.push(frameforwarding.FrameForwardingCapabilities{Supported: false, Reason: "gpu-compositing-disabled"})
	f.frames.mu.Unlock()
	if result, err := f.service.Reconnect(id, "automatic"); err != nil ||
		!reflect.DeepEqual(result, OfficeReconnectResult{Outcome: "unavailable", Reason: "gpu-compositing-disabled"}) {
		t.Fatal(result, err)
	}
	f.frames.mu.Lock()
	f.frames.capabilitiesOnce.push(frameforwarding.FrameForwardingCapabilities{Supported: false})
	f.frames.mu.Unlock()
	if result, err := f.service.Reconnect(id, "user"); err != nil ||
		!reflect.DeepEqual(result, OfficeReconnectResult{Outcome: "unavailable", Reason: "frame forwarding is unsupported"}) {
		t.Fatal(result, err)
	}
	if len(f.frames.closeCalls()) != 0 {
		t.Fatal(f.frames.closeCalls())
	}
	if result, err := f.service.Reconnect(id, "automatic"); err != nil || result.Outcome != "reconnected" || result.Status.NativeView.Rx != rx(2) {
		t.Fatal(result, err)
	}
}

func TestReleasingADocumentAfterTheHostWithdrewFrameForwardingStillClosesItsEngineAndLogsTheChannelFailure(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	f.framesDisposer.Dispose()
	if err := f.service.Release(id); err != nil {
		t.Fatal(err)
	}
	if f.document(0).detachCount() != 1 || len(f.frames.closeCalls()) != 0 || !f.warned("Frame forwarding is unavailable.") || f.closedCount() != 1 {
		t.Fatal(f.document(0).detachCount(), f.frames.closeCalls(), f.warnings(), f.closedCount())
	}
}

func TestDisposalEndsTheEventStreamWaitsForAdmittedWorkAndLogsDocumentCloseFailures(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	events := subscribe(f.service)
	waitFor(t, func() bool { f.service.mu.Lock(); defer f.service.mu.Unlock(); return len(f.service.subscribers) == 1 })
	f.mustOpen(source)
	f.mustOpen(withOwner(source, "second"))
	f.onClose(func() error { return errors.New("document close failed") })
	f.dispose()
	<-events.done
	if f.closedCount() != 2 || !f.warned("document close failed") {
		t.Fatal(f.closedCount(), f.warnings())
	}
}

func TestUnclassifiedKitFailuresRetainTheirOriginalRejection(t *testing.T) {
	for _, failure := range []error{
		errors.New("Native frame viewport is stale: unrelated failure"),
		errors.New("Native texture credit timed out: device lost"),
	} {
		t.Run(failure.Error(), func(t *testing.T) {
			f := newFixture(t, fixtureOptions{})
			id := f.mustOpen(source).DocumentID
			f.document(0).surfaceOnce.push(func() (SharedFrame, error) { return SharedFrame{}, failure })
			if _, err := f.service.Paint(id, paintRequest(1, 2)); err != failure {
				t.Fatal(err)
			}
		})
	}
}

func TestReleaseWaitsForAFailedReattachmentToFinishClosingItsEngine(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	closing, started := make(chan struct{}), make(chan struct{})
	id := f.mustOpen(source).DocumentID
	f.document(0).emit(EditorEvent{Kind: "failure", Error: errors.New("engine exited")})
	f.onClose(func() error {
		close(started)
		<-closing
		return nil
	})
	reattaching := make(chan error, 1)
	go func() {
		_, err := f.open(source)
		reattaching <- err
	}()
	<-started
	release := behind(f, sourceView, func() (struct{}, error) { return struct{}{}, f.service.Release(id) })
	if _, err := f.service.Availability(); err != nil {
		t.Fatal(err)
	}
	if len(release) != 0 {
		t.Fatal("released before the engine closed")
	}
	close(closing)
	expectError(t, <-reattaching, "engine exited")
	if _, err := receive(t, release); err != nil {
		t.Fatal(err)
	}
	if f.closedCount() != 1 {
		t.Fatal(f.closedCount())
	}
}

func TestAFailedProducerReconnectKeepsFrameOperationsUnavailableUntilReattachmentSucceeds(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	native := f.document(0)
	native.attachOnce.push(func() error { return errors.New("producer refused") })
	_, err := f.service.Reconnect(id, "user")
	expectError(t, err, "producer refused")
	_, err = f.service.Paint(id, paintRequest(1, 1))
	expectError(t, err, "Office shared rendering is unavailable.")
	_, err = f.service.Presentation(id, OfficePresentationControl{Action: "stream", Enabled: true, StreamID: "stream", Generation: 1})
	expectError(t, err, "Office shared rendering is unavailable.")
	if _, err := f.service.Reconnect(id, "user"); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.Presentation(id, OfficePresentationControl{Action: "stream", Enabled: true, StreamID: strings.Repeat("x", 257), Generation: 1})
	expectError(t, err, "Invalid Office stream identifier.")
	if len(native.presentationCalls()) != 0 {
		t.Fatal(native.presentationCalls())
	}
}

func TestEngineFailureDuringReattachmentRejectsTheOpenAndReportsAFailedEngineClose(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	f.mustOpen(source)
	engine := f.document(0)
	engine.mu.Lock()
	engine.getInfoOnce.push(func() (OfficeDocumentInfo, error) {
		engine.emit(EditorEvent{Kind: "failure", Error: errors.New("engine exited while reattaching")})
		return info, nil
	})
	engine.mu.Unlock()
	f.onClose(func() error { return errors.New("close failed") })
	_, err := f.open(source)
	expectError(t, err, "engine exited while reattaching")
	if !f.warned("close failed") || f.frames.openCount() != 0 {
		t.Fatal(f.warnings(), f.frames.openCount())
	}
}

func TestAnEngineFailureReportsChannelCleanupRejectionWithoutLosingDocumentRelease(t *testing.T) {
	f := newFixture(t, fixtureOptions{})
	id := f.mustOpen(source).DocumentID
	f.frames.mu.Lock()
	f.frames.closeOnce.push(errors.New("channel close failed"))
	f.frames.mu.Unlock()
	f.document(0).emit(EditorEvent{Kind: "failure", Error: errors.New("engine exited")})
	if err := f.service.Release(id); err != nil {
		t.Fatal(err)
	}
	if !f.warned("channel close failed") || f.closedCount() != 1 {
		t.Fatal(f.warnings(), f.closedCount())
	}
}

func TestASmallSourceLimitLeavesTheRGBAOutputBudgetAvailableToTheEditor(t *testing.T) {
	const maxDocumentBytes, maxPagePreviewBytes = 1024 * 1024, 4 * 1024 * 1024
	f := newFixture(t, fixtureOptions{config: map[string]any{"maxDocumentBytes": maxDocumentBytes, "maxPagePreviewBytes": maxPagePreviewBytes}})
	f.mustOpen(source)
	if options := f.kit.request(-1).Options; options.MaxInputBytes != maxDocumentBytes || options.MaxOutputBytes != maxPagePreviewBytes {
		t.Fatalf("%+v", options)
	}
}
