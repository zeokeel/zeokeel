// 第 17.3 节第 8 条（真实后端）：只读 token 调用写工具 → 403 insufficient_scope → 客户端追加授权后成功（第 10.9.4 节）。
import { authorize, callTool, registerClient, rpc } from '../../support/mcp-real.ts'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'

test('路径 8：只读 token 写入 → 403 insufficient_scope → 追加授权后成功 @real', async ({
  page,
  request,
  baseURL,
  world,
  loginAs,
}) => {
  void world
  registerClient()
  const resource = `${baseURL}/mcp/apps/crm`
  await loginAs('sales1', PASSWORDS.sales1)
  const readOnly = await authorize(page, request, resource, 'app:crm:read')
  const stamp = Date.now().toString(36)

  // 直接调用的写工具：exposure: progressive 时对象的 create 为 extended 层（经 catalog_invoke 调用，无法 step-up，
  // 第 10.9.1 节），这里用 core 层的写工具 file_upload（第 10.4.2 节）
  const upload = {
    object: 'opportunity',
    field: 'contract_file',
    name: `scope-${stamp}.pdf`,
    size: 14,
    mime: 'application/pdf',
  }
  const denied = await rpc(request, resource, readOnly, 'tools/call', { name: 'file_upload', arguments: upload })
  expect(denied.status).toBe(403)
  expect(denied.wwwAuthenticate).toContain('insufficient_scope')
  const scope = /scope="([^"]+)"/.exec(denied.wwwAuthenticate)?.[1] ?? ''
  expect(scope).toContain('app:crm:write')
  expect(denied.wwwAuthenticate).toContain('resource_metadata=')

  // step-up：按 WWW-Authenticate 中的 scope 重新授权
  const upgraded = await authorize(page, request, resource, scope)
  const ok = await callTool(page, request, resource, upgraded, 'file_upload', upload)
  expect(String(ok.structured.fileId ?? '')).toMatch(/^[0-9a-f-]{36}$/)
})
