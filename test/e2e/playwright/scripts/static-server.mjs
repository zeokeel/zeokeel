// mock 项目的静态服务器：托管前端构建产物（internal/web/dist），带第 16.2 节的安全响应头，
// 非静态资源路径回退到 index.html（前端路由）。后端接口（/api、/auth、/files）由测试中的 page.route 模拟，
// 漏网的请求在这里返回 501，便于定位缺少的模拟。
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { extname, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { cspFromSpec } from './csp-spec.mjs'

const root = resolve(
  process.env.ZEOKEEL_E2E_DIST ?? fileURLToPath(new URL('../../../../internal/web/dist', import.meta.url)),
)
const port = Number(process.env.ZEOKEEL_E2E_MOCK_PORT ?? 4317)

if (!existsSync(join(root, 'index.html'))) {
  console.error(`前端尚未构建：${root}/index.html 不存在。先运行 pnpm -C web -F @zeokeel/console build`)
  process.exit(1)
}

// 启动时把构建产物整体读入内存：同一台机器上并行的前端构建（vite 会先清空 dist）不会让运行中的用例拿到缺文件或半截文件
// （曾导致全量运行时偶发的 ERR_CONNECTION_REFUSED 与 ENOENT）。
const files = new Map()
for (const e of readdirSync(root, { recursive: true, withFileTypes: true })) {
  if (!e.isFile()) continue
  const full = join(e.parentPath, e.name)
  files.set(`/${relative(root, full).split(sep).join('/')}`, readFileSync(full))
}
const indexHtml = files.get('/index.html')

// 第 16.2 节（未配置独立文件域名），与 internal/web 一致（ADR-017：script-src 含 'unsafe-eval'）
const CSP =
  "default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
  "connect-src 'self'; frame-ancestors 'none'; worker-src 'self' blob:; base-uri 'none'; form-action 'self'"

// 启动时对照规格原文：规格修改而这里未同步时拒绝启动
const specCsp = cspFromSpec()
if (specCsp !== CSP) {
  console.error(`静态服务器的 CSP 与规格第 16.2 节不一致：\n  规格：${specCsp}\n  这里：${CSP}`)
  process.exit(1)
}

export const securityHeaders = {
  'Strict-Transport-Security': 'max-age=31536000; includeSubDomains',
  'Content-Security-Policy': CSP,
  'X-Content-Type-Options': 'nosniff',
  'Referrer-Policy': 'strict-origin-when-cross-origin',
  'Permissions-Policy': 'camera=(), microphone=(), geolocation=()',
  'Cross-Origin-Opener-Policy': 'same-origin-allow-popups',
}

// ADR-098：站点页面（移动端 /m、应用站点 /a、/t、公开表单 /p）开放摄像头与定位，其余页面保持禁用（与 internal/web 一致）
const devicePolicy = 'camera=(self), microphone=(), geolocation=(self)'
const devicePath = /^\/(m|a|t|p)(\/|$)/

const types = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json',
  '.webmanifest': 'application/manifest+json',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
  '.woff2': 'font/woff2',
  '.ttf': 'font/ttf',
  '.wasm': 'application/wasm',
}

const backend = /^\/(api|auth|files|oauth|mcp|\.well-known)(\/|$)/

createServer((req, res) => {
  const path = decodeURIComponent(new URL(req.url ?? '/', 'http://x').pathname)
  for (const [k, v] of Object.entries(securityHeaders)) res.setHeader(k, v)
  if (devicePath.test(path)) res.setHeader('Permissions-Policy', devicePolicy)
  if (path === '/healthz') {
    res.writeHead(200, { 'Content-Type': 'text/plain' }).end('ok')
    return
  }
  if (backend.test(path)) {
    res
      .writeHead(501, { 'Content-Type': 'application/json' })
      .end(
        JSON.stringify({ code: 'internal', message: `mock 未处理的后端请求：${req.method} ${path}`, retryable: false }),
      )
    return
  }
  let file = path
  let body = files.get(file)
  if (body === undefined) {
    // 带扩展名的静态资源不存在时 404；其余为前端路由
    if (extname(path) !== '') {
      res.writeHead(404).end()
      return
    }
    // 移动端（/m，第 12.6 节）有自己的入口页
    // 公开表单页（/p/*，第 12.13 节）也由移动端产物提供
    const mobile = (path === '/m' || path.startsWith('/m/') || path.startsWith('/p/')) && files.has('/m/index.html')
    file = mobile ? '/m/index.html' : '/index.html'
    body = mobile ? files.get(file) : indexHtml
  }
  const type = types[extname(file)] ?? 'application/octet-stream'
  res.writeHead(200, {
    'Content-Type': type,
    'Cache-Control': file.endsWith('/index.html') ? 'no-store' : 'public, max-age=31536000, immutable',
  })
  res.end(body)
}).listen(port, '127.0.0.1', () => {
  console.log(`静态服务器：http://127.0.0.1:${port}（${root}）`)
})
