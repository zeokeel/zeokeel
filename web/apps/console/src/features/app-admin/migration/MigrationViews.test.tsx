import type { DraftPlanOutput, Migration } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../../shared/testing.tsx'
import type { VersionRow } from './history.ts'
import { MigrationView, PlanSummary, PlanView, RollbackPlan, VersionHistory } from './MigrationViews.tsx'

const plan: DraftPlanOutput = {
  risk: 'high',
  text: '新增列 <b>x</b>',
  executable: true,
  contentHash: 'h1',
  changes: [{ change: 'modified', kind: 'Object', name: 'thing', id: 'obj_1' }],
  plan: {
    app: 'a',
    risk: 'high',
    steps: [
      {
        seq: 1,
        phase: 'expand',
        kind: 'add_column',
        table: 't1',
        statements: ['ALTER TABLE t1 ADD x'],
        supported: true,
      },
    ],
    notes: ['需要回填'],
    blocked: null,
  },
}

describe('PlanView（发布前展示迁移计划，第 12.5 节）', () => {
  it('显示风险、资源差异与说明，文本按纯文本显示', async () => {
    const html = await renderHtml(<PlanView plan={plan} />)
    expect(html).toContain('高')
    expect(html).toContain('thing')
    expect(html).toContain('修改')
    expect(html).toContain('需要回填')
    expect(html).not.toContain('<b>x</b>')
  })
  it('业务摘要在前；步骤与计划说明（SQL）折叠在技术详情中，默认不展开（ADR-040）', async () => {
    const html = await renderHtml(<PlanView plan={{ ...plan, summary: '本次发布：新增 1 个字段，不影响已有数据。' }} />)
    expect(html).toContain('本次发布：新增 1 个字段，不影响已有数据。')
    expect(html).toContain('技术详情')
    expect(html).toContain('对象 · thing')
    expect(html).not.toContain('add_column')
    expect(html).not.toContain('ALTER TABLE')
  })
  it('PlanSummary：摘要与风险（发布面板中在折叠的计划详情之外显示）', async () => {
    const html = await renderHtml(<PlanSummary plan={{ ...plan, summary: '本次发布：删除 1 个字段' }} />)
    expect(html).toContain('本次发布：删除 1 个字段')
    expect(html).toContain('高')
    expect(html).not.toContain('thing')
  })
  it('不可执行或有阻止项时提示', async () => {
    const html = await renderHtml(
      <PlanView
        plan={{
          ...plan,
          executable: false,
          plan: { ...(plan.plan as NonNullable<DraftPlanOutput['plan']>), blocked: ['列被视图引用'] },
        }}
      />,
    )
    expect(html).toContain('列被视图引用')
    expect(html).toContain('data-plan-blocked')
  })
})

const mig: Migration = {
  id: 'mig_1',
  kind: 'publish',
  status: 'failed',
  risk: 'medium',
  planText: '计划',
  phase: 'backfill',
  error: '回填失败',
  createdAt: '2026-12-10T00:00:00Z',
  steps: [
    { seq: 1, phase: 'expand', kind: 'add_column', status: 'done', attempts: 1 },
    {
      seq: 2,
      phase: 'backfill',
      kind: 'backfill',
      status: 'failed',
      attempts: 3,
      progress: { rows: 1200, done: false },
      lastError: '超时',
    },
  ],
}

describe('MigrationView（发布详情 / 迁移进度页）', () => {
  it('显示状态、阶段、当前步骤（中文名）、回填行数、错误与进度', async () => {
    const html = await renderHtml(<MigrationView migration={mig} onResume={() => {}} onAbort={() => {}} />)
    expect(html).toContain('回填')
    expect(html).toContain('回填数据')
    expect(html).toContain('回填失败')
    expect(html).toContain('超时')
    expect(html).toContain('1,200')
    expect(html).toContain('50%')
  })
  it('迁移 ID、步骤表与计划说明折叠在技术详情中，默认不展开', async () => {
    const html = await renderHtml(
      <MigrationView
        migration={{ ...mig, planText: '生成汇总函数 rollup_xsr15（对象 asset）' }}
        onResume={() => {}}
        onAbort={() => {}}
      />,
    )
    expect(html).toContain('技术详情')
    expect(html).not.toContain('mig_1')
    expect(html).not.toContain('add_column')
    expect(html).not.toContain('rollup_xsr15')
  })
  it('有目标版本时显示版本号与发布人', async () => {
    const html = await renderHtml(
      <MigrationView
        migration={{ ...mig, status: 'completed', error: null, toVersionNo: 3, createdBy: 'u1' }}
        userName={(id) => (id === 'u1' ? '张三' : '')}
        onResume={() => {}}
        onAbort={() => {}}
      />,
    )
    expect(html).toContain('v3')
    expect(html).toContain('张三')
  })
  it('完成后不显示 "阶段"（内部的迁移阶段名对已完成的发布没有意义，ADR-132）', async () => {
    const done = await renderHtml(
      <MigrationView
        migration={{ ...mig, status: 'completed', phase: 'switch', error: null }}
        onResume={() => {}}
        onAbort={() => {}}
      />,
    )
    expect(done).not.toContain('切换')
    expect(done).not.toMatch(/>阶段</)
  })
  it('失败时显示续跑与中止；完成后不显示', async () => {
    const html = await renderHtml(<MigrationView migration={mig} onResume={() => {}} onAbort={() => {}} />)
    expect(html).toContain('data-action="resume"')
    expect(html).toContain('data-action="abort"')
    const done = await renderHtml(
      <MigrationView migration={{ ...mig, status: 'completed', error: null }} onResume={() => {}} onAbort={() => {}} />,
    )
    expect(done).not.toContain('data-action="resume"')
    expect(done).not.toContain('data-action="abort"')
  })
})

describe('VersionHistory（版本历史）', () => {
  const rows: VersionRow[] = [
    {
      key: 'v2',
      versionNo: 2,
      current: true,
      publishedBy: 'u1',
      publishedAt: '2026-12-02T00:00:00Z',
      summary: '本次发布：新增 1 个字段，不影响已有数据。',
      migration: { ...mig, id: 'mig_01J', status: 'completed', toVersionNo: 2 },
    },
    { key: 'v1', versionNo: 1, current: false, publishedAt: '2026-12-01T00:00:00Z' },
  ]
  it('主列为版本号、发布人、时间与业务摘要，不显示迁移 ID', async () => {
    const html = await renderHtml(<VersionHistory app="a" rows={rows} userName={(id) => (id === 'u1' ? '张三' : '')} />)
    expect(html).toContain('v2')
    expect(html).toContain('v1')
    expect(html).toContain('当前版本')
    expect(html).toContain('张三')
    expect(html).toContain('本次发布：新增 1 个字段，不影响已有数据。')
    expect(html).toContain('/studio/a/versions/mig_01J')
    expect(html).not.toMatch(/>mig_01J</)
  })
})

describe('版本历史 "恢复到此版本"（ADR-097）', () => {
  const rows: VersionRow[] = [
    { key: 'v2', versionNo: 2, current: true },
    { key: 'v1', versionNo: 1, current: false },
    { key: 'mig', current: false },
  ]
  it('只对非当前的已发布版本显示，传入 onRollback 时才显示', async () => {
    const html = await renderHtml(<VersionHistory app="a" rows={rows} userName={() => ''} onRollback={() => {}} />)
    expect(html.match(/data-action="rollback"/g)?.length).toBe(1)
    expect(html).toContain('data-rollback-version="1"')
    expect(html).toContain('恢复到此版本')
    const plain = await renderHtml(<VersionHistory app="a" rows={rows} userName={() => ''} />)
    expect(plain).not.toContain('恢复到此版本')
  })
  it('RollbackPlan：说明、计划摘要与回收站保留天数', async () => {
    const html = await renderHtml(
      <RollbackPlan
        version={1}
        result={{
          draft: { contentHash: 'h1', valid: true, diagnostics: [] },
          plan: { ...plan, summary: '本次发布：删除 1 个字段' },
          trashDays: 30,
        }}
      />,
    )
    expect(html).toContain('版本 1')
    expect(html).toContain('本次发布：删除 1 个字段')
    expect(html).toContain('30 天内可恢复')
  })
  it('RollbackPlan：预览时已有未发布的修改，提示确认后会被覆盖；没有时不提示', async () => {
    const result = { draft: { contentHash: 'h1', valid: true, diagnostics: [] }, plan, trashDays: 30 }
    const html = await renderHtml(<RollbackPlan version={1} result={{ ...result, replacesDraft: true }} />)
    expect(html).toContain('data-rollback-replaces')
    expect(html).toContain('覆盖')
    expect(await renderHtml(<RollbackPlan version={1} result={result} />)).not.toContain('data-rollback-replaces')
  })
  it('RollbackPlan：历史版本在当前环境下有错误时提示修正', async () => {
    const html = await renderHtml(
      <RollbackPlan
        version={1}
        result={{
          draft: {
            contentHash: 'h1',
            valid: false,
            diagnostics: [{ severity: 'error', step: 5, code: 'x', doc: 0, path: '', message: '引用的对象不存在' }],
          },
          trashDays: 30,
        }}
      />,
    )
    expect(html).toContain('1 个问题')
    expect(html).toContain('引用的对象不存在')
  })
})
