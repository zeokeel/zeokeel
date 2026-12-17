// 公共 fixture：每个用例自动监听 CSP 违规（出现即失败），mock 用例另有模拟后端。
import { test as base, expect } from '@playwright/test'
import { MockBackend } from '../mock/backend.ts'
import { CrmScenario, PASSWORD } from '../mock/crm.ts'
import { MockMcp } from '../mock/mcp.ts'
import { formatViolations, watchCsp } from './csp.ts'

export { expect }

interface CspFixture {
  /** 本用例中出现的 CSP 违规（第 16.2 节）。 */
  cspViolations: Awaited<ReturnType<typeof watchCsp>>
}

/** 所有用例共用：CSP 违规监听。 */
export const test = base.extend<CspFixture>({
  cspViolations: [
    async ({ context }, use) => {
      const violations = await watchCsp(context)
      await use(violations)
      expect(violations, `出现 CSP 违规：\n${formatViolations(violations)}`).toEqual([])
    },
    { auto: true },
  ],
})

interface MockFixtures {
  backend: MockBackend
  /** 已从模板建好 CRM 应用的场景（第 17.3 节第 1 条的"首次安装"用 freshInstall 选项）。 */
  crm: CrmScenario
  mcp: MockMcp
  freshInstall: boolean
  /** 以某个用户登录（mock 会话直接建立，不走登录页）。 */
  loginAs: (username: string) => Promise<void>
}

export const mockTest = test.extend<MockFixtures>({
  freshInstall: [false, { option: true }],
  backend: async ({ context }, use) => {
    const b = new MockBackend()
    await b.install(context)
    await use(b)
  },
  crm: async ({ backend, freshInstall }, use) => {
    await use(new CrmScenario(backend, { withApp: !freshInstall }))
  },
  mcp: async ({ backend, crm: _crm, baseURL }, use) => {
    await use(new MockMcp(backend, baseURL ?? ''))
  },
  loginAs: async ({ backend, crm: _crm }, use) => {
    await use(async (username) => {
      const u = backend.users.get(username)
      if (!u || u.password !== PASSWORD) throw new Error(`没有用户 ${username}`)
      backend.session = u
    })
  },
})
