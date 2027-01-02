import { errorFromResponse } from '@zeokeel/api-client'
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { Table } from 'antd'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it } from 'vitest'
import { ZkThemeProvider } from '../theme/index.ts'
import { AppCard } from './AppCard.tsx'
import { AppIcon } from './AppIcon.tsx'
import { EmptyState, ErrorState, errorText } from './EmptyState.tsx'
import { EnvBadge, EnvBanner } from './Env.tsx'
import { ILLUSTRATIONS, Illustration } from './illustrations.tsx'
import { KpiCard } from './KpiCard.tsx'
import { PageHeader } from './PageHeader.tsx'
import { answersComplete, QuestionCard } from './QuestionCard.tsx'
import { StatusTag } from './StatusTag.tsx'
import { StepWizard } from './StepWizard.tsx'
import { TemplateCard } from './TemplateCard.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})

function stripStyleBlocks(html: string): string {
  let out = ''
  let i = 0
  while (i < html.length) {
    const start = html.indexOf('<style', i)
    if (start < 0) {
      out += html.slice(i)
      break
    }
    out += html.slice(i, start)
    const openEnd = html.indexOf('>', start)
    const close = openEnd < 0 ? -1 : html.indexOf('</style>', openEnd + 1)
    if (openEnd < 0 || close < 0) {
      out += html.slice(start)
      break
    }
    i = close + '</style>'.length
  }
  return out
}

function html(node: ReactNode): string {
  return stripStyleBlocks(
    renderToString(
      <I18nextProvider i18n={i18n}>
        <ZkThemeProvider>{node}</ZkThemeProvider>
      </I18nextProvider>,
    ),
  )
}

describe('EmptyState 两档（ADR-131）', () => {
  it('区块级 inline：一行小图标 + 一句话 + 可选操作，不渲染插画', () => {
    const s = html(
      <EmptyState size="inline" illustration="list" title="还没有联系人" action={<a href="/n">新建联系人</a>} />,
    )
    expect(s).toContain('data-size="inline"')
    expect(s).toContain('还没有联系人')
    expect(s).toContain('新建联系人')
    expect(s).not.toContain('data-zk="illustration"')
  })
  it('compact 按区块级显示（旧写法兼容）', () => {
    const s = html(<EmptyState size="compact" title="还没有关联记录" />)
    expect(s).toContain('data-size="inline"')
    expect(s).not.toContain('data-zk="illustration"')
  })
  it('整页级（default / large）：插画 + 标题 + 说明 + 主操作', () => {
    const s = html(
      <EmptyState title="还没有应用" description="说明" action={<button type="button">新建应用</button>} />,
    )
    expect(s).toContain('data-size="page"')
    expect(s).toContain('data-zk="illustration"')
    expect(s).toContain('说明')
  })
  it('antd 组件没有自定义空状态时用区块级空状态，不出现 antd 默认插画', () => {
    const s = html(<Table rowKey="id" dataSource={[]} columns={[{ title: '名称', dataIndex: 'name' }]} />)
    expect(s).toContain('data-size="inline"')
    expect(s).not.toContain('ant-empty-img')
  })
})

describe('PageHeader', () => {
  it('标题为 h1，操作区在右；无面包屑时不渲染面包屑', () => {
    const s = html(
      <PageHeader title="用户" description="管理平台用户" actions={<button type="button">新建用户</button>} />,
    )
    expect(s).toMatch(/<h1[^>]*>用户<\/h1>/)
    expect(s).toContain('管理平台用户')
    expect(s).toContain('新建用户')
    expect(s).not.toContain('ant-breadcrumb')
  })
  it('v3 页面标题为 24/32（不再用 20px）', () => {
    const s = html(<PageHeader title="用户" />)
    expect(s).toMatch(/<h1[^>]*font-size:24px;line-height:32px/)
  })
  it('三级页面显示面包屑', () => {
    expect(html(<PageHeader title="字段" breadcrumb={[{ title: '数据模型' }, { title: '客户' }]} />)).toContain(
      'ant-breadcrumb',
    )
  })
})

describe('EmptyState', () => {
  it('插图 + 一句话 + 主操作，role=status', () => {
    const s = html(
      <EmptyState illustration="apps" title="还没有应用" action={<button type="button">新建应用</button>} />,
    )
    expect(s).toContain('role="status"')
    expect(s).toContain('<svg')
    expect(s).toContain('还没有应用')
    expect(s).toContain('新建应用')
  })
  it('内置 7 种插图且都能渲染', () => {
    expect(ILLUSTRATIONS).toHaveLength(7)
    for (const n of ILLUSTRATIONS) expect(renderToString(<Illustration name={n} />)).toContain('aria-hidden="true"')
  })
  it('错误变体显示原因与重试', () => {
    const s = html(<ErrorState error={new Error('网络中断')} onRetry={() => {}} />)
    expect(s).toContain('加载失败')
    expect(s).toContain('网络中断')
    expect(s).toContain('重试')
  })
  it('错误态语义：role="alert" 与 data-state="error"（两档都是），空状态仍是 role="status"', () => {
    for (const size of ['default', 'inline'] as const) {
      const s = html(<ErrorState size={size} error={new Error('x')} />)
      expect(s).toContain('role="alert"')
      expect(s).toContain('data-state="error"')
      expect(s).not.toContain('role="status"')
    }
    expect(html(<EmptyState title="空" />)).toContain('role="status"')
  })
  it('平台缺陷：统一文案与编号，不显示能力 ID，不提供重试（ADR-041）', () => {
    const e = errorFromResponse(
      404,
      {
        code: 'not_found',
        message: '能力 crm.role.list 不存在',
        retryable: false,
        details: { reason: 'capability_not_found' },
      },
      'req-7',
    )
    const s = html(<ErrorState error={e} onRetry={() => {}} />)
    expect(s).toContain('平台内部错误，已记录，编号 req-7')
    expect(s).not.toContain('crm.role.list')
    expect(s).not.toContain('重试')
  })
  it('平台缺陷带编号时提供 "复制编号"；无编号时不提供（ADR-467）', () => {
    const e = errorFromResponse(500, {
      code: 'internal',
      message: '内部错误',
      traceId: '01a2895a-9b12-7c6a-baf4-a21f99cf438f',
    })
    const s = html(<ErrorState error={e} />)
    expect(s).toContain('data-action="copy-error-ref"')
    expect(s).toContain('复制编号')
    const n = html(<ErrorState error={errorFromResponse(500, { code: 'internal', message: '内部错误' })} />)
    expect(n).toContain('平台内部错误，已记录')
    expect(n).not.toContain('复制编号')
  })
  it('能力不存在且带 appLoadError：在折叠的技术详情里显示应用加载原因（ADR-467）', () => {
    const e = errorFromResponse(404, {
      code: 'not_found',
      message: '能力 crm.lead.query 不存在',
      traceId: 't-2',
      details: { reason: 'capability_not_found', appLoadError: '对象 lead 的字段 owner 引用了不存在的对象 staff' },
    })
    const s = html(<ErrorState error={e} />)
    expect(s).toContain('<details')
    expect(s).toContain('技术详情')
    expect(s).toContain('对象 lead 的字段 owner 引用了不存在的对象 staff')
    expect(s).not.toContain('crm.lead.query')
    expect(
      html(<ErrorState error={errorFromResponse(500, { code: 'internal', message: 'x', traceId: 't' })} />),
    ).not.toContain('<details')
  })
  it('不可重试的业务错误：显示消息与提示，不提供重试', () => {
    const e = errorFromResponse(403, {
      code: 'forbidden',
      message: '无权查看',
      hint: '请联系应用管理员',
      retryable: false,
    })
    const s = html(<ErrorState error={e} onRetry={() => {}} />)
    expect(s).toContain('无权查看')
    expect(s).toContain('请联系应用管理员')
    expect(s).not.toContain('重试')
  })
  it('平台内部错误（5xx）在加载失败时提供重试：可能是瞬时故障，重新读取无副作用（ADR-130）', () => {
    const e = errorFromResponse(500, { code: 'internal', message: 'SQLSTATE 42703', retryable: false }, 'r-1')
    const s = html(<ErrorState error={e} onRetry={() => {}} />)
    expect(s).toContain('平台内部错误，已记录，编号 r-1')
    expect(s).not.toContain('SQLSTATE')
    expect(s).toContain('重试')
  })
  it('错误态可以带返回入口（403 / 404）', () => {
    const e = errorFromResponse(404, { code: 'not_found', message: '记录不存在', retryable: false })
    const s = html(<ErrorState error={e} onRetry={() => {}} action={<a href="/x">返回列表</a>} />)
    expect(s).toContain('记录不存在')
    expect(s).toContain('返回列表')
    expect(s).not.toContain('重试')
  })
  it('errorText：操作失败提示同样经过归类', () => {
    const t = i18n.t.bind(i18n)
    expect(errorText(t, errorFromResponse(500, { code: 'internal', message: 'x', traceId: 't1' }))).toBe(
      '平台内部错误，已记录，编号 t1',
    )
    expect(errorText(t, errorFromResponse(409, { code: 'conflict', message: '已被修改' }))).toBe('已被修改')
    expect(errorText(t, undefined)).toBe('操作失败，请稍后重试')
  })
})

describe('StatusTag', () => {
  it('自动配色写入 data-color', () => {
    const sm = { initial: 'draft', transitions: [{ from: ['draft'], to: 'approved' }] }
    expect(html(<StatusTag value="approved" label="已通过" stateMachine={sm} />)).toContain('data-color="green"')
    expect(html(<StatusTag value="draft" stateMachine={sm} />)).toContain('data-color="default"')
  })
})

describe('EnvBadge / EnvBanner', () => {
  it('徽标文字为 "测试版"', () => {
    expect(html(<EnvBadge />)).toContain('测试版')
  })
  it('提示条含应用名、色带与操作', () => {
    const s = html(<EnvBanner appName="费用报销" actions={<button type="button">回到构建工作室</button>} />)
    expect(s).toContain('这是 费用报销 的测试版')
    expect(s).toContain('data-zk="env-band"')
    expect(s).toContain('回到构建工作室')
    expect(s).toContain('role="note"')
  })
  it('折叠时只保留色带与展开按钮', () => {
    const s = html(<EnvBanner appName="x" defaultCollapsed />)
    expect(s).not.toContain('role="note"')
    expect(s).toContain('展开测试版提示')
  })
})

describe('AppCard', () => {
  const app = {
    key: 'crm',
    name: '客户管理',
    status: 'active',
    description: '线索到回款',
    myAccess: { prod: true, test: true, admin: true },
  }
  it('构建中：显示 "构建中" 与两个入口', () => {
    const s = html(<AppCard app={app} openHref="/a/crm/" buildHref="/studio/crm" />)
    expect(s).toContain('构建中')
    expect(s).toContain('href="/studio/crm"')
    expect(s).toContain('href="/a/crm/"')
  })
  it('终端用户只有 "打开"', () => {
    const s = html(<AppCard app={{ ...app, launchedAt: '2026-01-01T00:00:00Z' }} openHref="/a/crm/" />)
    expect(s).toContain('已上线')
    expect(s).not.toContain('/studio/')
  })
  it('只有业务管理员：显示 "应用设置"，不显示 "构建"（第 12.11.2 节）', () => {
    const s = html(<AppCard app={app} openHref="/a/crm/" settingsHref="/studio/crm/roles" />)
    expect(s).toContain('href="/studio/crm/roles"')
    expect(s).toContain('应用设置')
    expect(s).not.toContain('>构建<')
  })
  it('已停用：不显示 "打开"（站点已不可访问），仍可构建', () => {
    const s = html(<AppCard app={{ ...app, status: 'disabled' }} openHref="/a/crm/" buildHref="/studio/crm" />)
    expect(s).toContain('已停用')
    expect(s).not.toContain('href="/a/crm/"')
    expect(s).toContain('href="/studio/crm"')
  })
  it('首字图标', () => {
    expect(html(<AppCard app={app} />)).toContain('>客<')
  })
  it('显示应用名称（用户起的名字），不用品牌标题（空白应用的品牌标题是 key，模板的是模板标题）', () => {
    const s = html(<AppCard app={{ ...app, name: '我的CRM', branding: { title: '销售管理' } }} />)
    expect(s).toContain('>我的CRM<')
    expect(s).toContain('aria-label="我的CRM"')
  })
  it('应用标识不常驻在名称下方（业务用户的噪音），悬停名称时显示', () => {
    const s = html(<AppCard app={app} openHref="/a/crm/" />)
    expect(s).not.toContain('>crm<')
    expect(s).toContain('title="客户管理（crm）"')
  })
  it('"构建" 与 "打开" 用同一种按钮样式', () => {
    const s = html(<AppCard app={app} openHref="/a/crm/" buildHref="/studio/crm" />)
    const btns = s.match(/<a[^>]*class="[^"]*ant-btn[^"]*"[^>]*>/g) ?? []
    expect(btns).toHaveLength(2)
    const variant = (b: string) => /ant-btn-(text|default|primary|link)\b/.exec(b)?.[1]
    expect(variant(btns[0] ?? '')).toBe(variant(btns[1] ?? ''))
  })
  it('没有描述时不留空行；操作行贴卡片底部（同一行的卡片底边对齐）', () => {
    const s = html(<AppCard app={{ ...app, description: '' }} openHref="/a/crm/" />)
    expect(s).not.toContain('data-zk="app-card-desc"')
    expect(s).toMatch(/data-zk="app-card"[^>]*style="[^"]*display:flex;flex-direction:column/)
  })
})

describe('AppIcon', () => {
  it('上传的 Logo 放在带底色和描边的图标块里，与首字图标对齐', () => {
    const s = html(<AppIcon name="固定资产" logo="data:image/svg+xml;base64,AAAA" size={40} />)
    expect(s).toContain('data-zk="app-icon"')
    expect(s).toMatch(/data-zk="app-icon"[^>]*style="[^"]*width:40px;height:40px/)
    expect(s).toMatch(/data-zk="app-icon"[^>]*style="[^"]*border-radius:12px/)
    expect(s).toMatch(/<img[^>]*src="data:image\/svg\+xml;base64,AAAA"/)
  })
})

describe('TemplateCard', () => {
  const tp = {
    name: 'expense',
    title: '费用报销',
    summary: '员工在线提交报销',
    category: 'finance',
    icon: 'wallet',
    color: '#1A7F4B',
    scope: { objects: 3, roles: 4, approvals: 1, workflows: 2, views: 6, dashboards: 1 },
  }
  it('无截图时显示分类插图；显示范围计数与分类名', () => {
    const s = html(<TemplateCard template={tp} href="/templates/expense" />)
    expect(s).toContain('<svg')
    expect(s).toContain('3 个对象')
    expect(s).toContain('4 个角色')
    expect(s).toContain('财务')
    expect(s).toContain('href="/templates/expense"')
  })
  it('有截图时用截图', () => {
    const s = html(<TemplateCard template={{ ...tp, screenshots: [{ file: 'list.png', caption: '我的报销' }] }} />)
    expect(s).toContain('/template-shots/expense/list.png')
    expect(s).toContain('alt="我的报销"')
  })
})

describe('StepWizard', () => {
  it('显示第几步、步骤标题与下一步 / 上一步', () => {
    const s = html(
      <StepWizard
        steps={[
          { key: 'a', title: '描述需求' },
          { key: 'b', title: 'AI 生成' },
        ]}
        current={1}
        onNext={() => {}}
        onPrev={() => {}}
      >
        <p>内容</p>
      </StepWizard>,
    )
    expect(s).toContain('第 2 步，共 2 步')
    expect(s).toMatch(/<h2[^>]*>AI 生成<\/h2>/)
    expect(s).toContain('下一步')
    expect(s).toContain('上一步')
    expect(s).toContain('内容')
  })
  it('页头、操作、面板与页脚用样式类布局（窄屏由 CSS 改为上下排列，不靠内联样式，ADR-480）', () => {
    const s = html(
      <StepWizard
        steps={[{ key: 'a', title: '描述需求' }]}
        current={0}
        toolbar={<button type="button">稍后继续</button>}
        onNext={() => {}}
      >
        <p>内容</p>
      </StepWizard>,
    )
    expect(s).toMatch(/class="zk-wizard-head"(?![^>]*style="[^"]*display)/)
    expect(s).toMatch(/class="zk-wizard-tools"(?![^>]*style)/)
    expect(s).toContain('class="zk-wizard-panel"')
    expect(s).toContain('class="zk-wizard-foot"')
  })
})

describe('QuestionCard', () => {
  const qs = [
    { id: 'q1', text: '报销需要几级审批？', options: ['一级', '两级'], allowOther: true },
    { id: 'q2', text: '需要哪些报表？', options: ['月度汇总', '部门对比'], multiple: true },
  ]
  it('选项为可切换的芯片，"其他（自填）" 可选', () => {
    const s = html(<QuestionCard questions={qs} onSubmit={() => {}} />)
    expect(s).toContain('报销需要几级审批？')
    expect(s).toContain('aria-pressed="false"')
    expect(s).toContain('其他（自填）')
    expect(s).toMatch(/<button[^>]*disabled[^>]*><span>提交回答/)
  })
  it('提交后折叠为摘要', () => {
    const s = html(<QuestionCard questions={qs} answered={{ q1: ['两级'], q2: ['月度汇总', '部门对比'] }} />)
    expect(s).toContain('已回答')
    expect(s).toContain('月度汇总、部门对比')
  })
  it('answersComplete：每题都要有回答', () => {
    expect(answersComplete(qs, { q1: ['一级'] })).toBe(false)
    expect(answersComplete(qs, { q1: ['一级'], q2: [' '] })).toBe(false)
    expect(answersComplete(qs, { q1: ['一级'], q2: ['月度汇总'] })).toBe(true)
  })
})

describe('KpiCard', () => {
  it('标题与数值', () => {
    const s = html(<KpiCard title="待审批" value="12" delta={3} />)
    expect(s).toContain('待审批')
    expect(s).toContain('12')
    expect(s).toContain('较上期增加 3')
  })
})

describe('SectionTitle（卡片、对话框、详情内的分区小标题，ADR-480）', () => {
  it('渲染为 h3（可改级别），用 zk-subtitle 样式（16/600，与 Section 标题同级），inline 时不留下边距', async () => {
    const { SectionTitle } = await import('./SectionTitle.tsx')
    expect(html(<SectionTitle>参数</SectionTitle>)).toBe('<h3 class="zk-subtitle">参数</h3>')
    expect(
      html(
        <SectionTitle level={4} inline>
          步骤
        </SectionTitle>,
      ),
    ).toBe('<h4 class="zk-subtitle" data-inline="true">步骤</h4>')
  })
})
