// 角色名字面量守卫的单元测试（ADR-232：界面不得按角色名判断权限）。运行：node --test scripts/role-literals/
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { findViolations, isExempt } from './check.mjs'

test('非测试源码中的平台角色名字面量与 roles.includes(admin) 报错', () => {
  const v = findViolations(
    'apps/console/src/x.ts',
    [
      'const ok = 1',
      "if (roles.includes('platform_admin')) {}",
      'const r = "org_admin"',
      'const a = `auditor`',
      "x === 'app_creator'",
      "if (m.user.roles.includes('admin')) {}",
      'if (roles.includes( "admin" )) {}',
    ].join('\n'),
  )
  assert.deepEqual(
    v.map((x) => x.line),
    [2, 3, 4, 5, 6, 7],
  )
  assert.match(v[0].text, /platform_admin/)
})

test('不误报：对象键、相近的名字、注释中的说明', () => {
  const v = findViolations(
    'packages/ui/src/a.ts',
    [
      'const t = { platform_admin: "平台管理员" }',
      "const k = 'platform_admins'",
      "const s = 'admin.users'",
      "// 不再判断 'platform_admin'",
      " * 例如 roles.includes('admin')",
      "roles.includes('admin.x')",
    ].join('\n'),
  )
  assert.deepEqual(v, [])
})

test('白名单：测试文件、测试夹具、i18n 文案、"我的身份" 显示映射', () => {
  for (const p of [
    'apps/console/src/a.test.ts',
    'apps/console/src/a.test.tsx',
    'apps/console/src/shared/permissions.fixtures.ts',
    'apps/console/src/features/workbench/i18n.ts',
    'apps/console/src/features/platform-admin/i18n.lazy.ts',
    'packages/i18n/src/zh.ts',
    'apps/mobile/src/pages/MePage.tsx',
    'apps/console/src/features/platform-admin/PlatformRolesPage.tsx',
  ])
    assert.equal(isExempt(p), true, p)
  for (const p of ['apps/console/src/shell/useConsole.ts', 'packages/renderer/src/siteStatus.ts'])
    assert.equal(isExempt(p), false, p)
})
