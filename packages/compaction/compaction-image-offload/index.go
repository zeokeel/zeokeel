// Port of DSH packages/compaction/compaction-image-offload/src/index.ts.

package compactionimageoffload

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// Name is DSH `export const name`.
const Name = "compaction-image-offload"

// Plugin is the `@deepseek-ai/dsh-compaction-image-offload` Loader row (DSH
// `apply`): it mounts the agent and summary recovery listeners without
// configuration.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `export const inject = ['agents', 'sessions']`.
func (*Plugin) Inject() []string { return []string{coreagent.ServiceName, session.ServiceName} }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	sessions, _ := ctx.Get(session.Key)
	if _, err := sessions.RegisterMessageProjection(ctx, ImageOffloadProjection); err != nil {
		return err
	}
	if _, err := coreagent.OnRequestError(ctx, func(c context.Context, payload coreagent.RequestErrorPayload, next func() (*coreagent.RequestErrorAction, error)) (*coreagent.RequestErrorAction, error) {
		failure := payload.Failure
		if failure.Code != llm.ImageOffloadRequiredCode || failure.OffloadImages == nil || (c != nil && c.Err() != nil) {
			return next()
		}
		s := payload.Agent.Session()
		// A durable surface repair, not a provider retry: it spends no retry
		// budget and logs no retry event.
		offloaded, err := OffloadOldestImages(s, s.Surface().Nodes(), *failure.OffloadImages)
		if err != nil {
			return nil, err
		}
		if !offloaded {
			return next()
		}
		return &coreagent.RequestErrorAction{Kind: coreagent.RequestErrorRetry}, nil
	}); err != nil {
		return err
	}
	_, err := compaction.OnSummaryError(ctx, func(payload compaction.SummaryErrorPayload, next func() (bool, error)) (bool, error) {
		llmError, ok := payload.Error.(*llm.LlmError)
		if !ok || llmError.Failure.Code != llm.ImageOffloadRequiredCode || llmError.Failure.OffloadImages == nil {
			return next()
		}
		// DSH `signal?.throwIfAborted()`: reject with the abort reason.
		if reason := compaction.SignalReason(payload.Signal); reason != nil {
			return false, reason
		}
		offloaded, err := OffloadOldestImages(payload.Session, payload.SourceEventSeqs, *llmError.Failure.OffloadImages)
		if err != nil {
			return false, err
		}
		if !offloaded {
			return next()
		}
		return true, nil
	})
	return err
}
