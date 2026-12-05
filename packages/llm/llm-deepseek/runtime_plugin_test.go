// Port of the remaining `plugin registration and config` cases of DSH
// packages/llm/llm-deepseek/tests/runtime.spec.ts that assert the resolver and
// the catalog surface rather than a mounted provider: the endpoint default,
// the retired option and model settings, the whole bound table, the reasoning
// defaults, the capacity and output-cap precedence, the built-in catalog's V4
// capabilities, the package's exported surface, and the once-per-call
// resolution seam. The mounted-provider cases live in runtime_registration_test.go.

package llmdeepseek

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// TestResolvesTheMessagesEndpointWithoutRewritingOverrides is DSH's `resolves
// the Messages endpoint without rewriting overrides`: the public endpoint is
// the default, a configured one is used verbatim, and the retired `protocol`
// option is refused instead of ignored.
func TestResolvesTheMessagesEndpointWithoutRewritingOverrides(t *testing.T) {
	if got := mustConnection(t, Options{}).BaseURL; got != PublicBaseURL {
		t.Fatalf("default base URL = %q", got)
	}
	if PublicBaseURL != "https://api.deepseek.com/anthropic" {
		t.Fatalf("public base URL = %q", PublicBaseURL)
	}
	for _, baseURL := range []string{"https://example.com", "https://example.com/custom", "https://example.com/anthropic///"} {
		if got := mustConnection(t, Options{"baseURL": baseURL}).BaseURL; got != baseURL {
			t.Fatalf("%s: got %q", baseURL, got)
		}
	}
	rejects(t, Options{"protocol": "messages"}, "protocol is not configurable; remove it and use a Messages-compatible baseURL")
}

// packageExports lists the exported package-level function names of the
// package's own non-test sources.
func packageExports(t *testing.T) []string {
	t.Helper()
	files, err := parser.ParseDir(token.NewFileSet(), ".", func(info fs.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, directory := range files {
		for _, file := range directory.Files {
			for _, declaration := range file.Decls {
				function, ok := declaration.(*ast.FuncDecl)
				if !ok || function.Recv != nil {
					continue
				}
				names = append(names, function.Name.Name)
			}
		}
	}
	return names
}

// TestKeepsWireHelpersOffThePackageRoot is DSH's `keeps wire helpers off the
// package root`: serialization, SSE parsing, and the failure mappers stay
// internal, so only the adapter's supported surface is exported.
func TestKeepsWireHelpersOffThePackageRoot(t *testing.T) {
	exported := map[string]bool{}
	for _, name := range packageExports(t) {
		if ast.IsExported(name) {
			exported[name] = true
		}
	}
	for _, helper := range []string{
		"HTTPErrorCode", "HttpErrorCode", "SerializeMessages", "SerializeRequest",
		"ParseSSE", "MapFinishReason", "MapUsage", "Translate", "Done",
	} {
		if exported[helper] {
			t.Fatalf("%s is exported from the package root", helper)
		}
	}
	// The supported surface is still there: the adapter, the catalog, the
	// upload index, and the file store are what embedders construct.
	for _, name := range []string{"NewDeepSeekAdapter", "DefaultModels", "ResolveAdapterOptions",
		"NewDeepSeekUploadIndex", "NewDeepSeekFileStore", "ModelInfo"} {
		if !exported[name] {
			t.Fatalf("%s is missing from the package root", name)
		}
	}
}

// TestRejectsTheRetiredImageMaxBytesModelSetting is DSH's top-level `rejects
// the retired imageMaxBytes model setting instead of ignoring its soft target`.
func TestRejectsTheRetiredImageMaxBytesModelSetting(t *testing.T) {
	rejects(t, Options{"models": []any{map[string]any{
		"id": "vision", "inputModalities": []any{"text", "image"}, "imageMaxBytes": 1_024.0,
	}}}, "replace model imageMaxBytes with imageTargetBytes")
}

// TestRejectsOutOfBoundsAdapterOptions is DSH's `rejects %s=%s` table plus the
// maxRequestFilesBytes and maxInlineRequestImageBytes tables.
func TestRejectsOutOfBoundsAdapterOptions(t *testing.T) {
	const maxSafeIntegerValue = 1<<53 - 1
	cases := []struct {
		field    string
		value    float64
		fragment string
	}{
		{"maxImagesPerRequest", 0, "maxImagesPerRequest must be a positive safe integer"},
		{"maxImagesPerRequest", 1.5, "maxImagesPerRequest must be a positive safe integer"},
		{"imageOffloadByteQuantum", 0, "imageOffloadByteQuantum must be a positive safe integer"},
		{"imageOffloadByteQuantum", maxSafeIntegerValue + 1, "imageOffloadByteQuantum must be a positive safe integer"},
		{"inlineImageOffloadByteQuantum", 0, "inlineImageOffloadByteQuantum must be a positive safe integer"},
		{"inlineImageOffloadByteQuantum", maxSafeIntegerValue + 1, "inlineImageOffloadByteQuantum must be a positive safe integer"},
		{"imageOffloadCountQuantum", 0, "imageOffloadCountQuantum must be a positive safe integer"},
		{"imageOffloadCountQuantum", 1.5, "imageOffloadCountQuantum must be a positive safe integer"},
		{"fileExpiresAfterSeconds", 3_599, "fileExpiresAfterSeconds must be an integer from 3600 through 2592000"},
		{"fileExpiresAfterSeconds", 2_592_001, "fileExpiresAfterSeconds must be an integer from 3600 through 2592000"},
		{"fileRefreshMarginSeconds", -1, "fileRefreshMarginSeconds must be a non-negative integer"},
		{"fileRefreshMarginSeconds", 604_800, "fileRefreshMarginSeconds must be a non-negative integer"},
		{"fileUploadConcurrency", 0, "fileUploadConcurrency"},
		{"fileUploadConcurrency", 4, "fileUploadConcurrency"},
		{"fileUploadConcurrency", 1.5, "fileUploadConcurrency"},
		{"fileUploadMaxRetries", -1, "fileUploadMaxRetries"},
		{"fileUploadMaxRetries", 3, "fileUploadMaxRetries"},
		{"fileUploadMaxRetries", 1.5, "fileUploadMaxRetries"},
		{"fileUploadRetryDelayMs", 0, "fileUploadRetryDelayMs"},
		{"fileUploadRetryDelayMs", float64(timeout.MaxTimerDelayMs + 1), "fileUploadRetryDelayMs"},
		{"fileUploadRetryDelayMs", 1.5, "fileUploadRetryDelayMs"},
		{"fileQuotaCleanupBatch", 0, "fileQuotaCleanupBatch must be an integer from 1 through 1000"},
		{"fileQuotaCleanupBatch", 1_001, "fileQuotaCleanupBatch must be an integer from 1 through 1000"},
		{"maxRequestFilesBytes", 0, "maxRequestFilesBytes must be a positive safe integer"},
		{"maxRequestFilesBytes", 1.5, "maxRequestFilesBytes must be a positive safe integer"},
		{"maxRequestFilesBytes", maxSafeIntegerValue + 1, "maxRequestFilesBytes must be a positive safe integer"},
		{"maxInlineRequestImageBytes", 0, "maxInlineRequestImageBytes must be a positive safe integer"},
		{"maxInlineRequestImageBytes", 1.5, "maxInlineRequestImageBytes must be a positive safe integer"},
		{"maxInlineRequestImageBytes", maxSafeIntegerValue + 1, "maxInlineRequestImageBytes must be a positive safe integer"},
	}
	for _, entry := range cases {
		rejects(t, Options{entry.field: entry.value}, entry.fragment)
	}
}

// TestUsesTheConfiguredReasoningDefault is DSH's `uses the configured %s
// reasoning default`.
func TestUsesTheConfiguredReasoningDefault(t *testing.T) {
	efforts := []llm.LlmReasoningEffortInfo{
		{ID: "off", Name: "Off", Description: "Use for simple tasks that do not need reasoning."},
		{ID: "low", Name: "Low", Description: "Prefer for routine or latency-sensitive tasks."},
		{ID: "high", Name: "High", Description: "The default balance for most tasks."},
		{ID: "max", Name: "Max", Description: "Reserve for the hardest quality-first tasks."},
	}
	for _, effort := range []string{"off", "low", "max"} {
		info := ModelInfo(mustConnection(t, Options{"reasoningEffort": effort}), "deepseek-official", "unlisted-pass-through")
		if info.Reasoning == nil || !reflect.DeepEqual(info.Reasoning.Efforts, efforts) || info.Reasoning.DefaultEffort != llm.ReasoningEffortID(effort) {
			t.Fatalf("%s: %+v", effort, info.Reasoning)
		}
	}
}

// TestAcceptsOffWhenThinkingIsDeploymentDisabled is DSH's `accepts off as the
// default when thinking is deployment-disabled` and `accepts disabled thinking
// with off at the resolver boundary`.
func TestAcceptsOffWhenThinkingIsDeploymentDisabled(t *testing.T) {
	offOnly := []llm.LlmReasoningEffortInfo{
		{ID: "off", Name: "Off", Description: "Use for simple tasks that do not need reasoning."},
	}
	for _, config := range []Options{
		{"thinking": "disabled", "reasoningEffort": "off"},
		{"thinking": "disabled"},
	} {
		info := ModelInfo(mustConnection(t, config), "deepseek-official", "unlisted-pass-through")
		if info.Reasoning == nil || !reflect.DeepEqual(info.Reasoning.Efforts, offOnly) || info.Reasoning.DefaultEffort != "off" {
			t.Fatalf("%v: %+v", config, info.Reasoning)
		}
	}
	for _, effort := range []string{"low", "high", "max"} {
		rejects(t, Options{"thinking": "disabled", "reasoningEffort": effort},
			`only reasoningEffort "off" can be configured when thinking is disabled`)
	}
}

// TestUsesExactModelCapacityBeforeTheAdapterWideDefault is DSH's `uses exact
// model capacity before the adapter-wide default`.
func TestUsesExactModelCapacityBeforeTheAdapterWideDefault(t *testing.T) {
	connection := mustConnection(t, Options{
		"defaultContextWindow": 256_000.0,
		"models": []any{
			map[string]any{"id": "inherits-default"},
			map[string]any{"id": "exact-override", "contextWindow": 64_000.0},
		},
	})
	want := map[string]int{"inherits-default": 256_000, "exact-override": 64_000, "unlisted-pass-through": 256_000}
	for model, contextWindow := range want {
		info := ModelInfo(connection, "deepseek-official", model)
		if info.Context == nil || info.Context.ContextWindow != contextWindow {
			t.Fatalf("%s: %+v", model, info.Context)
		}
	}
}

// TestPrefersAModelsOwnOutputCapOverTheProfileDefault is DSH's `prefers a
// model's own output cap over the profile default`.
func TestPrefersAModelsOwnOutputCapOverTheProfileDefault(t *testing.T) {
	connection := mustConnection(t, Options{
		"maxTokens": 4_096.0,
		"models": []any{
			map[string]any{"id": "capped", "maxTokens": 512.0},
			map[string]any{"id": "uncapped"},
		},
	})
	for model, want := range map[string]int{"capped": 512, "uncapped": 4_096, "not-in-catalog": 4_096} {
		info := ModelInfo(connection, "deepseek-official", model)
		if info.DefaultMaxTokens == nil || *info.DefaultMaxTokens != want {
			t.Fatalf("%s: %+v", model, info.DefaultMaxTokens)
		}
	}
}

// TestAdvertisesConfiguredModelsWithoutRestrictingArbitraryRequestIDs is DSH's
// `advertises configured models without restricting arbitrary request ids`.
func TestAdvertisesConfiguredModelsWithoutRestrictingArbitraryRequestIDs(t *testing.T) {
	connection := mustConnection(t, Options{"models": []any{
		map[string]any{"id": "private-fast", "contextWindow": 32_000.0},
		map[string]any{
			"id": "private-reasoner", "name": "Private Reasoner", "description": "Higher reasoning budget",
			"contextWindow": 64_000.0, "inputModalities": []any{"text", "image"},
		},
	}})
	fast := ModelInfo(connection, "deepseek-official", "private-fast")
	if fast.Name != "private-fast" || fast.Context.ContextWindow != 32_000 ||
		!reflect.DeepEqual(fast.InputModalities, []llm.ModelModality{llm.ModalityText}) {
		t.Fatalf("%+v", fast)
	}
	reasoner := ModelInfo(connection, "deepseek-official", "private-reasoner")
	if reasoner.Name != "Private Reasoner" || reasoner.Description != "Higher reasoning budget" ||
		!reflect.DeepEqual(reasoner.InputModalities, []llm.ModelModality{llm.ModalityText, llm.ModalityImage}) {
		t.Fatalf("%+v", reasoner)
	}
	arbitrary := ModelInfo(connection, "deepseek-official", "arbitrary-unlisted")
	if arbitrary.Context.ContextWindow != 1_000_000 || arbitrary.DefaultMaxTokens == nil || *arbitrary.DefaultMaxTokens != 256_000 {
		t.Fatalf("%+v", arbitrary)
	}
}

// TestKeepsDeepSeekV4ProWithItsV4Capabilities is DSH's `keeps deepseek-v4-pro
// available with its V4 capabilities`, resolved from the built-in catalog.
func TestKeepsDeepSeekV4ProWithItsV4Capabilities(t *testing.T) {
	connection := mustConnection(t, Options{})
	pro := ModelInfo(connection, "deepseek-official", "deepseek-v4-pro")
	if pro.Name != "DeepSeek-V4-Pro" || pro.Context.ContextWindow != 1_048_576 ||
		pro.DefaultMaxTokens == nil || *pro.DefaultMaxTokens != 256_000 ||
		!reflect.DeepEqual(pro.InputModalities, []llm.ModelModality{llm.ModalityText}) ||
		pro.SystemPromptUpdate != "" || pro.Description == "" {
		t.Fatalf("%+v", pro)
	}
	flash := ModelInfo(connection, "deepseek-official", "deepseek-flash")
	if flash.Name != "DeepSeek-V4.1-Flash" || flash.SystemPromptUpdate != llm.SystemPromptUpdateInHistory ||
		flash.Context.ContextWindow != 1_048_576 || flash.DefaultMaxTokens == nil || *flash.DefaultMaxTokens != 256_000 ||
		flash.Reasoning == nil || flash.Reasoning.DefaultEffort != "high" || len(flash.Reasoning.Efforts) != 4 ||
		!reflect.DeepEqual(flash.InputModalities, []llm.ModelModality{llm.ModalityText, llm.ModalityImage}) {
		t.Fatalf("%+v", flash)
	}
}

// TestResolvesConnectionFactsAndTheCredentialOncePerStreamCall is DSH's
// `resolves connection facts and the credential exactly once per stream call`.
func TestResolvesConnectionFactsAndTheCredentialOncePerStreamCall(t *testing.T) {
	server := newLoopback(t, nil, nil)
	var optionsCalls, authCalls, userCalls atomic.Int32
	adapter := NewDeepSeekAdapter(DeepSeekAdapterOptions[conn]{
		Options: func() (conn, error) {
			optionsCalls.Add(1)
			return ResolveAdapterOptions(Options{"baseURL": server.URL()}, nil)
		},
		ResolveAuth: func(context.Context, conn, string) (*DeepSeekRequestAuth, error) {
			authCalls.Add(1)
			return &DeepSeekRequestAuth{Headers: map[string]string{"x-api-key": "per-request-key"}}, nil
		},
		ResolveUserID: func() string {
			userCalls.Add(1)
			return "test-user"
		},
		PrepareExtensions: emptyExtensions,
	})
	if _, err := collect(adapter.Stream(testOptions())); err != nil {
		t.Fatal(err)
	}
	if optionsCalls.Load() != 1 || authCalls.Load() != 1 || userCalls.Load() != 1 {
		t.Fatalf("options %d, auth %d, user %d", optionsCalls.Load(), authCalls.Load(), userCalls.Load())
	}
	if got := server.Requests(); len(got) != 1 || got[0].Headers.Get("x-api-key") != "per-request-key" {
		t.Fatalf("%+v", got)
	}
}
