// MCP 接入地址与客户端配置片段（第 10.10.2 节，ADR-105）：个人设置 "连接 AI 助手"、平台管理 OAuth 客户端页、
// 应用设置 "MCP 接入" 共用。站点地址取 platform.deployment.info 的 publicUrl（server.public_url），为空时退回当前 origin。

import type { AppItemV2, McpStage } from '@zeokeel/api-client'
import { brandIds } from '@zeokeel/brand'

/** 配置片段中的服务器名称（客户端里显示的连接名，用户可自行改名）。 */
export const MCP_SERVER_NAME = brandIds.id

/** 站点地址：publicUrl 非空时取它，否则取当前页面 origin；去掉末尾斜杠。 */
export function siteBase(publicUrl: string | undefined, origin: string): string {
  const base = publicUrl?.trim() || origin
  return base.replace(/\/+$/, '')
}

/** 各 MCP 端点的完整地址。 */
export function mcpEndpoints(base: string) {
  const app = (key: string) => `${base}/mcp/apps/${encodeURIComponent(key)}`
  return {
    aggregate: `${base}/mcp`,
    platform: `${base}/mcp/platform`,
    app,
    appTest: (key: string) => `${app(key)}/test`,
  }
}

export interface McpAppEndpoint {
  key: string
  name: string
  url: string
  /** 正式版的接入阶段（旧后端缺失）。 */
  stage?: McpStage
}

/** 按应用端点：本人在正式版有角色的已上线应用；接入阶段为关闭的不列出（与聚合地址的范围一致，第 10.10.2 节）。 */
export function mcpAppEndpoints(
  items: ReadonlyArray<Pick<AppItemV2, 'key' | 'name' | 'status' | 'myAccess' | 'branding' | 'mcpStage'>>,
  base: string,
): McpAppEndpoint[] {
  const e = mcpEndpoints(base)
  return items
    .filter((a) => a.status === 'active' && a.myAccess?.prod && a.mcpStage !== 'off')
    .map((a) => ({
      key: a.key,
      name: a.branding?.title || a.name || a.key,
      url: e.app(a.key),
      ...(a.mcpStage ? { stage: a.mcpStage } : {}),
    }))
}

/** 通用客户端配置（mcpServers，标准 Streamable HTTP 写法）；给出 token 时附 Bearer 请求头。 */
export function mcpClientConfig(url: string, token?: string): string {
  const server: Record<string, unknown> = { type: 'http', url }
  if (token) server.headers = { Authorization: `Bearer ${token}` }
  return JSON.stringify({ mcpServers: { [MCP_SERVER_NAME]: server } }, null, 2)
}

/** Claude Code 命令行添加远程 MCP 服务器。 */
export function claudeCodeCommand(url: string): string {
  return `claude mcp add --transport http ${MCP_SERVER_NAME} ${url}`
}
