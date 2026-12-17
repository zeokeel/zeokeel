#!/usr/bin/env node
// 角色名字面量守卫（ADR-232、第 12.11.5 节）：界面的入口、页面、按钮可见性只读 platform.me.permissions
// 与 /api/capabilities，不得按角色名判断。apps/** 与 packages/** 的非测试源码中禁止出现平台角色名字面量
// 'platform_admin' | 'org_admin' | 'auditor' | 'app_creator' 与 roles.includes('admin')。
// 白名单：测试与测试夹具、i18n 文案文件、"我的身份" 显示映射、平台角色管理页（角色键是被管理的数据）。
import { readdirSync, readFileSync } from 'node:fs'
import { join, relative, sep } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROLE_LITERAL = /(['"`])(platform_admin|org_admin|auditor|app_creator)\1/
const ADMIN_INCLUDES = /\broles\??\.includes\(\s*(['"`])admin\1\s*\)/
const SOURCE = /\.(ts|tsx|js|jsx|mjs)$/

/** 白名单文件（相对 web/ 的路径）。 */
const EXEMPT_FILES = new Set([
  // "我的身份" 显示映射（第 12.11.5 节允许）
  'apps/mobile/src/pages/MePage.tsx',
  // 平台角色管理：角色键是被管理的数据，不用于判断本人权限
  'apps/console/src/features/platform-admin/PlatformRolesPage.tsx',
])

/** 是否豁免检查：测试、测试夹具、i18n 文案、白名单文件。 */
export function isExempt(path) {
  const p = path.split(sep).join('/')
  if (EXEMPT_FILES.has(p)) return true
  if (/\.(test|spec)\.[cm]?[jt]sx?$/.test(p) || /\.fixtures\.[jt]sx?$/.test(p)) return true
  if (p.includes('/__tests__/') || p.includes('/test/')) return true
  if (/(^|\/)i18n(\.lazy)?\.[jt]sx?$/.test(p) || p.startsWith('packages/i18n/')) return true
  return false
}

/** 找出一段源码中的违规行（跳过注释行）。 */
export function findViolations(path, text) {
  const out = []
  text.split('\n').forEach((raw, i) => {
    const line = raw.trim()
    if (line.startsWith('//') || line.startsWith('*') || line.startsWith('/*')) return
    if (ROLE_LITERAL.test(line) || ADMIN_INCLUDES.test(line)) out.push({ path, line: i + 1, text: line })
  })
  return out
}

function* walk(dir) {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.name === 'node_modules' || e.name === 'dist' || e.name.startsWith('.')) continue
    const p = join(dir, e.name)
    if (e.isDirectory()) yield* walk(p)
    else if (SOURCE.test(e.name)) yield p
  }
}

/** 扫描 web/apps 与 web/packages，返回全部违规。 */
export function scan(root) {
  const out = []
  for (const top of ['apps', 'packages']) {
    for (const file of walk(join(root, top))) {
      const rel = relative(root, file).split(sep).join('/')
      if (isExempt(rel)) continue
      out.push(...findViolations(rel, readFileSync(file, 'utf8')))
    }
  }
  return out
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  const root = join(fileURLToPath(new URL('.', import.meta.url)), '..', '..')
  const v = scan(root)
  if (v.length) {
    for (const x of v)
      console.error(`${x.path}:${x.line}: 不得按角色名判断权限，改读 platform.me.permissions（ADR-232）：${x.text}`)
    process.exit(1)
  }
}
