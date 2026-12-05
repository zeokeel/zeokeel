// The static half of DSH packages/api/session-controller's `./typert`
// artifact: the `session`, `fileReferences` and `skills` descriptors,
// declared at package load (see packages/api/gateway/static.go).
//
// DSH registers this package's generated descriptors into `ctx.typert.local`
// when its Loader entry mounts, so the endpoints are known even when the
// controller itself never activates (a missing service leaves it pending) and
// the Gateway answers `gateway/service-unavailable` while resolving the
// receiver. Go has no generated artifact, so the descriptors are declared
// once, here, and the receivers are resolved from the invocation at call
// time.

package sessioncontroller

import (
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	filereference "github.com/zeokeel/zeokeel/packages/context/file-reference"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// sessionService owns the `session` namespace: the Cordis key the Gateway
// checks (and the handler resolves) at call time.
var sessionService = gateway.WithService(ServiceName)

// sessionOf resolves the controller owning one `session` invocation. The
// Gateway already refused the call when the service is absent, so a missing
// receiver here is a descriptor/handler mismatch, not a pending service.
func sessionOf(inv *gateway.Invocation) *SessionController {
	return gateway.MustReceiver[*SessionController](inv)
}

// fileReferencesOf resolves the `sessionFileReferences` service.
func fileReferencesOf(inv *gateway.Invocation) *SessionFileReferences {
	return gateway.MustReceiver[*SessionFileReferences](inv)
}

// skillCatalogOf resolves the `sessionSkillCatalog` service.
func skillCatalogOf(inv *gateway.Invocation) *SessionSkillCatalog {
	return gateway.MustReceiver[*SessionSkillCatalog](inv)
}

// sessionMethods is the `session` namespace's Remote surface, in DSH's
// descriptor order.
var sessionMethods = []gateway.Method{
	gateway.Unary(Namespace, "list", func(inv *gateway.Invocation, args listArgs) (SessionListValue, error) {
		return sessionOf(inv).List(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "search", func(inv *gateway.Invocation, args searchArgs) (SessionSearchValue, error) {
		return sessionOf(inv).Search(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "create", func(inv *gateway.Invocation, args requestArgs[SessionCreateRequest]) (SessionCreateValue, error) {
		return sessionOf(inv).Create(inv, args.Request)
	}, sessionService),
	gateway.Unary(Namespace, "selectModel", func(inv *gateway.Invocation, args requestArgs[SessionSelectModelRequest]) (SessionSelectModelValue, error) {
		return sessionOf(inv).SelectModel(inv, args.Request)
	}, sessionService),
	gateway.Unary(Namespace, "initializeDefaultModel", func(inv *gateway.Invocation, _ struct{}) (gateway.Void, error) {
		return gateway.Void{}, sessionOf(inv).InitializeDefaultModel(inv)
	}, sessionService),
	gateway.Unary(Namespace, "rename", func(inv *gateway.Invocation, args requestArgs[SessionRenameRequest]) (SessionRenameValue, error) {
		return sessionOf(inv).Rename(inv, args.Request)
	}, sessionService),
	gateway.Unary(Namespace, "fork", func(inv *gateway.Invocation, args requestArgs[SessionForkRequest]) (SessionForkValue, error) {
		return sessionOf(inv).Fork(inv, args.Request)
	}, sessionService),
	gateway.Unary(Namespace, "prompt", func(inv *gateway.Invocation, args requestArgs[SessionPromptRequest]) (SessionPromptValue, error) {
		return sessionOf(inv).Prompt(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "attachment", func(inv *gateway.Invocation, args requestArgs[SessionAttachmentRequest]) (SessionAttachmentValue, error) {
		return sessionOf(inv).Attachment(inv, args.Request)
	}, sessionService),
	gateway.Unary(Namespace, "updateQueue", func(inv *gateway.Invocation, args requestArgs[SessionUpdateQueueRequest]) (SessionUpdateQueueValue, error) {
		return sessionOf(inv).UpdateQueue(inv, args.Request)
	}, sessionService),
	gateway.Unary(Namespace, "cancel", func(inv *gateway.Invocation, args requestArgs[SessionCancelRequest]) (SessionCancelValue, error) {
		return sessionOf(inv).Cancel(inv, args.Request)
	}, sessionService),
	gateway.Unary(Namespace, "page", func(inv *gateway.Invocation, args requestArgs[SessionPageRequest]) (SessionEventsPage, error) {
		return sessionOf(inv).Page(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "events", func(inv *gateway.Invocation, args requestArgs[SessionPageRequest]) (SessionEventsPage, error) {
		return sessionOf(inv).Page(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Stream(Namespace, "observeEvent", func(inv *gateway.Invocation, args requestArgs[SessionObserveEventRequest], yield func(SessionEventFrame) error) error {
		return sessionOf(inv).ObserveEvent(inv, args.Request, yield)
	}, sessionService, gateway.WithCancellation()),
	gateway.Stream(Namespace, "observeProjections", func(inv *gateway.Invocation, args requestArgs[SessionProjectionsRequest], yield func(SessionProjectionFrame) error) error {
		return sessionOf(inv).ObserveProjections(inv, args.Request, yield)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "projections", func(inv *gateway.Invocation, args requestArgs[SessionProjectionsRequest]) (any, error) {
		return sessionOf(inv).Projections(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "state", func(inv *gateway.Invocation, args requestArgs[SessionStateRequest]) (SessionState, error) {
		return sessionOf(inv).State(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Stream(Namespace, "observeState", func(inv *gateway.Invocation, args requestArgs[SessionStateRequest], yield func(SessionState) error) error {
		return sessionOf(inv).ObserveState(inv, args.Request, yield)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "wait", func(inv *gateway.Invocation, args requestArgs[SessionWaitRequest]) (SessionWaitValue, error) {
		return sessionOf(inv).Wait(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Stream(Namespace, "follow", func(inv *gateway.Invocation, args requestArgs[SessionFollowRequest], yield func(any) error) error {
		return sessionOf(inv).Follow(inv, args.Request, yield)
	}, sessionService, gateway.WithCancellation()),
	gateway.Stream(Namespace, "control", func(inv *gateway.Invocation, _ struct{}, yield func(SessionControlFrame) error) error {
		return sessionOf(inv).Control(inv, yield)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "modelCatalog", func(inv *gateway.Invocation, _ struct{}) (ModelCatalog, error) {
		return sessionOf(inv).ModelCatalog()
	}, sessionService),
	// The desktop handoffs (DSH `src/index.ts` desktop half, implemented in
	// desktop.go): a capability probe, the verified open, and the file
	// handler query. Each is `cancellation: {parameter: 'signal'}` in the
	// description except the probe, which takes nothing.
	gateway.Unary(Namespace, "canOpenWorkspacePath", func(inv *gateway.Invocation, _ struct{}) (bool, error) {
		return sessionOf(inv).CanOpenWorkspacePath(), nil
	}, sessionService),
	gateway.Unary(Namespace, "openWorkspacePath", func(inv *gateway.Invocation, args requestArgs[SessionOpenWorkspacePathRequest]) (SessionOpenWorkspacePathValue, error) {
		return sessionOf(inv).OpenWorkspacePath(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
	gateway.Unary(Namespace, "workspacePathApplications", func(inv *gateway.Invocation, args requestArgs[WorkspacePathApplicationsRequest]) ([]nativecommand.NativeFileApplication, error) {
		return sessionOf(inv).WorkspacePathApplications(inv, args.Request)
	}, sessionService, gateway.WithCancellation()),
}

// fileReferenceMethods is the `fileReferences` namespace: DSH's
// SessionFileReferences service, mounted by the controller when the composed
// file-reference provider exists.
var fileReferenceMethods = []gateway.Method{
	gateway.Unary("fileReferences", "list", func(inv *gateway.Invocation, args fileReferenceArgs) ([]filereference.FileReferenceCandidate, error) {
		if args.Agent == nil {
			return nil, gateway.NewRemoteError("session/not-found", "agent is unavailable", map[string]any{})
		}
		return fileReferencesOf(inv).List(invocationSignal(inv), args.Agent, args.Query)
	}, gateway.WithService(serviceSessionFileReferences), gateway.WithCancellation()),
}

// skillCatalogMethods is the `skills` namespace: DSH's SessionSkillCatalog
// service, mounted by the controller when its own injects are present.
var skillCatalogMethods = []gateway.Method{
	gateway.Unary(SkillsNamespace, "list", func(inv *gateway.Invocation, args requestArgs[SkillListRequest]) (SkillListValue, error) {
		return skillCatalogOf(inv).SkillList(inv, args.Request)
	}, gateway.WithService(serviceSessionSkillCatalog), gateway.WithCancellation()),
}

func init() {
	gateway.Declare(PackageName,
		append(append(append([]gateway.Method{}, sessionMethods...), fileReferenceMethods...), skillCatalogMethods...)...)
}
