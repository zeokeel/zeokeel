// "模型与用途" 页 "渠道与模型" 的对话框（第 21.15 节，ADR-491）：默认渠道（assistant.* 设置）、其他渠道、渠道下的模型。
// 密钥永不回显：只有 "已设置" 与 "替换"。

import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import {
  type AiChannelView,
  type AssistantProvider,
  type AssistantTestOutput,
  reservedModelParams,
  type SettingsBatchUpdateInput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Form, Input, Modal, Radio, Switch } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { TestResult } from './AiTestResult.tsx'
import {
  type AiErrors,
  type AiField,
  type AiForm,
  connectionErrors,
  connectionPayload,
  EXAMPLES,
  formFromSaved,
  PROVIDERS,
  probeInput,
  type SavedAi,
  withModelChange,
} from './aiModel.ts'
import {
  type ChannelErrors,
  type ChannelField,
  type ChannelForm,
  channelFormErrors,
  channelFormFrom,
  emptyChannelForm,
  type ModelErrors,
  type ModelField,
  type ModelForm,
  modelFormErrors,
  modelTestInput,
} from './aiModelList.ts'
import { emptyParamRow, type ParamRow, paramRowErrors, paramsTotalError } from './modelParams.ts'

const hint = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }

function Hint({ children }: { children: ReactNode }) {
  return <span style={hint}>{children}</span>
}

const errorExtra = (text: string) => ({
  validateStatus: 'error' as const,
  extra: <span style={{ color: cssVar('color.error') }}>{text}</span>,
})

/** 接口类型：两张可选卡片（名称 + 说明）。 */
function ProviderPicker({
  value,
  onChange,
  disabled,
}: {
  value: AiForm['provider']
  onChange: (p: AiForm['provider']) => void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  return (
    <Radio.Group
      aria-label={t('aiModel.provider')}
      value={value}
      disabled={disabled}
      onChange={(e) => onChange(e.target.value)}
      style={{ display: 'grid', gap: tokens.space[2], width: '100%' }}
    >
      {PROVIDERS.map((p) => (
        <Radio
          key={p}
          value={p}
          className="zk-card zk-card-interactive"
          data-provider={p}
          data-checked={value === p}
          style={{
            display: 'flex',
            alignItems: 'flex-start',
            marginInlineEnd: 0,
            padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
            cursor: disabled ? 'default' : 'pointer',
            ...(value === p
              ? { borderColor: cssVar('color.primary'), background: cssVar('color.primaryBgSubtle') }
              : {}),
          }}
        >
          <span style={{ display: 'grid', gap: tokens.space[1] / 2, paddingInlineStart: tokens.space[1] }}>
            <span style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }}>
              {t(`aiModel.providerName.${p}`)}
            </span>
            <span style={hint}>{t(`aiModel.providerDesc.${p}`)}</span>
          </span>
        </Radio>
      ))}
    </Radio.Group>
  )
}

/** 模型参数表格（ADR-520）：每行参数名与值，值按 JSON 解析（不是 JSON 时按字符串）。 */
export function ModelParamsEditor({
  rows,
  provider,
  showErrors,
  onChange,
}: {
  rows: ParamRow[]
  provider: AssistantProvider | ''
  showErrors: boolean
  onChange: (rows: ParamRow[]) => void
}) {
  const { t } = useTranslation()
  const rowErrors = paramRowErrors(rows, provider)
  // 参数名错误输入时就提示（重复、保留字段一眼就能改），整体错误同样即时显示
  const total = paramsTotalError(rows)
  const setRow = (i: number, patch: Partial<ParamRow>) =>
    onChange(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  return (
    <div data-zk="ai-model-params" style={{ display: 'grid', gap: tokens.space[2] }}>
      {rows.map((r, i) => {
        const e = rowErrors[i]
        const showE = e && (showErrors || e === 'duplicate' || e === 'reserved' || e === 'keyInvalid')
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 行没有稳定标识，只增删不重排
          <div key={i} data-param-row={i} style={{ display: 'grid', gap: tokens.space[1] }}>
            <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
              <Input
                aria-label={t('aiModels.paramKey')}
                data-field="paramKey"
                value={r.key}
                placeholder="temperature"
                maxLength={64}
                autoComplete="off"
                spellCheck={false}
                status={showE ? 'error' : undefined}
                style={{ flex: '2 1 0', minWidth: 0 }}
                onChange={(ev) => setRow(i, { key: ev.target.value })}
              />
              <Input
                aria-label={t('aiModels.paramValue')}
                data-field="paramValue"
                value={r.value}
                placeholder="0.7"
                autoComplete="off"
                spellCheck={false}
                style={{ flex: '3 1 0', minWidth: 0, fontFamily: tokens.font.familyMono }}
                onChange={(ev) => setRow(i, { value: ev.target.value })}
              />
              <Button
                type="text"
                aria-label={t('aiModels.paramRemove')}
                data-action="ai-param-remove"
                icon={<DeleteOutlined aria-hidden="true" />}
                onClick={() => onChange(rows.filter((_, j) => j !== i))}
              />
            </div>
            {showE && (
              <span style={{ ...hint, color: cssVar('color.error') }}>
                {t(`aiModels.paramError.${e}`, { key: r.key.trim(), reserved: reservedList(provider) })}
              </span>
            )}
          </div>
        )
      })}
      {total && <span style={{ ...hint, color: cssVar('color.error') }}>{t(`aiModels.paramError.${total}`)}</span>}
      <div>
        <Button
          size="small"
          data-action="ai-param-add"
          icon={<PlusOutlined aria-hidden="true" />}
          onClick={() => onChange([...rows, emptyParamRow()])}
        >
          {t('aiModels.paramAdd')}
        </Button>
      </div>
    </div>
  )
}

const reservedList = (provider: AssistantProvider | '') => reservedModelParams(provider).join('、')

export interface ConnectionFieldsProps {
  form: AiForm
  /** 已保存过密钥。 */
  hasApiKey: boolean
  /** 默认模型还没有模型名（首次配置）时一并填写。 */
  withModel: boolean
  errors: AiErrors
  testResult?: AssistantTestOutput
  onChange: (f: AiForm) => void
}

/** 默认渠道的字段（接口类型、服务地址、API Key；首次配置时加模型名），写 assistant.* 设置。 */
export function ConnectionFields({ form, hasApiKey, withModel, errors, testResult, onChange }: ConnectionFieldsProps) {
  const { t } = useTranslation()
  const set = (patch: Partial<AiForm>) => onChange({ ...form, ...patch })
  const ex = EXAMPLES[form.provider]
  const anthropic = form.provider === 'anthropic'
  const item = (f: AiField, extra?: ReactNode) => {
    const e = errors[f]
    if (e) return errorExtra(t(`aiModel.error.${e}`))
    return extra === undefined ? {} : { extra }
  }
  const keyKept = hasApiKey && !form.replaceKey
  return (
    <Form layout="vertical" component="div" requiredMark={false} data-zk="ai-connection">
      <p style={{ margin: 0, marginBottom: tokens.space[4] }}>
        <Hint>{t('aiModels.defaultChannelDialogHint')}</Hint>
      </p>
      <Form.Item label={t('aiModel.provider')}>
        <ProviderPicker value={form.provider} onChange={(p) => onChange(withModelChange(form, { provider: p }))} />
      </Form.Item>
      <Form.Item
        htmlFor="ai-baseUrl"
        label={t('aiModel.baseUrl')}
        {...item(
          'baseUrl',
          <Hint>{t(anthropic ? 'aiModel.baseUrlHintAnthropic' : 'aiModel.baseUrlHint', { example: ex.baseUrl })}</Hint>,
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
            <Button size="small" data-action="ai-replace-key" onClick={() => set({ replaceKey: true, apiKey: '' })}>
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
            {hasApiKey && (
              <Button onClick={() => set({ replaceKey: false, apiKey: '' })}>{t('aiModel.apiKeyCancel')}</Button>
            )}
          </div>
        )}
      </Form.Item>
      {withModel && (
        <Form.Item
          htmlFor="ai-model"
          label={t('aiModel.model')}
          {...item(
            'model',
            <Hint>{t(anthropic ? 'aiModel.modelHintAnthropic' : 'aiModel.modelHint', { example: ex.model })}</Hint>,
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
      )}
      {testResult && <TestResult r={testResult} />}
    </Form>
  )
}

/** 默认渠道对话框：经 platform.settings.update 写 assistant.provider / base_url / api_key（人工确认）。 */
export function DefaultChannelDialog({
  open,
  saved,
  busy,
  onClose,
  onSave,
}: {
  open: boolean
  saved: SavedAi
  busy: boolean
  onClose: () => void
  onSave: (payload: SettingsBatchUpdateInput) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [form, setForm] = useState<AiForm>(() => formFromSaved(saved))
  const [show, setShow] = useState(false)
  const [testing, setTesting] = useState(false)
  const [result, setResult] = useState<AssistantTestOutput>()
  const withModel = !saved.model
  useEffect(() => {
    if (!open) return
    setForm(formFromSaved(saved))
    setShow(false)
    setResult(undefined)
  }, [open, saved])
  const errors = connectionErrors(form, saved.hasApiKey, withModel)
  const payload = connectionPayload(form, saved, withModel)
  const test = () => {
    if (errors.baseUrl || errors.model || (errors.apiKey && !saved.hasApiKey)) {
      setShow(true)
      return
    }
    setTesting(true)
    setResult(undefined)
    client
      .call<AssistantTestOutput>('platform.assistant.test', { ...probeInput(form) })
      .then(setResult)
      .catch((e: unknown) => setResult({ ok: false, error: { code: 'error', message: errorText(t, e) } }))
      .finally(() => setTesting(false))
  }
  return (
    <Modal
      open={open}
      title={t('aiModels.defaultChannelDialog')}
      onCancel={onClose}
      destroyOnHidden
      footer={[
        <Button key="test" data-action="ai-test" loading={testing} onClick={test}>
          {testing ? t('aiModel.testing') : t('aiModel.test')}
        </Button>,
        <Button key="cancel" onClick={onClose}>
          {t('aiModels.cancel')}
        </Button>,
        <Button
          key="save"
          type="primary"
          data-action="ai-channel-save"
          loading={busy}
          disabled={!payload}
          onClick={() => {
            setShow(true)
            if (Object.keys(errors).length === 0 && payload) onSave(payload)
          }}
        >
          {payload ? t('aiModels.save') : t('aiModels.noChanges')}
        </Button>,
      ]}
    >
      <ConnectionFields
        form={form}
        hasApiKey={saved.hasApiKey}
        withModel={withModel}
        errors={show ? errors : {}}
        {...(result ? { testResult: result } : {})}
        onChange={(f) => {
          setForm(f)
          setResult(undefined)
        }}
      />
    </Modal>
  )
}

/** 其他渠道的对话框：名称、接口类型、服务地址、API Key（platform.ai_channel.save）。 */
export function ChannelDialog({
  open,
  editing,
  busy,
  onClose,
  onSave,
}: {
  open: boolean
  editing?: AiChannelView
  busy: boolean
  onClose: () => void
  onSave: (f: ChannelForm) => void
}) {
  const { t } = useTranslation()
  const [form, setForm] = useState<ChannelForm>(emptyChannelForm)
  const [show, setShow] = useState(false)
  useEffect(() => {
    if (!open) return
    setForm(editing ? channelFormFrom(editing) : emptyChannelForm())
    setShow(false)
  }, [open, editing])
  const errors: ChannelErrors = channelFormErrors(form)
  const shown = show ? errors : {}
  const set = (patch: Partial<ChannelForm>) => setForm({ ...form, ...patch })
  const item = (f: ChannelField, extra?: ReactNode) => {
    const e = shown[f]
    if (e) return errorExtra(t(`aiModels.error.${e}`))
    return extra === undefined ? {} : { extra }
  }
  const ex = EXAMPLES[form.provider]
  const keyKept = form.existing && !form.replaceKey
  return (
    <Modal
      open={open}
      title={editing ? t('aiModels.channelDialogEdit') : t('aiModels.channelDialogAdd')}
      onCancel={onClose}
      destroyOnHidden
      footer={[
        <Button key="cancel" onClick={onClose}>
          {t('aiModels.cancel')}
        </Button>,
        <Button
          key="save"
          type="primary"
          data-action="ai-channel-dialog-save"
          loading={busy}
          onClick={() => {
            setShow(true)
            if (Object.keys(errors).length === 0) onSave(form)
          }}
        >
          {t('aiModels.save')}
        </Button>,
      ]}
    >
      <Form layout="vertical" component="div" requiredMark={false} data-zk="ai-channel-dialog">
        <Form.Item label={t('aiModels.channelName')} htmlFor="ach-title" {...item('title')}>
          <Input
            id="ach-title"
            data-field="title"
            value={form.title}
            maxLength={40}
            placeholder={t('aiModels.channelNamePlaceholder')}
            onChange={(e) => set({ title: e.target.value })}
          />
        </Form.Item>
        <Form.Item label={t('aiModel.provider')}>
          <ProviderPicker value={form.provider} onChange={(p) => set({ provider: p })} />
        </Form.Item>
        <Form.Item
          label={t('aiModel.baseUrl')}
          htmlFor="ach-baseUrl"
          {...item(
            'baseUrl',
            <Hint>
              {t(form.provider === 'anthropic' ? 'aiModel.baseUrlHintAnthropic' : 'aiModel.baseUrlHint', {
                example: ex.baseUrl,
              })}
            </Hint>,
          )}
        >
          <Input
            id="ach-baseUrl"
            data-field="baseUrl"
            value={form.baseUrl}
            placeholder={ex.baseUrl}
            inputMode="url"
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => set({ baseUrl: e.target.value })}
          />
        </Form.Item>
        <Form.Item
          label={t('aiModel.apiKey')}
          htmlFor="ach-apiKey"
          {...item('apiKey', <Hint>{t('aiModels.channelKeyHint')}</Hint>)}
        >
          {keyKept ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3], flexWrap: 'wrap' }}>
              <StatusTag value="set" color="green" dot label={t('aiModel.apiKeySet')} />
              <Button size="small" data-action="ach-replace-key" onClick={() => set({ replaceKey: true, apiKey: '' })}>
                {t('aiModel.apiKeyReplace')}
              </Button>
            </div>
          ) : (
            <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
              <Input.Password
                id="ach-apiKey"
                data-field="apiKey"
                value={form.apiKey}
                autoComplete="new-password"
                placeholder={t('aiModel.apiKeyPlaceholder')}
                onChange={(e) => set({ apiKey: e.target.value })}
              />
              {form.existing && (
                <Button onClick={() => set({ replaceKey: false, apiKey: '' })}>{t('aiModel.apiKeyCancel')}</Button>
              )}
            </div>
          )}
        </Form.Item>
      </Form>
    </Modal>
  )
}

/** 渠道下的模型对话框：名称、模型名、读图、输出上限、上下文长度；接入方式取渠道。默认模型不显示名称。 */
export function ModelDialog({
  open,
  title,
  initial,
  isDefault,
  base,
  busy,
  onClose,
  onSave,
}: {
  open: boolean
  title: string
  initial: ModelForm
  /** 默认模型（写 assistant.* 设置，没有名称）。 */
  isDefault: boolean
  /** 测试连接以哪个已保存模型为底；undefined = 不能测试（渠道下还没有模型）。 */
  base: { key?: string } | undefined
  busy: boolean
  onClose: () => void
  onSave: (f: ModelForm) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [form, setForm] = useState<ModelForm>(initial)
  const [show, setShow] = useState(false)
  const [testing, setTesting] = useState(false)
  const [result, setResult] = useState<AssistantTestOutput>()
  useEffect(() => {
    if (!open) return
    setForm(initial)
    setShow(false)
    setResult(undefined)
  }, [open, initial])
  const errors: ModelErrors = modelFormErrors(form)
  const shown = show ? errors : {}
  const replace = (next: ModelForm) => {
    setForm(next)
    setResult(undefined)
  }
  const set = (patch: Partial<ModelForm>) => replace({ ...form, ...patch })
  const item = (f: ModelField, extra?: ReactNode) => {
    const e = shown[f]
    if (e) return errorExtra(t(`aiModels.error.${e}`))
    return extra === undefined ? {} : { extra }
  }
  const ex = EXAMPLES[form.provider]
  const test = () => {
    if (!base) return
    if (errors.model) {
      setShow(true)
      return
    }
    setTesting(true)
    client
      .call<AssistantTestOutput>('platform.assistant.test', { ...modelTestInput(form, base.key) })
      .then(setResult)
      .catch((e: unknown) => setResult({ ok: false, error: { code: 'error', message: errorText(t, e) } }))
      .finally(() => setTesting(false))
  }
  return (
    <Modal
      open={open}
      title={title}
      onCancel={onClose}
      destroyOnHidden
      footer={[
        <Button key="test" data-action="ai-model-dialog-test" loading={testing} disabled={!base} onClick={test}>
          {t('aiModels.test')}
        </Button>,
        <Button key="cancel" onClick={onClose}>
          {t('aiModels.cancel')}
        </Button>,
        <Button
          key="save"
          type="primary"
          data-action="ai-model-dialog-save"
          loading={busy}
          onClick={() => {
            setShow(true)
            if (Object.keys(errors).length === 0) onSave(form)
          }}
        >
          {t('aiModels.save')}
        </Button>,
      ]}
    >
      <Form layout="vertical" component="div" requiredMark={false} data-zk="ai-model-dialog">
        {isDefault && (
          <Alert
            type="info"
            showIcon
            title={t('aiModels.defaultModelHint')}
            style={{ marginBottom: tokens.space[4] }}
          />
        )}
        {!isDefault && (
          <Form.Item label={t('aiModels.name')} htmlFor="aim-title" {...item('title')}>
            <Input
              id="aim-title"
              data-field="title"
              value={form.title}
              maxLength={40}
              placeholder={t('aiModels.namePlaceholder')}
              onChange={(e) => set({ title: e.target.value })}
            />
          </Form.Item>
        )}
        <Form.Item
          label={t('aiModel.model')}
          htmlFor="aim-model"
          {...item('model', <Hint>{t('aiModel.modelHint', { example: ex.model })}</Hint>)}
        >
          <Input
            id="aim-model"
            data-field="model"
            value={form.model}
            placeholder={ex.model}
            maxLength={200}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => replace(withModelChange(form, { model: e.target.value }))}
          />
        </Form.Item>
        <Form.Item label={t('aiModels.vision')} htmlFor="aim-vision" extra={<Hint>{t('aiModels.visionHint')}</Hint>}>
          <Switch
            id="aim-vision"
            data-field="vision"
            checked={form.vision}
            onChange={(v) => set({ vision: v, visionTouched: true })}
          />
        </Form.Item>
        <div
          style={{
            display: 'grid',
            gap: `0 ${px(tokens.space[4])}`,
            gridTemplateColumns: `repeat(auto-fit, minmax(${px(200)}, 1fr))`,
          }}
        >
          <Form.Item
            label={t('aiModels.maxOutputTokens')}
            htmlFor="aim-maxOutputTokens"
            {...item('maxOutputTokens', <Hint>{t('aiModels.maxOutputTokensHint')}</Hint>)}
          >
            <Input
              id="aim-maxOutputTokens"
              data-field="maxOutputTokens"
              className="zk-tabular"
              inputMode="numeric"
              value={form.maxOutputTokens}
              placeholder="16000"
              suffix="tokens"
              onChange={(e) => set({ maxOutputTokens: e.target.value })}
            />
          </Form.Item>
          <Form.Item
            label={t('aiModels.contextWindow')}
            htmlFor="aim-contextWindow"
            {...item('contextWindow', <Hint>{t('aiModels.contextWindowHint')}</Hint>)}
          >
            <Input
              id="aim-contextWindow"
              data-field="contextWindow"
              className="zk-tabular"
              inputMode="numeric"
              value={form.contextWindow}
              placeholder="128000"
              suffix="tokens"
              onChange={(e) => set({ contextWindow: e.target.value })}
            />
          </Form.Item>
        </div>
        <Form.Item
          label={t('aiModels.params')}
          extra={<Hint>{t('aiModels.paramsHint')}</Hint>}
          {...(shown.params ? { validateStatus: 'error' as const } : {})}
        >
          <ModelParamsEditor
            rows={form.params}
            provider={form.provider}
            showErrors={show}
            onChange={(params) => set({ params })}
          />
        </Form.Item>
        {!base && <Hint>{t('aiModels.testAfterSave')}</Hint>}
        {result && <TestResult r={result} />}
      </Form>
    </Modal>
  )
}
