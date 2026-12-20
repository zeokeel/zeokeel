package federation

// MCPPreset 是内置推荐连接（ADR-497）：厂商官方托管的远程 MCP 服务。员工在"自定义连接"里一键连接，
// 平台按 MCP 授权规范自动发现授权服务器、动态注册客户端，员工用自己的账号授权（第 23.5.6.1 节）；
// 连接成功后与员工自己添加的连接一样保存、使用。
type MCPPreset struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

// MCPPresets 来自 DeepSeek dsh 0.3.0-rc.4 内置的连接器（@deepseek-ai/dsh-notion、-tencent-docs、-linear）。
var MCPPresets = []MCPPreset{
	{Key: "notion", Title: "Notion", URL: "https://mcp.notion.com/mcp", Description: "搜索、阅读和编辑你有权限的 Notion 页面与数据库"},
	{Key: "tencent-docs", Title: "腾讯文档", URL: "https://docs.qq.com/openapi/mcp", Description: "查找、阅读和编辑你的腾讯文档、表格"},
	{Key: "linear", Title: "Linear", URL: "https://mcp.linear.app/mcp", Description: "查看和更新你在 Linear 里的议题、项目"},
}
