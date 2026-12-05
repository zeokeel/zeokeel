// Port of DSH packages/api/job-controller/src/index.ts.
//
// Host job Remote owner: streams the background-job roster one session can
// see and one job's retained output to browsers over the `job` namespace,
// and stops a job on a human's behalf. The streams are projections of
// `ctx.jobs`; the model's consuming cursor and notice state never observe
// them, and a human kill is not the model's own, so the completion notice
// still reaches the owning agent.

package jobcontroller

import (
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/typert/registry"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service key (`ctx.jobController`).
const ServiceName = "jobController"

// Namespace is the Remote namespace.
const Namespace = "job"

// Key resolves the controller.
var Key = cordis.NewServiceKey[*JobController](ServiceName)

// Default coalescing window and per-frame byte budget.
const (
	DefaultObserveFlushMs       = 100
	DefaultObserveMaxFrameBytes = 64 * 1024
)

// Config is the DSH `JobController.Config` schema.
var Config = schemastery.Object(
	schemastery.Field("observeFlushMs", schemastery.Natural().Min(1).Default(DefaultObserveFlushMs)),
	schemastery.Field("observeMaxFrameBytes", schemastery.Natural().Min(1).Default(DefaultObserveMaxFrameBytes)),
)

// Options is the decoded Config.
type Options struct {
	ObserveFlushMs       int64 `json:"observeFlushMs"`
	ObserveMaxFrameBytes int64 `json:"observeMaxFrameBytes"`
}

// Plugin mounts the controller.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "job-controller" }

// Inject is DSH `static inject = ['jobs', 'typert']`.
func (*Plugin) Inject() []string { return []string{JobsServiceName, registry.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	controller := &JobController{ctx: ctx, options: options}
	if _, err := ctx.Provide(Key, controller); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, methods...)
	return err
}

type requestArgs[T any] struct {
	Request T `remote:"request"`
}

// JobController is the Host service backing the `job` Remote namespace.
type JobController struct {
	ctx     cordis.Context
	options Options
}

func (c *JobController) jobs() (JobRegistry, error) { return c.ctx.Require(JobsKey) }

// List streams the jobs one session can see as whole-set frames.
func (c *JobController) List(inv *gateway.Invocation, request JobListRequest, yield func(JobListFrame) error) error {
	jobs, err := c.jobs()
	if err != nil {
		return err
	}
	return streamJobRows(jobs, request, RowsOptions{FlushMs: c.options.ObserveFlushMs}, inv.Signal, yield)
}

// Follow streams one job's retained output, then its terminal projection.
func (c *JobController) Follow(inv *gateway.Invocation, request JobFollowRequest, yield func(JobFollowFrame) error) error {
	jobs, err := c.jobs()
	if err != nil {
		return err
	}
	return observeJobOutput(jobs, request, ObserveJobOptions{FlushMs: c.options.ObserveFlushMs, MaxFrameBytes: c.options.ObserveMaxFrameBytes}, inv.Signal, yield)
}

// Kill kills one background job on a human's behalf, recording
// `cancelled by the user`.
func (c *JobController) Kill(request JobKillRequest) (JobKillValue, error) {
	jobs, err := c.jobs()
	if err != nil {
		return JobKillValue{}, err
	}
	session := request.SessionID
	if _, err := jobs.Get(request.JobID, &session); err != nil {
		// `unknown job` and `belongs to another session` both mean this
		// session's list no longer carries a killable row.
		return JobKillValue{}, gateway.NewRemoteError(CodeNotFound, jsString(err), map[string]any{
			"sessionId": request.SessionID,
			"jobId":     request.JobID,
		})
	}
	outcome, err := jobs.Kill(request.JobID, &session, "cancelled by the user")
	if err != nil {
		return JobKillValue{}, err
	}
	return JobKillValue{Outcome: outcome}, nil
}

// jsString is JavaScript `String(error)`: `<name>: <message>`.
func jsString(err error) string {
	var named interface{ ErrorName() string }
	if errors.As(err, &named) {
		return named.ErrorName() + ": " + err.Error()
	}
	return "Error: " + err.Error()
}

// jobControllerOf resolves the controller owning one `job` invocation. The
// Gateway already refused the call when the service is absent.
func jobControllerOf(inv *gateway.Invocation) *JobController {
	return gateway.MustReceiver[*JobController](inv)
}

// service is the option every `job` method carries: the Cordis key checked
// (and resolved) at call time.
var service = gateway.WithService(ServiceName)

// Methods is the static Remote surface of this package, declared at package
// load (see packages/api/gateway/static.go).
var methods = []gateway.Method{
	gateway.Stream(Namespace, "list", func(inv *gateway.Invocation, a requestArgs[JobListRequest], yield func(JobListFrame) error) error {
		return jobControllerOf(inv).List(inv, a.Request, yield)
	}, service, gateway.WithCancellation()),
	gateway.Stream(Namespace, "follow", func(inv *gateway.Invocation, a requestArgs[JobFollowRequest], yield func(JobFollowFrame) error) error {
		return jobControllerOf(inv).Follow(inv, a.Request, yield)
	}, service, gateway.WithCancellation()),
	gateway.Unary(Namespace, "kill", func(inv *gateway.Invocation, a requestArgs[JobKillRequest]) (JobKillValue, error) {
		return jobControllerOf(inv).Kill(a.Request)
	}, service),
}

func init() { gateway.Declare(PackageName, methods...) }
