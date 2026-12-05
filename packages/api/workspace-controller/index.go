// Port of DSH packages/api/workspace-controller/src/index.ts.
//
// Host Workspace Remote owner: explicit commands and reconnect-safe state.

package workspacecontroller

import (
	"context"
	"slices"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	remoteaccess "github.com/zeokeel/zeokeel/packages/api/remote-access"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.workspaceController`).
const ServiceName = "workspaceController"

// Namespace is the Remote namespace.
const Namespace = "workspace"

// Key resolves the controller.
var Key = cordis.NewServiceKey[*WorkspaceController](ServiceName)

// DefaultDocumentsLookupTimeoutMs is the schema default of
// `documentsLookupTimeoutMs`.
const DefaultDocumentsLookupTimeoutMs = 10_000

// Config is the DSH `WorkspaceController.Config` schema: the first-use
// directory policy for the Host account.
var Config = schemastery.Object(
	schemastery.Field("documentsDirectory", schemastery.String()),
	schemastery.Field("documentsLookupTimeoutMs", schemastery.Natural().Min(1).Default(DefaultDocumentsLookupTimeoutMs)),
)

// Options is the decoded Config.
type Options struct {
	// DocumentsDirectory overrides the system Documents directory with a
	// fully qualified path ("" = unset).
	DocumentsDirectory string `json:"documentsDirectory"`
	// DocumentsLookupTimeoutMs bounds the operating system's Documents lookup.
	DocumentsLookupTimeoutMs int64 `json:"documentsLookupTimeoutMs"`
}

// Plugin mounts the controller.
type Plugin struct {
	// Internals replace the Documents lookup's platform facts (tests).
	Internals DocumentsDirectoryInternals
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "WorkspaceController" }

// Inject is DSH `static inject = ['remoteAccess', 'typert', 'workspaceRegistry']`.
func (*Plugin) Inject() []string {
	return []string{remoteaccess.ServiceName, registry.ServiceName, workspace.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

type requestArgs[T any] struct {
	Request T `remote:"request"`
}

// Activate implements cordis.Plugin.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	if options.DocumentsLookupTimeoutMs == 0 {
		options.DocumentsLookupTimeoutMs = DefaultDocumentsLookupTimeoutMs
	}
	if _, err := gateway.RegisterResource(ctx, gateway.ResourceDeclaration{Kind: workspace.ResourceKind, Field: "workspaceId"}); err != nil {
		return err
	}
	if options.DocumentsDirectory != "" {
		if _, err := ValidateDocumentsDirectory(options.DocumentsDirectory, p.Internals.Platform); err != nil {
			return err
		}
	}
	workspaces, err := ctx.Require(workspace.Key)
	if err != nil {
		return err
	}
	access, err := ctx.Require(remoteaccess.Key)
	if err != nil {
		return err
	}
	feed, err := NewWorkspaceFeed(ctx, workspaces)
	if err != nil {
		return err
	}
	controller := &WorkspaceController{
		options:   options,
		internals: p.Internals,
		registry:  workspaces,
		access:    access,
		commands:  &WorkspaceCommands{registry: workspaces},
		feed:      feed,
	}
	if _, err := ctx.Provide(Key, controller); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, methods...); err != nil {
		return err
	}
	// This package is the Loader entry for both Remote owners it hosts; the
	// child stays pending until a picking backend is composed.
	_, err = ctx.Plugin(DirectoryPickerPlugin{}, nil)
	return err
}

// WorkspaceController is the Host service backing the `workspace` Remote
// namespace.
type WorkspaceController struct {
	options   Options
	internals DocumentsDirectoryInternals
	registry  *workspace.WorkspaceRegistry
	access    *remoteaccess.RemoteAccessService
	commands  *WorkspaceCommands
	feed      *WorkspaceFeed
}

// Commands exposes the Workspace business API.
func (c *WorkspaceController) Commands() *WorkspaceCommands { return c.commands }

// InitializeDefault initializes or reuses the default Workspace during
// first-use startup; the result is gateway.Void (undefined) when first-use
// initialization is ineligible, else a WorkspaceValue.
func (c *WorkspaceController) InitializeDefault(signal context.Context) (any, error) {
	if signal == nil {
		signal = context.Background()
	}
	w, err := c.registry.InitializeDefault(func() (string, error) {
		lookup, cancel := context.WithTimeout(signal, time.Duration(c.options.DocumentsLookupTimeoutMs)*time.Millisecond)
		defer cancel()
		return DefaultWorkspaceDirectoryPath(lookup, c.options.DocumentsDirectory, c.internals)
	})
	if err != nil {
		return nil, err
	}
	if w == nil {
		return gateway.Void{}, nil
	}
	return WorkspaceValue{Workspace: workspaceView(w)}, nil
}

// Follow streams a complete Workspace baseline followed by ordered
// increments, filtered by remote access for a non-owner (a delivered
// Workspace that is no longer admitted is replaced by a `replace` frame).
func (c *WorkspaceController) Follow(inv *gateway.Invocation, yield func(WorkspaceFollowFrame) error) error {
	visible := func(id workspace.WorkspaceID) bool {
		return c.access.Allows(inv, gateway.RemoteAccessResource{Kind: workspace.ResourceKind, ID: string(id)})
	}
	sessions := func(ids []session.SessionID) []session.SessionID {
		out := []session.SessionID{}
		for _, id := range ids {
			if c.access.Allows(inv, gateway.RemoteAccessResource{Kind: "session", ID: string(id)}) {
				out = append(out, id)
			}
		}
		return out
	}
	delivered := map[workspace.WorkspaceID]bool{}
	filtered := func(value WorkspaceBaseline) *WorkspaceBaseline {
		clear(delivered)
		items := []WorkspaceView{}
		for _, item := range value.Items {
			if !visible(item.WorkspaceID) {
				continue
			}
			delivered[item.WorkspaceID] = true
			item.SessionIDs = sessions(item.SessionIDs)
			items = append(items, item)
		}
		return &WorkspaceBaseline{Items: items, ArchivedSessionIDs: sessions(value.ArchivedSessionIDs), PinnedSessionIDs: sessions(value.PinnedSessionIDs)}
	}
	replace := func() error {
		baseline, err := c.feed.Baseline()
		if err != nil {
			return err
		}
		return yield(WorkspaceFollowFrame{Type: FrameReplace, Value: filtered(baseline)})
	}
	signal := inv.Signal
	if signal == nil {
		signal = context.Background()
	}
	return c.feed.Follow(signal, func(frame WorkspaceFollowFrame) error {
		switch frame.Type {
		case FrameBaseline:
			return yield(WorkspaceFollowFrame{Type: FrameBaseline, Value: filtered(*frame.Value)})
		case FrameUpsert:
			id := frame.Workspace.WorkspaceID
			if visible(id) {
				delivered[id] = true
				view := *frame.Workspace
				view.SessionIDs = sessions(view.SessionIDs)
				return yield(WorkspaceFollowFrame{Type: FrameUpsert, Workspace: &view})
			}
			if delivered[id] {
				return replace()
			}
			return nil
		case FrameRemove:
			if delivered[frame.WorkspaceID] {
				delete(delivered, frame.WorkspaceID)
				return yield(frame)
			}
			return nil
		case FrameOrder:
			if slices.ContainsFunc(frame.WorkspaceIDs, func(id workspace.WorkspaceID) bool { return delivered[id] && !visible(id) }) {
				return replace()
			}
			order := []workspace.WorkspaceID{}
			for _, id := range frame.WorkspaceIDs {
				if visible(id) {
					order = append(order, id)
				}
			}
			return yield(WorkspaceFollowFrame{Type: FrameOrder, WorkspaceIDs: order})
		case FrameArchived:
			return yield(WorkspaceFollowFrame{Type: FrameArchived, ArchivedSessionIDs: sessions(frame.ArchivedSessionIDs)})
		case FramePinned:
			return yield(WorkspaceFollowFrame{Type: FramePinned, PinnedSessionIDs: sessions(frame.PinnedSessionIDs)})
		}
		return nil
	})
}

// workspaceOf resolves the controller owning one `workspace` invocation. The
// Gateway already refused the call when the service is absent.
func workspaceOf(inv *gateway.Invocation) *WorkspaceController {
	return gateway.MustReceiver[*WorkspaceController](inv)
}

// service is the option every `workspace` method carries: the Cordis key
// checked (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// methods is this package's static Remote surface, declared at package load
// (see packages/api/gateway/static.go).
var methods = []gateway.Method{
	gateway.Unary(Namespace, "create", func(inv *gateway.Invocation, a requestArgs[WorkspaceCreateRequest]) (WorkspaceCreateValue, error) {
		return workspaceOf(inv).commands.Create(a.Request)
	}, service),
	gateway.Unary(Namespace, "initializeDefault", func(inv *gateway.Invocation, _ noArgs) (any, error) {
		return workspaceOf(inv).InitializeDefault(inv.Signal)
	}, service, gateway.WithCancellation()),
	gateway.Unary(Namespace, "rename", func(inv *gateway.Invocation, a requestArgs[WorkspaceRenameRequest]) (WorkspaceValue, error) {
		return workspaceOf(inv).commands.Rename(a.Request)
	}, service),
	gateway.Unary(Namespace, "delete", func(inv *gateway.Invocation, a requestArgs[WorkspaceDeleteRequest]) (WorkspaceDeleteValue, error) {
		return workspaceOf(inv).commands.Delete(a.Request)
	}, service),
	gateway.Unary(Namespace, "insertBefore", func(inv *gateway.Invocation, a requestArgs[WorkspaceInsertBeforeRequest]) (WorkspaceOrderValue, error) {
		return workspaceOf(inv).commands.InsertBefore(a.Request)
	}, service),
	gateway.Unary(Namespace, "insertSessionBefore", func(inv *gateway.Invocation, a requestArgs[WorkspaceInsertSessionBeforeRequest]) (WorkspaceValue, error) {
		return workspaceOf(inv).commands.InsertSessionBefore(a.Request)
	}, service),
	gateway.Unary(Namespace, "archiveSession", func(inv *gateway.Invocation, a requestArgs[WorkspaceArchiveSessionRequest]) (WorkspaceArchiveValue, error) {
		return workspaceOf(inv).commands.ArchiveSession(a.Request)
	}, service),
	gateway.Unary(Namespace, "unarchiveSession", func(inv *gateway.Invocation, a requestArgs[WorkspaceUnarchiveSessionRequest]) (WorkspaceArchiveValue, error) {
		return workspaceOf(inv).commands.UnarchiveSession(a.Request)
	}, service),
	gateway.Unary(Namespace, "pinSession", func(inv *gateway.Invocation, a requestArgs[WorkspacePinSessionRequest]) (WorkspacePinValue, error) {
		return workspaceOf(inv).commands.PinSession(a.Request)
	}, service),
	gateway.Unary(Namespace, "unpinSession", func(inv *gateway.Invocation, a requestArgs[WorkspaceUnpinSessionRequest]) (WorkspacePinValue, error) {
		return workspaceOf(inv).commands.UnpinSession(a.Request)
	}, service),
	gateway.Stream(Namespace, "follow", func(inv *gateway.Invocation, _ noArgs, yield func(WorkspaceFollowFrame) error) error {
		return workspaceOf(inv).Follow(inv, yield)
	}, service, gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, methods...) }
