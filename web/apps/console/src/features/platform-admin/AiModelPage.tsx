import { useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  AssistantSystemStatus,
  AssistantTestOutput,
  SettingsGetOutput,
  SystemStatusOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { CopyButton, cssVar, ErrorState, errorText, KpiCard, px, Section, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Form, Input, Progress, Radio, Skeleton, Switch } from 'antd'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { AiModelsCard } from './AiModelsCard.tsx'
import { TestResult } from './AiTestResult.tsx'
import {
  type AiErrors,
  type AiField,
  type AiForm,
  aiErrors,
  batchPayload,
  ENABLE_SNIPPET,
  EXAMPLES,
  formFromSaved,
  PROVIDERS,
  probeInput,
  type SavedAi,
  savedFromSettings,
  usageOf,
  withModelChange,
} from './aiModel.ts'
import { TaskLimitsCard } from './TaskLimitsCard.tsx'
import { WebToolsCard } from './WebToolsCard.tsx'

const KEYS = [
  'assistant.provider',
  'assistant.base_url',
  'assistant.api_key',
  'assistant.model',
  'assistant.max_tokens_per_day',
  'assistant.max_fix_rounds',
  'assistant.max_output_tokens',
  'assistant.context_window',
  'assistant.supports_vision',
]

export interface AiModelViewProps {
  status: AssistantSystemStatus
  saved: SavedAi
  form: AiForm
  /** 要显示的字段错误（用户尝试保存或测试之后）。 */
  errors: AiErrors
  /** 有未保存的改动。 */
  dirty: boolean
  busy: boolean
  testing: boolean
  testResult?: AssistantTestOutput
  onChange: (f: AiForm) => void
  onTest: () => void
  onSave: () => void
  /** 模型设置之后的附加卡片（"联网搜索与网页读取"，ADR-271）。 */
  footer?: ReactNode
}

function Hint({ children }: { children: ReactNode }) {
  return <span style={{ color: cssVar('color.textSecondary') }}>{children}</span>
}

/** 模块未启用：说明、zeokeel.yaml 片段与重启提示（第 14.2.1 节）。 */
function DisabledNotice() {
  const { t } = useTranslation()
  return (
    <Alert
      type="warning"
      showIcon
      data-zk="ai-disabled"
      title={t('aiModel.disabledTitle')}
      description={
        <div style={{ display: 'grid', gap: tokens.space[3], marginTop: tokens.space[1] }}>
          <span>{t('aiModel.disabledBody')}</span>
          <div style={{ position: 'relative', maxWidth: tokens.layout.formMaxWidth }}>
            <pre
              data-zk="ai-snippet"
              style={{
                margin: 0,
                padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
                borderRadius: tokens.radius.control,
                background: cssVar('color.bgContainer'),
                border: `solid ${cssVar('color.border')}`,
                borderWidth: 1,
                fontFamily: tokens.font.familyMono,
                fontSize: tokens.font.size.xs,
                lineHeight: px(tokens.font.lineHeight.xs),
                color: cssVar('color.text'),
              }}
            >
              <span style={{ color: cssVar('color.textTertiary') }}># zeokeel.yaml</span>
              {`\n${ENABLE_SNIPPET}`}
            </pre>
            <CopyButton
              text={ENABLE_SNIPPET}
              label={t('aiModel.copy')}
              action="copy-ai-snippet"
              variant="text"
              copiedLabel={t('aiModel.copied')}
              resetMs={2000}
              style={{ position: 'absolute', top: tokens.space[1], right: tokens.space[1] }}
            />
          </div>
          <span>{t('aiModel.disabledRestart')}</span>
        </div>
      }
    />
  )
}

function StatusCards({ status }: { status: AssistantSystemStatus }) {
  const { t, i18n } = useTranslation()
  const nf = new Intl.NumberFormat(i18n.language)
  const u = usageOf(status)
  return (
    <div
      style={{
        display: 'grid',
        gap: tokens.layout.cardGap,
        gridTemplateColumns: `repeat(auto-fit, minmax(${px(240)}, 1fr))`,
        marginBottom: tokens.space[6],
      }}
    >
      <KpiCard
        title={t('aiModel.moduleCard')}
        value={
          <StatusTag
            dot
            value={status.enabled ? 'enabled' : 'disabled'}
            color={status.enabled ? 'green' : 'default'}
            label={status.enabled ? t('aiModel.enabled') : t('aiModel.disabled')}
          />
        }
        hint={t('aiModel.moduleHint')}
      />
      <KpiCard
        title={t('aiModel.configCard')}
        value={
          <StatusTag
            dot
            value={status.configured ? 'configured' : 'missing'}
            color={status.configured ? 'green' : 'orange'}
            label={status.configured ? t('aiModel.configured') : t('aiModel.notConfigured')}
          />
        }
        hint={t('aiModel.configHint')}
      />
      <KpiCard
        title={t('aiModel.usageCard')}
        value={nf.format(u.used)}
        suffix={t('aiModel.usageUnit')}
        hint={
          u.limit === undefined ? (
            t('aiModel.usageUnlimited')
          ) : (
            <span style={{ display: 'grid', gap: tokens.space[1] }}>
              <Progress
                percent={u.percent ?? 0}
                showInfo={false}
                size="small"
                status={(u.percent ?? 0) >= 100 ? 'exception' : 'normal'}
              />
              {t('aiModel.usageOf', { limit: nf.format(u.limit) })}
            </span>
          )
        }
      />
    </div>
  )
}

/** "AI 模型" 页的展示（无状态）。 */
export function AiModelView({
  status,
  saved,
  form,
  errors,
  dirty,
  busy,
  testing,
  testResult,
  onChange,
  onTest,
  onSave,
  footer,
}: AiModelViewProps) {
  const { t } = useTranslation()
  const set = (patch: Partial<AiForm>) => onChange({ ...form, ...patch })
  const editable = status.enabled
  const ex = EXAMPLES[form.provider]
  const anthropic = form.provider === 'anthropic'
  // 字段错误放在 extra 中（服务端渲染与无动画时也可见，同 NotifyChannelsCard）；没有错误时 extra 为说明
  const item = (f: AiField, hint?: ReactNode) =>
    errors[f]
      ? {
          validateStatus: 'error' as const,
          extra: <span style={{ color: cssVar('color.error') }}>{t(`aiModel.error.${errors[f]}`)}</span>,
        }
      : hint === undefined
        ? {}
        : { extra: hint }
  const keyKept = saved.hasApiKey && !form.replaceKey
  return (
    <div className="zk-container" data-page="admin-ai">
      <StatusCards status={status} />
      {!status.enabled && (
        <div style={{ marginBottom: tokens.space[6] }}>
          <DisabledNotice />
        </div>
      )}
      <Form layout="vertical" component="div" disabled={!editable} requiredMark={false}>
        <div
          style={{
            display: 'grid',
            gap: tokens.layout.cardGap,
            gridTemplateColumns: 'minmax(0, 1fr)',
            overflowWrap: 'anywhere',
          }}
        >
          <Section title={t('aiModel.connection')}>
            <div style={{ maxWidth: tokens.layout.formMaxWidth }}>
              <p style={{ margin: 0, marginBottom: tokens.space[4] }}>
                <Hint>{t('aiModel.connectionHint')}</Hint>
              </p>
              <Form.Item label={t('aiModel.provider')}>
                <Radio.Group
                  aria-label={t('aiModel.provider')}
                  value={form.provider}
                  onChange={(e) => onChange(withModelChange(form, { provider: e.target.value }))}
                  style={{ display: 'grid', gap: tokens.space[2], width: '100%' }}
                >
                  {PROVIDERS.map((p) => (
                    <Radio
                      key={p}
                      value={p}
                      className="zk-card zk-card-interactive"
                      data-provider={p}
                      data-checked={form.provider === p}
                      style={{
                        display: 'flex',
                        alignItems: 'flex-start',
                        marginInlineEnd: 0,
                        padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
                        cursor: editable ? 'pointer' : 'default',
                        ...(form.provider === p
                          ? { borderColor: cssVar('color.primary'), background: cssVar('color.primaryBgSubtle') }
                          : {}),
                      }}
                    >
                      <span style={{ display: 'grid', gap: tokens.space[1] / 2, paddingInlineStart: tokens.space[1] }}>
                        <span style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }}>
                          {t(`aiModel.providerName.${p}`)}
                        </span>
                        <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
                          {t(`aiModel.providerDesc.${p}`)}
                        </span>
                      </span>
                    </Radio>
                  ))}
                </Radio.Group>
              </Form.Item>
              <Form.Item
                htmlFor="ai-baseUrl"
                label={t('aiModel.baseUrl')}
                {...item(
                  'baseUrl',
                  t(anthropic ? 'aiModel.baseUrlHintAnthropic' : 'aiModel.baseUrlHint', { example: ex.baseUrl }),
                )}
              >
                <Input
                  id="ai-baseUrl"
                  data-field="baseUrl"
                  value={form.baseUrl}
                  placeholder={ex.baseUrl}
                  inputMode="url"
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(e) => set({ baseUrl: e.target.value })}
                />
              </Form.Item>
              <Form.Item label={t('aiModel.apiKey')} htmlFor="ai-apiKey" {...item('apiKey')}>
                {keyKept ? (
                  <div
                    data-zk="ai-key-set"
                    style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3], flexWrap: 'wrap' }}
                  >
                    <StatusTag value="set" color="green" dot label={t('aiModel.apiKeySet')} />
                    <Hint>{t('aiModel.apiKeySetHint')}</Hint>
                    <Button
                      size="small"
                      data-action="ai-replace-key"
                      onClick={() => set({ replaceKey: true, apiKey: '' })}
                    >
                      {t('aiModel.apiKeyReplace')}
                    </Button>
                  </div>
                ) : (
                  <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
                    <Input.Password
                      id="ai-apiKey"
                      data-field="apiKey"
                      value={form.apiKey}
                      autoComplete="new-password"
                      placeholder={t('aiModel.apiKeyPlaceholder')}
                      onChange={(e) => set({ apiKey: e.target.value })}
                    />
                    {saved.hasApiKey && (
                      <Button onClick={() => set({ replaceKey: false, apiKey: '' })}>
                        {t('aiModel.apiKeyCancel')}
                      </Button>
                    )}
                  </div>
                )}
              </Form.Item>
              <Form.Item
                htmlFor="ai-model"
                label={t('aiModel.model')}
                {...item(
                  'model',
                  t(anthropic ? 'aiModel.modelHintAnthropic' : 'aiModel.modelHint', { example: ex.model }),
                )}
              >
                <Input
                  id="ai-model"
                  data-field="model"
                  value={form.model}
                  placeholder={ex.model}
                  maxLength={200}
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(e) => onChange(withModelChange(form, { model: e.target.value }))}
                />
              </Form.Item>
              <Form.Item
                htmlFor="ai-vision"
                label={t('aiModels.vision')}
                extra={<Hint>{t('aiModels.visionHint')}</Hint>}
              >
                <Switch
                  id="ai-vision"
                  data-field="vision"
                  checked={form.vision}
                  onChange={(v) => set({ vision: v, visionTouched: true })}
                />
              </Form.Item>
            </div>
          </Section>
          <Section title={t('aiModel.limits')}>
            <div
              style={{
                display: 'grid',
                gap: `0 ${px(tokens.space[6])}`,
                gridTemplateColumns: `repeat(auto-fit, minmax(${px(260)}, 1fr))`,
                maxWidth: tokens.layout.formMaxWidth,
              }}
            >
              <Form.Item
                htmlFor="ai-maxTokensPerDay"
                label={t('aiModel.maxTokensPerDay')}
                {...item('maxTokensPerDay', t('aiModel.maxTokensPerDayHint'))}
              >
                <Input
                  id="ai-maxTokensPerDay"
                  data-field="maxTokensPerDay"
                  className="zk-tabular"
                  inputMode="numeric"
                  value={form.maxTokensPerDay}
                  suffix="tokens"
                  onChange={(e) => set({ maxTokensPerDay: e.target.value })}
                />
              </Form.Item>
              <Form.Item
                htmlFor="ai-maxFixRounds"
                label={t('aiModel.maxFixRounds')}
                {...item('maxFixRounds', t('aiModel.maxFixRoundsHint'))}
              >
                <Input
                  id="ai-maxFixRounds"
                  data-field="maxFixRounds"
                  className="zk-tabular"
                  inputMode="numeric"
                  value={form.maxFixRounds}
                  onChange={(e) => set({ maxFixRounds: e.target.value })}
                />
              </Form.Item>
              <Form.Item
                htmlFor="ai-maxOutputTokens"
                label={t('aiModel.maxOutputTokens')}
                {...item('maxOutputTokens', t('aiModel.maxOutputTokensHint'))}
              >
                <Input
                  id="ai-maxOutputTokens"
                  data-field="maxOutputTokens"
                  className="zk-tabular"
                  inputMode="numeric"
                  value={form.maxOutputTokens}
                  suffix="tokens"
                  onChange={(e) => set({ maxOutputTokens: e.target.value })}
                />
              </Form.Item>
              <Form.Item
                htmlFor="ai-contextWindow"
                label={t('aiModel.contextWindow')}
                {...item('contextWindow', t('aiModel.contextWindowHint'))}
              >
                <Input
                  id="ai-contextWindow"
                  data-field="contextWindow"
                  className="zk-tabular"
                  inputMode="numeric"
                  value={form.contextWindow}
                  suffix="tokens"
                  onChange={(e) => set({ contextWindow: e.target.value })}
                />
              </Form.Item>
            </div>
          </Section>
          {editable && (
            <div
              className="zk-section"
              data-zk="ai-actions"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: tokens.space[4],
                flexWrap: 'wrap',
                padding: `${px(tokens.space[4])} ${px(tokens.layout.cardPadding)}`,
              }}
            >
              <div style={{ flex: 1, minWidth: 0 }}>
                {testResult ? <TestResult r={testResult} /> : <Hint>{t('aiModel.saveHint')}</Hint>}
              </div>
              <Button data-action="ai-test" loading={testing} onClick={onTest}>
                {testing ? t('aiModel.testing') : t('aiModel.test')}
              </Button>
              <Button type="primary" data-action="ai-save" loading={busy} disabled={!dirty} onClick={onSave}>
                {dirty ? t('aiModel.save') : t('aiModel.noChanges')}
              </Button>
            </div>
          )}
        </div>
      </Form>
      {footer && <div style={{ marginTop: tokens.layout.cardGap }}>{footer}</div>}
    </div>
  )
}

/** /admin/ai：AI 模型（第 14.2.1 节）。状态来自 platform.system.status，设置来自 platform.settings.get，保存为一次批量更新（人工确认）。 */
export function AiModelPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const status = useQuery({
    queryKey: ['platform.system.status'],
    queryFn: ({ signal }) => client.call<SystemStatusOutput>('platform.system.status', {}, { signal }),
  })
  const settings = useQuery({
    queryKey: ['platform.settings.get', 'assistant'],
    queryFn: ({ signal }) => client.call<SettingsGetOutput>('platform.settings.get', { keys: KEYS }, { signal }),
  })
  const saved = useMemo(() => savedFromSettings(settings.data?.settings ?? {}), [settings.data])
  const [form, setForm] = useState<AiForm>(() => formFromSaved(saved))
  const [showErrors, setShowErrors] = useState(false)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<AssistantTestOutput>()
  useEffect(() => {
    setForm(formFromSaved(saved))
    setShowErrors(false)
  }, [saved])

  const all = aiErrors(form, saved.hasApiKey)
  const payload = batchPayload(form, saved)
  const change = (f: AiForm) => {
    setForm(f)
    setTestResult(undefined)
  }
  const test = () => {
    const blocking = (['baseUrl', 'model', 'apiKey'] as const).filter((f) => all[f] !== undefined)
    if (blocking.length > 0 && !(blocking.length === 1 && blocking[0] === 'apiKey' && saved.hasApiKey)) {
      setShowErrors(true)
      return
    }
    setTesting(true)
    setTestResult(undefined)
    client
      .call<AssistantTestOutput>('platform.assistant.test', { ...probeInput(form) })
      .then(setTestResult)
      .catch((e: unknown) => setTestResult({ ok: false, error: { code: 'error', message: errorText(t, e) } }))
      .finally(() => setTesting(false))
  }
  const save = () => {
    setShowErrors(true)
    if (Object.keys(all).length > 0 || !payload) return
    void run(async () => {
      await client.call('platform.settings.update', { ...payload }, idem())
      void message.success(t('aiModel.saved'))
      await Promise.all([
        qc.invalidateQueries({ queryKey: ['platform.settings.get'] }),
        qc.invalidateQueries({ queryKey: ['platform.system.status'] }),
        qc.invalidateQueries({ queryKey: ['assistant.configured'] }),
      ])
    })
  }

  const error = status.error ?? settings.error
  if (error) {
    return (
      <ErrorState
        error={error}
        onRetry={() => {
          void status.refetch()
          void settings.refetch()
        }}
      />
    )
  }
  if (!status.data || !settings.data) {
    return (
      <div className="zk-container">
        <Skeleton active paragraph={{ rows: 8 }} />
      </div>
    )
  }
  return (
    <AiModelView
      status={status.data.assistant ?? { enabled: false, configured: false }}
      saved={saved}
      form={form}
      errors={showErrors ? all : {}}
      dirty={payload !== undefined}
      busy={busy}
      testing={testing}
      {...(testResult ? { testResult } : {})}
      onChange={change}
      onTest={test}
      onSave={save}
      footer={
        status.data.assistant?.enabled ? (
          <div style={{ display: 'grid', gap: tokens.layout.cardGap }}>
            <AiModelsCard />
            <WebToolsCard />
            <TaskLimitsCard />
          </div>
        ) : undefined
      }
    />
  )
}
