// Port of DSH packages/experimental/browser-use-stagehand-native/src/native.ts:
// native Stagehand operations run inside one isolated browser Worker.
//
// Replacement (PARITY.md `## 偏差`): DSH hands the CDP connection to the pinned
// Stagehand SDK, which owns act/observe/extract with its own browser extension
// and model requests. Go has no JS runtime, so the connection is driven by
// `internal/browsermcp` (CDP over a WebSocket) and the natural-language
// operations are served by the in-process reasoning loop in infer.go.

package browserusestagehandnative

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/browsermcp"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// StagehandModelConfig is the profile-owned model settings accepted by the
// pinned Stagehand SDK (DSH `StagehandModelConfig`).
type StagehandModelConfig struct {
	// ModelName is the provider-prefixed model name. DSH takes it from the
	// pinned Stagehand model catalog; this port resolves it against the local
	// llm providers as `provider/model`.
	ModelName string `json:"modelName"`
	// APIKey is an explicit model API key. The field is kept, required, and
	// validated exactly as in DSH; this port's inference runs through the
	// local llm provider's own credentials, so the value is never transmitted.
	APIKey string `json:"apiKey"`
	// Headers are additional model request headers. Kept for configuration
	// compatibility; the local llm providers own their own headers.
	Headers map[string]string `json:"headers,omitempty"`
}

// NativeBrowserConfig are the resolved browser options accepted by the native
// runtime and the attachment worker (DSH `NativeBrowserConfig`).
type NativeBrowserConfig struct {
	// Model is the explicit model configuration.
	Model StagehandModelConfig `json:"model"`
	// Mode says whether the runtime owns Chromium or only its connection.
	Mode string `json:"mode"`
	// CDPEndpoint is an existing browser's configured debugging endpoint.
	CDPEndpoint string `json:"cdpEndpoint,omitempty"`
	// ExecutablePath selects an owned Chromium instance.
	ExecutablePath string `json:"executablePath,omitempty"`
	// Headless hides an owned browser's window.
	Headless bool `json:"headless"`
	// OperationTimeoutMs is the deadline for Chromium startup, navigation, and
	// natural-language actions.
	OperationTimeoutMs float64 `json:"operationTimeoutMs"`
	// ShutdownGraceMs is the time allowed for worker shutdown before it is
	// terminated.
	ShutdownGraceMs float64 `json:"shutdownGraceMs"`
}

// OperationTimeout is the per-operation deadline as a duration.
func (c NativeBrowserConfig) OperationTimeout() time.Duration {
	return time.Duration(c.OperationTimeoutMs) * time.Millisecond
}

// ShutdownGrace is the shutdown grace as a duration.
func (c NativeBrowserConfig) ShutdownGrace() time.Duration {
	return time.Duration(c.ShutdownGraceMs) * time.Millisecond
}

// NonblankAPIKeyMessage is DSH's `z.string().refine(...)` rejection text.
const NonblankAPIKeyMessage = "Stagehand requires a nonblank model API key"

// StagehandModelSchema validates and normalizes one explicit model
// configuration (DSH `stagehandModelSchema`).
var StagehandModelSchema = schemastery.Transform(
	schemastery.Object(
		schemastery.Field("modelName", schemastery.String().Required()),
		schemastery.Field("apiKey", schemastery.String().Role("secret").Required()),
		schemastery.Field("headers", schemastery.Dict(schemastery.String())),
	).Required(),
	func(value any, options *schemastery.Options) (any, error) {
		model, err := ParseStagehandModel(value)
		if err != nil {
			return nil, schemastery.NewValidationError(err.Error(), options)
		}
		normalized := map[string]any{"modelName": model.ModelName, "apiKey": model.APIKey}
		if model.Headers != nil {
			headers := make(map[string]any, len(model.Headers))
			for name, header := range model.Headers {
				headers[name] = header
			}
			normalized["headers"] = headers
		}
		return normalized, nil
	},
)

// ParseStagehandModel validates one untrusted model configuration. The
// messages follow the two checks DSH composes: `stagehandModelSchema`'s own
// zod shape and the pinned SDK's `StagehandleClientCreateConfigSchema`.
func ParseStagehandModel(value any) (StagehandModelConfig, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return StagehandModelConfig{}, errors.New("Invalid input: expected object, received " + jsTypeName(value))
	}
	modelName, present := object["modelName"]
	name, isString := modelName.(string)
	if !present || !isString {
		return StagehandModelConfig{}, errors.New("Invalid input: expected string, received " + jsTypeName(modelName))
	}
	apiKey, present := object["apiKey"]
	key, isString := apiKey.(string)
	if !present || !isString {
		return StagehandModelConfig{}, errors.New("Invalid input: expected string, received " + jsTypeName(apiKey))
	}
	if strings.TrimSpace(key) == "" {
		return StagehandModelConfig{}, errors.New(NonblankAPIKeyMessage)
	}
	model := StagehandModelConfig{ModelName: name, APIKey: key}
	if raw, present := object["headers"]; present {
		headers, isObject := raw.(map[string]any)
		if !isObject {
			return StagehandModelConfig{}, errors.New("Invalid input: expected record, received " + jsTypeName(raw))
		}
		model.Headers = make(map[string]string, len(headers))
		for header, entry := range headers {
			value, isString := entry.(string)
			if !isString {
				return StagehandModelConfig{}, errors.New("Invalid input: expected string, received " + jsTypeName(entry))
			}
			model.Headers[header] = value
		}
	}
	for key := range object {
		if key != "modelName" && key != "apiKey" && key != "headers" {
			return StagehandModelConfig{}, errors.New(`Unrecognized key: "` + key + `"`)
		}
	}
	if _, _, err := splitModelName(model.ModelName); err != nil {
		return StagehandModelConfig{}, err
	}
	return model, nil
}

// splitModelName splits a provider-prefixed model name. DSH resolves the name
// against Stagehand's catalog; this port needs `provider/model` for the local
// llm routes.
func splitModelName(modelName string) (string, string, error) {
	provider, model, found := strings.Cut(modelName, "/")
	if !found || provider == "" || model == "" {
		return "", "", fmt.Errorf("Stagehand model %q is not a provider-prefixed model name", modelName)
	}
	return provider, model, nil
}

// jsTypeName is zod's received-type word for a decoded JSON value.
func jsTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	}
	return "object"
}

// BrowserMethod is one member of the closed set of native browser operations
// (DSH `BrowserMethod`).
type BrowserMethod string

// The native browser operations, in DSH's `Object.keys(browserInputs)` order.
const (
	MethodNavigate   BrowserMethod = "navigate"
	MethodTabs       BrowserMethod = "tabs"
	MethodScreenshot BrowserMethod = "screenshot"
	MethodAct        BrowserMethod = "act"
	MethodObserve    BrowserMethod = "observe"
	MethodExtract    BrowserMethod = "extract"
)

// BrowserMethods lists every native operation in DSH's declaration order.
var BrowserMethods = []BrowserMethod{
	MethodNavigate, MethodTabs, MethodScreenshot, MethodAct, MethodObserve, MethodExtract,
}

// TabActions are the `tabs` operation's actions.
const (
	TabsList   = "list"
	TabsNew    = "new"
	TabsSelect = "select"
	TabsClose  = "close"
)

// TabUnavailableMessage is DSH's `selectPage` failure text.
const TabUnavailableMessage = "Stagehand browser tab is unavailable; list tabs to select a current pageId"

// BrowserArguments is one validated operation request. Only the fields the
// method declares are meaningful (DSH's per-method zod objects).
type BrowserArguments struct {
	// PageID is the requested tab; "" means the active tab.
	PageID string
	// URL is the navigation target (`navigate`, `tabs action=new`).
	URL string
	// Action is the `tabs` action.
	Action string
	// FullPage captures beyond the viewport (`screenshot`).
	FullPage bool
	// Instruction is the natural-language request (`act`/`observe`/`extract`).
	Instruction string
	// Schema is the caller-selected extraction schema (nil = absent).
	Schema json.RawMessage
}

// ParseBrowserArguments validates one operation's untrusted arguments (DSH
// `browserInputs[method].parse`). It returns the decoded arguments and the
// zod-shaped violations; violations are empty on success.
func ParseBrowserArguments(method BrowserMethod, args json.RawMessage) (BrowserArguments, []string) {
	var arguments BrowserArguments
	decoded, violations := decodeArgumentObject(args)
	if len(violations) > 0 {
		return arguments, violations
	}
	pageViolations := func() []string {
		if raw, present := decoded["pageId"]; present {
			text, isString := raw.(string)
			if !isString {
				return []string{"arguments.pageId: Invalid input: expected string, received " + jsTypeName(raw)}
			}
			if text == "" {
				return []string{"arguments.pageId: Too small: expected string to have >=1 characters"}
			}
			arguments.PageID = text
		}
		return nil
	}
	instruction := func() []string {
		raw, present := decoded["instruction"]
		text, isString := raw.(string)
		switch {
		case !present || !isString:
			return []string{"arguments.instruction: Invalid input: expected string, received " + jsTypeName(raw)}
		case text == "":
			return []string{"arguments.instruction: Too small: expected string to have >=1 characters"}
		}
		arguments.Instruction = text
		return nil
	}
	urlField := func(name string, required bool) []string {
		raw, present := decoded[name]
		text, isString := raw.(string)
		if !present {
			if required {
				return []string{"arguments." + name + ": Invalid input: expected string, received undefined"}
			}
			return nil
		}
		if !isString {
			return []string{"arguments." + name + ": Invalid input: expected string, received " + jsTypeName(raw)}
		}
		if !isURL(text) {
			return []string{"arguments." + name + ": Invalid URL"}
		}
		arguments.URL = text
		return nil
	}
	var issues []string
	switch method {
	case MethodNavigate:
		issues = append(issues, pageViolations()...)
		issues = append(issues, urlField("url", true)...)
	case MethodTabs:
		raw, present := decoded["action"]
		action, isString := raw.(string)
		switch {
		case !present || !isString:
			issues = append(issues, "arguments.action: Invalid input: expected string, received "+jsTypeName(raw))
		case action != TabsList && action != TabsNew && action != TabsSelect && action != TabsClose:
			issues = append(issues, `arguments.action: Invalid option: expected one of "list"|"new"|"select"|"close"`)
		}
		if len(issues) == 0 {
			arguments.Action = action
			if action == TabsNew {
				issues = append(issues, urlField("url", false)...)
			}
			if action == TabsSelect || action == TabsClose {
				raw, present := decoded["pageId"]
				text, isString := raw.(string)
				switch {
				case !present || !isString:
					issues = append(issues, "arguments.pageId: Invalid input: expected string, received "+jsTypeName(raw))
				case text == "":
					issues = append(issues, "arguments.pageId: Too small: expected string to have >=1 characters")
				default:
					arguments.PageID = text
				}
			}
		}
	case MethodScreenshot:
		issues = append(issues, pageViolations()...)
		if raw, present := decoded["fullPage"]; present {
			fullPage, isBoolean := raw.(bool)
			if !isBoolean {
				issues = append(issues, "arguments.fullPage: Invalid input: expected boolean, received "+jsTypeName(raw))
			}
			arguments.FullPage = fullPage
		}
	case MethodAct, MethodObserve:
		issues = append(issues, pageViolations()...)
		issues = append(issues, instruction()...)
	case MethodExtract:
		issues = append(issues, pageViolations()...)
		issues = append(issues, instruction()...)
		if raw, present := decoded["schema"]; present {
			object, isObject := raw.(map[string]any)
			if !isObject {
				issues = append(issues, "arguments.schema: Invalid input: expected record, received "+jsTypeName(raw))
			} else {
				encoded, err := json.Marshal(object)
				if err != nil {
					issues = append(issues, "arguments.schema: Invalid input: could not encode the schema")
				} else {
					arguments.Schema = encoded
				}
			}
		}
	default:
		issues = append(issues, "Invalid option: expected one of "+methodOptions())
	}
	issues = append(issues, unrecognizedArgumentKeys(method, decoded, arguments.Action)...)
	return arguments, issues
}

// decodeArgumentObject decodes one argument payload, treating a missing or
// null value as `{}` exactly as DSH's `tools/execute` wrapper does.
func decodeArgumentObject(args json.RawMessage) (map[string]any, []string) {
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var decoded any
	if err := json.Unmarshal(args, &decoded); err != nil {
		return nil, []string{"arguments: Invalid input: expected object, received undefined"}
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return nil, []string{"arguments: Invalid input: expected object, received " + jsTypeName(decoded)}
	}
	return object, nil
}

// methodOptions renders the closed method set for one rejected method name.
func methodOptions() string {
	quoted := make([]string, 0, len(BrowserMethods))
	for _, method := range BrowserMethods {
		quoted = append(quoted, `"`+string(method)+`"`)
	}
	return strings.Join(quoted, "|")
}

// isURL is DSH's `z.url()` check over a decoded string: an absolute URL that
// WHATWG `new URL()` accepts.
func isURL(value string) bool {
	if strings.TrimSpace(value) != value || value == "" {
		return false
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	return parsed.Scheme != ""
}

// UnrecognizedArgumentKeys reports whether the operation's arguments carry a
// key it does not declare. DSH's operation objects are `.strict()`.
func unrecognizedArgumentKeys(method BrowserMethod, decoded map[string]any, action string) []string {
	declared := map[string]bool{"pageId": true}
	switch method {
	case MethodNavigate:
		declared["url"] = true
	case MethodTabs:
		declared["action"] = true
		switch action {
		case TabsNew:
			declared["url"] = true
		case TabsList:
		default:
			// select/close declare pageId only (already declared above).
		}
	case MethodScreenshot:
		declared["fullPage"] = true
	case MethodAct, MethodObserve:
		declared["instruction"] = true
	case MethodExtract:
		declared["instruction"] = true
		declared["schema"] = true
	}
	var unknown []string
	for key := range decoded {
		if !declared[key] {
			unknown = append(unknown, `arguments: Unrecognized key: "`+key+`"`)
		}
	}
	return unknown
}

// llmLookup resolves the local model runtime for the natural-language
// operations. DSH never needs one: its Stagehand extension owns those requests.
type llmLookup func() (*llm.LlmRuntime, bool)

// NativeBrowserRuntime is the native browser operations and cleanup owned by
// one live Session (DSH `NativeBrowserRuntime`).
type NativeBrowserRuntime interface {
	// Execute runs one operation after validating its arguments.
	Execute(c context.Context, method BrowserMethod, args json.RawMessage) (any, error)
	// Close releases native browser state before Worker termination
	// disconnects CDP.
	Close(c context.Context) error
}

// dialBrowser connects to an existing browser's debugging endpoint. It is the
// package seam for the CDP client, mirroring DSH's `localBrowser.connect`.
var dialBrowser = func(c context.Context, endpoint string) (*browsermcp.Browser, error) {
	return browsermcp.Attach(c, endpoint)
}

// OpenNativeBrowser connects to the configured endpoint and returns the native
// operation runtime (DSH `openNativeBrowser`). The host owns launched Chromium
// separately; this runtime owns only its CDP connection. lookup resolves the
// local model runtime that serves act/observe/extract.
func OpenNativeBrowser(c context.Context, config NativeBrowserConfig, lookup llmLookup) (NativeBrowserRuntime, error) {
	if strings.TrimSpace(config.CDPEndpoint) == "" {
		return nil, NewStagehandError("Stagehand browser endpoint is unavailable; list tabs after reconnecting", CodeOperationFailed, nil)
	}
	browser, err := dialBrowser(c, config.CDPEndpoint)
	if err != nil {
		return nil, NewStagehandError(err.Error(), CodeOperationFailed, err)
	}
	provider, model, err := splitModelName(config.Model.ModelName)
	if err != nil {
		browser.Close()
		return nil, NewStagehandError(err.Error(), CodeOperationFailed, err)
	}
	return &nativeRuntime{
		browser:  browser,
		config:   config,
		provider: provider,
		model:    model,
		pageIDs:  map[string]string{},
		llm:      lookup,
	}, nil
}

// nativeRuntime is one Session's CDP connection and page bookkeeping.
type nativeRuntime struct {
	browser  *browsermcp.Browser
	config   NativeBrowserConfig
	provider string
	model    string
	// llm resolves the local model runtime for act/observe/extract.
	llm llmLookup

	mu      sync.Mutex
	pageIDs map[string]string
	next    int
}

// Close releases the CDP connection; an externally owned browser keeps
// running (DSH: `stagehand.close()` on a connection the host does not own).
func (r *nativeRuntime) Close(context.Context) error {
	if r.browser != nil {
		r.browser.Close()
	}
	return nil
}

// Execute runs one native browser operation (DSH `execute`).
func (r *nativeRuntime) Execute(c context.Context, method BrowserMethod, args json.RawMessage) (any, error) {
	arguments, violations := ParseBrowserArguments(method, args)
	if len(violations) > 0 {
		return nil, NewStagehandError("invalid arguments: "+strings.Join(violations, "; "), CodeOperationFailed, nil)
	}
	operationCtx, cancel := r.operationContext(c)
	defer cancel()
	switch method {
	case MethodNavigate:
		return r.navigate(operationCtx, arguments)
	case MethodTabs:
		return r.tabs(operationCtx, arguments)
	case MethodScreenshot:
		return r.screenshot(operationCtx, arguments)
	case MethodAct:
		return r.act(operationCtx, arguments)
	case MethodObserve:
		return r.observe(operationCtx, arguments)
	case MethodExtract:
		return r.extract(operationCtx, arguments)
	}
	return nil, NewStagehandError("Invalid option: expected one of "+methodOptions()+fmt.Sprintf(", received %q", string(method)), CodeOperationFailed, nil)
}

// operationContext bounds one operation by the configured deadline.
func (r *nativeRuntime) operationContext(c context.Context) (context.Context, context.CancelFunc) {
	if c == nil {
		c = context.Background()
	}
	timeout := r.config.OperationTimeout()
	if timeout <= 0 {
		return context.WithCancel(c)
	}
	return context.WithTimeout(c, timeout)
}

// navigate loads one tab and reports its current facts.
func (r *nativeRuntime) navigate(c context.Context, args BrowserArguments) (any, error) {
	page, err := r.selectPage(c, args.PageID)
	if err != nil {
		return nil, err
	}
	if _, err := r.browser.Navigate(c, args.URL, r.config.OperationTimeout()); err != nil {
		return nil, classifyOperation("navigate", err)
	}
	return textResult(navigateResult{PageID: page.ID, URL: args.URL, Title: page.Title}), nil
}

// navigateResult is the navigate operation's reported page facts.
type navigateResult struct {
	PageID string `json:"pageId"`
	URL    string `json:"url"`
	Title  string `json:"title"`
}

// tabListResult is the `tabs` operation's reply.
type tabListResult struct {
	Tabs []tabResult `json:"tabs"`
}

// tabResult is one tab's reported facts.
type tabResult struct {
	PageID string `json:"pageId"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Active bool   `json:"active"`
}

// tabs lists, creates, selects, or closes one tab (DSH `tabs`).
func (r *nativeRuntime) tabs(c context.Context, args BrowserArguments) (any, error) {
	switch args.Action {
	case TabsNew:
		if _, err := r.browser.NewPage(c, args.URL); err != nil {
			return nil, classifyOperation("tabs", err)
		}
	case TabsSelect:
		index, _, err := r.resolvePage(c, args.PageID)
		if err != nil {
			return nil, err
		}
		if _, err := r.browser.SelectPage(c, index); err != nil {
			return nil, classifyOperation("tabs", err)
		}
	case TabsClose:
		index, _, err := r.resolvePage(c, args.PageID)
		if err != nil {
			return nil, err
		}
		if err := r.browser.ClosePage(c, index); err != nil {
			return nil, classifyOperation("tabs", err)
		}
	}
	pages, err := r.listPages(c)
	if err != nil {
		return nil, classifyOperation("tabs", err)
	}
	return textResult(tabListResult{Tabs: pages}), nil
}

// screenshot captures one tab as an MCP text-and-image result.
func (r *nativeRuntime) screenshot(c context.Context, args BrowserArguments) (any, error) {
	page, err := r.selectPage(c, args.PageID)
	if err != nil {
		return nil, err
	}
	data, err := r.browser.Screenshot(c, args.FullPage)
	if err != nil {
		return nil, classifyOperation("screenshot", err)
	}
	return map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "Screenshot of tab " + page.ID + "."},
		map[string]any{"type": "image", "data": data, "mimeType": "image/png"},
	}}, nil
}

// act performs one natural-language action (DSH `stagehand.act`). The action
// is planned and executed by the in-process reasoning loop.
func (r *nativeRuntime) act(c context.Context, args BrowserArguments) (any, error) {
	page, err := r.selectPage(c, args.PageID)
	if err != nil {
		return nil, err
	}
	outcome, err := r.runAction(c, page, args.Instruction)
	if err != nil {
		return nil, err
	}
	if !outcome.Success {
		return nil, NewStagehandError(outcome.Message, CodeActFailed, nil)
	}
	return textResult(actResult{Data: actData{Success: outcome.Success, Message: outcome.Message}}), nil
}

// observe lists the actions matching an instruction (DSH `stagehand.observe`).
func (r *nativeRuntime) observe(c context.Context, args BrowserArguments) (any, error) {
	page, err := r.selectPage(c, args.PageID)
	if err != nil {
		return nil, err
	}
	actions, err := r.runObserve(c, page, args.Instruction)
	if err != nil {
		return nil, err
	}
	return textResult(observeResult{Data: actions}), nil
}

// extract reads page data with an optional JSON Schema (DSH
// `stagehand.extract`).
func (r *nativeRuntime) extract(c context.Context, args BrowserArguments) (any, error) {
	page, err := r.selectPage(c, args.PageID)
	if err != nil {
		return nil, err
	}
	data, err := r.runExtract(c, page, args.Instruction, args.Schema)
	if err != nil {
		return nil, err
	}
	return textResult(extractResult{Data: data}), nil
}

// actResult is the act operation's reported outcome.
type actResult struct {
	Data actData `json:"data"`
}

// actData is one action's success flag and message.
type actData struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

// observeResult is the observe operation's candidate actions.
type observeResult struct {
	Data []observedAction `json:"data"`
}

// observedAction is one candidate action for a natural-language instruction.
type observedAction struct {
	Description string            `json:"description"`
	Method      string            `json:"method"`
	Arguments   map[string]string `json:"arguments"`
}

// extractResult is the extract operation's data.
type extractResult struct {
	Data any `json:"data"`
}

// pageRef is one resolved tab: its DSH pageId, browser index, and facts.
type pageRef struct {
	ID    string
	Index int
	URL   string
	Title string
}

// selectPage resolves the requested tab and makes it the active one (DSH
// `selectPage` + `browser.context.setActivePage`).
func (r *nativeRuntime) selectPage(c context.Context, pageID string) (pageRef, error) {
	index, page, err := r.resolvePage(c, pageID)
	if err != nil {
		return pageRef{}, err
	}
	if _, err := r.browser.SelectPage(c, index); err != nil {
		return pageRef{}, classifyOperation("selectPage", err)
	}
	return page, nil
}

// resolvePage finds the tab a request names without changing the selection.
func (r *nativeRuntime) resolvePage(c context.Context, pageID string) (int, pageRef, error) {
	pages, err := r.listPages(c)
	if err != nil {
		return 0, pageRef{}, classifyOperation("listPages", err)
	}
	if pageID == "" {
		for index, page := range pages {
			if page.Active {
				return index, pageRef{ID: page.PageID, Index: index, URL: page.URL, Title: page.Title}, nil
			}
		}
		return 0, pageRef{}, NewStagehandError(TabUnavailableMessage, CodeTabNotFound, nil)
	}
	for index, page := range pages {
		if page.PageID == pageID {
			return index, pageRef{ID: page.PageID, Index: index, URL: page.URL, Title: page.Title}, nil
		}
	}
	return 0, pageRef{}, NewStagehandError(TabUnavailableMessage, CodeTabNotFound, nil)
}

// listPages reads the open tabs and assigns each a stable DSH pageId.
func (r *nativeRuntime) listPages(c context.Context) ([]tabResult, error) {
	pages, err := r.browser.Pages(c)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	results := make([]tabResult, 0, len(pages))
	for _, page := range pages {
		id, ok := r.pageIDs[page.TargetID]
		if !ok {
			r.next++
			id = fmt.Sprintf("tab-%d", r.next)
			r.pageIDs[page.TargetID] = id
		}
		results = append(results, tabResult{PageID: id, URL: page.URL, Title: page.Title, Active: page.Selected})
	}
	return results, nil
}

// textResult wraps one value as the canonical MCP text result (DSH
// `textResult`).
func textResult(value any) any {
	encoded, err := json.Marshal(value)
	if err != nil {
		encoded = []byte(`null`)
	}
	return map[string]any{"content": []any{
		map[string]any{"type": "text", "text": string(encoded)},
	}}
}

// classifyOperation maps one CDP-layer failure to the provider's failure
// class: cancellation keeps its cause, everything else is an operation
// failure carrying the transport's text.
func classifyOperation(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return NewStagehandError(err.Error(), CodeOperationFailed, err)
}
