// 从规格第 16.2 节的响应头代码块中解析主站 CSP（未配置独立文件域名：去掉 [<files.public_url>] 占位）。
// static-server.mjs 与用例都用它对照，保证 mock 的 CSP 与规格、internal/web 一致。
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

export const SPEC_FILE = fileURLToPath(new URL('../../../../docs/spec/16-security.md', import.meta.url))

export function cspFromSpec(text = readFileSync(SPEC_FILE, 'utf8')) {
  const section = text.split(/^## 16\.2 /m)[1]?.split(/^## /m)[0] ?? ''
  const block = section.match(/```\n([\s\S]*?)```/)?.[1] ?? ''
  const m = block.match(/Content-Security-Policy:([\s\S]*?)\n(?=[A-Z][A-Za-z-]+:)/)
  if (!m) throw new Error('规格第 16.2 节中找不到 Content-Security-Policy')
  return m[1]
    .replace(/\s*\[<files\.public_url>\]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
    .replace(/;$/, '')
}
