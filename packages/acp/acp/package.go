// Package acp is the Go port of DSH packages/acp/acp (@deepseek-ai/dsh-acp): the
// automation-only Agent Client Protocol server that exposes persistent harness
// sessions to trusted programmatic clients over JSON-RPC stdio.
//
// The bridge carries standard configuration, MCP mounts, prompt content,
// committed semantic updates, cancellation, and one-shot permission decisions;
// presentation and human-interaction features stay with the harness UI modules.
package acp

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
)

// PackageName is the DSH package.json name this Go package ports; it is also the
// Loader row name.
const PackageName = "@deepseek-ai/dsh-acp"

func init() {
	registry.Register(PackageName, func() cordis.Plugin { return &Plugin{} })
}

// ProtocolVersion is the ACP protocol version this agent serves (the
// @agentclientprotocol/sdk PROTOCOL_VERSION constant).
const ProtocolVersion = 1

// Agent identity reported to clients.
const (
	// AgentName is the wire identity of this ACP agent (`agentInfo.name`).
	AgentName = "deepseek-harness-acp"
	// AgentVersion is the reported implementation version.
	AgentVersion = "0.0.1"
)

// ACP method names (`AGENT_METHODS` in @agentclientprotocol/sdk).
const (
	MethodInitialize      = "initialize"
	MethodAuthenticate    = "authenticate"
	MethodSessionNew      = "session/new"
	MethodSessionList     = "session/list"
	MethodSessionResume   = "session/resume"
	MethodSessionClose    = "session/close"
	MethodSessionSetConfg = "session/set_config_option"
	MethodSessionPrompt   = "session/prompt"
	MethodSessionCancel   = "session/cancel"
)

// ACP client (server-to-client) method names (`CLIENT_METHODS`).
const (
	ClientMethodRequestPermission = "session/request_permission"
	ClientMethodSessionUpdate     = "session/update"
)

// JSON-RPC error codes used by ACP (RequestError).
const (
	codeInvalidParams = -32602
	codeInternalError = -32603
)

// StopReason is ACP's terminal reason vocabulary.
type StopReason = string

// ACP stop reasons.
const (
	StopEndTurn   StopReason = "end_turn"
	StopMaxTokens StopReason = "max_tokens"
	StopCancelled StopReason = "cancelled"
)
