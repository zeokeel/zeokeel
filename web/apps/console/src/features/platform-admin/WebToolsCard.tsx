// "AI 模型" 页的 "联网搜索与网页读取" 卡片（第 21.8.6 节，ADR-271、272）：搜索服务、API Key（只写不读）、
// 测试搜索；网页读取开关、超时与大小上限，并明确说明网页读取不限制地址（含内网）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type AssistantWebSettings,
  getAssistantWebSettings,
  setAssistantWebSettings,
  testAssistantWebSearch,
  WEB_SEARCH_PROVIDERS,
  type WebSearchProvider,
  type WebSearchResultItem,
  webSearchIsModel,
  webSearchNeedsKey,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, errorText, hairline, px, Section, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Form, Input, InputNumber, Select, Skeleton, Switch } from 'antd'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  formFromWebSettings,
  savePayload,
  searchDraft,
  type WebToolsErrors,
  type WebToolsField,
  type WebToolsForm,
  webToolsErrors,
} from './webTools.ts'

export const WEB_SETTINGS_KEY = ['platform.assistant.web.get'] as const

export type WebTestResult = { results: WebSearchResultItem[] } | { error: string }

export interface WebToolsViewProps {
  data: AssistantWebSettings
  form: WebToolsForm
  errors: WebToolsErrors
  dirty: boolean
  busy: boolean
  testing: boolean
  testQuery: string
  testResult?: WebTestResult
  onChange: (f: WebToolsForm) => void
  onTestQuery: (q: string) => void
  onTest: () => void
  onSave: () => void
}

const hintStyle = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }
const grid2 = {
  display: 'grid',
  gap: `0 ${px(tokens.space[4])}`,
  gridTemplateColumns: `repeat(auto-fit, minmax(${px(180)}, 1fr))`,
}

/** 卡片（纯视图）。 */
export function WebToolsView(p: WebToolsViewProps) {
  const { t } = useTranslation()
  const { form, errors, data } = p
  const set = (patch: Partial<WebToolsForm>) => p.onChange({ ...form, ...patch })
  const setCustom = (patch: Partial<WebToolsForm['custom']>) => set({ custom: { ...form.custom, ...patch } })
  const err = (f: WebToolsField, hint?: ReactNode) =>
    errors[f]
      ? {
          validateStatus: 'error' as const,
          extra: (
            <span style={{ color: cssVar('color.error') }}>
              {t(
                f === 'provider' || f === 'apiKey' || f === 'custom'
                  ? `webTools.error.${f}`
                  : `webTools.error.${errors[f]}`,
              )}
            </span>
          ),
        }
      : hint === undefined
        ? {}
        : { extra: <span style={hintStyle}>{hint}</span> }
  const s = data.search
  const isModel = webSearchIsModel(form.provider)
  const status = s.ready ? 'ready' : s.enabled ? 'incomplete' : 'off'
  const defEndpoint = form.provider ? data.defaultEndpoints?.[form.provider] : undefined
  const endpointHint =
    form.provider === 'searxng'
      ? t('webTools.endpointHintSearx')
      : form.provider === 'custom'
        ? t('webTools.endpointHintCustom')
        : defEndpoint
          ? t('webTools.endpointHintDefault', { url: defEndpoint })
          : undefined
  const keyLabel = s.apiKeySet
    ? form.clearApiKey
      ? t('webTools.apiKeyCleared')
      : t('webTools.apiKeySet')
    : webSearchNeedsKey(form.provider)
      ? t('webTools.apiKeyUnset')
      : t('webTools.apiKeyOptional')
  return (
    <Section
      title={t('webTools.title')}
      extra={
        <span data-zk="web-tools-status" data-status={status}>
          <StatusTag tone={status === 'ready' ? 'success' : status === 'off' ? 'neutral' : 'warning'}>
            {t(`webTools.status.${status}`)}
          </StatusTag>
        </span>
      }
    >
      <div data-zk="web-tools" style={{ maxWidth: tokens.layout.formMaxWidth }}>
        <p style={{ marginTop: 0, color: cssVar('color.textSecondary') }}>{t('webTools.intro')}</p>
        <Form layout="vertical" component="div" requiredMark={false}>
          <h3 style={{ fontSize: tokens.font.size.md, margin: `${px(tokens.space[2])} 0` }}>
            {t('webTools.searchTitle')}
          </h3>
          <Form.Item extra={<span style={hintStyle}>{t('webTools.searchOffHint')}</span>}>
            <div style={{ display: 'inline-flex', gap: tokens.space[2], alignItems: 'center' }}>
              <Switch
                checked={form.searchEnabled}
                data-action="web-search-enabled"
                aria-label={t('webTools.searchEnabled')}
                onChange={(v) => set({ searchEnabled: v })}
              />
              <span>{t('webTools.searchEnabled')}</span>
            </div>
          </Form.Item>
          {form.searchEnabled && (
            <>
              <Form.Item label={t('webTools.provider')} {...err('provider')}>
                <Select<WebSearchProvider>
                  data-zk="web-search-provider"
                  aria-label={t('webTools.provider')}
                  placeholder={t('webTools.providerPlaceholder')}
                  value={form.provider || undefined}
                  onChange={(v) => set({ provider: v })}
                  options={WEB_SEARCH_PROVIDERS.map((v) => ({ value: v, label: t(`webTools.providerName.${v}`) }))}
                />
              </Form.Item>
              {isModel && (
                <>
                  <Alert type="info" showIcon data-zk="web-search-model-hint" title={t('webTools.modelHint')} />
                  <Form.Item
                    label={t('webTools.maxUses')}
                    style={{ marginTop: tokens.space[3] }}
                    {...err('maxUses', t('webTools.maxUsesHint'))}
                  >
                    <InputNumber
                      data-zk="web-search-max-uses"
                      min={1}
                      max={20}
                      value={form.maxUses}
                      style={{ width: '100%' }}
                      onChange={(v) => set({ maxUses: Number(v ?? 0) })}
                    />
                  </Form.Item>
                </>
              )}
              {form.provider !== 'custom' && !isModel && (
                <Form.Item label={t('webTools.endpoint')} {...err('endpoint', endpointHint)}>
                  <Input
                    data-zk="web-search-endpoint"
                    value={form.endpoint}
                    placeholder={defEndpoint ?? 'http://searxng.intra:8080'}
                    onChange={(e) => set({ endpoint: e.target.value })}
                  />
                </Form.Item>
              )}
              {!isModel && (
                <Form.Item label={t('webTools.apiKey')} {...err('apiKey', keyLabel)}>
                  <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
                    <Input.Password
                      data-zk="web-search-api-key"
                      autoComplete="new-password"
                      value={form.apiKey}
                      placeholder={t('webTools.apiKeyPlaceholder')}
                      onChange={(e) => set({ apiKey: e.target.value, clearApiKey: false })}
                    />
                    {s.apiKeySet && !form.clearApiKey && (
                      <Button
                        type="link"
                        data-action="web-search-clear-key"
                        onClick={() => set({ apiKey: '', clearApiKey: true })}
                      >
                        {t('webTools.apiKeyClear')}
                      </Button>
                    )}
                  </div>
                </Form.Item>
              )}
              {form.provider === 'custom' && <CustomFields form={form} errors={errors} onChange={setCustom} />}
              {!isModel && (
                <>
                  <div style={grid2}>
                    <Form.Item label={t('webTools.count')} {...err('count')}>
                      <InputNumber
                        min={1}
                        max={10}
                        value={form.count}
                        style={{ width: '100%' }}
                        onChange={(v) => set({ count: Number(v ?? 0) })}
                      />
                    </Form.Item>
                    <Form.Item label={t('webTools.timeout')} {...err('timeoutSec')}>
                      <InputNumber
                        min={1}
                        max={60}
                        value={form.timeoutSec}
                        style={{ width: '100%' }}
                        onChange={(v) => set({ timeoutSec: Number(v ?? 0) })}
                      />
                    </Form.Item>
                    <Form.Item label={t('webTools.language')}>
                      <Input
                        value={form.language}
                        placeholder={t('webTools.languagePlaceholder')}
                        onChange={(e) => set({ language: e.target.value })}
                      />
                    </Form.Item>
                    <Form.Item label={t('webTools.region')}>
                      <Input
                        value={form.region}
                        placeholder={t('webTools.regionPlaceholder')}
                        onChange={(e) => set({ region: e.target.value })}
                      />
                    </Form.Item>
                  </div>
                  <Form.Item label={t('webTools.testQuery')}>
                    <div style={{ display: 'flex', gap: tokens.space[2] }}>
                      <Input
                        data-zk="web-search-test-query"
                        value={p.testQuery}
                        placeholder={t('webTools.testDefault')}
                        onChange={(e) => p.onTestQuery(e.target.value)}
                        onPressEnter={p.onTest}
                      />
                      <Button data-action="web-search-test" loading={p.testing} onClick={p.onTest}>
                        {p.testing ? t('webTools.testing') : t('webTools.test')}
                      </Button>
                    </div>
                  </Form.Item>
                  {p.testResult && <TestResultView r={p.testResult} />}
                </>
              )}
            </>
          )}

          <h3 style={{ fontSize: tokens.font.size.md, margin: `${px(tokens.space[4])} 0 ${px(tokens.space[2])}` }}>
            {t('webTools.fetchTitle')}
          </h3>
          <Form.Item>
            <div style={{ display: 'inline-flex', gap: tokens.space[2], alignItems: 'center' }}>
              <Switch
                checked={form.fetchEnabled}
                data-action="web-fetch-enabled"
                aria-label={t('webTools.fetchEnabled')}
                onChange={(v) => set({ fetchEnabled: v })}
              />
              <span>{t('webTools.fetchEnabled')}</span>
            </div>
          </Form.Item>
          {form.fetchEnabled && (
            <>
              <Alert type="warning" showIcon data-zk="web-fetch-warn" title={t('webTools.fetchWarn')} />
              <div style={{ ...grid2, marginTop: tokens.space[3] }}>
                <Form.Item label={t('webTools.fetchTimeout')} {...err('fetchTimeoutSec')}>
                  <InputNumber
                    min={1}
                    max={120}
                    value={form.fetchTimeoutSec}
                    style={{ width: '100%' }}
                    onChange={(v) => set({ fetchTimeoutSec: Number(v ?? 0) })}
                  />
                </Form.Item>
                <Form.Item label={t('webTools.fetchMax')} {...err('fetchMaxMB')}>
                  <InputNumber
                    min={0.1}
                    max={50}
                    step={1}
                    value={form.fetchMaxMB}
                    style={{ width: '100%' }}
                    onChange={(v) => set({ fetchMaxMB: Number(v ?? 0) })}
                  />
                </Form.Item>
              </div>
            </>
          )}
          <p style={{ ...hintStyle, marginTop: 0 }}>{t('webTools.proxyHint')}</p>
          <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <Button type="primary" data-action="web-tools-save" loading={p.busy} disabled={!p.dirty} onClick={p.onSave}>
              {p.dirty ? t('webTools.save') : t('webTools.noChanges')}
            </Button>
          </div>
        </Form>
      </div>
    </Section>
  )
}

function CustomFields({
  form,
  errors,
  onChange,
}: {
  form: WebToolsForm
  errors: WebToolsErrors
  onChange: (patch: Partial<WebToolsForm['custom']>) => void
}) {
  const { t } = useTranslation()
  const c = form.custom
  const text = (k: 'resultsPath' | 'titleField' | 'urlField' | 'snippetField' | 'dateField', ph: string) => (
    <Form.Item label={t(`webTools.custom.${k}`)}>
      <Input value={c[k]} placeholder={ph} onChange={(e) => onChange({ [k]: e.target.value })} />
    </Form.Item>
  )
  return (
    <div
      data-zk="web-search-custom"
      style={{
        border: hairline(cssVar('color.split')),
        borderRadius: tokens.radius.card,
        padding: `${px(tokens.space[3])} ${px(tokens.space[4])} 0`,
        marginBottom: tokens.space[4],
      }}
    >
      <div style={{ fontWeight: tokens.font.weight.medium }}>{t('webTools.custom.title')}</div>
      <p style={{ ...hintStyle, marginTop: tokens.space[1] }}>{t('webTools.custom.hint')}</p>
      {errors.custom && <p style={{ color: cssVar('color.error'), marginTop: 0 }}>{t('webTools.error.custom')}</p>}
      <div style={grid2}>
        <Form.Item label={t('webTools.custom.method')}>
          <Select<'GET' | 'POST'>
            value={c.method === 'POST' ? 'POST' : 'GET'}
            onChange={(v) => onChange({ method: v })}
            options={[
              { value: 'GET', label: 'GET' },
              { value: 'POST', label: 'POST' },
            ]}
          />
        </Form.Item>
      </div>
      <Form.Item label={t('webTools.custom.urlTemplate')}>
        <Input
          data-zk="web-search-url-template"
          value={c.urlTemplate}
          placeholder="https://search.intra/api?q={query}&size={count}"
          onChange={(e) => onChange({ urlTemplate: e.target.value })}
        />
      </Form.Item>
      <Form.Item label={t('webTools.custom.headers')}>
        <Input.TextArea
          rows={2}
          value={c.headers}
          placeholder="Authorization: Bearer {apiKey}"
          onChange={(e) => onChange({ headers: e.target.value })}
        />
      </Form.Item>
      {c.method === 'POST' && (
        <Form.Item label={t('webTools.custom.bodyTemplate')}>
          <Input.TextArea
            rows={3}
            value={c.bodyTemplate}
            placeholder={'{"query":"{query}","size":{count}}'}
            onChange={(e) => onChange({ bodyTemplate: e.target.value })}
          />
        </Form.Item>
      )}
      <div style={grid2}>
        {text('resultsPath', 'data.items')}
        {text('titleField', 'title')}
        {text('urlField', 'url')}
        {text('snippetField', 'summary')}
        {text('dateField', 'publishedAt')}
      </div>
    </div>
  )
}

function TestResultView({ r }: { r: WebTestResult }) {
  const { t } = useTranslation()
  if ('error' in r) {
    return (
      <Alert
        type="error"
        showIcon
        data-zk="web-search-test-result"
        data-ok="false"
        title={t('webTools.testFailed', { message: r.error })}
        style={{ marginBottom: tokens.space[4] }}
      />
    )
  }
  if (r.results.length === 0) {
    return (
      <Alert
        type="info"
        showIcon
        data-zk="web-search-test-result"
        data-ok="true"
        title={t('webTools.testEmpty')}
        style={{ marginBottom: tokens.space[4] }}
      />
    )
  }
  return (
    <div data-zk="web-search-test-result" data-ok="true" style={{ marginBottom: tokens.space[4] }}>
      <div style={{ color: cssVar('color.success') }}>{t('webTools.testOk', { count: r.results.length })}</div>
      <ol style={{ margin: `${px(tokens.space[1])} 0 0`, paddingInlineStart: tokens.space[5] }}>
        {r.results.map((x) => (
          <li key={x.url} style={{ marginBottom: tokens.space[1] }}>
            <a href={x.url} target="_blank" rel="noopener noreferrer" style={{ wordBreak: 'break-all' }}>
              {x.title}
            </a>
            {x.snippet && <div style={hintStyle}>{x.snippet}</div>}
          </li>
        ))}
      </ol>
    </div>
  )
}

/** 容器：读取、保存、测试（仅平台管理员；无权限或读取失败时显示错误态）。 */
export function WebToolsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: WEB_SETTINGS_KEY,
    retry: false,
    queryFn: ({ signal }) => getAssistantWebSettings(client, { signal }),
  })
  const base = useMemo(() => (q.data ? formFromWebSettings(q.data) : undefined), [q.data])
  const [form, setForm] = useState<WebToolsForm>()
  const [showErrors, setShowErrors] = useState(false)
  const [testQuery, setTestQuery] = useState('')
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<WebTestResult>()
  useEffect(() => {
    setForm(base)
    setShowErrors(false)
  }, [base])
  if (q.isError) {
    return (
      <Section title={t('webTools.title')}>
        <ErrorState error={q.error} onRetry={() => void q.refetch()} size="compact" />
      </Section>
    )
  }
  if (!q.data || !form || !base) {
    return (
      <Section title={t('webTools.title')}>
        <Skeleton active />
      </Section>
    )
  }
  const data = q.data
  const all = webToolsErrors(form, data.search.apiKeySet)
  const dirty = JSON.stringify(form) !== JSON.stringify(base)
  const test = () => {
    const blocking = (['provider', 'endpoint', 'apiKey', 'custom'] as const).filter((f) => all[f] !== undefined)
    if (blocking.length > 0) {
      setShowErrors(true)
      return
    }
    setTesting(true)
    setTestResult(undefined)
    const key = form.apiKey.trim()
    testAssistantWebSearch(client, {
      query: testQuery.trim() || t('webTools.testDefault'),
      search: searchDraft(form),
      ...(key ? { apiKey: key } : {}),
    })
      .then((r) =>
        setTestResult(r.ok ? { results: r.results } : { error: r.error?.message ?? t('common.unknownError') }),
      )
      .catch((e: unknown) => setTestResult({ error: errorText(t, e) }))
      .finally(() => setTesting(false))
  }
  const save = () => {
    setShowErrors(true)
    if (Object.keys(all).length > 0) return
    void run(async () => {
      await setAssistantWebSettings(client, savePayload(form), idem())
      void message.success(t('webTools.saved'))
      await qc.invalidateQueries({ queryKey: WEB_SETTINGS_KEY })
    })
  }
  return (
    <WebToolsView
      data={data}
      form={form}
      errors={showErrors ? all : {}}
      dirty={dirty}
      busy={busy}
      testing={testing}
      testQuery={testQuery}
      {...(testResult ? { testResult } : {})}
      onChange={(f) => {
        setForm(f)
        setTestResult(undefined)
      }}
      onTestQuery={setTestQuery}
      onTest={test}
      onSave={save}
    />
  )
}
