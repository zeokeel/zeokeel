import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  ApiError,
  createApiClient,
  emptySkillForm,
  MY_SKILLS_KEY,
  type MySkillItem,
  type SkillOverview,
} from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../../shared/testing.tsx'
import { MySkillsPage } from './MySkillsPage.tsx'
import { SkillEditorForm } from './SkillEditor.tsx'
import { SkillSuggestHintView } from './SkillSuggestHint.tsx'
import { PersonalSkillsOverviewView } from './SkillsAdminOverview.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

const item = (o: Partial<MySkillItem> = {}): MySkillItem => ({
  id: 's1',
  name: 'personal-0123456789ab',
  title: '月度报销汇总',
  description: '整理上月报销并发给财务',
  when: '每月初整理上月报销',
  source: 'mine',
  scopeLevel: 'personal',
  ownerDeptId: null,
  status: 'enabled',
  shareRequested: false,
  fileCount: 1,
  noteCount: 2,
  stepCount: 3,
  lastSuccessAt: '2026-12-10T08:00:00Z',
  stale: false,
  createdAt: '2026-11-01T00:00:00Z',
  updatedAt: '2026-12-10T08:00:00Z',
  ...o,
})

function wrap(qc: QueryClient, node: ReactNode) {
  return (
    <QueryClientProvider client={qc}>
      <RendererProvider client={never}>
        <App>{node}</App>
      </RendererProvider>
    </QueryClientProvider>
  )
}

async function renderPage(
  opts: { items?: MySkillItem[]; mineCount?: number; error?: unknown; lng?: string; path?: string } = {},
) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  if (opts.error === undefined)
    qc.setQueryData(MY_SKILLS_KEY, {
      items: opts.items ?? [],
      mineCount: opts.mineCount ?? (opts.items ?? []).filter((i) => i.source === 'mine').length,
      mineLimit: 100,
    })
  else
    await qc.prefetchQuery({
      queryKey: MY_SKILLS_KEY,
      queryFn: async () => {
        throw opts.error
      },
      retry: false,
    })
  return renderHtml(wrap(qc, <MySkillsPage />), opts.lng ?? 'zh-CN', opts.path ?? '/assistant/skills')
}

describe('我的技能页（ADR-335～338）', () => {
  it('列出个人技能与团队技能：来源、状态、最近成功使用、经验数，不显示技能标识', async () => {
    const html = await renderPage({
      items: [
        item(),
        item({
          id: 's2',
          name: 'contract-review',
          title: '合同审核',
          source: 'team',
          scopeLevel: 'org',
          status: 'disabled',
          lastSuccessAt: null,
          fileCount: 0,
          noteCount: 0,
          stepCount: 0,
        }),
        item({ id: 's3', title: '周报', status: 'trial', stale: true, shareRequested: true }),
      ],
    })
    expect(html).toContain('我的技能')
    expect(html).toContain('月度报销汇总')
    expect(html).toContain('合同审核')
    expect(html).toContain('data-source="mine"')
    expect(html).toContain('data-source="team"')
    expect(html).toContain('全公司')
    expect(html).toContain('试用中')
    expect(html).toContain('已停用')
    expect(html).toContain('最近成功使用')
    expect(html).toContain('还没有成功使用过')
    expect(html).toContain('超过 90 天没有成功用过')
    expect(html).toContain('已申请分享给团队')
    expect(html).toContain('3 个步骤')
    expect(html).toContain('2 条经验')
    expect(html).toContain('我创建的 2 / 100')
    expect(html).toContain('data-action="skill-create"')
    expect(html).toContain('data-action="skill-from-chat"')
    // 不出现技术标识
    expect(html).not.toContain('personal-0123456789ab')
    expect(html).not.toContain('contract-review')
    expect(html).not.toContain('Skill')
  })

  it('筛选：?tab=team 只显示团队技能；没有时给出对应空态', async () => {
    const items = [item(), item({ id: 's2', title: '合同审核', source: 'team', scopeLevel: 'org' })]
    const team = await renderPage({ items, path: '/assistant/skills?tab=team' })
    expect(team).toContain('合同审核')
    expect(team).not.toContain('月度报销汇总')
    const mineOnly = await renderPage({ items: [item()], path: '/assistant/skills?tab=team' })
    expect(mineOnly).toContain('管理员还没有给你分发团队技能')
  })

  it('空态：说明怎么得到技能，并给出两种开始方式', async () => {
    const html = await renderPage({ items: [] })
    expect(html).toContain('data-zk="empty"')
    expect(html).toContain('还没有技能')
    expect(html).toContain('把对话总结成技能')
    expect((html.match(/data-action="skill-from-chat"/g) ?? []).length).toBeGreaterThanOrEqual(2)
    const en = await renderPage({ items: [], lng: 'en-US' })
    expect(en).toContain('No skills yet')
  })

  it('达到上限：新建与生成不可用并说明原因', async () => {
    const html = await renderPage({ items: [item()], mineCount: 100 })
    expect(html).toContain('已达到 100 个上限')
  })

  it('读取失败显示重试；加载中显示骨架屏', async () => {
    const err = await renderPage({ error: new ApiError(503, { code: 'unavailable', message: 'x', retryable: true }) })
    expect(err).toContain('data-state="error"')
    expect(err).not.toContain('还没有技能')
    const qc = new QueryClient()
    const loading = await renderHtml(wrap(qc, <MySkillsPage />))
    expect(loading).toContain('ant-skeleton')
  })
})

describe('技能编辑器', () => {
  it('分区：基本信息、开始前需要的信息、步骤（三种门控）、产出、经验笔记；草稿提示', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <SkillEditorForm
          value={{
            ...emptySkillForm(),
            title: '月度报销汇总',
            when: '每月初',
            steps: [
              { title: '导出报销单', detail: '', gate: 'auto' },
              { title: '把汇总表发给财务', detail: '', gate: 'confirm' },
            ],
            inputs: [{ name: '月份', description: '', required: true }],
            outputs: [{ kind: 'file', description: '汇总表' }],
            notes: [{ text: '财务邮箱改成了 fin@corp', verified: '2026-11' }],
          }}
          onChange={() => {}}
          draft="model"
        />,
      ),
    )
    expect(html).toContain('这是根据对话整理的草稿')
    expect(html).toContain('什么时候用')
    expect(html).toContain('开始前需要的信息')
    expect(html).toContain('需要我确认')
    expect(html).toContain('自动做')
    expect(html).toContain('做完应该得到')
    expect(html).toContain('经验笔记')
    expect(html).toContain('已验证：2026-11')
    expect(html).toContain('data-zk="skill-step"')
  })

  it('模型不可用时的基础草稿提示；校验问题就地显示', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <SkillEditorForm value={emptySkillForm()} onChange={() => {}} draft="basic" showProblems />,
      ),
    )
    expect(html).toContain('模型暂不可用')
    expect(html).toContain('请填写名称')
    expect(html).toContain('请至少写一个步骤或补充指引')
  })

  it('团队技能只读', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <SkillEditorForm
          value={{ ...emptySkillForm(), title: '合同审核', when: '审合同', instructions: '逐条检查' }}
          onChange={() => {}}
          readOnly
        />,
      ),
    )
    expect(html).toContain('团队技能由管理员维护')
    expect(html).not.toContain('data-action="skill-add-step"')
    // 只读时不显示空分区与编辑提示
    expect(html).not.toContain('开始前需要的信息')
    expect(html).not.toContain('请设为 "需要我确认"')
    expect(html).not.toContain('一句话说明')
    expect(html).toContain('逐条检查')
  })
})

describe('完成多步任务后的轻提示', () => {
  it('一行提示 + 存为技能 / 不再提示', async () => {
    const html = await renderHtml(<SkillSuggestHintView onSave={() => {}} onDismiss={() => {}} />)
    expect(html).toContain('要把这次做法存为技能吗？')
    expect(html).toContain('data-action="skill-suggest-save"')
    expect(html).toContain('data-action="skill-suggest-dismiss"')
  })
})

describe('管理员：员工的个人技能概况', () => {
  const ov: SkillOverview = {
    total: 12,
    owners: 5,
    shareRequests: [
      {
        id: 'p1',
        title: '月度报销汇总',
        when: '每月初',
        ownerId: 'u1',
        ownerName: '张三',
        requestedAt: '2026-12-10T08:00:00Z',
      },
    ],
  }
  it('只显示数量与分享申请；可设为团队技能', async () => {
    const html = await renderHtml(
      wrap(new QueryClient(), <PersonalSkillsOverviewView data={ov} onPromote={() => {}} />),
    )
    expect(html).toContain('5 位员工共创建了 12 个个人技能')
    expect(html).toContain('月度报销汇总')
    expect(html).toContain('张三')
    expect(html).toContain('data-action="skill-promote"')
  })
  it('没有申请时说明', async () => {
    const html = await renderHtml(
      wrap(
        new QueryClient(),
        <PersonalSkillsOverviewView data={{ total: 0, owners: 0, shareRequests: [] }} onPromote={() => {}} />,
      ),
    )
    expect(html).toContain('暂无员工申请分享')
  })
})
