// Port of DSH packages/experimental/liveshare/src/host/viewer-read.ts.
//
// Owner-side reader for one share's viewer requests: assembly and the host
// services it reads. The Relay forwards each request unread, so this module is
// its only reader on the owner side. The reader is assembled from three
// cooperating parts: the lifecycle owns streams, calls, Peers, and lifecycle
// refusals; the fork orchestrator owns fork orchestration and branch facts; the
// dispatch classifies and answers each request.

package liveshare

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// ViewerReadConnection is the Connection members the owner dispatches viewer
// calls through.
type ViewerReadConnection interface {
	CreateSharedFetchHandler(channel string) connection.ConnectionFetchHandler
	CreatePeer(owner cordis.Context, options connection.PeerOptions) (connection.PeerScope, error)
}

// ViewerReadDeps are the host services one owner uses to answer viewer reads.
type ViewerReadDeps struct {
	// Context is the host context new reader Peers are owned by.
	Context cordis.Context
	// Connection is the Host Connection service.
	Connection ViewerReadConnection
	// Gateway is the Typert gateway's carrier-facing stream opener.
	Gateway gateway.TypertGatewayWireStream
	// SharedSessionIDs returns the source Sessions the named share serves.
	SharedSessionIDs func(shareID string) []string
	// Forks are the forked children this Host created.
	Forks ForkRegistryService
	// ForkStateOf returns the share state a fork decision needs.
	ForkStateOf func(shareID string) *ForkShareState
	// ViewerStillAdmitted reports whether the asserted viewer still holds
	// access to one share this host publishes.
	ViewerStillAdmitted func(shareID string, viewer liveshareprotocol.ShareRpcActor) bool
	// RefreshAdmission refreshes authoritative admission at request ingress.
	RefreshAdmission func(shareID string, signal context.Context) error
	// WriteRefusal is the refusal the policy's write rules give one reader
	// prompt or cancel, read before dispatch.
	WriteRefusal func(viewer ShareViewerPrincipal, action, sessionID string, concrete bool) string
	// AccessChanged reports that a fork changed the policy's bindings.
	AccessChanged func()
	// SourceConfined reports whether the share's source Session carries a
	// usable confined access layer.
	SourceConfined func(shareID, sessionID string) bool
	// SourceRefusal is why that Session carries no usable layer.
	SourceRefusal func(shareID, sessionID string) string
	// PrepareSource resolves or resumes one Session through the owner's own
	// service, without executing anything.
	PrepareSource func(ctx context.Context, sessionID string) error
	// PrepareSourceForReader starts preparing one share's writable source
	// Session without waiting.
	PrepareSourceForReader func(shareID string)
	// EnforceChild installs this child's execution limit and returns its
	// disposer.
	EnforceChild func(ctx context.Context, childSessionID string, write bool) (func(), error)
	// PrepareChild resolves or resumes one child through the composition's own
	// activation path.
	PrepareChild func(ctx context.Context, childSessionID string) error
	// Debug logs every allowed endpoint.
	Debug bool
	// ReadAsset reads one resource of the owner's served page.
	ReadAsset func(path string, peer webserver.PeerScope) (ViewerAnswer, error)
}

// viewerReadService is the owner-side reader answering one share's forwarded
// viewer requests.
type viewerReadService struct {
	lifecycle *ViewerLifecycle
	fork      *ViewerFork
	dispatch  *ViewerDispatch
}

// CreateViewerReadService builds the owner-side reader.
func CreateViewerReadService(deps ViewerReadDeps) ViewerReadService {
	lifecycle := NewViewerLifecycle(deps)
	service := &viewerReadService{lifecycle: lifecycle}
	fork := NewViewerFork(ViewerForkDeps{Deps: deps, Lifecycle: lifecycle,
		Dispatch: func() *ViewerDispatch { return service.dispatch }})
	service.fork = fork
	service.dispatch = NewViewerDispatch(ViewerDispatchDeps{Deps: deps, Lifecycle: lifecycle,
		Fork: func() *ViewerFork { return service.fork }})
	return service
}

// Answer answers one request for one share.
func (s *viewerReadService) Answer(ctx context.Context, shareID string, request ViewerRequest,
	actor liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	return s.dispatch.Answer(ctx, shareID, request, actor)
}

// CancelPendingCalls cancels pending calls without releasing retained streams.
func (s *viewerReadService) CancelPendingCalls(shareID string) {
	s.lifecycle.CancelPendingCalls(shareID)
}

// RecheckAdmission ends only calls, streams, and reader Peers whose reader lost
// admission.
func (s *viewerReadService) RecheckAdmission(shareID string) { s.lifecycle.RecheckAdmission(shareID) }

// CloseShare ends one share's calls, streams, and reader Peers.
func (s *viewerReadService) CloseShare(shareID string) { s.lifecycle.CloseShare(shareID) }

// CloseViewerStreams releases the streams one reader of one share opened.
func (s *viewerReadService) CloseViewerStreams(shareID string, viewer liveshareprotocol.ShareRpcActor) int {
	return s.lifecycle.CloseViewerStreams(shareID, viewer)
}

// Close cancels pending calls, releases every open stream, and disposes every
// reader Peer.
func (s *viewerReadService) Close() { s.lifecycle.Close() }
