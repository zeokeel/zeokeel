import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AuditDetail, AuditTable } from './AuditPage.tsx'
import { JobDetail, JobKind, JobStatusTag } from './JobsPage.tsx'
import { SystemStatusView } from './SystemStatusPage.tsx'

describe('平台管理视图', () => {
  it('审计参数按纯文本显示（不解释 HTML）', async () => {
    const html = await renderHtml(
      <AuditDetail
        e={{ id: 'a', at: 't', capabilityId: 'x.y', outcome: 'ok', args: { name: '<b>x</b>' }, recordIds: ['r-1'] }}
      />,
    )
    expect(html).toContain('&lt;b&gt;x&lt;/b&gt;')
    expect(html).not.toContain('<b>x</b>')
    expect(html).toContain('r-1')
  })

  it('审计列表没有结果：说明原因并提示换筛选条件，而不是只写 "暂无数据"', async () => {
    const html = await renderHtml(<AuditTable rows={[]} userName={() => ''} capabilityTitle={(id) => id} />)
    expect(html).toContain('没有符合条件的操作记录')
    expect(html).toContain('换个时间范围或筛选条件再试')
  })

  it('审计列表：本地时间、用户姓名、能力标题与结果名称', async () => {
    const html = await renderHtml(
      <AuditTable
        rows={[
          {
            id: 'a1',
            at: '2026-01-01T00:00:00Z',
            userId: 'u-1',
            channel: 'ui',
            capabilityId: 'platform.ui.preferences.set',
            outcome: 'ok',
            durationMs: 12,
          },
        ]}
        userName={(id) => (id === 'u-1' ? '张三' : '')}
        capabilityTitle={(id) => (id === 'platform.ui.preferences.set' ? '保存个人偏好' : id)}
      />,
    )
    expect(html).not.toContain('2026-01-01T00:00:00Z')
    expect(html).toContain('张三')
    expect(html).toContain('保存个人偏好')
    expect(html).toContain('成功')
    expect(html).toContain('界面')
    expect(html).toContain('12 ms')
  })

  it('任务状态与详情（中英文）', async () => {
    expect(await renderHtml(<JobStatusTag status="failed" />)).toContain('失败')
    expect(await renderHtml(<JobStatusTag status="failed" />, 'en-US')).toContain('Failed')
    const html = await renderHtml(
      <JobDetail
        job={{
          id: 'j1',
          queue: 'default',
          kind: 'export',
          status: 'failed',
          lastError: '磁盘已满',
          createdAt: '2026-01-01',
        }}
      />,
    )
    expect(html).toContain('磁盘已满')
    expect(html).toContain('export')
  })

  it('任务类型与时间按业务语言显示', async () => {
    const html = await renderHtml(
      <JobDetail
        job={{
          id: 'j2',
          queue: 'maintenance',
          kind: 'app.delete',
          status: 'succeeded',
          createdAt: '2026-01-01T00:00:00Z',
        }}
      />,
    )
    expect(html).toContain('删除应用')
    expect(html).not.toContain('2026-01-01T00:00:00Z')
    expect(await renderHtml(<JobKind kind="system.task" />)).toContain('系统定时维护')
    // 未登记的类型给业务名 "后台任务"，不显示内部类型名（与后端通知一致，ADR-140）
    const unknown = await renderHtml(<JobKind kind="x.unknown" />)
    expect(unknown).toContain('后台任务')
    expect(unknown).not.toContain('x.unknown')
  })

  it('后端会提交的任务类型都有业务名（含导入应用、离职交接、服务时限等）', async () => {
    const kinds = [
      'app.export',
      'app.provision',
      'app.delete',
      'app.import',
      'app.import_data',
      'app.search_reindex',
      'approval.execute',
      'approval.timeout',
      'data.bulk_delete',
      'data.bulk_transition',
      'data.bulk_update',
      'data.export',
      'data.import',
      'data.purge_deleted',
      'idp.sync',
      'migration.run',
      'migration.drift_check',
      'notify.channel',
      'notify.deliver',
      'notify.im',
      'platform.handover',
      'schema.alias_expiry',
      'search.index',
      'search.semantic_backfill',
      'sla.eval',
      'sla.recalc',
      'system.task',
      'testenv.clear',
      'testenv.provision',
      'testenv.reset',
      'testenv.seed',
      'testenv.sync',
      'todo.sync',
      'trash.purge',
      'webhook.deliver',
      'workflow.listen',
      'workflow.step',
      'workflow.trigger',
      'file.extract_text',
    ]
    for (const k of kinds) {
      const html = await renderHtml(<JobKind kind={k} />)
      expect(html, k).not.toContain('后台任务')
      expect(html, k).not.toContain(k)
    }
  })

  it('系统状态：版本、数据库、实例与队列', async () => {
    const html = await renderHtml(
      <SystemStatusView
        s={{
          version: '1.2.3',
          checkedAt: '2026-01-01T00:00:00Z',
          database: { serverVersion: '19.0', schemaVersion: 7 },
          instances: [{ id: 'i1', hostname: 'node-a', alive: false, version: '1.2.3', roles: ['web'] }],
          jobs: [{ queue: 'default', queued: 4, running: 1, failed24h: 2 }],
          apps: { active: 3, disabled: 1 },
        }}
      />,
      'en-US',
    )
    expect(html).toContain('1.2.3')
    expect(html).toContain('19.0')
    expect(html).toContain('node-a')
    expect(html).toContain('Down')
    expect(html).toContain('default')
    expect(html).not.toContain('2026-01-01T00:00:00Z')
  })

  it('系统状态：助理 / 计费 / 运行环境健康卡业务化显示并可点去处理（ADR-248）', async () => {
    const html = await renderHtml(
      <SystemStatusView
        s={{
          checkedAt: '2026-01-01T00:00:00Z',
          database: { serverVersion: '19.0', schemaVersion: 7 },
          instances: [],
          jobs: [],
          apps: {},
          health: {
            assistant: { status: 'degraded', running: 2, waiting: 1, blocked24h: 25, failed24h: 0, done24h: 9 },
            billing: { status: 'ok', enforced: false },
            runtime: { status: 'off', enabled: false, reason: '用户隔离运行时未启用' },
          },
        }}
      />,
    )
    expect(html).toContain('助理任务')
    expect(html).toContain('需要关注')
    expect(html).toContain('只记录用量，不拦截')
    expect(html).toContain('助理电脑未启用')
    expect(html).toContain('href="/admin/assistant"')
    expect(html).toContain('href="/admin/models/billing"')
    expect(html).toContain('href="/admin/runtime"')
    expect(html).not.toContain('blocked24h')
    // 24 小时内卡住 > 0 时用警告语义；为 0 的项保持中性
    expect(html).toMatch(/24 小时内卡住[\s\S]{0,200}?data-zk="health-fact-warning"[^>]*>25</)
    expect((html.match(/data-zk="health-fact-warning"/g) ?? []).length).toBe(1)
    // 命名统一为「模型与计费」（链接与计费健康卡标题），不再出现 "用量与计费"
    expect(html).toContain('前往模型与计费')
    expect(html).not.toContain('去用量与计费')
    expect(html).toContain('模型与计费')
  })

  it('系统状态：运维检查卡显示 doctor 检查与最终失败任务的错误（ADR-481）', async () => {
    const html = await renderHtml(
      <SystemStatusView
        s={{
          checkedAt: '2026-01-01T00:00:00Z',
          database: { serverVersion: '19.0', schemaVersion: 7 },
          instances: [],
          jobs: [],
          apps: {},
          health: {
            assistant: { status: 'ok' },
            billing: { status: 'ok', enforced: false },
            runtime: { status: 'ok', enabled: true },
            ops: {
              checks: [
                { id: 'sandbox_rootfs', name: '沙箱基础镜像存在', status: 'ok', message: '基础镜像 abc' },
                {
                  id: 'disk_space',
                  name: '数据目录磁盘剩余空间',
                  status: 'warning',
                  message: '以下目录剩余空间不足',
                  details: ['数据目录 /var/lib：剩余 1.0 GiB（2.0%）'],
                },
              ],
              failedJobs: [
                {
                  id: 'j1',
                  queue: 'import',
                  kind: 'data.import',
                  finishedAt: '2026-01-01T00:00:00Z',
                  lastError: '连接 <b>超时</b>',
                },
              ],
            },
          },
        }}
      />,
    )
    expect(html).toContain('data-testid="system-ops"')
    expect(html).toContain('运维检查')
    expect(html).toContain('沙箱基础镜像存在')
    expect(html).toContain('数据目录 /var/lib：剩余 1.0 GiB（2.0%）')
    expect(html).toContain('近 24 小时最终失败的任务')
    expect(html).toContain('data.import')
    // 错误原文按纯文本显示
    expect(html).toContain('连接 &lt;b&gt;超时&lt;/b&gt;')
    expect(html).not.toContain('2026-01-01T00:00:00Z')
  })

  it('系统状态：24 小时内卡住为 0 时不加警告样式', async () => {
    const html = await renderHtml(
      <SystemStatusView
        s={{
          checkedAt: '2026-01-01T00:00:00Z',
          database: { serverVersion: '19.0', schemaVersion: 7 },
          instances: [],
          jobs: [],
          apps: {},
          health: {
            assistant: { status: 'ok', running: 1, waiting: 0, blocked24h: 0, failed24h: 0, done24h: 3 },
            billing: { status: 'ok', enforced: false },
            runtime: { status: 'off', enabled: false },
          },
        }}
      />,
    )
    expect(html).toContain('24 小时内卡住')
    expect(html).not.toContain('health-fact-warning')
  })

  it('系统状态：AI 模型的状态链接到 /admin/models', async () => {
    const html = await renderHtml(
      <SystemStatusView
        s={{
          checkedAt: '2026-01-01T00:00:00Z',
          database: { serverVersion: '19.0', schemaVersion: 7 },
          instances: [],
          jobs: [],
          apps: {},
          assistant: { enabled: true, configured: false },
        }}
      />,
    )
    expect(html).toContain('href="/admin/models"')
    expect(html).toContain('未配置')
    expect(html).toContain('前往模型与计费')
  })
})
