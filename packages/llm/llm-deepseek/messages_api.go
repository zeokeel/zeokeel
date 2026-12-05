// Port of DSH packages/llm/llm-deepseek/src/messages-api.ts.
//
// Shared DeepSeek Messages API endpoint and header policy.

package llmdeepseek

import (
	"net/url"
	"strings"
)

// MessagesFilesBeta is the required opt-in for Messages file operations and
// file-referenced image requests.
const MessagesFilesBeta = "files-api-2025-04-14"

// MessagesToolChangesBeta is the required opt-in for mid-conversation
// `tool_addition` and `tool_removal` blocks.
const MessagesToolChangesBeta = "mid-conversation-tool-changes-2026-07-01"

// MessagesAPIRoot resolves the API root without duplicating an explicit
// provider version path.
func MessagesAPIRoot(baseURL string) string {
	base := strings.TrimRight(baseURL, "/")
	if parsed, err := url.Parse(base); err == nil {
		path := parsed.EscapedPath()
		if path == "" {
			path = "/"
		}
		if strings.HasSuffix(path, "/v1") {
			return base
		}
	}
	return base + "/v1"
}
