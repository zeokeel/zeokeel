// Port of DSH packages/experimental/webhook/src/session.ts.
//
// Workspace-backed Session creation for one settled webhook rule result.

package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/packages/util/crypto"
)

// TypeError is the JavaScript TypeError DSH throws for a malformed rule
// result (same shape as the credentials port's TypeError).
type TypeError struct{ Message string }

func (e *TypeError) Error() string { return e.Message }

func typeErrorf(format string, arguments ...any) error {
	return &TypeError{Message: fmt.Sprintf(format, arguments...)}
}

// resolvedWebhookSessionRequest are the detached values the creation
// transaction keeps across asynchronous preflight.
type resolvedWebhookSessionRequest struct {
	workspacePath    string
	title            string
	prompt           string
	agentPreset      string
	permissionPreset string
	agentOptions     agent.AgentOptions
}

// recordOf converts one same-process rule result into the untyped record DSH's
// resolveRequest validates: a JSON object. A nil, array, or scalar value is not
// a record.
func recordOf(input any) (map[string]any, bool) {
	switch typed := input.(type) {
	case nil:
		return nil, false
	case map[string]any:
		return typed, true
	case *sf.Object:
		if typed == nil {
			return nil, false
		}
		encoded, err := json.Marshal(typed)
		if err != nil {
			return nil, false
		}
		var record map[string]any
		if err := json.Unmarshal(encoded, &record); err != nil {
			return nil, false
		}
		return record, record != nil
	case []any:
		return nil, false
	}
	// A typed request value (recommended API): detach through JSON exactly as
	// DSH snapshots a same-process result before crossing awaits.
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, false
	}
	var record map[string]any
	if err := json.Unmarshal(encoded, &record); err != nil {
		return nil, false
	}
	return record, record != nil
}

// requiredString requires one non-empty string field from an untyped rule
// result.
func requiredString(record map[string]any, field string) (string, error) {
	value, ok := record[field].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return "", typeErrorf("webhook Session request %s must be a non-empty string", field)
	}
	return value, nil
}

// resolveRequest snapshots and validates a same-process rule result before
// crossing awaits.
func resolveRequest(ctx cordis.Context, deps Deps, input any) (resolvedWebhookSessionRequest, error) {
	record, ok := recordOf(input)
	if !ok {
		return resolvedWebhookSessionRequest{}, typeErrorf("webhook rule result must be null or a Session request object")
	}
	workspacePath, err := requiredString(record, "workspacePath")
	if err != nil {
		return resolvedWebhookSessionRequest{}, err
	}
	if !filepath.IsAbs(workspacePath) {
		return resolvedWebhookSessionRequest{}, typeErrorf("webhook Session request workspacePath must be absolute, got %s", jsonQuote(workspacePath))
	}
	title, err := requiredString(record, "title")
	if err != nil {
		return resolvedWebhookSessionRequest{}, err
	}
	prompt, err := requiredString(record, "prompt")
	if err != nil {
		return resolvedWebhookSessionRequest{}, err
	}
	agentPreset, err := requiredString(record, "agentPreset")
	if err != nil {
		return resolvedWebhookSessionRequest{}, err
	}
	permissionPreset, err := requiredString(record, "permissionPreset")
	if err != nil {
		return resolvedWebhookSessionRequest{}, err
	}
	model, hasModel := record["model"]
	if hasModel {
		if model == nil {
			return resolvedWebhookSessionRequest{}, typeErrorf("webhook Session request model must be an object")
		}
		if _, isObject := model.(map[string]any); !isObject {
			return resolvedWebhookSessionRequest{}, typeErrorf("webhook Session request model must be an object")
		}
	}
	var agentOptions agent.AgentOptions
	if !hasModel {
		selection := deps.AgentDefaultModel.CurrentSelection()
		agentOptions = agent.AgentOptions{
			Provider:        selection.Provider,
			Model:           selection.Model,
			ReasoningEffort: selection.ReasoningEffort,
		}
	} else {
		modelRecord := model.(map[string]any)
		provider, err := requiredString(modelRecord, "provider")
		if err != nil {
			return resolvedWebhookSessionRequest{}, err
		}
		modelID, err := requiredString(modelRecord, "model")
		if err != nil {
			return resolvedWebhookSessionRequest{}, err
		}
		agentOptions = agent.AgentOptions{Provider: provider, Model: modelID}
		if raw, present := modelRecord["maxTokens"]; present {
			maxTokens, ok := safeInteger(raw)
			if !ok || maxTokens <= 0 {
				return resolvedWebhookSessionRequest{}, typeErrorf("webhook Session request model.maxTokens must be a positive safe integer")
			}
			agentOptions.MaxTokens = &maxTokens
		}
	}
	return resolvedWebhookSessionRequest{
		workspacePath: workspacePath, title: title, prompt: prompt,
		agentPreset: agentPreset, permissionPreset: permissionPreset, agentOptions: agentOptions,
	}, nil
}

// safeInteger reads a JavaScript safe integer (a JSON number with no fraction
// and an exact integer representation).
func safeInteger(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok {
		switch typed := value.(type) {
		case int:
			number = float64(typed)
		case int64:
			number = float64(typed)
		default:
			return 0, false
		}
	}
	if math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
		return 0, false
	}
	if math.Abs(number) > 1<<53-1 {
		return 0, false
	}
	return int(number), true
}

// jsonQuote is JavaScript's JSON.stringify for a string (no HTML escaping).
func jsonQuote(value string) string {
	var buffer strings.Builder
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `"` + value + `"`
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// reportRollbackFailure logs a rollback failure without replacing the
// operation's original failure.
func reportRollbackFailure(ctx cordis.Context, subject string, err error) {
	ctx.Logger().Warn(fmt.Sprintf("webhook: %s rollback failed: %s", subject, llm.ErrorChain(err)), nil)
}

// CreateWebhookSession creates, attaches, titles, configures, and prompts one
// ordinary root Session. Successful prompt admission ends webhook ownership of
// the operation; the Agent remains lifecycle-owned by ctx and follows normal
// Session behavior.
//
// request is the settled same-process rule result: a *WebhookSessionRequest (or
// any JSON object with those fields), which DSH validates as untyped `unknown`.
func CreateWebhookSession(
	ctx cordis.Context,
	deps Deps,
	delivery VerifiedWebhookDelivery,
	ruleID WebhookRuleID,
	request any,
	signal context.Context,
) error {
	resolved, err := resolveRequest(ctx, deps, request)
	if err != nil {
		return err
	}
	if signal == nil {
		signal = context.Background()
	}
	if _, err := deps.PermissionPresets.Resolve(resolved.permissionPreset); err != nil {
		return err
	}
	preset, err := deps.AgentPresets.Resolve(resolved.agentPreset)
	if err != nil {
		return err
	}
	lease, err := deps.AgentPresets.AcquireScope(preset.ID)
	if err != nil {
		return err
	}
	defer func() { _ = lease.Dispose() }()
	if cause := context.Cause(signal); cause != nil {
		return cause
	}

	created, err := deps.WorkspaceRegistry.Create(resolved.workspacePath, "")
	if err != nil {
		return err
	}
	if cause := context.Cause(signal); cause != nil {
		return cause
	}
	sessionID := session.SessionID("webhook-" + crypto.RandomUUID())
	handle, err := deps.Agents.CreateAgent(ctx, agent.CreateAgentOptions{
		SessionID:    sessionID,
		Signal:       signal,
		Meta:         &agent.CreateAgentMeta{Cwd: created.Path(), AgentPreset: preset.ID},
		AgentOptions: &resolved.agentOptions,
		Setup: func(agentCtx cordis.Context, _ agent.Agent) (agent.AgentSetupCommit, error) {
			if _, err := deps.AgentPresets.Mount(agentCtx, preset.ID); err != nil {
				return nil, err
			}
			return nil, nil
		},
	})
	if err != nil {
		return err
	}

	attached := false
	rollback := func(cause error) error {
		if attached {
			if detachErr := created.DetachSession(sessionID); detachErr != nil {
				reportRollbackFailure(ctx, fmt.Sprintf("Workspace detach for Session %q", string(sessionID)), detachErr)
			}
		}
		if disposeErr := handle.Dispose(); disposeErr != nil {
			reportRollbackFailure(ctx, fmt.Sprintf("Agent disposal for Session %q", string(sessionID)), disposeErr)
		}
		return cause
	}

	if cause := context.Cause(signal); cause != nil {
		return rollback(cause)
	}
	if err := created.AttachSession(sessionID); err != nil {
		return rollback(err)
	}
	attached = true
	if cause := context.Cause(signal); cause != nil {
		return rollback(cause)
	}
	if err := deps.PermissionPresets.Set(handle.Session(), resolved.permissionPreset); err != nil {
		return rollback(err)
	}
	if _, err := deps.SessionTitle.Rename(handle.Session(), resolved.title); err != nil {
		return rollback(err)
	}
	message := llm.CreateUserMessage(
		[]llm.ContentBlock{llm.TextBlock(resolved.prompt)},
		webhookSource(delivery, ruleID),
	)
	if err := handle.Followup(message); err != nil {
		return rollback(err)
	}
	return nil
}
