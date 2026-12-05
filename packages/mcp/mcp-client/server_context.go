// Port of DSH packages/mcp/mcp-client/src/server-context.ts: publish
// connection-owned MCP resources and literal server instructions.

package mcpclient

import (
	"encoding/json"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	mcpresources "github.com/zeokeel/zeokeel/packages/mcp/mcp-resources"
)

// ServerContext is the connection-owned value the resource and prompt
// consumers read.
type ServerContext struct {
	// Resources is resource access through the current generation.
	Resources mcpresources.McpResourceProvider
	// Instructions reads the last successfully connected server's attributed
	// instructions ("" when none is active).
	Instructions func() string
}

// RegisterServerContext contributes server context to the services enabled by
// this composition.
func RegisterServerContext(ctx cordis.Context, server string, connection ServerContext) error {
	if _, err := ctx.Inject([]string{mcpresources.ServiceName}, func(inner cordis.Context) error {
		service, ok := cordis.Get(inner, mcpresources.Key)
		if !ok {
			return nil
		}
		_, err := service.Register(server, connection.Resources)
		return err
	}); err != nil {
		return err
	}
	if _, err := ctx.Inject([]string{systemprompt.ServiceName}, func(inner cordis.Context) error {
		service, ok := cordis.Get(inner, systemprompt.Key)
		if !ok {
			return nil
		}
		superseded := "The earlier instructions supplied by MCP server " + quoteJSON(server) + " no longer apply."
		interpolate := false
		_, err := service.Section(inner, systemprompt.PromptSection{
			Name:        "mcp:" + server,
			Order:       service.GetSectionOrder("MCP_SERVERS"),
			Interpolate: &interpolate,
			TextFunc:    func(*systemprompt.AssembleContext) string { return connection.Instructions() },
			Replacement: &superseded,
			Retirement:  &superseded,
		})
		return err
	}); err != nil {
		return err
	}
	return nil
}

// quoteJSON renders one string as a JSON literal (JS JSON.stringify).
func quoteJSON(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%q", value)
	}
	return string(encoded)
}
