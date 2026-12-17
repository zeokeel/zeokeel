import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, createApiClient, MY_SKILLS_KEY, type MySkillItem } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { MOBILE_CONNECTORS_KEY } from './ConnectorsPage.tsx'
import { MobileSkillsPage } from './SkillsPage.tsx'

const wrap = (qc: QueryClient) => (
  <QueryClientProvider client={qc}>
    <RendererProvider client={createApiClient({ transport: () => new Promise<Response>(() => {}) })}>
      <MobileSkillsPage />
    </RendererProvider>
  </QueryClientProvider>
)

const item = (o: Partial<MySkillItem> = {}): MySkillItem => ({
  id: 's1',
  name: 'personal-0123456789ab',
  title: '月度报销汇总',
  when: '每月初整理上月报销',
  source: 'mine',
  scopeLevel: 'personal',
  ownerDeptId: null,
  status: 'enabled',
  shareRequested: false,
  fileCount: 0,
  noteCount: 0,
  stepCount: 3,
  lastSuccessAt: null,
  stale: false,
  createdAt: '2026-12-01T00:00:00Z',
  updatedAt: '2026-12-01T00:00:00Z',
  ...o,
})

// 移动端 "我的" → 我的技能（ADR-336）：查看、启用 / 停用、删除；新建与编辑在电脑上
describe('MobileSkillsPage', () => {
  it('列出个人与团队技能：来源、状态、开关；个人技能可删除；不显示技能标识', async () => {
    const qc = new QueryClient()
    qc.setQueryData(MY_SKILLS_KEY, {
      items: [
        item(),
        item({
          id: 's2',
          name: 'contract-review',
          title: '合同审核',
          source: 'team',
          scopeLevel: 'org',
          status: 'disabled',
        }),
        item({ id: 's3', title: '周报', status: 'trial', stale: true }),
      ],
      mineCount: 2,
      mineLimit: 100,
    })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('data-zk="m-skills"')
    expect(html).toContain('月度报销汇总')
    expect(html).toContain('合同审核')
    expect(html).toContain('试用中')
    expect(html).toContain('超过 90 天')
    expect(html).toContain('data-action="m-skill-toggle"')
    expect((html.match(/data-action="m-skill-delete"/g) ?? []).length).toBe(2)
    expect(html).toContain('在电脑上')
    expect(html).not.toContain('personal-0123456789ab')
    expect(html).not.toContain('contract-review')
  })

  it('空态与出错', async () => {
    const qc = new QueryClient()
    qc.setQueryData(MY_SKILLS_KEY, { items: [], mineCount: 0, mineLimit: 100 })
    expect(await renderHtml(wrap(qc))).toContain('还没有技能')
    const qe = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
    await qe.prefetchQuery({
      queryKey: MY_SKILLS_KEY,
      queryFn: async () => {
        throw new ApiError(503, { code: 'unavailable', message: 'x', retryable: true })
      },
      retry: false,
    })
    expect(await renderHtml(wrap(qe))).toContain('data-action="retry"')
  })
  it('随连接器提供的技能（ADR-419）：只读列出，未授权时提示去授权；未开通的不列', async () => {
    const qc = new QueryClient()
    qc.setQueryData(MY_SKILLS_KEY, { items: [], mineCount: 0, mineLimit: 100 })
    qc.setQueryData(MOBILE_CONNECTORS_KEY, {
      customAllowed: false,
      items: [
        {
          name: 'lark',
          title: '飞书',
          abilities: [],
          status: 'not_connected',
          statusText: '',
          hint: '',
          action: 'authorize',
          enabled: true,
          skills: [
            { key: 'lark/im', title: '飞书消息', description: '找群、看聊天记录' },
            { key: 'lark/mail', title: '飞书邮件', description: '飞书邮箱：Use when user mentions 起草邮件' },
          ],
          skillsActive: false,
          skillsHint: '授权飞书后，助理会按这些技能帮你处理飞书里的事',
        },
        {
          name: 'wecom',
          title: '企业微信',
          abilities: [],
          status: 'not_enabled',
          statusText: '',
          hint: '',
          action: 'none',
          enabled: true,
          skills: [],
        },
      ],
    })
    const html = await renderHtml(wrap(qc))
    expect(html).toContain('随飞书连接器提供')
    expect(html).toContain('飞书消息')
    expect(html).toContain('去授权')
    expect(html).toContain('暂未生效')
    expect(html).not.toContain('随企业微信连接器提供')
    expect(html).not.toContain('m-skill-toggle')
    // 官方说明里的英文路由提示不显示（r7 走查）
    expect(html).toContain('找群、看聊天记录')
    expect(html).not.toContain('Use when')
  })
})
