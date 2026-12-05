// Port of DSH packages/experimental/client-ui-office-frame-forwarding/src/index.ts.
//
// Default Desktop Office preview: native document sessions, shared frame
// views, and their Remote operations.

package officeframeforwarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	workspacefiles "github.com/zeokeel/zeokeel/packages/api/workspace-files"
	officekit "github.com/zeokeel/zeokeel/packages/document/office-kit"
	frameforwarding "github.com/zeokeel/zeokeel/packages/experimental/frame-forwarding"
	"github.com/zeokeel/zeokeel/packages/fs/fs"
	sandboxpolicy "github.com/zeokeel/zeokeel/packages/sandbox/sandbox-policy"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// ServiceName is the Cordis service and Remote namespace (`ctx.officePreview`).
const ServiceName = "officePreview"

// Key is the `officePreview` service.
var Key = cordis.NewServiceKey[*OfficePreview](ServiceName)

var selectionCommands = map[string]bool{"SelectAll": true, "GoToStartOfDoc": true, "GoToEndOfDoc": true, "GoToCell": true, "Copy": true}

var navigationKeys = map[int64]bool{1024: true, 1025: true, 1026: true, 1027: true, 1028: true, 1029: true, 1030: true, 1031: true, 1281: true, 1282: true}

var errInvalidCoordinate = errors.New("Invalid Office coordinate.")

// integer validates a renderer-supplied coordinate or counter: a safe
// integer from minimum to maximum inclusive.
func integer(value float64, minimum, maximum int64) (int64, error) {
	if value != value || value < float64(minimum) || value > float64(maximum) || value != float64(int64(value)) ||
		value > maxSafeInteger || value < -maxSafeInteger {
		return 0, errInvalidCoordinate
	}
	return int64(value), nil
}

func coordinate(value float64, minimum, maximum int64) (int, error) {
	number, err := integer(value, minimum, maximum)
	return int(number), err
}

func rectangle(value Rect) (EditorRect, error) {
	var rect EditorRect
	var err error
	if rect.X, err = coordinate(value.X, 0, 2147483647); err != nil {
		return rect, err
	}
	if rect.Y, err = coordinate(value.Y, 0, 2147483647); err != nil {
		return rect, err
	}
	if rect.Width, err = coordinate(value.Width, 1, 2147483647); err != nil {
		return rect, err
	}
	if rect.Height, err = coordinate(value.Height, 1, 2147483647); err != nil {
		return rect, err
	}
	return rect, nil
}

func renderArea(value Rect, part *float64) (RenderArea, error) {
	rect, err := rectangle(value)
	if err != nil {
		return RenderArea{}, err
	}
	area := RenderArea{EditorRect: rect}
	if part != nil {
		index, err := coordinate(*part, 0, 10000)
		if err != nil {
			return RenderArea{}, err
		}
		area.Part = &index
	}
	return area, nil
}

// documentInfo validates the backend reported across the Kit process boundary
// before exposing native geometry.
func documentInfo(value OfficeDocumentInfo, err error) (OfficeDocumentInfo, error) {
	if err != nil {
		return OfficeDocumentInfo{}, err
	}
	if value.RenderBackend != "ganesh" && value.RenderBackend != "graphite" {
		return OfficeDocumentInfo{}, errors.New("Native Office requires GPU rendering.")
	}
	return value, nil
}

func documentExpired() error {
	return gateway.NewRemoteError("office/document-expired", "Office document is closed.", map[string]any{})
}

// timer is a scheduled callback (DSH `setTimeout` handle).
type timer interface{ Stop() bool }

// clock is the time source: Now is DSH `performance.now()`, AfterFunc DSH
// `setTimeout`.
type clock interface {
	Now() time.Duration
	AfterFunc(d time.Duration, f func()) timer
}

type realClock struct{ start time.Time }

func (c realClock) Now() time.Duration { return time.Since(c.start) }

func (realClock) AfterFunc(d time.Duration, f func()) timer { return time.AfterFunc(d, f) }

func milliseconds(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }

// documentRecord is one canonical file opened for one view address and
// owner. Fields below the separator are guarded by OfficePreview.mu.
type documentRecord struct {
	id        OfficeDocumentID
	viewKey   string
	revision  int64
	sessionID string
	target    fs.FsTarget
	version   string
	format    string
	document  EditorDocument

	clientID    OfficeClientID
	hasClient   bool
	lease       *asyncChannel[OfficeRetentionFrame]
	orphanTimer timer
	// orphanGeneration identifies the current grace period; a queued expiry
	// closes the document only while it still matches. Reattaching or
	// closing bumps it, so DSH's `record.orphanTimer !== timer` check has a
	// pointer-identity constant here (Go may give two `new(struct{})`
	// allocations the same address).
	orphanGeneration uint64
	// channel is the frame-forwarding channel owned by this document view.
	channel *frameforwarding.FrameChannel
	// attached is whether the current engine holds the channel's producer
	// connection.
	attached bool
	// automaticReconnects is the clock reading of each automatic reconnect
	// inside the current window.
	automaticReconnects []time.Duration
	// presentation is the latest slide, including a natural end until the
	// renderer acknowledges it with stop.
	presentation *OfficeEngineEvent
	failed       *string
	unsubscribe  func()
}

type runtimeProbe struct {
	kit       officeKitService
	done      chan struct{}
	supported bool
	err       error
}

type framesProbe struct {
	done      chan struct{}
	supported bool
}

// OfficePreview is the Remote-only service for read-only native Office
// documents. The operations of one document view run in Remote arrival order;
// different views run concurrently, so one view's slow or waiting operation
// does not delay another's.
type OfficePreview struct {
	ctx    cordis.Context
	config Config
	kit    func() officeKitService
	clock  clock

	mu        sync.Mutex
	documents map[OfficeDocumentID]*documentRecord
	// subscribers are the live `events` streams.
	subscribers map[*asyncChannel[OfficeDocumentEvent]]bool
	// queues is the completion of the last queued operation of each document
	// view, by tab and address.
	queues map[string]chan struct{}
	// pendingOpens are in-flight `officeKit.OpenDocument` calls, including
	// timed-out opens awaiting late teardown.
	pendingOpens map[chan struct{}]bool
	// nativeRuntime is the cached runtime probe for the active `officeKit`
	// provider instance; replaced if `officeKit` reloads.
	nativeRuntime *runtimeProbe
	nativeFrames  *framesProbe
	stopped       bool
}

// NewOfficePreview builds the service owned by ctx (the Desktop Host scope).
func NewOfficePreview(ctx cordis.Context, config Config) (*OfficePreview, error) {
	return newOfficePreview(ctx, config, nil, nil)
}

func newOfficePreview(ctx cordis.Context, config Config, kit func(cordis.Context) officeKitService, clk clock) (*OfficePreview, error) {
	if config.ChannelConnectTimeoutMs >= config.OperationTimeoutMs {
		return nil, errors.New("Office channelConnectTimeoutMs must be shorter than operationTimeoutMs.")
	}
	if kit == nil {
		kit = func(ctx cordis.Context) officeKitService {
			if service, ok := cordis.Get(ctx, officekit.Key); ok && service != nil {
				return service
			}
			return nil
		}
	}
	if clk == nil {
		clk = realClock{start: time.Now()}
	}
	s := &OfficePreview{
		ctx: ctx, config: config, kit: func() officeKitService { return kit(ctx) }, clock: clk,
		documents: map[OfficeDocumentID]*documentRecord{}, subscribers: map[*asyncChannel[OfficeDocumentEvent]]bool{},
		queues: map[string]chan struct{}{}, pendingOpens: map[chan struct{}]bool{},
	}
	if _, err := ctx.EffectLabeled("officePreview: close documents", func() cordis.Effect {
		return cordis.Effect{s.stop}
	}); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *OfficePreview) warn(err error) { s.ctx.Logger().Warn(err.Error(), nil) }

// stop ends the event streams, waits for admitted work and pending opens,
// and closes every document.
func (s *OfficePreview) stop() {
	s.mu.Lock()
	s.stopped = true
	subscribers := make([]*asyncChannel[OfficeDocumentEvent], 0, len(s.subscribers))
	for subscriber := range s.subscribers {
		subscribers = append(subscribers, subscriber)
	}
	queues := make([]chan struct{}, 0, len(s.queues))
	for _, tail := range s.queues {
		queues = append(queues, tail)
	}
	s.mu.Unlock()
	for _, subscriber := range subscribers {
		subscriber.End()
	}
	for _, tail := range queues {
		<-tail
	}
	s.mu.Lock()
	opens := make([]chan struct{}, 0, len(s.pendingOpens))
	for open := range s.pendingOpens {
		opens = append(opens, open)
	}
	s.mu.Unlock()
	for _, open := range opens {
		<-open
	}
	s.mu.Lock()
	records := make([]*documentRecord, 0, len(s.documents))
	for _, record := range s.documents {
		records = append(records, record)
	}
	s.mu.Unlock()
	failures := make([]error, len(records))
	var wait sync.WaitGroup
	for index, record := range records {
		wait.Add(1)
		go func() {
			defer wait.Done()
			failures[index] = s.closeDocument(record)
		}()
	}
	wait.Wait()
	for _, err := range failures {
		if err != nil {
			s.warn(err)
		}
	}
	s.mu.Lock()
	s.documents = map[OfficeDocumentID]*documentRecord{}
	s.mu.Unlock()
}

// frames is the frame-forwarding service; its Capabilities report whether
// this Host can present frames.
func (s *OfficePreview) frames() (frameforwarding.FrameForwardingService, error) {
	frames, ok := cordis.Get(s.ctx, frameforwarding.Key)
	if !ok || frames == nil {
		return nil, errors.New("Frame forwarding is unavailable.")
	}
	return frames, nil
}

func (s *OfficePreview) fs() fs.FileSystem {
	fsys, _ := cordis.Get(s.ctx, fs.Key)
	return fsys
}

// nativeEngine decides whether this Host offers native preview through the
// current `officeKit` and `frameForwarding` providers. Desktop can stop
// presenting native frames later, after Chromium stops compositing on the
// GPU; opening a channel then fails, and Reconnect reports it. It returns the
// active `officeKit` service when native preview is available, otherwise nil.
func (s *OfficePreview) nativeEngine() (officeKitService, error) {
	kit := s.kit()
	if kit == nil {
		return nil, nil
	}
	frames, err := s.frames()
	if err != nil {
		return nil, nil
	}
	s.mu.Lock()
	probe := s.nativeRuntime
	owner := probe == nil || probe.kit != kit
	if owner {
		probe = &runtimeProbe{kit: kit, done: make(chan struct{})}
		s.nativeRuntime = probe
	}
	s.mu.Unlock()
	if owner {
		info, err := kit.DiscoverRuntime()
		probe.err = err
		probe.supported = err == nil && info != nil && info["backend"] == "native" && info["nativePreview"] == true
		if err != nil {
			// Do not retain a rejected discovery so a later retry observes
			// current state rather than a cached error.
			s.mu.Lock()
			if s.nativeRuntime == probe {
				s.nativeRuntime = nil
			}
			s.mu.Unlock()
		}
		close(probe.done)
	}
	<-probe.done
	if probe.err != nil {
		return nil, probe.err
	}
	if !probe.supported {
		return nil, nil
	}
	s.mu.Lock()
	framesState := s.nativeFrames
	owner = framesState == nil
	if owner {
		framesState = &framesProbe{done: make(chan struct{})}
		s.nativeFrames = framesState
	}
	s.mu.Unlock()
	if owner {
		capabilities, err := frames.Capabilities(context.Background())
		switch {
		case err != nil:
			s.ctx.Logger().Warn(fmt.Sprintf("Native Office preview is unavailable: %s", err.Error()), nil)
		case !capabilities.Supported:
			reason := capabilities.Reason
			if reason == "" {
				reason = "frame forwarding is unsupported"
			}
			s.ctx.Logger().Warn(fmt.Sprintf("Native Office preview is unavailable: %s", reason), nil)
		default:
			framesState.supported = true
		}
		close(framesState.done)
	}
	<-framesState.done
	if framesState.supported {
		return kit, nil
	}
	return nil, nil
}

// Availability reports whether documents of the connected workspace render
// natively on this Host: `local` when a native runtime, Desktop frame
// forwarding, and the workspace files share this Host.
func (s *OfficePreview) Availability() (OfficePreviewAvailability, error) {
	policy, _ := cordis.Get(s.ctx, sandboxpolicy.Key)
	root := ""
	if policy != nil {
		root = policy.WorkspaceRoot
	}
	if _, ok := s.fs().ProcessPathFromHostPath(root); !ok {
		return OfficePreviewAvailability{Local: false}, nil
	}
	kit, err := s.nativeEngine()
	if err != nil {
		return OfficePreviewAvailability{}, err
	}
	return OfficePreviewAvailability{Local: kit != nil}, nil
}

func viewKey(address, owner string) string {
	encoded, _ := json.Marshal([]string{address, owner})
	return string(encoded)
}

// Open opens a Session file, or reattaches the document already bound to
// this view, yielding loading stages followed by the opened document.
// Cancelling signal stops progress delivery; an admitted open completes and
// waits for a renderer lease until its grace period expires.
func (s *OfficePreview) Open(signal context.Context, scope *workspacefiles.WorkspaceFileScope, request OfficeOpenRequest,
	yield func(OfficeOpenProgress) error) error {
	channel := newAsyncChannel[OfficeOpenProgress]()
	key := viewKey(request.Address, request.Owner)
	s.enqueue(key, func() {
		document, err := s.openDocument(scope, request, key, func(stage string) {
			channel.Push(OfficeOpenProgress{Kind: "stage", Stage: stage})
		})
		if err != nil {
			channel.Fail(err)
			return
		}
		channel.Push(OfficeOpenProgress{Kind: "opened", Document: &document})
		channel.End()
	})
	return channel.Iterate(signal, nil, yield)
}

// Events observes engine callbacks and failures independently of document
// ownership until cancellation or disposal.
func (s *OfficePreview) Events(signal context.Context, yield func(OfficeDocumentEvent) error) error {
	channel := newAsyncChannel[OfficeDocumentEvent]()
	s.mu.Lock()
	if s.stopped {
		channel.End()
	} else {
		s.subscribers[channel] = true
	}
	s.mu.Unlock()
	return channel.Iterate(signal, func() {
		s.mu.Lock()
		delete(s.subscribers, channel)
		s.mu.Unlock()
	}, yield)
}

// Retain retains an open document for this renderer and synchronizes its
// slideshow on reattachment: it yields the current slideshow state followed
// by changes until release, replacement or disconnection. clientID is stable
// across carrier reconnects within one renderer; losing this lease starts the
// document's orphan grace period.
func (s *OfficePreview) Retain(signal context.Context, documentID OfficeDocumentID, clientID OfficeClientID,
	yield func(OfficeRetentionFrame) error) error {
	channel := newAsyncChannel[OfficeRetentionFrame]()
	record, err := operate(s, documentID, false, func(record *documentRecord) (*documentRecord, error) {
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		s.mu.Lock()
		presentation := record.presentation
		takeover := record.hasClient && record.clientID != clientID && presentation != nil
		s.mu.Unlock()
		if takeover {
			if !presentation.Ended {
				if err := record.document.Presentation(PresentationControl{Action: "stop"}); err != nil {
					return nil, err
				}
			}
			s.mu.Lock()
			record.presentation = nil
			s.mu.Unlock()
		}
		s.mu.Lock()
		if record.orphanTimer != nil {
			record.orphanTimer.Stop()
		}
		record.orphanTimer = nil
		// Retaining cancels the grace period, including an expiry already
		// queued for it.
		record.orphanGeneration++
		previous := record.lease
		record.lease = channel
		record.clientID, record.hasClient = clientID, true
		frame := OfficeRetentionFrame{}
		if record.presentation != nil {
			current := *record.presentation
			frame.Presentation = &current
		}
		s.mu.Unlock()
		if previous != nil {
			previous.End()
		}
		channel.Push(frame)
		return record, nil
	})
	if err != nil {
		return err
	}
	return channel.Iterate(signal, func() {
		s.mu.Lock()
		if record.lease != channel {
			s.mu.Unlock()
			return
		}
		record.lease = nil
		s.mu.Unlock()
		s.scheduleOrphan(record)
	}, yield)
}

// Info reads status and current geometry; geometry is absent after a
// renderer failure.
func (s *OfficePreview) Info(documentID OfficeDocumentID) (OfficeDocumentGeometry, error) {
	return operate(s, documentID, true, func(record *documentRecord) (OfficeDocumentGeometry, error) {
		status := s.status(record)
		if status.Failed != nil {
			return OfficeDocumentGeometry{OfficeDocumentStatus: status}, nil
		}
		info, err := documentInfo(record.document.GetInfo())
		if err != nil {
			return OfficeDocumentGeometry{}, err
		}
		return OfficeDocumentGeometry{OfficeDocumentStatus: s.status(record), Info: &info}, nil
	})
}

// Viewport sets the visible area used by native input and drawing: the
// visible twip area and the render window's physical-pixel/twip ratio,
// including render DPR.
func (s *OfficePreview) Viewport(documentID OfficeDocumentID, viewport OfficeViewport) (OfficeDocumentStatus, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeDocumentStatus, error) {
		rect, err := rectangle(viewport.Rect)
		if err != nil {
			return OfficeDocumentStatus{}, err
		}
		value := EditorViewport{EditorRect: rect}
		if value.PixelSize, err = coordinate(viewport.PixelSize, 1, 65536); err != nil {
			return OfficeDocumentStatus{}, err
		}
		if value.TwipSize, err = coordinate(viewport.TwipSize, 1, 1000000); err != nil {
			return OfficeDocumentStatus{}, err
		}
		if err := record.document.SetViewport(value); err != nil {
			return OfficeDocumentStatus{}, err
		}
		return s.status(record), nil
	})
}

// Part selects a sheet or slide and returns the selected part's geometry.
func (s *OfficePreview) Part(documentID OfficeDocumentID, part float64) (OfficeDocumentGeometry, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeDocumentGeometry, error) {
		index, err := coordinate(part, 0, 10000)
		if err != nil {
			return OfficeDocumentGeometry{}, err
		}
		info, err := documentInfo(record.document.SetPart(index))
		if err != nil {
			return OfficeDocumentGeometry{}, err
		}
		return OfficeDocumentGeometry{OfficeDocumentStatus: s.status(record), Info: &info}, nil
	})
}

// Paint renders one document region into the document's shared view and
// returns the shared frame dimensions; the frame arrives through frame
// forwarding. `office/frame-retry` rejects with a structured reason while
// leaving the document usable: `stale` waits for viewport readiness,
// `credit-timeout` for credit.
func (s *OfficePreview) Paint(documentID OfficeDocumentID, request OfficePaintRequest) (OfficeFrameReply, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeFrameReply, error) {
		area, err := renderArea(request.Rect, request.Part)
		if err != nil {
			return OfficeFrameReply{}, err
		}
		width, err := coordinate(request.PixelWidth, 1, MaxOfficePixelDimension)
		if err != nil {
			return OfficeFrameReply{}, err
		}
		height, err := coordinate(request.PixelHeight, 1, MaxOfficePixelDimension)
		if err != nil {
			return OfficeFrameReply{}, err
		}
		frameRequest, err := s.frameRequest(record, request.Frame)
		if err != nil {
			return OfficeFrameReply{}, err
		}
		frame, err := record.document.RenderSurface(area, width, height, frameRequest)
		if err != nil {
			return OfficeFrameReply{}, err
		}
		return OfficeFrameReply{OfficeDocumentStatus: s.status(record), Width: frame.Width, Height: frame.Height}, nil
	})
}

// PagePreview renders a static page preview without using the shared-frame
// channel, queued with this document's other operations. Each edge is at most
// 4096 and the RGBA bytes must fit `maxPagePreviewBytes`; closed or failed
// documents reject without rendering.
func (s *OfficePreview) PagePreview(documentID OfficeDocumentID, request OfficePagePreviewRequest) (OfficePagePreviewReply, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficePagePreviewReply, error) {
		area, err := renderArea(request.Rect, request.Part)
		if err != nil {
			return OfficePagePreviewReply{}, err
		}
		width, err := coordinate(request.PixelWidth, 1, MaxOfficePixelDimension)
		if err != nil {
			return OfficePagePreviewReply{}, err
		}
		height, err := coordinate(request.PixelHeight, 1, MaxOfficePixelDimension)
		if err != nil {
			return OfficePagePreviewReply{}, err
		}
		limit := s.config.MaxPagePreviewBytes
		if int64(width)*int64(height)*4 > limit {
			return OfficePagePreviewReply{}, gateway.NewRemoteError("gateway/bad-request",
				"Office page preview exceeds maxPagePreviewBytes; request fewer pixels.", map[string]any{
					"issues": []any{map[string]any{"pixelWidth": width, "pixelHeight": height, "maxPagePreviewBytes": limit}},
				})
		}
		rendered, err := record.document.Render(area, width, height)
		if err != nil {
			return OfficePagePreviewReply{}, err
		}
		if int64(len(rendered.Pixels)) > limit {
			return OfficePagePreviewReply{}, gateway.NewRemoteError("gateway/internal",
				"Office page preview returned more bytes than maxPagePreviewBytes.", map[string]any{})
		}
		return OfficePagePreviewReply{OfficeDocumentStatus: s.status(record), Width: rendered.Width, Height: rendered.Height,
			RGBA: gateway.Bytes(rendered.Pixels)}, nil
	})
}

// Values queries Calc row and column boundaries and returns LibreOfficeKit's
// header JSON.
func (s *OfficePreview) Values(documentID OfficeDocumentID, query OfficeHeaderQuery) (OfficeQueryResult, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeQueryResult, error) {
		area, err := rectangle(query.Area)
		if err != nil {
			return OfficeQueryResult{}, err
		}
		value, err := record.document.GetValues(query.Command, area)
		if err != nil {
			return OfficeQueryResult{}, err
		}
		return OfficeQueryResult{Value: value}, nil
	})
}

func (s *OfficePreview) nativeControl(record *documentRecord, control OfficePresentationControl) (PresentationControl, error) {
	switch control.Action {
	case "start":
		width, err := coordinate(control.PixelWidth, 1, MaxOfficePixelDimension)
		if err != nil {
			return PresentationControl{}, err
		}
		height, err := coordinate(control.PixelHeight, 1, MaxOfficePixelDimension)
		if err != nil {
			return PresentationControl{}, err
		}
		part, err := coordinate(control.Part, 0, 10000)
		if err != nil {
			return PresentationControl{}, err
		}
		return PresentationControl{Action: "start", PixelWidth: width, PixelHeight: height, Part: part}, nil
	case "resize":
		width, err := coordinate(control.PixelWidth, 1, MaxOfficePixelDimension)
		if err != nil {
			return PresentationControl{}, err
		}
		height, err := coordinate(control.PixelHeight, 1, MaxOfficePixelDimension)
		if err != nil {
			return PresentationControl{}, err
		}
		return PresentationControl{Action: "resize", PixelWidth: width, PixelHeight: height}, nil
	case "next", "previous", "stop":
		return PresentationControl{Action: control.Action}, nil
	case "pause":
		return PresentationControl{Action: "pause", Paused: control.Paused}, nil
	case "stream":
		s.mu.Lock()
		attached := record.attached
		s.mu.Unlock()
		if !attached {
			return PresentationControl{}, errors.New("Office shared rendering is unavailable.")
		}
		if len(utf16.Encode([]rune(control.StreamID))) > 256 {
			return PresentationControl{}, errors.New("Invalid Office stream identifier.")
		}
		generation, err := integer(control.Generation, 0, 2147483647)
		if err != nil {
			return PresentationControl{}, err
		}
		if control.Enabled {
			return PresentationControl{Action: "stream", Enabled: true, RequestID: control.StreamID, Generation: generation,
				FrameRate: s.config.PresentationFrameRate}, nil
		}
		return PresentationControl{Action: "stream", Enabled: false, RequestID: control.StreamID, Generation: generation}, nil
	default:
		rendered, _ := json.Marshal(control)
		return PresentationControl{}, fmt.Errorf("unreachable variant in Office presentation control: %s", rendered)
	}
}

// Presentation controls a slideshow; streams require a native view.
func (s *OfficePreview) Presentation(documentID OfficeDocumentID, control OfficePresentationControl) (OfficeDocumentStatus, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeDocumentStatus, error) {
		native, err := s.nativeControl(record, control)
		if err != nil {
			return OfficeDocumentStatus{}, err
		}
		if control.Action == "start" {
			// Kit may report a later slide or the end before acknowledging
			// start.
			starting := &OfficeEngineEvent{Kind: "presentation", Part: native.Part, Ended: false}
			s.mu.Lock()
			previous := record.presentation
			record.presentation = starting
			s.mu.Unlock()
			if err := record.document.Presentation(native); err != nil {
				s.mu.Lock()
				if record.presentation == starting {
					record.presentation = previous
				}
				s.mu.Unlock()
				return OfficeDocumentStatus{}, err
			}
		} else {
			if err := record.document.Presentation(native); err != nil {
				return OfficeDocumentStatus{}, err
			}
			if control.Action == "stop" {
				s.mu.Lock()
				record.presentation = nil
				s.mu.Unlock()
			}
		}
		return s.status(record), nil
	})
}

// Selection copies the native selection in the requested clipboard format.
func (s *OfficePreview) Selection(documentID OfficeDocumentID, mime string) (OfficeSelectionText, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeSelectionText, error) {
		status := s.status(record)
		text, err := record.document.GetSelection(mime)
		if err != nil {
			return OfficeSelectionText{}, err
		}
		return OfficeSelectionText{OfficeDocumentStatus: status, Text: text}, nil
	})
}

// Command runs a whitelisted selection or navigation command with its UNO
// arguments; content commands remain unavailable.
func (s *OfficePreview) Command(documentID OfficeDocumentID, request OfficeSelectionCommand) (OfficeDocumentStatus, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeDocumentStatus, error) {
		if !selectionCommands[request.Command] {
			return OfficeDocumentStatus{}, errors.New("Office document is read-only.")
		}
		if err := record.document.Dispatch(request.Command, request.Arguments); err != nil {
			return OfficeDocumentStatus{}, err
		}
		return s.status(record), nil
	})
}

func editorInput(input OfficeSelectionInput) (EditorInput, error) {
	var err error
	if input.Op == "mouse" {
		value := EditorInput{Op: "mouse"}
		if value.Type, err = coordinate(input.Type, 0, 2); err != nil {
			return EditorInput{}, err
		}
		if value.X, err = coordinate(input.X, 0, 2147483647); err != nil {
			return EditorInput{}, err
		}
		if value.Y, err = coordinate(input.Y, 0, 2147483647); err != nil {
			return EditorInput{}, err
		}
		if value.Count, err = coordinate(input.Count, 1, 3); err != nil {
			return EditorInput{}, err
		}
		if value.Buttons, err = coordinate(input.Buttons, 0, 7); err != nil {
			return EditorInput{}, err
		}
		if value.Modifiers, err = coordinate(input.Modifiers, 0, 65535); err != nil {
			return EditorInput{}, err
		}
		return value, nil
	}
	// JavaScript `key & 4095` truncates the number to a 32-bit integer.
	if input.Character != 0 || input.Key != input.Key || !navigationKeys[int64(int32(int64(input.Key)))&4095] {
		return EditorInput{}, errors.New("Office document is read-only.")
	}
	value := EditorInput{Op: "key", Character: 0}
	if value.Type, err = coordinate(input.Type, 0, 1); err != nil {
		return EditorInput{}, err
	}
	if value.Key, err = coordinate(input.Key, 0, 65535); err != nil {
		return EditorInput{}, err
	}
	return value, nil
}

// Input delivers selection pointer input in twips or a navigation key
// without a character.
func (s *OfficePreview) Input(documentID OfficeDocumentID, input OfficeSelectionInput) (OfficeDocumentStatus, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeDocumentStatus, error) {
		value, err := editorInput(input)
		if err != nil {
			return OfficeDocumentStatus{}, err
		}
		if err := record.document.Input(value); err != nil {
			return OfficeDocumentStatus{}, err
		}
		return s.status(record), nil
	})
}

// Reconnect connects the document's running engine to a new frame-forwarding
// channel after the renderer lost the previous one. The engine keeps its
// render backend and unsaved edits. Preview resumes on the last slide shown.
// An automatic request changes nothing while the channel is open, and each
// document replaces at most `automaticReconnects` channels per
// `automaticReconnectWindowMs` automatically, because a frame of the new
// channel can crash Chromium's GPU process again. A user request always
// replaces the channel and is not limited.
func (s *OfficePreview) Reconnect(documentID OfficeDocumentID, trigger string) (OfficeReconnectResult, error) {
	return operate(s, documentID, false, func(record *documentRecord) (OfficeReconnectResult, error) {
		frames, err := s.frames()
		if err != nil {
			return OfficeReconnectResult{}, err
		}
		s.mu.Lock()
		channel := record.channel
		s.mu.Unlock()
		if trigger == "automatic" && channel != nil && frames.IsOpen(channel.Rx) {
			return OfficeReconnectResult{Outcome: "reconnected", Status: s.status(record)}, nil
		}
		now := s.clock.Now()
		window := milliseconds(s.config.AutomaticReconnectWindowMs)
		if trigger == "automatic" {
			s.mu.Lock()
			kept := record.automaticReconnects[:0:0]
			for _, at := range record.automaticReconnects {
				if now-at < window {
					kept = append(kept, at)
				}
			}
			record.automaticReconnects = kept
			limited := int64(len(kept)) >= s.config.AutomaticReconnects
			s.mu.Unlock()
			if limited {
				return OfficeReconnectResult{Outcome: "limited"}, nil
			}
		}
		capabilities, err := frames.Capabilities(context.Background())
		if err != nil {
			return OfficeReconnectResult{}, err
		}
		if !capabilities.Supported {
			reason := capabilities.Reason
			if reason == "" {
				reason = "frame forwarding is unsupported"
			}
			return OfficeReconnectResult{Outcome: "unavailable", Reason: reason}, nil
		}
		s.mu.Lock()
		playback := record.presentation
		record.presentation = nil
		s.mu.Unlock()
		if playback != nil {
			restored := *playback
			err := func() error {
				if !restored.Ended {
					if err := record.document.Presentation(PresentationControl{Action: "stop"}); err != nil {
						return err
					}
					restored.Ended = true
				}
				_, err := record.document.SetPart(restored.Part)
				return err
			}()
			if err != nil {
				s.mu.Lock()
				record.presentation = &restored
				s.mu.Unlock()
				return OfficeReconnectResult{}, err
			}
		}
		// The renderer's viewport versions start over on the new channel,
		// which the engine joins at once.
		if err := s.closeChannel(record); err != nil {
			return OfficeReconnectResult{}, err
		}
		if err := s.connectProducer(record); err != nil {
			return OfficeReconnectResult{}, err
		}
		s.mu.Lock()
		record.attached = true
		if trigger == "automatic" {
			record.automaticReconnects = append(record.automaticReconnects, now)
		}
		s.mu.Unlock()
		return OfficeReconnectResult{Outcome: "reconnected", Status: s.status(record)}, nil
	})
}

// Release closes a document and its frame-forwarding channel; an unknown
// document is already released. It returns after the native process and
// channel are closed.
func (s *OfficePreview) Release(documentID OfficeDocumentID) error {
	s.mu.Lock()
	queued := s.documents[documentID]
	s.mu.Unlock()
	if queued == nil {
		return nil
	}
	var err error
	<-s.enqueue(queued.viewKey, func() {
		s.mu.Lock()
		record := s.documents[documentID]
		s.mu.Unlock()
		if record == nil {
			return
		}
		err = s.closeDocument(record)
	})
	return err
}

// enqueue admits work behind the view's earlier operations, in call order,
// and runs it on its own goroutine; the returned channel closes after work
// returns.
func (s *OfficePreview) enqueue(view string, work func()) <-chan struct{} {
	s.mu.Lock()
	previous := s.queues[view]
	done := make(chan struct{})
	s.queues[view] = done
	s.mu.Unlock()
	go func() {
		if previous != nil {
			<-previous
		}
		defer func() {
			close(done)
			s.mu.Lock()
			if s.queues[view] == done {
				delete(s.queues, view)
			}
			s.mu.Unlock()
		}()
		work()
	}()
	return done
}

// operate runs one document operation in its view's order. Kit's transient
// frame rejections become `office/frame-retry`.
func operate[T any](s *OfficePreview, documentID OfficeDocumentID, allowFailed bool, run func(*documentRecord) (T, error)) (T, error) {
	s.mu.Lock()
	queued := s.documents[documentID]
	s.mu.Unlock()
	var result T
	if queued == nil {
		return result, documentExpired()
	}
	var err error
	<-s.enqueue(queued.viewKey, func() {
		s.mu.Lock()
		record := s.documents[documentID]
		var failed *string
		if record != nil {
			failed = record.failed
		}
		s.mu.Unlock()
		if record == nil {
			err = documentExpired()
			return
		}
		if failed != nil && !allowFailed {
			err = errors.New(*failed)
			return
		}
		result, err = run(record)
		if err != nil {
			// Kit exposes these transient frame rejections as text; only this
			// Host adapter interprets it.
			reason := ""
			switch err.Error() {
			case "Native frame viewport is stale":
				reason = "stale"
			case "Native texture credit timed out":
				reason = "credit-timeout"
			}
			if reason != "" && gateway.RemoteErrorOf(err) == nil {
				retry := gateway.NewRemoteError("office/frame-retry", err.Error(), map[string]any{"reason": reason})
				retry.Cause = err
				err = retry
			}
		}
	})
	return result, err
}

// frameRequest supplies the Kit-only correlation field; Office callers send
// only an acknowledged generation.
func (s *OfficePreview) frameRequest(record *documentRecord, request OfficeFrameRequest) (FrameRequest, error) {
	s.mu.Lock()
	attached := record.attached
	s.mu.Unlock()
	if !attached {
		return FrameRequest{}, errors.New("Office shared rendering is unavailable.")
	}
	generation, err := integer(request.Generation, 0, 2147483647)
	if err != nil {
		return FrameRequest{}, err
	}
	return FrameRequest{RequestID: string(crypto.RandomUUID()), Generation: generation}, nil
}

func (s *OfficePreview) status(record *documentRecord) OfficeDocumentStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(record)
}

func (s *OfficePreview) statusLocked(record *documentRecord) OfficeDocumentStatus {
	status := OfficeDocumentStatus{DocumentID: record.id}
	if record.channel != nil && record.failed == nil {
		status.NativeView = &OfficeNativeView{Rx: record.channel.Rx, FrameTimeoutMs: s.config.FrameTimeoutMs}
	}
	if record.failed != nil {
		failed := *record.failed
		status.Failed = &failed
	}
	return status
}

func (s *OfficePreview) opened(record *documentRecord, info OfficeDocumentInfo) OfficeOpenedDocument {
	c := s.config
	return OfficeOpenedDocument{OfficeDocumentStatus: s.status(record), Info: info, Format: record.format, Version: record.version,
		Rendering: OfficeRendering{OperationTimeoutMs: c.OperationTimeoutMs, OverscanViewports: c.OverscanViewports,
			ReanchorHysteresis: c.ReanchorHysteresis, ZoomSettleMs: c.ZoomSettleMs, CreditRetryLimit: c.CreditRetryLimit,
			MaxPagePreviewBytes: c.MaxPagePreviewBytes}}
}

func (s *OfficePreview) options() *officekit.ConverterOptions {
	return &officekit.ConverterOptions{MaxInputBytes: s.config.MaxDocumentBytes, MaxOutputBytes: s.config.MaxPagePreviewBytes,
		TimeoutMs: s.config.OperationTimeoutMs}
}

// extname is Node's `path.extname`: the last `.` suffix of the base name,
// empty for a base name that only starts with a dot.
func extname(path string) string {
	base := path[strings.LastIndexAny(path, "/")+1:]
	index := strings.LastIndex(base, ".")
	if index <= 0 || strings.Trim(base, ".") == "" {
		return ""
	}
	return base[index:]
}

func (s *OfficePreview) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (s *OfficePreview) openDocument(scope *workspacefiles.WorkspaceFileScope, request OfficeOpenRequest, key string,
	onProgress func(stage string)) (OfficeOpenedDocument, error) {
	var kit officeKitService
	if !s.isStopped() {
		var err error
		if kit, err = s.nativeEngine(); err != nil {
			return OfficeOpenedDocument{}, err
		}
	}
	if kit == nil {
		return OfficeOpenedDocument{}, errors.New("Native Office preview is unavailable.")
	}
	if request.Path == "" || request.Address == "" || request.Owner == "" {
		return OfficeOpenedDocument{}, errors.New("Office requires an explicit session file and view identity.")
	}
	revision, err := integer(request.Revision, 0, maxSafeInteger)
	if err != nil {
		return OfficeOpenedDocument{}, err
	}
	sessionID, workspaceRoot := "", ""
	if scope != nil {
		sessionID, workspaceRoot = scope.SessionID, scope.WorkspaceRoot
	}
	fsys := s.fs()
	background := context.Background()
	target, err := fsys.Resolve(background, request.Path, fs.ResolveOptions{Cwd: workspaceRoot})
	if err != nil {
		return OfficeOpenedDocument{}, err
	}
	path := fsys.ProcessPath(target)
	if hostPath, ok := fsys.ProcessPathFromHostPath(path); !ok || hostPath != path {
		return OfficeOpenedDocument{}, errors.New("Native Office requires a local filesystem.")
	}
	var owned *documentRecord
	s.mu.Lock()
	for _, record := range s.documents {
		if record.viewKey == key {
			owned = record
			break
		}
	}
	s.mu.Unlock()
	if owned != nil {
		if owned.sessionID != sessionID || owned.target.TargetKey != target.TargetKey {
			return OfficeOpenedDocument{}, errors.New("Office view is already bound to another file.")
		}
		if owned.revision != revision {
			if err := s.closeDocument(owned); err != nil {
				return OfficeOpenedDocument{}, err
			}
		}
	}
	if owned != nil && owned.revision == revision {
		info, err := s.reattach(owned)
		if err != nil {
			if cleanup := s.closeDocument(owned); cleanup != nil {
				s.warn(cleanup)
			}
			return OfficeOpenedDocument{}, err
		}
		s.scheduleOrphan(owned)
		return s.opened(owned, info), nil
	}
	format := strings.ToLower(strings.TrimPrefix(extname(path), "."))
	if format != "docx" && format != "xlsx" && format != "pptx" {
		return OfficeOpenedDocument{}, errors.New("Unsupported native Office format.")
	}
	stat, err := fsys.Stat(background, target)
	if err != nil {
		return OfficeOpenedDocument{}, err
	}
	if stat == nil || stat.Type != "file" {
		return OfficeOpenedDocument{}, errors.New("Office file is missing or is not a regular file.")
	}
	data, err := fsys.ReadBytes(background, target, s.config.MaxDocumentBytes)
	if err != nil {
		return OfficeOpenedDocument{}, err
	}
	again, err := fsys.Stat(background, target)
	if err != nil {
		return OfficeOpenedDocument{}, err
	}
	if again == nil || again.Version != stat.Version {
		return OfficeOpenedDocument{}, errors.New("Office file changed while opening.")
	}
	document, err := s.openWithinDeadline(kit, officekit.OfficeEditorRequest{
		Data: data, Format: format, RenderBackend: s.config.RenderBackend, Options: s.options(),
	}, onProgress)
	if err != nil {
		return OfficeOpenedDocument{}, err
	}
	record := &documentRecord{
		id: OfficeDocumentID(crypto.RandomUUID()), viewKey: key, revision: revision, sessionID: sessionID, target: target,
		version: string(stat.Version), format: format, document: document,
	}
	var openingFailure error
	record.unsubscribe = sync.OnceFunc(document.OnEvent(func(event EditorEvent) {
		if event.Kind == "failure" {
			s.mu.Lock()
			openingFailure = event.Error
			s.mu.Unlock()
		}
	}))
	initialInfo, err := documentInfo(document.InitialInfo(), nil)
	if err == nil {
		err = s.connectProducer(record)
		if err == nil {
			s.mu.Lock()
			record.attached = true
			err = openingFailure
			s.mu.Unlock()
		}
	}
	if err != nil {
		if cleanup := s.closeDocument(record); cleanup != nil {
			return OfficeOpenedDocument{}, cleanup
		}
		return OfficeOpenedDocument{}, err
	}
	record.unsubscribe()
	s.mu.Lock()
	s.documents[record.id] = record
	s.mu.Unlock()
	s.subscribe(record)
	s.scheduleOrphan(record)
	return s.opened(record, initialInfo), nil
}

// reattach gives a reattaching renderer a fresh channel, since it starts its
// viewport versions over.
func (s *OfficePreview) reattach(owned *documentRecord) (OfficeDocumentInfo, error) {
	failed := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if owned.failed != nil {
			return errors.New(*owned.failed)
		}
		return nil
	}
	if err := failed(); err != nil {
		return OfficeDocumentInfo{}, err
	}
	if err := s.closeChannel(owned); err != nil {
		return OfficeDocumentInfo{}, err
	}
	if err := s.connectProducer(owned); err != nil {
		return OfficeDocumentInfo{}, err
	}
	s.mu.Lock()
	owned.attached = true
	s.mu.Unlock()
	info, err := documentInfo(owned.document.GetInfo())
	if err != nil {
		return OfficeDocumentInfo{}, err
	}
	// Engine events can mark the record failed during reattachment.
	if err := failed(); err != nil {
		return OfficeDocumentInfo{}, err
	}
	return info, nil
}

// openWithinDeadline opens through Kit within `operationTimeoutMs`, and keeps
// observing an opener that ignores its abort so a late document cannot
// escape ownership: a late document is closed, a late failure logged.
func (s *OfficePreview) openWithinDeadline(kit officeKitService, request officekit.OfficeEditorRequest,
	onProgress func(stage string)) (EditorDocument, error) {
	deadline := errors.New(fmt.Sprintf("Office open exceeded %dms.", s.config.OperationTimeoutMs))
	startup, abort := context.WithCancelCause(context.Background())
	var mu sync.Mutex
	settled := false
	// settle decides once whether the open completed (true) or timed out.
	settle := func() bool {
		mu.Lock()
		defer mu.Unlock()
		if settled {
			return false
		}
		settled = true
		return true
	}
	timeout := s.clock.AfterFunc(milliseconds(s.config.OperationTimeoutMs), func() {
		if settle() {
			abort(deadline)
		}
	})
	defer timeout.Stop()
	request.Signal = startup
	request.OnProgress = func(stage string) {
		if startup.Err() == nil {
			onProgress(stage)
		}
	}
	type opening struct {
		document officekit.EditorDocument
		err      error
	}
	result := make(chan opening, 1)
	pending := make(chan struct{})
	s.mu.Lock()
	s.pendingOpens[pending] = true
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.pendingOpens, pending)
			s.mu.Unlock()
			close(pending)
		}()
		document, err := kit.OpenDocument(request)
		if settle() {
			result <- opening{document, err}
			return
		}
		if err != nil {
			if !errors.Is(err, deadline) {
				s.warn(err)
			}
			return
		}
		if document != nil {
			if err := document.Close(); err != nil {
				s.warn(err)
			}
		}
	}()
	select {
	case opened := <-result:
		if opened.err != nil {
			return nil, opened.err
		}
		document, ok := opened.document.(EditorDocument)
		if !ok {
			// A Kit binding without the interactive surface cannot preview
			// natively.
			if opened.document != nil {
				if err := opened.document.Close(); err != nil {
					s.warn(err)
				}
			}
			return nil, errors.New("Native Office preview is unavailable.")
		}
		return document, nil
	case <-startup.Done():
		return nil, deadline
	}
}

func (s *OfficePreview) subscribe(record *documentRecord) {
	record.unsubscribe = sync.OnceFunc(record.document.OnEvent(func(event EditorEvent) {
		var engine OfficeEngineEvent
		switch event.Kind {
		case "revision":
			return
		case "presentation":
			engine = OfficeEngineEvent{Kind: "presentation", Part: event.Part, Ended: event.Ended}
			s.mu.Lock()
			if record.presentation == nil {
				s.mu.Unlock()
				return
			}
			current := engine
			record.presentation = &current
			lease := record.lease
			s.mu.Unlock()
			if lease != nil {
				frame := engine
				lease.Push(OfficeRetentionFrame{Presentation: &frame})
			}
			return
		case "failure":
			message := ""
			if event.Error != nil {
				message = event.Error.Error()
			}
			engine = OfficeEngineEvent{Kind: "failure", Error: message}
			s.mu.Lock()
			record.failed = &message
			record.attached = false
			record.presentation = nil
			s.mu.Unlock()
			// Serialize channel teardown with admitted operations and
			// release.
			s.enqueue(record.viewKey, func() {
				if err := s.closeChannel(record); err != nil {
					s.warn(err)
				}
			})
		default:
			engine = OfficeEngineEvent{Kind: event.Kind, Type: event.Type, Payload: event.Payload}
		}
		s.mu.Lock()
		status := s.statusLocked(record)
		subscribers := make([]*asyncChannel[OfficeDocumentEvent], 0, len(s.subscribers))
		for subscriber := range s.subscribers {
			subscribers = append(subscribers, subscriber)
		}
		s.mu.Unlock()
		for _, subscriber := range subscribers {
			subscriber.Push(OfficeDocumentEvent{OfficeDocumentStatus: status, Event: engine})
		}
	}))
}

// ensureChannel opens a channel after the caller has released any preceding
// one.
func (s *OfficePreview) ensureChannel(record *documentRecord) (frameforwarding.FrameChannel, error) {
	frames, err := s.frames()
	if err != nil {
		return frameforwarding.FrameChannel{}, err
	}
	capabilities, err := frames.Capabilities(context.Background())
	if err != nil {
		return frameforwarding.FrameChannel{}, err
	}
	if !capabilities.Supported {
		return frameforwarding.FrameChannel{}, errors.New("Office FrameForwarding is unavailable.")
	}
	channel, err := frames.Channel(context.Background(), s.ctx)
	if err != nil {
		return frameforwarding.FrameChannel{}, err
	}
	s.mu.Lock()
	record.channel = &channel
	s.mu.Unlock()
	return channel, nil
}

// connectProducer connects the document engine to its channel; the caller
// records the attachment.
func (s *OfficePreview) connectProducer(record *documentRecord) error {
	channel, err := s.ensureChannel(record)
	if err != nil {
		return err
	}
	return record.document.AttachSurfaceTransport(channel.Tx, SurfaceTransportOptions{TimeoutMs: s.config.ChannelConnectTimeoutMs})
}

// disconnectProducer closes the current engine's producer connection and
// keeps the channel; an exited engine has none to close.
func (s *OfficePreview) disconnectProducer(record *documentRecord) error {
	s.mu.Lock()
	attached := record.attached
	record.attached = false
	s.mu.Unlock()
	if !attached {
		return nil
	}
	return record.document.DetachSurfaceTransport()
}

// closeChannel destroys the document view's channel; releasing, reattaching,
// or reconnecting the view does this.
func (s *OfficePreview) closeChannel(record *documentRecord) error {
	s.mu.Lock()
	channel := record.channel
	record.channel = nil
	s.mu.Unlock()
	if channel == nil {
		return nil
	}
	disconnected := s.disconnectProducer(record)
	frames, err := s.frames()
	if err != nil {
		return err
	}
	if err := frames.Close(channel.Rx); err != nil {
		return err
	}
	return disconnected
}

func (s *OfficePreview) scheduleOrphan(record *documentRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record.lease != nil || s.stopped {
		return
	}
	if record.orphanTimer != nil {
		record.orphanTimer.Stop()
	}
	record.orphanGeneration++
	generation := record.orphanGeneration
	record.orphanTimer = s.clock.AfterFunc(milliseconds(s.config.OrphanRetentionMs), func() {
		s.enqueue(record.viewKey, func() {
			s.mu.Lock()
			current := record.orphanGeneration
			s.mu.Unlock()
			if current != generation {
				return
			}
			if err := s.closeDocument(record); err != nil {
				s.warn(err)
			}
		})
	})
}

func (s *OfficePreview) closeDocument(record *documentRecord) error {
	s.mu.Lock()
	if record.orphanTimer != nil {
		record.orphanTimer.Stop()
	}
	record.orphanTimer = nil
	// Invalidate an expiry already queued for this document.
	record.orphanGeneration++
	lease := record.lease
	record.lease = nil
	unsubscribe := record.unsubscribe
	s.mu.Unlock()
	if lease != nil {
		lease.End()
	}
	if unsubscribe != nil {
		unsubscribe()
	}
	if err := s.closeChannel(record); err != nil {
		s.warn(err)
	}
	if err := record.document.Close(); err != nil {
		failed := "Office document cleanup failed."
		s.mu.Lock()
		record.failed = &failed
		s.documents[record.id] = record
		s.mu.Unlock()
		s.scheduleOrphan(record)
		return err
	}
	s.mu.Lock()
	delete(s.documents, record.id)
	s.mu.Unlock()
	return nil
}

// --- Remote ---

type documentArgs struct {
	DocumentID OfficeDocumentID `remote:"documentId"`
}

type openArgs struct {
	Scope   *workspacefiles.WorkspaceFileScope `remote:"workspaceFileScope,lookup"`
	Request OfficeOpenRequest                  `remote:"request"`
}

type retainArgs struct {
	DocumentID OfficeDocumentID `remote:"documentId"`
	ClientID   OfficeClientID   `remote:"clientId"`
}

type viewportArgs struct {
	DocumentID OfficeDocumentID `remote:"documentId"`
	Viewport   OfficeViewport   `remote:"viewport"`
}

type partArgs struct {
	DocumentID OfficeDocumentID `remote:"documentId"`
	Part       float64          `remote:"part"`
}

type paintArgs struct {
	DocumentID OfficeDocumentID   `remote:"documentId"`
	Request    OfficePaintRequest `remote:"request"`
}

type pagePreviewArgs struct {
	DocumentID OfficeDocumentID         `remote:"documentId"`
	Request    OfficePagePreviewRequest `remote:"request"`
}

type valuesArgs struct {
	DocumentID OfficeDocumentID  `remote:"documentId"`
	Query      OfficeHeaderQuery `remote:"query"`
}

type presentationArgs struct {
	DocumentID OfficeDocumentID          `remote:"documentId"`
	Control    OfficePresentationControl `remote:"control"`
}

type selectionArgs struct {
	DocumentID OfficeDocumentID `remote:"documentId"`
	Mime       string           `remote:"mime"`
}

type commandArgs struct {
	DocumentID OfficeDocumentID       `remote:"documentId"`
	Request    OfficeSelectionCommand `remote:"request"`
}

type inputArgs struct {
	DocumentID OfficeDocumentID     `remote:"documentId"`
	Input      OfficeSelectionInput `remote:"input"`
}

type reconnectArgs struct {
	DocumentID OfficeDocumentID `remote:"documentId"`
	Trigger    string           `remote:"trigger"`
}

// pluginSeams are test substitutes for the `officeKit` service and the clock
// (DSH's spec provides a scripted officeKit and fake timers).
type pluginSeams struct {
	kit   func(cordis.Context) officeKitService
	clock clock
}

// Plugin is the Loader entry `@deepseek-ai/dsh-client-ui-office-frame-forwarding`
// (DSH default export OfficePreview, a TypertRemoteService).
type Plugin struct {
	seams *pluginSeams
}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject implements cordis.PluginInjector (DSH `static inject = ['fs',
// 'sandboxPolicy']`).
func (Plugin) Inject() []string { return []string{fs.ServiceName, sandboxpolicy.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate provides `officePreview` and registers its Remote methods.
func (p Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := ResolveConfig(value)
	if err != nil {
		return err
	}
	seams := p.seams
	if seams == nil {
		seams = &pluginSeams{}
	}
	s, err := newOfficePreview(ctx, config, seams.kit, seams.clock)
	if err != nil {
		return err
	}
	if _, err := cordis.Provide(ctx, Key, s); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, officePreviewMethods...)
	return err
}

// officePreviewOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func officePreviewOf(inv *gateway.Invocation) *OfficePreview {
	return gateway.MustReceiver[*OfficePreview](inv)
}

// service is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// cancellation marks the trailing `signal` parameter of the preview methods.
var cancellation = gateway.WithCancellation()

// officePreviewMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var officePreviewMethods = []gateway.Method{
	gateway.Unary(ServiceName, "availability", func(inv *gateway.Invocation, _ struct{}) (OfficePreviewAvailability, error) {
		return officePreviewOf(inv).Availability()
	}, service),
	gateway.Stream(ServiceName, "open", func(inv *gateway.Invocation, a openArgs, yield func(OfficeOpenProgress) error) error {
		return officePreviewOf(inv).Open(inv.Signal, a.Scope, a.Request, yield)
	}, service, cancellation),
	gateway.Stream(ServiceName, "events", func(inv *gateway.Invocation, _ struct{}, yield func(OfficeDocumentEvent) error) error {
		return officePreviewOf(inv).Events(inv.Signal, yield)
	}, service, cancellation),
	gateway.Stream(ServiceName, "retain", func(inv *gateway.Invocation, a retainArgs, yield func(OfficeRetentionFrame) error) error {
		return officePreviewOf(inv).Retain(inv.Signal, a.DocumentID, a.ClientID, yield)
	}, service, cancellation),
	gateway.Unary(ServiceName, "info", func(inv *gateway.Invocation, a documentArgs) (OfficeDocumentGeometry, error) {
		return officePreviewOf(inv).Info(a.DocumentID)
	}, service),
	gateway.Unary(ServiceName, "viewport", func(inv *gateway.Invocation, a viewportArgs) (OfficeDocumentStatus, error) {
		return officePreviewOf(inv).Viewport(a.DocumentID, a.Viewport)
	}, service),
	gateway.Unary(ServiceName, "part", func(inv *gateway.Invocation, a partArgs) (OfficeDocumentGeometry, error) {
		return officePreviewOf(inv).Part(a.DocumentID, a.Part)
	}, service),
	gateway.Unary(ServiceName, "paint", func(inv *gateway.Invocation, a paintArgs) (OfficeFrameReply, error) {
		return officePreviewOf(inv).Paint(a.DocumentID, a.Request)
	}, service),
	gateway.Unary(ServiceName, "pagePreview", func(inv *gateway.Invocation, a pagePreviewArgs) (OfficePagePreviewReply, error) {
		return officePreviewOf(inv).PagePreview(a.DocumentID, a.Request)
	}, service),
	gateway.Unary(ServiceName, "values", func(inv *gateway.Invocation, a valuesArgs) (OfficeQueryResult, error) {
		return officePreviewOf(inv).Values(a.DocumentID, a.Query)
	}, service),
	gateway.Unary(ServiceName, "presentation", func(inv *gateway.Invocation, a presentationArgs) (OfficeDocumentStatus, error) {
		return officePreviewOf(inv).Presentation(a.DocumentID, a.Control)
	}, service),
	gateway.Unary(ServiceName, "selection", func(inv *gateway.Invocation, a selectionArgs) (OfficeSelectionText, error) {
		return officePreviewOf(inv).Selection(a.DocumentID, a.Mime)
	}, service),
	gateway.Unary(ServiceName, "command", func(inv *gateway.Invocation, a commandArgs) (OfficeDocumentStatus, error) {
		return officePreviewOf(inv).Command(a.DocumentID, a.Request)
	}, service),
	gateway.Unary(ServiceName, "input", func(inv *gateway.Invocation, a inputArgs) (OfficeDocumentStatus, error) {
		return officePreviewOf(inv).Input(a.DocumentID, a.Input)
	}, service),
	gateway.Unary(ServiceName, "reconnect", func(inv *gateway.Invocation, a reconnectArgs) (OfficeReconnectResult, error) {
		return officePreviewOf(inv).Reconnect(a.DocumentID, a.Trigger)
	}, service),
	gateway.Unary(ServiceName, "release", func(inv *gateway.Invocation, a documentArgs) (gateway.Void, error) {
		return gateway.Void{}, officePreviewOf(inv).Release(a.DocumentID)
	}, service),
}

func init() { gateway.Declare(PackageName, officePreviewMethods...) }
