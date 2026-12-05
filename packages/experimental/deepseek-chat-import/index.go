// Port of DSH packages/experimental/deepseek-chat-import/src/index.ts.
//
// Host plugin importing a DeepSeek chat export (chat.deepseek.com
// `deepseek_data-*.zip`) uploaded by the browser as stored DSH Sessions in a
// chosen Workspace. The upload is processed in memory and never written to
// disk.

package deepseekchatimport

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	"github.com/zeokeel/zeokeel/packages/typert/protocol"
	typertregistry "github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/packages/workspace/workspace"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Context service and Remote namespace of the importer.
const ServiceName = "deepseekChatImport"

// Key is the `deepseekChatImport` service: upload route and Remote limits of
// the DeepSeek chat export importer.
var Key = cordis.NewServiceKey[*DeepseekChatImportService](ServiceName)

// Config is the deployment limits of the importer.
type Config struct {
	// MaxSessions is the most Sessions one import writes, choosing the
	// conversations the export index lists as most recently updated.
	MaxSessions int `json:"maxSessions"`
	// MaxUploadBytes is the largest export archive, in bytes, one upload may
	// carry; the whole archive is held in memory while it is imported.
	MaxUploadBytes int64 `json:"maxUploadBytes"`
	// MaxEntryBytes is the largest declared uncompressed size, in bytes, of
	// one archive entry; larger entries are not decompressed.
	MaxEntryBytes int64 `json:"maxEntryBytes"`
	// MaxTitleBytes is the largest UTF-8 size, in bytes, of an imported
	// title, matching the session-title service's limit of the composition.
	MaxTitleBytes int `json:"maxTitleBytes"`
}

// ConfigSchema is DSH's `DeepseekChatImportService.Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("maxSessions", schemastery.Natural().Min(1).Default(1000).
		Description("Most Sessions one import writes, choosing the conversations the export index lists as most recently updated.")),
	schemastery.Field("maxUploadBytes", schemastery.Natural().Min(1).Default(512*1024*1024).
		Description("Largest export archive, in bytes, one upload may carry; the whole archive is held in memory while it is imported.")),
	schemastery.Field("maxEntryBytes", schemastery.Natural().Min(1).Default(256*1024*1024).
		Description("Largest declared uncompressed size, in bytes, of one archive entry; larger entries are not decompressed.")),
	schemastery.Field("maxTitleBytes", schemastery.Natural().Min(1).Default(80).
		Description("Largest UTF-8 size, in bytes, of an imported title; keep it equal to the session-title maxTitleBytes.")),
)

// Plugin is the `deepseek-chat-import` plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "deepseek-chat-import" }

// Inject is DSH `['typert', 'connection', 'sessionPersistence', 'workspaceRegistry']`.
func (*Plugin) Inject() []string {
	return []string{typertregistry.ServiceName, connection.ServiceName, sessionpersistence.ServiceName, workspace.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// activeImport is the running import, which owns the single import slot.
type activeImport struct {
	cancel  context.CancelCauseFunc
	settled chan struct{}
}

// DeepseekChatImportService serves the owner-only export upload route and the
// limits the browser checks first.
type DeepseekChatImportService struct {
	ctx    cordis.Context
	config Config

	mu     sync.Mutex
	active *activeImport
}

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	service := &DeepseekChatImportService{ctx: ctx, config: config}
	registry, err := ctx.Require(workspace.Key)
	if err != nil {
		return err
	}
	persistence, err := ctx.Require(sessionpersistence.Key)
	if err != nil {
		return err
	}
	route := CreateUploadRoute(UploadRouteHandler{
		MaxUploadBytes: config.MaxUploadBytes,
		Claim:          service.claim,
		// The registry lookup validates the wire id; an unknown id answers false.
		Workspace: func(id string) (DeepseekChatImportWorkspace, bool) {
			target, ok := registry.Get(workspace.WorkspaceID(id))
			if !ok {
				return DeepseekChatImportWorkspace{}, false
			}
			return DeepseekChatImportWorkspace{ID: string(target.ID()), Path: target.Path(), AttachSession: target.AttachSession}, true
		},
		Import: func(signal context.Context, archive []byte, target DeepseekChatImportWorkspace, onProgress func(done, total int)) (*DeepseekChatImportResult, error) {
			deps := DeepseekChatImportDependencies{
				Persistence: persistenceAdapter{persistence},
				WorkspaceRegistered: func(id string) bool {
					_, ok := registry.Get(workspace.WorkspaceID(id))
					return ok
				},
				CreateID: randomUUID,
				Warn:     func(message string) { ctx.Logger().Warn(message, nil) },
			}
			if cache, ok := ctx.Get(sessionprojectioncache.Key); ok && cache != nil {
				deps.ProjectionCache = func(header session.SessionHeader, events []session.SessionEvent) error {
					_, err := cache.ColdSnapshot(header, 0, events)
					return err
				}
			}
			if store, ok := ctx.Get(attachment.Key); ok && store != nil {
				deps.Attachments = store
			}
			return ImportDeepseekChatExport(signal, deps, DeepseekChatImportRequest{
				Archive:    archive,
				Workspace:  target,
				Limits:     ImportLimits{MaxSessions: config.MaxSessions, MaxEntryBytes: config.MaxEntryBytes, MaxTitleBytes: config.MaxTitleBytes},
				OnProgress: onProgress,
			})
		},
		Failed: func(err error) { ctx.Logger().Error("deepseek-chat-import: import failed", err) },
	})
	conn, err := ctx.Require(connection.Key)
	if err != nil {
		return err
	}
	if _, err := conn.RegisterFetch(ctx, connection.ConnectionFetchRoute{
		Path: UploadPath, Methods: []string{http.MethodPost}, RequestBody: connection.BodyStreaming, Fetch: route,
	}); err != nil {
		return err
	}
	if _, err := ctx.EffectLabeled("deepseek-chat-import: running import", func() cordis.Effect {
		// Unloading cancels the running import and completes only after it stops writing.
		return cordis.Effect{cordis.CleanupOf(service.abortActive)}
	}); err != nil {
		return err
	}
	if _, err := gateway.Register(ctx, deepseekChatImportMethods...); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, service)
	return err
}

// Limits reports the limits the browser checks before uploading. Only the
// owner may import, so every other principal is refused with
// `deepseekChatImport/owner-only`.
func (s *DeepseekChatImportService) Limits(inv *gateway.Invocation) (DeepseekChatImportLimits, error) {
	if inv != nil {
		if err := cancelled(inv.Signal); err != nil {
			return DeepseekChatImportLimits{}, err
		}
		if protocol.PrincipalOf(inv) != nil {
			return DeepseekChatImportLimits{}, gateway.NewRemoteError(CodeOwnerOnly, "only the owner may import DeepSeek chat exports", map[string]any{})
		}
	}
	return DeepseekChatImportLimits{MaxUploadBytes: int(s.config.MaxUploadBytes)}, nil
}

func (s *DeepseekChatImportService) claim() *ImportClaim {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != nil {
		return nil
	}
	signal, cancel := context.WithCancelCause(context.Background())
	active := &activeImport{cancel: cancel, settled: make(chan struct{})}
	s.active = active
	var once sync.Once
	return &ImportClaim{Context: signal, Release: func() {
		once.Do(func() {
			s.mu.Lock()
			if s.active == active {
				s.active = nil
			}
			s.mu.Unlock()
			cancel(context.Canceled)
			close(active.settled)
		})
	}}
}

// abortActive cancels the running import and waits until it settles.
func (s *DeepseekChatImportService) abortActive() {
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if active == nil {
		return
	}
	active.cancel(errors.New("deepseek-chat-import: the service is unloading"))
	<-active.settled
}

type persistenceAdapter struct {
	persistence sessionpersistence.SessionPersistence
}

func (a persistenceAdapter) Create(ctx context.Context, header session.SessionHeader) (SessionWriter, error) {
	return a.persistence.Create(ctx, header, nil)
}

// randomUUID is `crypto.randomUUID()`: a version 4 UUID.
func randomUUID() string {
	var bytes [16]byte
	_, _ = rand.Read(bytes[:])
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
}

// deepseekChatImportOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func deepseekChatImportOf(inv *gateway.Invocation) *DeepseekChatImportService {
	return gateway.MustReceiver[*DeepseekChatImportService](inv)
}

// deepseekChatImportMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
var deepseekChatImportMethods = []gateway.Method{
	gateway.Unary(ServiceName, "limits", func(inv *gateway.Invocation, _ struct{}) (DeepseekChatImportLimits, error) {
		return deepseekChatImportOf(inv).Limits(inv)
	}, gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, deepseekChatImportMethods...) }
