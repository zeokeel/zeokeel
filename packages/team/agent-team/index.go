// Port of DSH packages/team/agent-team/src/index.ts.
//
// Shared task boards owned by subagent tree roots: the `agentTeams` service
// (Remote namespace `agentTeams`) registers the `agentTeam` projection and
// owns the per-Lead task journal.

package agentteam

import (
	"context"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.agentTeams`), also the Remote
// namespace.
const ServiceName = "agentTeams"

// Key is the typed handle of the `agentTeams` service.
var Key = cordis.NewServiceKey[*TeamService](ServiceName)

// DefaultMaxTasks is DSH `DEFAULT_MAX_TASKS`.
const DefaultMaxTasks = 256

// removedConfigKeys are the configuration keys removed when Team reused
// subagent creation and messaging.
var removedConfigKeys = []string{"maxMembers", "maxMessageBytes", "disposalTimeoutMs"}

// ConfigSchema is DSH `TeamService.Config`.
var ConfigSchema = z.Object(
	z.Field("maxTasks", z.Number().Step(1).Min(1).Default(float64(DefaultMaxTasks))),
	z.Field("defaultEnabled", z.Boolean().Default(false)),
)

// Plugin is the Loader row `@deepseek-ai/dsh-agent-team` (DSH default export
// TeamService).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// Inject implements DSH `static inject`.
func (*Plugin) Inject() []string {
	return []string{agent.ServiceName, session.ServiceName, sessionpersistence.ServiceName,
		sessionprojection.ServiceName, subagent.ServiceName}
}

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// TeamService is Agent Teams backed by the exact live Lead Session log.
type TeamService struct {
	ctx            cordis.Context
	config         Config
	maxTasks       int64
	defaultEnabled bool
	projection     *sessionprojection.ProjectionHandle[*TeamProjectionState]
	journal        *TeamJournal
	tasks          *TeamTaskBoard
}

// Activate registers the projection, builds the journal and task board, and
// provides `agentTeams`.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := decodeConfig(value, &config); err != nil {
		return err
	}
	maxTasks := int64(DefaultMaxTasks)
	if config.MaxTasks != nil {
		maxTasks = *config.MaxTasks
	}
	if maxTasks < 1 || maxTasks > maxSafeInteger {
		return NewTeamError("maxTasks must be a positive safe integer", CodeInvalidConfig)
	}
	service := &TeamService{ctx: ctx, config: config, maxTasks: maxTasks}
	if config.DefaultEnabled != nil {
		service.defaultEnabled = *config.DefaultEnabled
	}
	projection, err := sessionprojection.Register(ctx, TeamProjectionDefinition())
	if err != nil {
		return err
	}
	service.projection = projection
	service.journal = NewTeamJournal(ctx, projection)
	service.tasks = NewTeamTaskBoard(ctx, service.journal, maxTasks)
	if service.defaultEnabled {
		if _, err := agent.OnSerial(ctx, agent.EventCreated, func(c context.Context, payload agent.CreatedPayload) error {
			// Child activation ownership is registered after agent/created
			// settles.
			if payload.Source != agent.SourceStartup || payload.Agent.Session().Header().Origin == session.OriginSubagent {
				return nil
			}
			state := service.projection.StateOf(payload.Agent.Session())
			if state != nil && state.EnabledSet {
				return nil
			}
			return service.SetEnabled(payload.Agent, true, c)
		}); err != nil {
			return err
		}
	}
	if _, err := ctx.Provide(Key, service); err != nil {
		return err
	}
	_, err = gateway.Register(ctx, teamMethods...)
	return err
}

// decodeConfig validates the plugin configuration and rejects the removed
// keys.
func decodeConfig(value cordis.Value, config *Config) error {
	raw, ok := value.(map[string]any)
	if ok {
		for _, key := range removedConfigKeys {
			if _, present := raw[key]; present {
				return NewTeamError(
					"agent-team: "+key+" is no longer supported; teammates are subagents, so subagent limits and inbox delivery apply",
					CodeInvalidConfig)
			}
		}
	}
	return z.Decode(value, config)
}

// IsEnabled reports whether Team tools and guidance are enabled for the
// caller's subagent tree.
func (s *TeamService) IsEnabled(caller agent.Agent) (bool, error) {
	root, err := s.rootOf(caller)
	if err != nil {
		return false, err
	}
	return s.isRootEnabled(root), nil
}

// isRootEnabled reads the saved selection of one live root.
func (s *TeamService) isRootEnabled(root agent.Agent) bool {
	if s.projection == nil {
		return false
	}
	state := s.projection.StateOf(root.Session())
	if state == nil {
		return false
	}
	return state.EnabledSet && state.Enabled
}

// rootOf resolves the caller's live subagent tree root.
func (s *TeamService) rootOf(caller agent.Agent) (agent.Agent, error) {
	runtime, ok := cordis.Get(s.ctx, subagent.Key)
	if !ok || runtime == nil {
		return nil, NewTeamError("the subagent service is unavailable", CodeStateCorrupt)
	}
	return runtime.RootOf(caller)
}

// SetEnabled saves a root Session's Team selection without stopping children
// or deleting tasks. The selection takes effect before awaiting persistence.
func (s *TeamService) SetEnabled(target agent.Agent, enabled bool, signal context.Context) error {
	root, err := s.rootOf(target)
	if err != nil {
		return err
	}
	if root.ID() != target.ID() {
		return NewTeamError("change Team mode from the root Session", CodeLeadRequired)
	}
	if aborted(signal) {
		return context.Canceled
	}
	if s.isRootEnabled(root) != enabled {
		if _, err := root.Session().Append(EventMode, TeamModeEvent{Enabled: enabled}, nil); err != nil {
			return err
		}
	}
	store, ok := cordis.Get(s.ctx, session.Key)
	if !ok || store == nil {
		return NewTeamError("the sessions service is unavailable", CodeStateCorrupt)
	}
	if _, err := store.Flush(context.Background(), root.Session()); err != nil {
		return err
	}
	return nil
}

// CreateTask creates one unowned pending task in the Team Lead log.
func (s *TeamService) CreateTask(caller agent.Agent, request CreateTeamTaskRequest, signal context.Context) (TeamTaskView, error) {
	root, err := s.rootOf(caller)
	if err != nil {
		return TeamTaskView{}, err
	}
	return s.tasks.Create(caller, root, request, signal)
}

// GetTask returns one task, including a deleted tombstone.
func (s *TeamService) GetTask(caller agent.Agent, id TeamTaskID) (TeamTaskView, error) {
	root, err := s.rootOf(caller)
	if err != nil {
		return TeamTaskView{}, err
	}
	return s.tasks.Get(root, id)
}

// ListTasks lists current non-deleted tasks in numeric creation order.
func (s *TeamService) ListTasks(caller agent.Agent) ([]TeamTaskView, error) {
	root, err := s.rootOf(caller)
	if err != nil {
		return nil, err
	}
	return s.tasks.List(root)
}

// UpdateTask applies one authorized compare-and-set task transition.
func (s *TeamService) UpdateTask(caller agent.Agent, request UpdateTeamTaskRequest, signal context.Context) (TeamTaskView, error) {
	root, err := s.rootOf(caller)
	if err != nil {
		return TeamTaskView{}, err
	}
	return s.tasks.Update(caller, root, request, signal)
}

// setEnabledArgs is the `agentTeams/setEnabled` parameter order.
type setEnabledArgs struct {
	Agent   agent.Agent `remote:"agent,lookup"`
	Enabled bool        `remote:"enabled"`
}

// methods builds the browser-facing Remote methods.

// String implements fmt.Stringer for diagnostics.
func (s *TeamService) String() string {
	return fmt.Sprintf("agentTeams(maxTasks=%d)", s.maxTasks)
}

// teamOf resolves the service owning one invocation of this package.
// The Gateway already refused the call when the service is absent.
func teamOf(inv *gateway.Invocation) *TeamService {
	return gateway.MustReceiver[*TeamService](inv)
}

// teamMethods is this package's static Remote surface, declared at
// package load (see packages/api/gateway/static.go).
// teamService is the option every method here carries: the Cordis key
// checked (and resolved) at call time.
var teamService = gateway.WithService(ServiceName)

var teamMethods = []gateway.Method{
	gateway.Unary(ServiceName, "setEnabled",
		func(inv *gateway.Invocation, a setEnabledArgs) (gateway.Void, error) {
			return gateway.Void{}, teamOf(inv).SetEnabled(a.Agent, a.Enabled, inv.Signal)
		},
		gateway.WithService(ServiceName), gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, teamMethods...) }
