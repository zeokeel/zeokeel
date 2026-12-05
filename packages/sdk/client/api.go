// Port of DSH packages/sdk/client/src/api.ts.
//
// High-level run API over Client: route text to prompts or native commands and
// collect prompt activity for text and image input.

package sdkclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/sdk/protocol"
)

// Harness is a reusable SDK for running DeepSeek Harness agent turns in a
// runtime subprocess. The subprocess starts lazily on first use and stays owned
// by this instance until Close.
type Harness struct {
	// mu guards the lazily replaced client and the memoized handshake, which
	// concurrent Session runs on one Harness reach from several goroutines (DSH
	// has a single event loop; Go has no such serialization).
	mu        sync.Mutex
	client    *Client
	newClient func() *Client
	cwd       string
	provider  string
	model     string
	effort    llm.ReasoningEffortID
	maxTokens *int
	approval  *bool
	started   *harnessStart
	closed    bool
	// closeClient replaces the failed client's own teardown so a test can force
	// the cleanup half of a failed handshake (DSH stubs
	// `HarnessClient.prototype.close` for the same case). Nil in production.
	closeClient func(*Client) error
}

// harnessStart is one handshake attempt shared by every waiter: the attempt's
// outcome is published before its channel closes, so a later retry cannot clear
// the error a waiter is about to read.
type harnessStart struct {
	done chan struct{}
	err  error
}

// NewHarness builds the high-level API from public options.
func NewHarness(options HarnessOptions) (*Harness, error) {
	cwd := options.Cwd
	if cwd == "" {
		cwd = options.ProcessCwd
	}
	if cwd == "" {
		cwd = processCwd()
	}
	absolute, err := filepath.Abs(cwd)
	if err != nil {
		return nil, err
	}
	harness := &Harness{
		newClient: func() *Client { return NewClient(options.Options) },
		cwd:       absolute,
		provider:  options.Provider,
		model:     options.Model,
		effort:    options.ReasoningEffort,
		maxTokens: options.MaxTokens,
		approval:  options.ApprovalRequests,
	}
	if harness.provider == "" {
		harness.provider = "deepseek-official"
	}
	if harness.model == "" {
		harness.model = "deepseek-v4-flash"
	}
	harness.client = harness.newClient()
	return harness, nil
}

// NewHarnessWithRuntime builds the API over an explicit runtime specification
// (DSH's package-local fake-runtime constructor).
func NewHarnessWithRuntime(runtimeOptions RuntimeProcessOptions, options HarnessOptions) (*Harness, error) {
	if options.ProcessCwd == "" {
		options.ProcessCwd = runtimeOptions.Cwd
	}
	harness, err := NewHarness(options)
	if err != nil {
		return nil, err
	}
	harness.newClient = func() *Client { return NewClientWithRuntime(options.Options, runtimeOptions) }
	harness.client = harness.newClient()
	return harness, nil
}

// Client is the underlying JSON-RPC client (exposed for low-level access).
func (h *Harness) Client() *Client { return h.currentClient() }

// Start starts the subprocess and performs the `initialize` handshake once. On
// failure, successful cleanup reaps the runtime and installs a fresh client
// (Client.Close is permanent), so a later call retries with a new subprocess
// unless Close already ended this harness. If cleanup also fails the returned
// error joins both causes and retains the failed client rather than spawning
// alongside a process whose exit was not proved.
func (h *Harness) Start() error {
	h.mu.Lock()
	attempt := h.started
	if attempt != nil {
		h.mu.Unlock()
		<-attempt.done
		return attempt.err
	}
	attempt = &harnessStart{done: make(chan struct{})}
	h.started = attempt
	client := h.client
	h.mu.Unlock()

	go func() {
		err := h.handshake(client)
		if err == nil {
			close(attempt.done)
			return
		}
		cleanup := client.Close
		if h.closeClient != nil {
			cleanup = func() error { return h.closeClient(client) }
		}
		cleanupErr := cleanup()
		h.mu.Lock()
		if cleanupErr != nil {
			attempt.err = errors.Join(err, cleanupErr)
		} else {
			if !h.closed {
				h.client = h.newClient()
			}
			attempt.err = err
		}
		h.mu.Unlock()
		close(attempt.done)
	}()

	<-attempt.done
	// A failed handshake retries on the next call (DSH clears the memoized
	// promise); a closed harness does not.
	h.mu.Lock()
	if attempt.err != nil && !h.closed && h.started == attempt {
		h.started = nil
	}
	h.mu.Unlock()
	return attempt.err
}

// handshake starts one client and performs the process-wide initialize.
func (h *Harness) handshake(client *Client) error {
	if err := client.Start(); err != nil {
		return err
	}
	params := protocol.InitializeParams{CWD: h.cwd, Provider: h.provider, Model: h.model}
	if h.effort != "" {
		params.ReasoningEffort = h.effort
	}
	if h.maxTokens != nil {
		params.MaxTokens = h.maxTokens
	}
	if h.approval != nil {
		params.ApprovalRequests = h.approval
	}
	_, err := client.Initialize(params)
	return err
}

// currentClient returns the client owning the runtime right now.
func (h *Harness) currentClient() *Client {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.client
}

// Session opens a session handle (no wire traffic; the runtime creates the
// session on its first prompt or working-directory operation).
func (h *Harness) Session(sessionID string) *Session {
	if sessionID == "" {
		sessionID = "session-" + randomHex(16)
	}
	return &Session{harness: h, id: sessionID}
}

// ResumeSession starts the runtime and restores a persisted session without
// sending input.
func (h *Harness) ResumeSession(sessionID string, permissionMode string) (*Session, error) {
	if err := h.Start(); err != nil {
		return nil, err
	}
	if err := h.currentClient().ResumeSession(sessionID, permissionMode); err != nil {
		return nil, err
	}
	return &Session{harness: h, id: sessionID}, nil
}

// Run runs text or content blocks on a fresh or named Session through native
// input routing.
func (h *Harness) Run(input any, options *RunOptions) (*RunResult, error) {
	sessionID := ""
	if options != nil {
		sessionID = options.SessionID
	}
	return h.Session(sessionID).Run(input, options)
}

// Close shuts down and reaps the runtime subprocess. Idempotent and terminal.
func (h *Harness) Close() error {
	h.mu.Lock()
	h.closed = true
	client := h.client
	h.mu.Unlock()
	return client.Close()
}

// Session is one SDK session: a stable id plus owned activity intervals.
type Session struct {
	harness *Harness
	id      string
}

// ID is the wire session id this handle runs on.
func (s *Session) ID() string { return s.id }

// GetWorkingDirectory reads the effective directory and recovers a missing
// directory to the Session origin.
func (s *Session) GetWorkingDirectory() (string, error) {
	if err := s.harness.Start(); err != nil {
		return "", err
	}
	return s.harness.client.GetWorkingDirectory(s.id)
}

// SetWorkingDirectory changes the effective directory without moving existing
// processes; the workspace-write boundary follows it.
func (s *Session) SetWorkingDirectory(path string) (string, error) {
	if err := s.harness.Start(); err != nil {
		return "", err
	}
	return s.harness.client.SetWorkingDirectory(s.id, path)
}

// Run runs text or content blocks through native prompt-or-command routing.
func (s *Session) Run(input any, options *RunOptions) (*RunResult, error) {
	if err := s.harness.Start(); err != nil {
		return nil, err
	}
	client := s.harness.currentClient()
	subscription := client.SubscribeSessionTree(s.id)
	defer subscription.Close()
	timeZone := ""
	var observer func(Notification)
	if options != nil {
		timeZone = options.TimeZone
		observer = options.OnNotification
	}
	response, err := queryInput(client, s.id, input, timeZone)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	if response.Kind == protocol.QueryKindCommand {
		activity := newRunActivity(s.id, "", string(response.Execution.CommandID))
		for {
			notification, err := subscription.Next(ctx)
			if err != nil {
				return nil, err
			}
			params := decodeParamsObject(notification.Params)
			if notification.Method == protocol.NotificationSessionQueryCompleted {
				sessionID, _ := params["sessionId"].(string)
				if sessionID != s.id {
					if _, err := activity.record(notification, observer); err != nil {
						return nil, err
					}
					continue
				}
				commandID, _ := params["commandId"].(string)
				if commandID == "" {
					return nil, &SdkProtocolError{Message: "Invalid session.query.completed command identity"}
				}
				if commandID != string(response.Execution.CommandID) {
					continue
				}
				finalResponse, responseOK := params["finalResponse"].(string)
				finishReason, reasonOK := params["finishReason"].(string)
				if !responseOK || !reasonOK || finishReason == "" {
					return nil, &SdkProtocolError{Message: "Invalid session.query.completed result"}
				}
				// Failure completion can precede handler settlement; its
				// lifecycle is queued before the RPC response.
				for !activity.commandDone {
					queued, ok := subscription.TryNext()
					if !ok {
						break
					}
					if _, err := activity.record(queued, observer); err != nil {
						return nil, err
					}
				}
				return activity.result(&completion{finalResponse: finalResponse, finishReason: finishReason})
			}
			if _, err := activity.record(notification, observer); err != nil {
				return nil, err
			}
		}
	}
	activity := newRunActivity(s.id, response.MessageID, "")
	for {
		notification, err := subscription.Next(ctx)
		if err != nil {
			return nil, err
		}
		entered, err := activity.record(notification, observer)
		if err != nil {
			return nil, err
		}
		if !entered {
			continue
		}
		if notification.Method == protocol.NotificationSessionStatus {
			params := decodeParamsObject(notification.Params)
			if params["sessionId"] == s.id && params["status"] == protocol.SessionStatusIdle {
				break
			}
		}
	}
	return activity.result(nil)
}

type completion struct {
	finalResponse string
	finishReason  string
}

// runActivity collects one input's root events and Session-tree notifications
// from its admission.
type runActivity struct {
	sessionID   string
	messageID   string
	commandID   string
	commandDone bool
	received    bool
	events      []session.SessionEvent
	notifs      []Notification
}

func newRunActivity(sessionID, messageID, commandID string) *runActivity {
	return &runActivity{sessionID: sessionID, messageID: messageID, commandID: commandID}
}

// record ignores pre-receipt traffic and validates root events before invoking
// the observer. It reports whether the notification entered the activity and
// turns a failing observer into an error: DSH's throwing `onNotification`
// rejects the run, and Go's observer panics instead of throwing.
func (a *runActivity) record(notification Notification, observer func(Notification)) (bool, error) {
	if notification.Method == protocol.NotificationSessionQueryCompleted {
		return false, nil
	}
	params := decodeParamsObject(notification.Params)
	if !a.received {
		if notification.Method != protocol.NotificationSessionEvent ||
			params["sessionId"] != a.sessionID {
			return false, nil
		}
		eventRaw, ok := params["event"]
		if !ok || !a.matchesReceipt(eventRaw) {
			return false, nil
		}
		a.received = true
	}
	var event *session.SessionEvent
	if notification.Method == protocol.NotificationSessionEvent && params["sessionId"] == a.sessionID {
		encoded, err := json.Marshal(params["event"])
		if err != nil {
			return false, &SdkProtocolError{Message: "session.event carried no event envelope"}
		}
		// DSH validates every root event of the interval and rejects the run on a
		// malformed consumed field; swallowing it here would fold a corrupt log.
		decoded, err := validatedSessionEvent(encoded)
		if err != nil {
			return false, err
		}
		event = &decoded
	}
	if event != nil && event.Type == commands.EventCommandDone && a.commandID != "" {
		var data commands.CommandDoneData
		if event.DecodeData(&data) == nil && string(data.CommandID) == a.commandID {
			a.commandDone = true
		}
	}
	a.notifs = append(a.notifs, notification)
	if observer != nil {
		if err := invokeObserver(observer, notification); err != nil {
			return false, err
		}
	}
	if event != nil {
		a.events = append(a.events, *event)
	}
	return true, nil
}

// invokeObserver calls the observer, converting a panic into the run error
// DSH gets from a throwing callback.
func invokeObserver(observer func(Notification), notification Notification) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if failure, ok := recovered.(error); ok {
				err = failure
				return
			}
			err = fmt.Errorf("%v", recovered)
		}
	}()
	observer(notification)
	return nil
}

func (a *runActivity) matchesReceipt(eventRaw any) bool {
	encoded, err := json.Marshal(eventRaw)
	if err != nil {
		return false
	}
	var probe struct {
		Type json.RawMessage `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(encoded, &probe) != nil {
		return false
	}
	var eventType string
	if json.Unmarshal(probe.Type, &eventType) != nil {
		return false
	}
	if a.messageID != "" {
		return isInboxReceipt(eventType, probe.Data, a.messageID)
	}
	var data struct {
		CommandID string `json:"commandId"`
	}
	if eventType != commands.EventCommandRun || json.Unmarshal(probe.Data, &data) != nil {
		return false
	}
	return data.CommandID == a.commandID
}

// result builds the RunResult, checking the command lifecycle pairing.
func (a *runActivity) result(completed *completion) (*RunResult, error) {
	if completed != nil && !a.commandDone {
		return nil, &SdkProtocolError{Message: "Command completion is missing matching lifecycle events"}
	}
	var finishReason *string
	if completed != nil {
		value := completed.finishReason
		finishReason = &value
	} else {
		for index := len(a.events) - 1; index >= 0; index-- {
			event := a.events[index]
			if event.Type != session.EventTurnEnd {
				continue
			}
			var data session.TurnEndData
			if event.DecodeData(&data) == nil {
				value := data.Reason.Kind
				finishReason = &value
			}
			break
		}
	}
	finalResponse := ""
	if completed != nil {
		finalResponse = completed.finalResponse
	} else {
		finalResponse = FinalResponse(a.events)
	}
	return &RunResult{
		SessionID:     a.sessionID,
		FinalResponse: finalResponse,
		FinishReason:  finishReason,
		Events:        a.events,
		Notifications: a.notifs,
	}, nil
}

// FinalResponse extracts the concatenated text of the last assistant message.
func FinalResponse(events []session.SessionEvent) string {
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type != session.EventAssistantMessage {
			continue
		}
		var data session.AssistantMessageData
		if events[index].DecodeData(&data) != nil {
			return ""
		}
		var text strings.Builder
		for _, block := range data.Message.Content {
			if block.Type == llm.BlockText {
				text.WriteString(block.Text)
			}
		}
		return text.String()
	}
	return ""
}

// isInboxReceipt reports whether a raw session event is the durable enqueue
// receipt for messageID.
func isInboxReceipt(eventType string, data json.RawMessage, messageID string) bool {
	if eventType != "agent/inbox/spliced" {
		return false
	}
	var payload struct {
		Inserted []struct {
			ID string `json:"id"`
		} `json:"inserted"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return false
	}
	for _, message := range payload.Inserted {
		if message.ID == messageID {
			return true
		}
	}
	return false
}

// queryInput sends routed input for the high-level run API.
func queryInput(client *Client, sessionID string, input any, timeZone string) (protocol.SessionQueryResult, error) {
	blocks, err := normalizeInput(input)
	if err != nil {
		return protocol.SessionQueryResult{}, err
	}
	params := protocol.SessionQueryParams{SessionID: session.SessionID(sessionID), ContentBlocks: blocks}
	if timeZone != "" {
		params.TimeZone = &timeZone
	}
	raw, err := client.Request(context.Background(), protocol.MethodSessionQuery, params, nil)
	if err != nil {
		return protocol.SessionQueryResult{}, err
	}
	var value map[string]json.RawMessage
	if json.Unmarshal(raw, &value) == nil {
		var kind string
		_ = json.Unmarshal(value["kind"], &kind)
		switch kind {
		case protocol.QueryKindPrompt:
			var messageID string
			if json.Unmarshal(value["messageId"], &messageID) == nil && messageID != "" {
				return protocol.SessionQueryResult{Kind: protocol.QueryKindPrompt, MessageID: messageID}, nil
			}
		case protocol.QueryKindCommand:
			execution, err := commandExecution(value["execution"])
			if err != nil {
				return protocol.SessionQueryResult{}, err
			}
			return protocol.SessionQueryResult{Kind: protocol.QueryKindCommand, Execution: execution}, nil
		}
	}
	return protocol.SessionQueryResult{}, &SdkProtocolError{
		Message: "session/query returned an invalid routing result: " + string(raw)}
}

// normalizeInput turns a string into one text block; content blocks pass
// verbatim.
func normalizeInput(input any) ([]protocol.SdkPromptContentBlock, error) {
	switch value := input.(type) {
	case string:
		return []protocol.SdkPromptContentBlock{protocol.NewPromptContentBlock(llm.TextBlock(value))}, nil
	case []protocol.SdkPromptContentBlock:
		return value, nil
	default:
		return nil, fmt.Errorf("sdk client: unsupported input type %T", input)
	}
}

// commandExecution decodes the native handler result returned by session/query.
// The result object is validated field by field exactly as DSH does: a present
// `text` must be a string (an explicit null is refused), and a present
// `sourceEventSeq` must be a non-negative safe integer.
func commandExecution(raw json.RawMessage) (*commands.CommandExecution, error) {
	invalid := func() error {
		return &SdkProtocolError{Message: "session/query returned an invalid command result: " + string(raw)}
	}
	if !jsonObject(raw) {
		return nil, invalid()
	}
	var value struct {
		CommandID json.RawMessage `json:"commandId"`
		Result    json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return nil, invalid()
	}
	var commandID string
	if len(value.CommandID) == 0 || json.Unmarshal(value.CommandID, &commandID) != nil || commandID == "" {
		return nil, invalid()
	}
	if !jsonObject(value.Result) {
		return nil, invalid()
	}
	var result struct {
		Kind           json.RawMessage `json:"kind"`
		Text           json.RawMessage `json:"text"`
		SourceEventSeq json.RawMessage `json:"sourceEventSeq"`
	}
	if json.Unmarshal(value.Result, &result) != nil || len(result.Kind) == 0 {
		return nil, invalid()
	}
	var kind string
	if json.Unmarshal(result.Kind, &kind) != nil {
		return nil, invalid()
	}
	switch kind {
	case commands.KindSuccess:
		settled := commands.CommandResult{Kind: commands.KindSuccess}
		if len(result.Text) > 0 {
			var text *string
			if json.Unmarshal(result.Text, &text) != nil || text == nil {
				return nil, invalid()
			}
			settled.Text = text
		}
		if len(result.SourceEventSeq) > 0 {
			sequence, ok := safeSequence(result.SourceEventSeq)
			if !ok {
				return nil, invalid()
			}
			value := session.SessionSeq(sequence)
			settled.SourceEventSeq = &value
		}
		return &commands.CommandExecution{CommandID: commands.CommandId(commandID), Result: settled}, nil
	case commands.KindError:
		var text *string
		if len(result.Text) == 0 || json.Unmarshal(result.Text, &text) != nil || text == nil ||
			strings.TrimSpace(*text) == "" {
			return nil, invalid()
		}
		return &commands.CommandExecution{
			CommandID: commands.CommandId(commandID), Result: commands.Failure(*text),
		}, nil
	default:
		return nil, invalid()
	}
}

// jsonObject reports whether raw is a JSON object (DSH `isRecord`).
func jsonObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 9007199254740991

// safeSequence validates DSH's `Number.isSafeInteger(value) && value >= 0`.
func safeSequence(raw json.RawMessage) (int64, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return 0, false
	}
	number, ok := decoded.(json.Number)
	if !ok {
		return 0, false
	}
	value, err := number.Int64()
	if err != nil {
		asFloat, floatErr := number.Float64()
		if floatErr != nil || asFloat != math.Trunc(asFloat) {
			return 0, false
		}
		value = int64(asFloat)
	}
	if value < 0 || float64(value) > maxSafeInteger {
		return 0, false
	}
	return value, true
}

// randomHex mints n random bytes as hex (DSH's randomUUID without dashes for
// session ids).
func randomHex(size int) string {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buffer)
}
