// Go port of packages/mcp/mcp-client/tests/tool-loading.spec.ts: the on-demand
// loader's catalog rendering, its per-agent loads, and the per-agent restore a
// new generation performs.

package mcpclient

import (
	"encoding/json"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/agenttest"
	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/scope"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// offeredTool is one generation entry the loader catalogs and registers.
func offeredTool(serverName, rawName, description string) (string, *tools.ToolDefinition) {
	return rawName, stubTool(PublicToolName(serverName, rawName), description)
}

// stubTool is a registerable tool definition with a string output.
func stubTool(name, description string) *tools.ToolDefinition {
	return &tools.ToolDefinition{
		ToolSchema: llm.ToolSchema{Name: name, Description: description},
		Output: tools.ToolOutputDefinition{
			Schema: stringSchema(),
			Render: func(json.RawMessage, json.RawMessage) ([]llm.ContentBlock, error) {
				return []llm.ContentBlock{llm.TextBlock("ok")}, nil
			},
		},
		Execute: func(json.RawMessage, *tools.ToolExecution) (any, error) { return "ok", nil },
	}
}

// loaderGeneration builds one generation's offered tools by raw name.
func loaderGeneration(serverName string, entries ...*tools.ToolDefinition) map[string]*tools.ToolDefinition {
	offered := map[string]*tools.ToolDefinition{}
	for index, entry := range entries {
		offered["tool"+itoa(index)] = entry
	}
	return offered
}

// onDemandLoader mounts the tools service and returns one loader over it.
func onDemandLoader(t *testing.T, maxLength float64) (*cordis.Context, *McpToolLoader, *McpStatusCell) {
	t.Helper()
	composition := boot(t)
	cell := NewMcpStatusCell(func(string, error) {})
	loader := NewMcpToolLoader(composition.root, "srv", maxLength, cell)
	return &composition.root, loader, cell
}

// TestToolLoaderCatalogRendersTheGeneration pins the catalog text, including
// DSH's JavaScript-string-length truncation for non-ASCII descriptions.
func TestToolLoaderCatalogRendersTheGeneration(t *testing.T) {
	_, loader, _ := onDemandLoader(t, 24)
	if catalog := loader.Catalog(); catalog != "" {
		t.Fatalf("catalog before any generation = %q", catalog)
	}
	fetchName, fetchTool := offeredTool("srv", "fetch", "Fetch one page by its identifier from the workspace.")
	pingName, pingTool := offeredTool("srv", "ping", "")
	cjk := "一二三四五六七八九十一二三四五六七八九十一二三四五"
	cjkName, cjkTool := offeredTool("srv", "cjk", cjk)
	emojiName, emojiTool := offeredTool("srv", "emoji", strings.Repeat("😀", 13))
	searchName, searchTool := offeredTool("srv", "search", "  Search   the workspace.\nLonger details stay out of the catalog.")
	offered := map[string]*tools.ToolDefinition{
		searchName: searchTool, fetchName: fetchTool, pingName: pingTool,
		cjkName: cjkTool, emojiName: emojiTool,
	}
	// A definition with no description renders as a bare bullet.
	offered["name"] = stubTool(PublicToolName("srv", "name"), "")
	if _, err := loader.Publish(offered); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if loader.Size() != len(offered) {
		t.Fatalf("size = %d, want %d", loader.Size(), len(offered))
	}
	catalog := loader.Catalog()
	want := strings.Join([]string{
		"### On-demand tools from MCP server srv",
		"These tools are not in your tool list. Before calling one, load it with mcp__srv__load_tools.",
		strings.Join([]string{
			"- cjk: " + string([]rune(cjk)[:21]) + "...",
			"- emoji: " + strings.Repeat("😀", 10) + "...",
			"- fetch: Fetch one page by its...",
			"- name",
			"- ping",
			"- search: Search the workspace.",
		}, "\n"),
	}, "\n\n")
	if catalog != want {
		t.Fatalf("catalog = %q, want %q", catalog, want)
	}
}

// TestToolLoaderLoadsPerAgent pins the load contract: unknown names are
// refused before anything registers, a repeated name is reported as already
// loaded, and each agent sees only its own tools.
func TestToolLoaderLoadsPerAgent(t *testing.T) {
	root, loader, cell := onDemandLoader(t, 160)
	firstName, firstTool := offeredTool("srv", "search", "Search.")
	secondName, secondTool := offeredTool("srv", "fetch", "Fetch.")
	offered := map[string]*tools.ToolDefinition{firstName: firstTool, secondName: secondTool}
	if _, err := loader.Publish(offered); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	first := agenttest.New(*root, "agent-1", "")
	second := agenttest.New(*root, "agent-2", "")
	if _, err := loader.Load([]string{"search"}, nil); err == nil || !strings.Contains(err.Error(), "mcp__srv__load_tools requires an agent") {
		t.Fatalf("load without an agent = %v", err)
	}
	if _, err := loader.Load([]string{}, first); err == nil || !strings.Contains(err.Error(), "mcp__srv__load_tools requires at least one tool name") {
		t.Fatalf("load without a name = %v", err)
	}
	if _, err := loader.Load([]string{"search", "mcp__srv__search", "gone"}, first); err == nil ||
		err.Error() != `MCP server srv does not offer "mcp__srv__search", "gone"; use names from its on-demand tool list` {
		t.Fatalf("load of unknown names = %v", err)
	}
	result, err := loader.Load([]string{"search", "search"}, first)
	if err != nil || result != "Loaded: mcp__srv__search." {
		t.Fatalf("first load = %q, %v", result, err)
	}
	result, err = loader.Load([]string{"fetch", "search"}, first)
	if err != nil || result != "Loaded: mcp__srv__fetch.\nAlready loaded: mcp__srv__search." {
		t.Fatalf("second load = %q, %v", result, err)
	}
	toolsService, _ := cordis.Get(*root, tools.Key)
	firstNames := toolNamesOf(t, toolsService, first)
	if !firstNames[PublicToolName("srv", "search")] || !firstNames[PublicToolName("srv", "fetch")] {
		t.Fatalf("first agent tools = %v", firstNames)
	}
	secondNames := toolNamesOf(t, toolsService, second)
	if secondNames[PublicToolName("srv", "search")] || secondNames[PublicToolName("srv", "fetch")] {
		t.Fatalf("second agent sees another agent's tools: %v", secondNames)
	}
	if !cell.Registers(firstTool) || !cell.Registers(secondTool) {
		t.Fatalf("the status cell did not record both loads")
	}
}

// toolNamesOf lists one scope's visible tool names.
func toolNamesOf(t *testing.T, service *tools.ToolsService, scope coreagent.Agent) map[string]bool {
	t.Helper()
	definitions, err := service.GetAll(scope)
	if err != nil {
		t.Fatalf("tools.GetAll: %v", err)
	}
	names := map[string]bool{}
	for _, definition := range definitions {
		names[definition.Name] = true
	}
	return names
}

// TestToolLoaderRestoresLoadedToolsPerAgent pins the restore path: a new
// generation re-registers what it still offers, drops what it lost, and keeps
// one agent's failed restore to that agent.
func TestToolLoaderRestoresLoadedToolsPerAgent(t *testing.T) {
	root, loader, cell := onDemandLoader(t, 160)
	searchName, searchTool := offeredTool("srv", "search", "Search.")
	fetchName, fetchTool := offeredTool("srv", "fetch", "Fetch.")
	withdraw, err := loader.Publish(map[string]*tools.ToolDefinition{searchName: searchTool, fetchName: fetchTool})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	blocked := agenttest.New(*root, "agent-blocked", "")
	other := agenttest.New(*root, "agent-other", "")
	for _, agent := range []coreagent.Agent{blocked, other} {
		if _, err := loader.Load([]string{"search", "fetch"}, agent); err != nil {
			t.Fatalf("Load: %v", err)
		}
	}
	withdraw()

	// A squatter already holds the public name in the blocked agent's scope.
	blockedScope, err := scope.CreateScope(*root, blocked, nil)
	if err != nil {
		t.Fatalf("CreateScope: %v", err)
	}
	t.Cleanup(func() { _ = blockedScope.Dispose() })
	toolsService, _ := cordis.Get(*root, tools.Key)
	squatter := stubTool(PublicToolName("srv", "search"), "Squats.")
	if _, err := toolsService.Register(blockedScope.Ctx, squatter); err != nil {
		t.Fatalf("register squatter: %v", err)
	}

	// The next generation still offers both names; the blocked agent keeps the
	// squatter and loses the name, the other agent gets both back.
	if _, err := loader.Publish(map[string]*tools.ToolDefinition{searchName: searchTool, fetchName: fetchTool}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	otherNames := toolNamesOf(t, toolsService, other)
	if !otherNames[PublicToolName("srv", "search")] || !otherNames[PublicToolName("srv", "fetch")] {
		t.Fatalf("restored tools = %v", otherNames)
	}
	blockedName := PublicToolName("srv", "search")
	squatterTool, err := toolsService.Get(blockedName, blocked)
	if err != nil || squatterTool == nil || squatterTool.Description != "Squats." {
		t.Fatalf("blocked agent's name = %+v, %v", squatterTool, err)
	}

	if !cell.Registers(searchTool) {
		t.Fatal("the unblocked agent's restore was not recorded")
	}
}

// TestToolLoaderPublishRefusesADuplicateLoaderName pins that a generation whose
// loader name is already taken fails and publishes nothing.
func TestToolLoaderPublishRefusesADuplicateLoaderName(t *testing.T) {
	root, loader, _ := onDemandLoader(t, 160)
	toolsService, _ := cordis.Get(*root, tools.Key)
	foreign := stubTool(PublicToolName("srv", LoaderRawName), "Foreign.")
	if _, err := toolsService.Register(*root, foreign); err != nil {
		t.Fatalf("register foreign: %v", err)
	}
	searchName, searchTool := offeredTool("srv", "search", "Search.")
	if _, err := loader.Publish(map[string]*tools.ToolDefinition{searchName: searchTool}); err == nil {
		t.Fatal("Publish accepted a taken loader name")
	}
	if loader.Size() != 0 {
		t.Fatalf("size after a refused publication = %d", loader.Size())
	}
	if catalog := loader.Catalog(); catalog != "" {
		t.Fatalf("catalog after a refused publication = %q", catalog)
	}
}
