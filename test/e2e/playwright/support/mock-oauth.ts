// mock 项目的 OAuth 浏览器步骤（授权页由真实前端渲染，客户端侧由 MockMcp 模拟）。
import { expect, type Page } from '@playwright/test'
import { type MockMcp, REDIRECT_URI } from '../mock/mcp.ts'
import { ConsentPage } from '../pages/index.ts'

/** 在浏览器中完成授权：打开授权页 → 允许 → 回调地址带授权码；客户端用 code_verifier 换 token。 */
export async function authorizeInBrowser(page: Page, mcp: MockMcp, scopes: string[]): Promise<string> {
  await page
    .context()
    .route(`${REDIRECT_URI}**`, (r) =>
      r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>callback</title>ok' }),
    )
  const auth = mcp.authorize(scopes)
  await page.goto(auth.consentPath)
  const consent = new ConsentPage(page)
  await expect(consent.card().getByText('Example Agent')).toBeVisible()
  // CIMD 客户端运行在本机回调地址：提示无法验证发布者
  await expect(consent.card().getByText('该客户端运行在本机，无法验证其发布者')).toBeVisible()
  for (const s of scopes) await expect(consent.scope(s)).toBeVisible()
  await consent.approve()
  await page.waitForURL(`${REDIRECT_URI}**`)
  const cb = new URL(page.url())
  expect(cb.searchParams.get('state')).toBe(auth.state)
  const code = cb.searchParams.get('code')
  expect(code).toBeTruthy()
  return mcp.token(code ?? '', auth.verifier)
}
