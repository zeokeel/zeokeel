// Host-side seams the external test package cannot reach.
//
// DSH's own suite has the same need and solves it the same way: its
// tests/manager-internals.ts and tests/local-activation.ts import package
// private members (`managerState`, `requireLocalActivation`) to drive host
// deliveries that the public service deliberately does not expose. The public
// Go service exposes the model-authored `sendMessage` (steer) and the Remote
// `prompt`; a host `queue` delivery (one that targets a later turn) has no
// public face, so the tests reach the manager's own admission path here
// instead of duplicating it.

package subagent

import (
	"context"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// DeliverPromptForTest performs one host-authored delivery through the
// manager's admission path.
func DeliverPromptForTest(
	runtime *Runtime,
	childID session.SessionID,
	content []llm.ContentBlock,
	delivery Delivery,
	source llm.MessageSource,
	signal context.Context,
) (llm.MessageID, error) {
	manager, err := runtime.requireManager()
	if err != nil {
		return "", err
	}
	return manager.DeliverPrompt(childID, content, childDeliveryOptions{
		delivery: delivery,
		source:   source,
		signal:   signal,
	})
}

// DrainForTest runs the manager's whole-composition drain (DSH's
// `subagentManager(ctx).drain()` in tests/manager-internals.ts). The public
// service only exposes the scoped DrainDescendants; this is the global form
// the drain cases start from a lifecycle listener.
func DrainForTest(runtime *Runtime) error {
	manager, err := runtime.requireManager()
	if err != nil {
		return err
	}
	return manager.Drain()
}

// BeginDrainForTest performs the synchronous half of that drain (close
// admission, abort in-flight materializations) and returns the completion
// step, so a lifecycle listener can observe closed admission the way DSH's
// single-threaded `drain()` does before awaiting it outside the listener.
func BeginDrainForTest(runtime *Runtime) (func() error, error) {
	manager, err := runtime.requireManager()
	if err != nil {
		return nil, err
	}
	return manager.beginDrain(), nil
}
