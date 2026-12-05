// Port of DSH packages/llm/llm-deepseek-account/src/account-tasks.ts.
//
// Account sign-out policy over the latest logged request route of each
// running Agent.

package llmdeepseekaccount

import (
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	deepseekaccount "github.com/zeokeel/zeokeel/packages/account/deepseek-account"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// RunningTaskReporter is the part of the `deepseekAccount` service this
// package uses (*deepseekaccount.DeepSeekAccount implements it).
type RunningTaskReporter interface {
	RegisterRunningTaskReport(report func() bool) func()
}

var _ RunningTaskReporter = (*deepseekaccount.DeepSeekAccount)(nil)

// reporterKey resolves `ctx.deepseekAccount` structurally.
var reporterKey = cordis.NewServiceKey[RunningTaskReporter](deepseekaccount.ServiceName)

// signedOutCause is the cancellation cause of a signed-out account's tasks.
var signedOutCause = session.AgentCancelCause{Kind: "hook", Reason: deepseekaccount.EventSignedOut}

// isRunningAccountTask reports whether a running Agent's latest bound
// request used the account route provider.
func isRunningAccountTask(task agent.Agent, provider string) bool {
	if task.Status() != agent.StatusRunning {
		return false
	}
	context := task.Session().RequestContext()
	return context != nil && context.Provider == provider
}

// AgentLister is the part of the `agents` service this package uses
// (*agent.AgentRegistry implements it).
type AgentLister interface {
	List() []agent.Agent
}

var _ AgentLister = (*agent.AgentRegistry)(nil)

// agentsKey resolves `ctx.agents` structurally.
var agentsKey = cordis.NewServiceKey[AgentLister](agent.ServiceName)

// agentsOf is DSH `ctx.get('agents')?.list() ?? []`.
func agentsOf(ctx cordis.Context) []agent.Agent {
	registry, ok := ctx.Get(agentsKey)
	if !ok || registry == nil {
		return nil
	}
	return registry.List()
}

// CancelAccountTasks ends the running Agents whose latest request used the
// account route provider, keeping their inboxes. ctx's optional Agent
// registry is read when this runs; without one nothing is cancelled.
func CancelAccountTasks(ctx cordis.Context, provider string) {
	for _, task := range agentsOf(ctx) {
		if isRunningAccountTask(task, provider) {
			_ = task.Cancel(signedOutCause, &agent.CancelOptions{KeepInbox: true})
		}
	}
}

// InstallAccountTaskCancellation cancels signed-out account tasks, publishes
// sign-in guidance for rejected requests, and reports running account work
// to the account service's sign-out confirmation. Each listener attaches
// once the service it needs is mounted and detaches with ctx's plugin; a
// request that outlives the plugin ends its tasks through CancelAccountTasks
// when its credential is signed out.
func InstallAccountTaskCancellation(ctx cordis.Context, provider string) error {
	_, err := ctx.Inject([]string{agent.ServiceName}, func(scope cordis.Context) error {
		if _, err := agent.OnError(scope, func(payload agent.ErrorPayload) error {
			var failure *llm.LlmError
			if errors.As(payload.Error, &failure) && failure.Failure.Code == "ACCOUNT_SIGN_IN_REQUIRED" {
				scope.Emit(deepseekaccount.EventModelSignInRequired)
			}
			return nil
		}); err != nil {
			return err
		}
		if _, err := scope.On(deepseekaccount.EventSignedOut, func([]cordis.Value) cordis.EventResult {
			CancelAccountTasks(scope, provider)
			return cordis.Continue()
		}); err != nil {
			return err
		}
		_, err := scope.Inject([]string{deepseekaccount.ServiceName}, func(reporting cordis.Context) error {
			account, ok := reporting.Get(reporterKey)
			if !ok || account == nil {
				return nil
			}
			_, err := reporting.Effect(func() cordis.Effect {
				dispose := account.RegisterRunningTaskReport(func() bool {
					for _, task := range agentsOf(reporting) {
						if isRunningAccountTask(task, provider) {
							return true
						}
					}
					return false
				})
				return cordis.Effect{cordis.CleanupOf(dispose)}
			})
			return err
		})
		return err
	})
	return err
}
