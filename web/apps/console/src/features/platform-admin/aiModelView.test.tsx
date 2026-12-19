import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ConnectionFields, type ConnectionFieldsProps } from './AiModelDialogs.tsx'
import { AiModelView, type AiModelViewProps } from './AiModelPage.tsx'
import { formFromSaved, type SavedAi } from './aiModel.ts'

const saved: SavedAi = {
  provider: 'openai_compatible',
  baseUrl: 'https://llm.example.com/v1',
  model: 'qwen-max',
  maxTokensPerDay: 200000,
  hasApiKey: true,
}

function props(p: Partial<AiModelViewProps> = {}): AiModelViewProps {
  return {
    status: { enabled: true, configured: true, tokensToday: 1500, maxTokensPerDay: 200000 },
    form: formFromSaved(saved),
    errors: {},
    dirty: false,
    busy: false,
    onChange: () => {},
    onSave: () => {},
    ...p,
  }
}

function conn(p: Partial<ConnectionFieldsProps> = {}): ConnectionFieldsProps {
  return { form: formFromSaved(saved), hasApiKey: true, withModel: false, errors: {}, onChange: () => {}, ...p }
}

describe('AI 模型页', () => {
  it('输入框与标签关联（可访问名称）', async () => {
    const html = await renderHtml(<AiModelView {...props()} />)
    for (const id of ['ai-maxTokensPerDay', 'ai-maxFixRounds']) {
      expect(html).toContain(`for="${id}"`)
      expect(html).toContain(`id="${id}"`)
    }
    const c = await renderHtml(
      <ConnectionFields {...conn({ form: { ...formFromSaved(saved), replaceKey: true }, withModel: true })} />,
    )
    for (const id of ['ai-baseUrl', 'ai-apiKey', 'ai-model']) {
      expect(c).toContain(`for="${id}"`)
      expect(c).toContain(`id="${id}"`)
    }
  })

  it('状态卡：模块启用、已配置、今日用量与上限', async () => {
    const html = await renderHtml(<AiModelView {...props()} />)
    expect(html).toContain('AI 模块')
    expect(html).toContain('已启用')
    expect(html).toContain('已配置')
    expect(html).toContain('1,500')
    expect(html).toContain('200,000')
    expect(html).not.toContain('AI 模块未在配置文件中启用')
  })

  it('默认渠道：已设置的密钥不回显，只显示 “已设置” 与 “替换”，没有密码框', async () => {
    const html = await renderHtml(<ConnectionFields {...conn()} />)
    expect(html).toContain('已设置')
    expect(html).toContain('替换')
    expect(html).not.toContain('type="password"')
    expect(html).not.toContain('***')
  })

  it('替换密钥或未设置时显示密码框', async () => {
    const f = { ...formFromSaved(saved), replaceKey: true }
    const html = await renderHtml(<ConnectionFields {...conn({ form: f })} />)
    expect(html).toContain('type="password"')
    expect(html).toContain('取消替换')
  })

  it('assistant.enabled = false：说明未启用、给出配置片段与重启提示，表单只读、没有保存与测试', async () => {
    const html = await renderHtml(<AiModelView {...props({ status: { enabled: false, configured: false } })} />)
    expect(html).toContain('AI 模块未在配置文件中启用')
    expect(html).toContain('zeokeel.yaml')
    expect(html).toContain('assistant:')
    expect(html).toContain('enabled: true')
    expect(html).toContain('重启')
    expect(html).not.toContain('data-action="ai-save"')
    expect(html).toMatch(/<input[^>]*disabled/)
  })

  it('页面上只有用量限制（每日上限、修复轮数）与保存；模型接入与默认模型参数在渠道与模型里编辑', async () => {
    const html = await renderHtml(<AiModelView {...props({ channels: <div data-zk="slot-channels" /> })} />)
    expect(html).toContain('data-zk="slot-channels"')
    expect(html).toContain('每日 token 上限')
    expect(html).toContain('data-action="ai-save"')
    expect(html).not.toContain('data-field="baseUrl"')
    expect(html).not.toContain('data-field="maxOutputTokens"')
    expect(html.indexOf('slot-channels')).toBeLessThan(html.indexOf('每日 token 上限'))
  })

  it('openai_compatible 的说明列出 Qwen、DeepSeek、vLLM 与网关', async () => {
    const html = await renderHtml(<ConnectionFields {...conn()} />)
    expect(html).toContain('Qwen')
    expect(html).toContain('DeepSeek')
    expect(html).toContain('vLLM')
    expect(html).toContain('网关')
  })

  it('字段错误与测试结果', async () => {
    const html = await renderHtml(
      <ConnectionFields
        {...conn({
          errors: { baseUrl: 'url' },
          testResult: { ok: false, error: { code: 'unavailable', message: '模型服务返回 HTTP 401：invalid key' } },
        })}
      />,
    )
    expect(html).toContain('必须是 http:// 或 https:// 开头的地址')
    const lim = await renderHtml(<AiModelView {...props({ errors: { maxFixRounds: 'range' } })} />)
    expect(lim).toContain('必须是 0–5 的整数')
    expect(html).toContain('连接失败')
    expect(html).toContain('invalid key')
    const ok = await renderHtml(
      <ConnectionFields {...conn({ testResult: { ok: true, latencyMs: 42, model: 'qwen-max', reply: 'pong' } })} />,
    )
    expect(ok).toContain('连接成功（42 毫秒）')
    expect(ok).toContain('pong')
    // 显示当前生效的流式总超时上限（ADR-030）；过短时提示生成完整应用可能超时
    const long = await renderHtml(
      <ConnectionFields
        {...conn({ testResult: { ok: true, latencyMs: 42, model: 'm', reply: 'pong', streamTimeoutMs: 600000 } })}
      />,
    )
    expect(long).toContain('每次模型调用的时长上限：10 分钟')
    expect(long).not.toContain('上限偏短')
    const short = await renderHtml(
      <ConnectionFields
        {...conn({
          testResult: {
            ok: false,
            streamTimeoutMs: 30000,
            error: { code: 'unavailable', message: '模型回复超时（当前上限 30s）' },
          },
        })}
      />,
    )
    expect(short).toContain('每次模型调用的时长上限：30 秒')
    expect(short).toContain('上限偏短')
    expect(short).toContain('security.outbound_max_stream_timeout')
  })

  it('英文文案', async () => {
    const html = await renderHtml(
      <AiModelView {...props({ status: { enabled: false, configured: false } })} />,
      'en-US',
    )
    expect(html).toContain('The AI module is not enabled in the config file')
  })
})

describe('页面标题归属（ADR-421）', () => {
  it('AiModelView 不再自带 PageHeader：H1「模型与计费」由模型与计费外壳统一渲染', async () => {
    const html = await renderHtml(<AiModelView {...props()} />)
    expect(html).not.toContain('data-zk="page-header"')
    expect(html).not.toMatch(/<h1/)
  })
})
