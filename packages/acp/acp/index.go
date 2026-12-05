// Port of DSH packages/acp/acp/src/index.ts.
//
// Automation-only Agent Client Protocol server over JSON-RPC stdio.

package acp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	userapproval "github.com/zeokeel/zeokeel/packages/interaction/user-approval"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
	sessionpersistence "github.com/zeokeel/zeokeel/packages/session/session-persistence"
)

// defaultSessionListPageSize is DSH's default `session/list` page size.
const defaultSessionListPageSize = 100

// Config is the plugin config: the provider/model selection used for each
// ACP-created agent.
type Config struct {
	// Provider is the provider route for created agents ("" = the route's own
	// default).
	Provider string
	// Model is the model name for created agents ("" = the route's own default).
	Model string
	// SessionListPageSize is the maximum summaries returned by one session/list
	// page.
	SessionListPageSize int
}

// ConfigSchema is DSH `Config` (the runtime-only `stream` override is a Go
// plugin field instead).
var ConfigSchema = schemastery.Object(
	schemastery.Field("provider", schemastery.String()),
	schemastery.Field("model", schemastery.String()),
	schemastery.Field("sessionListPageSize",
		schemastery.Natural().Min(1).Default(defaultSessionListPageSize)),
)

// Hooks are the Go-only runtime wiring DSH takes from its config: the transport
// streams. A nil field uses the process stdio.
type Hooks struct {
	// Input is the JSON-RPC input; nil uses os.Stdin.
	Input io.Reader
	// Output is the JSON-RPC output; nil uses os.Stdout.
	Output io.Writer
}

// Plugin is the `@deepseek-ai/dsh-acp` Loader row (DSH plugin `name = 'acp'`).
type Plugin struct {
	// Hooks are the optional transport overrides.
	Hooks *Hooks
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "acp" }

// Inject is DSH `static inject = ['agents','llm','sessionPersistence','sessions']`.
// The `sessions` lookup is optional here because its only use (flush) goes
// through the persistence service in Go (see PARITY deviation 3).
func (*Plugin) Inject() []string { return []string{"agents", "llm", "sessionPersistence"} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// bridge is one mounted ACP connection.
type bridge struct {
	ctx          cordis.Context
	config       Config
	transport    *protocol.LineTransport
	sessions     map[session.SessionID]*AcpSession
	activating   map[session.SessionID]bool
	mu           sync.Mutex
	closed       bool
	imageEnabled bool
	disposers    []*cordis.Disposer
}

// Activate mounts the automation-only ACP server.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	pageSize := config.SessionListPageSize
	if pageSize == 0 {
		pageSize = defaultSessionListPageSize
	}
	if pageSize < 1 {
		return errors.New("acp: sessionListPageSize must be a positive safe integer")
	}
	config.SessionListPageSize = pageSize
	if _, ok := cordis.Get(ctx, sessionpersistence.Key); !ok {
		return errors.New("acp: the sessionPersistence service is required")
	}

	input := io.Reader(os.Stdin)
	output := io.Writer(os.Stdout)
	if p.Hooks != nil {
		if p.Hooks.Input != nil {
			input = p.Hooks.Input
		}
		if p.Hooks.Output != nil {
			output = p.Hooks.Output
		}
	}
	b := &bridge{
		ctx:        ctx,
		config:     config,
		transport:  protocol.NewLineTransport(input, output),
		sessions:   map[session.SessionID]*AcpSession{},
		activating: map[session.SessionID]bool{},
	}
	if err := b.subscribe(); err != nil {
		return err
	}
	b.installHandlers()
	if _, err := ctx.EffectLabeled("acp.connection", func() cordis.Effect {
		b.transport.Start()
		return cordis.Effect{func() {
			_ = b.quiesce()
			b.mu.Lock()
			disposers := b.disposers
			b.disposers = nil
			b.mu.Unlock()
			for index := len(disposers) - 1; index >= 0; index-- {
				disposers[index].Dispose()
			}
		}}
	}); err != nil {
		return err
	}
	return nil
}

// subscribe installs the runtime listeners the bridge projects.
func (b *bridge) subscribe() error {
	// session/event: project committed semantic updates.
	disposer, err := session.OnEvent(b.ctx, func(current *session.Session, event session.SessionEvent) {
		b.mu.Lock()
		record := b.sessions[current.ID()]
		b.mu.Unlock()
		if record != nil && record.OwnsSession(current) {
			record.OnSessionEvent(current, event)
		}
	})
	if err != nil {
		return err
	}
	b.disposers = append(b.disposers, disposer)

	// agent/inbox/claimed: correlate the accepted message with its turn.
	disposer, err = coreagent.OnInboxClaimed(b.ctx, func(payload coreagent.InboxClaimedPayload) error {
		if record := b.ownedRecord(payload.Agent); record != nil {
			record.OnInboxClaimed(payload.Message, payload.Turn)
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.disposers = append(b.disposers, disposer)

	// agent/error: correlate an interval failure with the active prompt.
	disposer, err = coreagent.OnError(b.ctx, func(payload coreagent.ErrorPayload) error {
		if record := b.ownedRecord(payload.Agent); record != nil {
			record.OnAgentError(payload.Error)
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.disposers = append(b.disposers, disposer)

	// agent/status: complete cancelled activity.
	disposer, err = coreagent.OnStatus(b.ctx, func(payload coreagent.StatusPayload) error {
		if record := b.ownedRecord(payload.Agent); record != nil {
			record.OnAgentStatus(payload.Status)
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.disposers = append(b.disposers, disposer)

	// llm/adapters-updated: re-project the model configuration options.
	disposer, err = b.ctx.On("llm/adapters-updated", func([]cordis.Value) cordis.EventResult {
		b.mu.Lock()
		records := make([]*AcpSession, 0, len(b.sessions))
		for _, record := range b.sessions {
			records = append(records, record)
		}
		b.mu.Unlock()
		for _, record := range records {
			record.TopologyChanged()
		}
		return cordis.Continue()
	})
	if err != nil {
		return err
	}
	b.disposers = append(b.disposers, disposer)

	// approval/request: offer one-shot permission choices only; never infer a
	// durable grant from an unknown client response.
	disposer, err = userapproval.OnRequest(b.ctx,
		func(c context.Context, request userapproval.ApprovalRequestEvent,
			next func() (userapproval.ApprovalOutcome, error)) (userapproval.ApprovalOutcome, error) {
			record := b.ownedRecord(request.Agent)
			if record == nil || request.CallID == "" {
				return next()
			}
			record.DrainUpdates()
			raw, err := b.transport.Request(b.lifetime(c), ClientMethodRequestPermission, map[string]any{
				"sessionId": string(record.Agent().Session().ID()),
				"toolCall":  map[string]any{"toolCallId": string(request.CallID)},
				"options": []any{
					map[string]any{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
					map[string]any{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"},
				},
			})
			if err != nil {
				return "", err
			}
			var response struct {
				Outcome struct {
					Outcome  string `json:"outcome"`
					OptionID string `json:"optionId"`
				} `json:"outcome"`
			}
			if err := json.Unmarshal(raw, &response); err != nil {
				return "", err
			}
			if response.Outcome.Outcome == "cancelled" {
				return userapproval.OutcomeCancelled, nil
			}
			if response.Outcome.OptionID == "allow-once" {
				return userapproval.OutcomeAllowedOnce, nil
			}
			return userapproval.OutcomeRejected, nil
		})
	if err != nil {
		return err
	}
	b.disposers = append(b.disposers, disposer)
	return nil
}

// lifetime composes the asker signal with the bridge lifetime.
func (b *bridge) lifetime(asker context.Context) context.Context {
	// The ACP connection itself is the lifetime: a closed connection closes the
	// transport, which fails pending requests.
	if asker == nil {
		return context.Background()
	}
	return asker
}

// ownedRecord returns the bridge-owned record for an agent, rejecting same-id
// impostors.
func (b *bridge) ownedRecord(candidate coreagent.Agent) *AcpSession {
	if candidate == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	record := b.sessions[candidate.Session().ID()]
	if record != nil && record.Owns(candidate) {
		return record
	}
	return nil
}

// assertOpen reports whether the bridge still accepts requests.
func (b *bridge) assertOpen() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return internalError("the ACP bridge has been disposed")
	}
	return nil
}

// quiesce disposes every owned session once.
func (b *bridge) quiesce() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	records := make([]*AcpSession, 0, len(b.sessions))
	for _, record := range b.sessions {
		records = append(records, record)
	}
	b.sessions = map[session.SessionID]*AcpSession{}
	b.mu.Unlock()
	failures := make([]error, 0, len(records))
	for _, record := range records {
		if err := record.Close("ACP bridge disposed"); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) == 1 {
		return failures[0]
	}
	if len(failures) > 1 {
		return errors.Join(failures...)
	}
	return nil
}

// agentOptions builds per-agent options from plugin config.
func (b *bridge) agentOptions() *coreagent.AgentOptions {
	options := &coreagent.AgentOptions{}
	if b.config.Provider != "" {
		options.Provider = b.config.Provider
	}
	if b.config.Model != "" {
		options.Model = b.config.Model
	}
	return options
}

// handleRequest dispatches one incoming ACP request.
func (b *bridge) handleRequest(method string, params json.RawMessage) (any, error) {
	switch method {
	case MethodInitialize:
		return b.initialize(params)
	case MethodAuthenticate:
		return map[string]any{}, nil
	case MethodSessionNew:
		return b.newSession(params)
	case MethodSessionList:
		return b.listSessions(params)
	case MethodSessionResume:
		return b.resumeSession(params)
	case MethodSessionClose:
		return b.closeSession(params)
	case MethodSessionSetConfg:
		return b.setSessionConfigOption(params)
	case MethodSessionPrompt:
		return b.prompt(params)
	default:
		return nil, invalidParams("unknown ACP method: " + method)
	}
}

// initialize answers the handshake.
func (b *bridge) initialize(params json.RawMessage) (any, error) {
	b.mu.Lock()
	enabled := supportsAcpImagePromptsLocked(b.ctx, b.config)
	b.imageEnabled = enabled
	b.mu.Unlock()
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"agentInfo":       map[string]any{"name": AgentName, "version": AgentVersion},
		"agentCapabilities": map[string]any{
			"mcpCapabilities":    map[string]any{"http": true},
			"promptCapabilities": map[string]any{"image": enabled, "audio": false, "embeddedContext": false},
			"sessionCapabilities": map[string]any{
				"close": map[string]any{}, "list": map[string]any{}, "resume": map[string]any{},
			},
		},
		"authMethods": []any{},
	}, nil
}

// supportsAcpImagePromptsLocked is SupportsACPImagePrompts without taking the
// bridge lock twice.
func supportsAcpImagePromptsLocked(ctx cordis.Context, config Config) bool {
	return SupportsACPImagePrompts(ctx, config.Provider, config.Model)
}

// newSession creates one ACP session.
func (b *bridge) newSession(params json.RawMessage) (any, error) {
	if err := b.assertOpen(); err != nil {
		return nil, err
	}
	var request newSessionRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, invalidParams("invalid session/new parameters")
	}
	if err := validateWorkspaceParams(request.Cwd, request.AdditionalDirectories); err != nil {
		return nil, err
	}
	sessionID := session.SessionID(newUUID())
	record, err := CreateAcpSession(b.ctx, CreateAcpSessionOptions{
		AcpSessionBuildOptions: AcpSessionBuildOptions{
			Cwd:          request.Cwd,
			McpServers:   request.McpServers,
			AgentOptions: b.agentOptions(),
			Signal:       context.Background(),
			Notify:       b.notify,
		},
		SessionID: sessionID,
	})
	if err != nil {
		var mcpError *AcpMcpConfigError
		if errors.As(err, &mcpError) {
			return nil, invalidParams(mcpError.Message)
		}
		return nil, internalError(err.Error())
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = record.Close("connection closed during session/new")
		return nil, internalError("connection closed during session/new")
	}
	b.sessions[sessionID] = record
	b.mu.Unlock()
	configOptions, err := record.ConfigOptions(context.Background())
	if err != nil {
		b.mu.Lock()
		delete(b.sessions, sessionID)
		b.mu.Unlock()
		_ = record.Close("session/new activation failed")
		return nil, internalError(err.Error())
	}
	return map[string]any{"sessionId": string(sessionID), "configOptions": configOptions}, nil
}

// resumeSession restores a persisted session.
func (b *bridge) resumeSession(params json.RawMessage) (any, error) {
	if err := b.assertOpen(); err != nil {
		return nil, err
	}
	var request resumeSessionRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, invalidParams("invalid session/resume parameters")
	}
	if err := validateWorkspaceParams(request.Cwd, request.AdditionalDirectories); err != nil {
		return nil, err
	}
	sessionID := session.SessionID(request.SessionID)
	b.mu.Lock()
	if _, exists := b.sessions[sessionID]; exists || b.activating[sessionID] {
		b.mu.Unlock()
		return nil, invalidParams("session is already active: " + request.SessionID)
	}
	if registry, ok := cordis.Get(b.ctx, coreagent.Key); ok && registry != nil {
		if _, live := registry.Get(sessionID); live {
			b.mu.Unlock()
			return nil, invalidParams("session is already active: " + request.SessionID)
		}
	}
	b.activating[sessionID] = true
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.activating, sessionID)
		b.mu.Unlock()
	}()

	persistence, _ := cordis.Get(b.ctx, sessionpersistence.Key)
	if persistence != nil {
		snapshot, err := persistence.Stat(context.Background(), sessionID)
		if err != nil || snapshot == nil || snapshot.Header.Origin == session.OriginSubagent {
			return nil, invalidParams("session is not resumable: " + request.SessionID)
		}
		if !sameDirectory(snapshot.Header.Cwd, request.Cwd) {
			return nil, invalidParams("session cwd does not match: " + request.Cwd)
		}
	}
	record, err := ResumeAcpSession(b.ctx, ResumeAcpSessionOptions{
		AcpSessionBuildOptions: AcpSessionBuildOptions{
			Cwd: request.Cwd, McpServers: request.McpServers, AgentOptions: b.agentOptions(),
			Signal: context.Background(), Notify: b.notify,
		},
		SessionID: sessionID,
	})
	if err != nil {
		var mcpError *AcpMcpConfigError
		if errors.As(err, &mcpError) {
			return nil, invalidParams(mcpError.Message)
		}
		return nil, internalError(err.Error())
	}
	if !sameDirectory(record.Agent().Session().Header().Cwd, request.Cwd) {
		_ = record.Close("session/resume cwd mismatch")
		return nil, invalidParams("session cwd does not match: " + request.Cwd)
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = record.Close("connection closed during session/resume")
		return nil, internalError("connection closed during session/resume")
	}
	b.sessions[sessionID] = record
	b.mu.Unlock()
	configOptions, err := record.ConfigOptions(context.Background())
	if err != nil {
		b.mu.Lock()
		delete(b.sessions, sessionID)
		b.mu.Unlock()
		_ = record.Close("session/resume option discovery failed")
		return nil, internalError(err.Error())
	}
	return map[string]any{"configOptions": configOptions}, nil
}

// listSessions pages the persisted sessions not currently active.
func (b *bridge) listSessions(params json.RawMessage) (any, error) {
	if err := b.assertOpen(); err != nil {
		return nil, err
	}
	var request listSessionsRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, invalidParams("invalid session/list parameters")
	}
	if request.Cwd != nil && *request.Cwd != "" && !filepath.IsAbs(*request.Cwd) {
		return nil, invalidParams("cwd must be an absolute path: " + *request.Cwd)
	}
	cursor, err := decodeSessionListCursor(request.Cursor)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	persistence, _ := cordis.Get(b.ctx, sessionpersistence.Key)
	if persistence == nil {
		return nil, internalError("session persistence is unavailable")
	}
	listed, err := persistence.List(context.Background())
	if err != nil {
		return nil, internalError(err.Error())
	}
	type entry struct {
		sessionID string
		cwd       string
		createdAt int64
	}
	entries := make([]entry, 0, len(listed))
	for _, snapshot := range listed {
		header := snapshot.Header
		b.mu.Lock()
		active := b.sessions[header.ID] != nil || b.activating[header.ID]
		b.mu.Unlock()
		if active || header.Origin == session.OriginSubagent || header.Cwd == "" || !filepath.IsAbs(header.Cwd) {
			continue
		}
		if request.Cwd != nil && *request.Cwd != "" && !sameDirectory(header.Cwd, *request.Cwd) {
			continue
		}
		entries = append(entries, entry{sessionID: string(header.ID), cwd: header.Cwd, createdAt: header.CreatedAt})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].createdAt != entries[j].createdAt {
			return entries[i].createdAt > entries[j].createdAt
		}
		return strings.Compare(entries[i].sessionID, entries[j].sessionID) < 0
	})
	remaining := entries
	if cursor != nil {
		filtered := make([]entry, 0, len(entries))
		for _, item := range entries {
			if isAfterSessionListCursor(item.createdAt, item.sessionID, *cursor) {
				filtered = append(filtered, item)
			}
		}
		remaining = filtered
	}
	page := remaining
	if len(page) > b.config.SessionListPageSize {
		page = page[:b.config.SessionListPageSize]
	}
	sessions := make([]map[string]any, 0, len(page))
	for _, item := range page {
		sessions = append(sessions, map[string]any{"sessionId": item.sessionID, "cwd": item.cwd})
	}
	response := map[string]any{"sessions": sessions}
	if len(remaining) > len(page) && len(page) > 0 {
		last := page[len(page)-1]
		response["nextCursor"] = encodeSessionListCursor(last.createdAt, last.sessionID)
	}
	return response, nil
}

// setSessionConfigOption applies one standard configuration option.
func (b *bridge) setSessionConfigOption(params json.RawMessage) (any, error) {
	if err := b.assertOpen(); err != nil {
		return nil, err
	}
	var request setConfigOptionRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, invalidParams("invalid session/set_config_option parameters")
	}
	record, err := b.requireSession(request.SessionID)
	if err != nil {
		return nil, err
	}
	options, err := record.SetConfig(request.ConfigID, request.Value, context.Background())
	if err != nil {
		var configError *AcpModelConfigError
		if errors.As(err, &configError) {
			return nil, invalidParams(configError.Message)
		}
		return nil, internalError(err.Error())
	}
	return map[string]any{"configOptions": options}, nil
}

// closeSession closes one session.
func (b *bridge) closeSession(params json.RawMessage) (any, error) {
	if err := b.assertOpen(); err != nil {
		return nil, err
	}
	var request closeSessionRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, invalidParams("invalid session/close parameters")
	}
	record, err := b.requireSession(request.SessionID)
	if err != nil {
		return nil, err
	}
	closeErr := record.Close("ACP session closed")
	b.mu.Lock()
	if b.sessions[record.Agent().Session().ID()] == record {
		delete(b.sessions, record.Agent().Session().ID())
	}
	b.mu.Unlock()
	if closeErr != nil {
		return nil, internalError("session close failed: " + closeErr.Error())
	}
	return map[string]any{}, nil
}

// prompt runs one prompt turn.
func (b *bridge) prompt(params json.RawMessage) (any, error) {
	if err := b.assertOpen(); err != nil {
		return nil, err
	}
	var request PromptRequest
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, invalidParams("invalid session/prompt parameters")
	}
	record, err := b.requireSession(request.SessionID)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	imageEnabled := b.imageEnabled
	b.mu.Unlock()
	return record.Prompt(request, imageEnabled, context.Background())
}

// cancel cancels the active prompt turn.
func (b *bridge) cancel(params json.RawMessage) error {
	var request struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil
	}
	b.mu.Lock()
	record := b.sessions[session.SessionID(request.SessionID)]
	b.mu.Unlock()
	if record != nil {
		record.Cancel()
	}
	return nil
}

// requireSession resolves one active record.
func (b *bridge) requireSession(sessionID string) (*AcpSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record := b.sessions[session.SessionID(sessionID)]
	if record == nil {
		return nil, invalidParams("unknown session: " + sessionID)
	}
	return record, nil
}

// notify sends one ordered protocol update while containing transport-only
// failure.
func (b *bridge) notify(update SessionNotification) error {
	raw, err := json.Marshal(update)
	if err != nil {
		return err
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return err
	}
	b.transport.Notify(ClientMethodSessionUpdate, payload)
	return nil
}

// installHandlers installs the transport request and notification handlers.
func (b *bridge) installHandlers() {
	b.transport.OnRequest(func(method string, params json.RawMessage) (any, error) {
		result, err := b.handleRequest(method, params)
		if err != nil {
			return nil, err
		}
		return result, nil
	})
	b.transport.OnNotification(func(method string, params json.RawMessage) {
		if method == MethodSessionCancel {
			_ = b.cancel(params)
		}
	})
}

// Wire request shapes.
type newSessionRequest struct {
	Cwd                   string      `json:"cwd"`
	McpServers            []MCPServer `json:"mcpServers"`
	AdditionalDirectories []string    `json:"additionalDirectories"`
}

type resumeSessionRequest struct {
	SessionID             string      `json:"sessionId"`
	Cwd                   string      `json:"cwd"`
	McpServers            []MCPServer `json:"mcpServers"`
	AdditionalDirectories []string    `json:"additionalDirectories"`
}

type listSessionsRequest struct {
	Cwd    *string `json:"cwd"`
	Cursor *string `json:"cursor"`
}

type closeSessionRequest struct {
	SessionID string `json:"sessionId"`
}

type setConfigOptionRequest struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     any    `json:"value"`
}

// validateWorkspaceParams rejects workspace features outside the automation
// contract.
func validateWorkspaceParams(cwd string, additionalDirectories []string) error {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return invalidParams("cwd must be an absolute path: " + cwd)
	}
	if len(additionalDirectories) > 0 {
		return invalidParams("additionalDirectories is not supported")
	}
	return nil
}

// sessionListCursor is the opaque keyset cursor.
type sessionListCursor struct {
	createdAt int64
	sessionID string
}

// decodeSessionListCursor decodes an opaque keyset cursor without assigning
// meaning to client metadata.
func decodeSessionListCursor(value *string) (*sessionListCursor, error) {
	if value == nil || *value == "" {
		return nil, nil
	}
	invalid := errors.New("session/list cursor is invalid")
	raw := *value
	for _, character := range raw {
		if !(character >= 'A' && character <= 'Z') && !(character >= 'a' && character <= 'z') &&
			!(character >= '0' && character <= '9') && character != '_' && character != '-' {
			return nil, invalid
		}
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, invalid
	}
	var fields []json.RawMessage
	if err := json.Unmarshal(decoded, &fields); err != nil || len(fields) != 2 {
		return nil, invalid
	}
	var createdAt int64
	var sessionID string
	if json.Unmarshal(fields[0], &createdAt) != nil || createdAt < 0 {
		return nil, invalid
	}
	if json.Unmarshal(fields[1], &sessionID) != nil || sessionID == "" {
		return nil, invalid
	}
	canonical, err := json.Marshal([]any{createdAt, sessionID})
	if err != nil {
		return nil, invalid
	}
	if base64.RawURLEncoding.EncodeToString(canonical) != raw {
		return nil, errors.New("session/list cursor is invalid")
	}
	return &sessionListCursor{createdAt: createdAt, sessionID: sessionID}, nil
}

// encodeSessionListCursor encodes the last returned ordering key.
func encodeSessionListCursor(createdAt int64, sessionID string) string {
	encoded, err := json.Marshal([]any{createdAt, sessionID})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(encoded)
}

// isAfterSessionListCursor tests whether an entry follows the cursor in
// newest-first list order.
func isAfterSessionListCursor(createdAt int64, sessionID string, cursor sessionListCursor) bool {
	return createdAt < cursor.createdAt ||
		(createdAt == cursor.createdAt && strings.Compare(sessionID, cursor.sessionID) > 0)
}

// newUUID mints DSH's randomUUID-equivalent identity.
func newUUID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	buffer[6] = (buffer[6] & 0x0f) | 0x40
	buffer[8] = (buffer[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(buffer)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}
