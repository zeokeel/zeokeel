import type { PublicApi, PublicFormInfo } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { PublicFormView, SuccessView } from './PublicFormPage.tsx'
import { StatusView } from './PublicStatusPage.tsx'

const api = {} as PublicApi
const info: PublicFormInfo = {
  app: 'itsm',
  form: 'repair',
  title: '设备报修',
  intro: '请写明设备位置',
  brand: { title: 'IT 服务台', primaryColor: '#0E7C86', footer: '由信息部维护' },
  submitLabel: '提交报修',
  schema: {
    type: 'object',
    required: ['title'],
    properties: {
      title: { type: 'string', title: '问题标题' },
      reporter_email: { type: 'string', format: 'email', title: '联系邮箱' },
    },
  },
  identity: { mode: 'email', emailField: 'reporter_email' },
  antiSpam: { honeypot: true, minSeconds: 3, proofOfWork: 0 },
  status: true,
  open: true,
  formToken: 'tok',
  challenge: 'c',
}

describe('公开表单页（第 12.13 节）', () => {
  it('显示品牌、标题、说明、字段、邮箱验证与自定义提交按钮；蜜罐对用户隐藏', async () => {
    const html = await renderHtml(<PublicFormView info={info} api={api} reload={() => {}} />)
    for (const s of [
      'IT 服务台',
      '设备报修',
      '请写明设备位置',
      '问题标题',
      '联系邮箱',
      '获取验证码',
      '提交报修',
      '由信息部维护',
    ]) {
      expect(html).toContain(s)
    }
    expect(html).toContain('--pf-primary:#0E7C86')
    expect(html).toMatch(/class="pf-hp" aria-hidden="true"/)
    expect(html).toContain('name="website"')
  })

  it('已停止收集时只显示说明', async () => {
    const html = await renderHtml(
      <PublicFormView info={{ ...info, open: false, formToken: undefined }} api={api} reload={() => {}} />,
    )
    expect(html).toContain('该表单已停止收集')
    expect(html).not.toContain('问题标题')
  })

  it('成功页显示提示与进度链接', async () => {
    const html = await renderHtml(
      <SuccessView
        result={{ message: '已收到，编号 IT-0001', statusUrl: 'https://h.example.com/p/s/abc.def' }}
        onAgain={() => {}}
      />,
    )
    expect(html).toContain('已收到，编号 IT-0001')
    expect(html).toContain('https://h.example.com/p/s/abc.def')
    expect(html).toContain('href="/s/abc.def"')
    expect(html).toContain('再填一份')
  })

  it('进度页显示字段，枚举为标签', async () => {
    const html = await renderHtml(
      <StatusView
        status={{
          title: '设备报修',
          brand: { title: 'IT 服务台' },
          submittedAt: '2026-12-01T08:00:00Z',
          fields: [
            { name: 'code', title: '工单号', type: 'text', value: 'IT-0001', display: 'IT-0001' },
            { name: 'status', title: '状态', type: 'enum', value: 'closed', display: '已关闭' },
            { name: 'resolution', title: '解决方案', type: 'longtext', value: null, display: '' },
          ],
        }}
      />,
    )
    expect(html).toContain('IT-0001')
    expect(html).toMatch(/class="pf-tag">已关闭/)
    expect(html).toContain('提交时间')
  })
})
