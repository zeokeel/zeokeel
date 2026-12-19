// "AI 模型" 页的 "更多模型与按用途选用" 卡片（第 21.15 节，ADR-279、ADR-280）。
// 只配一个模型时只有一句说明与 "添加模型"；有多个模型时列出模型（价目状态、用途）并可按用途指定。
// 密钥永不回显；员工侧没有任何模型选择。

import { PlusOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AI_MODEL_PURPOSES,
  type AiModelListOutput,
  type AiModelView,
  type AssistantTestOutput,
  deleteAiModel,
  listAiModels,
  saveAiModel,
  setAiModelRoutes,
  setDefaultAiModel,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, hairline, px, Section, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, type ButtonProps, Form, Input, Modal, Radio, Select, Skeleton, Switch } from 'antd'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { TestResult } from './AiTestResult.tsx'
import { EXAMPLES, PROVIDERS, withModelChange } from './aiModel.ts'
import {
  emptyModelForm,
  type ModelErrors,
  type ModelField,
  type ModelForm,
  modelFormErrors,
  modelFormFrom,
  modelLabel,
  modelSaveInput,
  modelTestInput,
  type RoutesDraft,
  routesDraft,
  routesPayload,
  showRouting,
} from './aiModelList.ts'

export const AI_MODELS_KEY = ['platform.ai_model.list'] as const

const hint = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }

export interface AiModelsViewProps {
  data: AiModelListOutput
  draft: RoutesDraft
  routesDirty: boolean
  busy: boolean
  /** 正在测试的模型 key 与测试结果。 */
  testing?: string
  tested?: { key: string; result: AssistantTestOutput }
  onAdd: () => void
  onEdit: (m: AiModelView) => void
  onTest: (m: AiModelView) => void
  onMakeDefault: (m: AiModelView) => void
  onRemove: (m: AiModelView) => void
  onDraft: (d: RoutesDraft) => void
  onSaveRoutes: () => void
}

function ModelRow(p: AiModelsViewProps & { m: AiModelView }) {
  const { t } = useTranslation()
  const { m } = p
  const used = m.usedFor ?? []
  const provider = m.provider ? t(`aiModels.providerShort.${m.provider}`) : ''
  return (
    <div
      data-zk="ai-model-row"
      data-key={m.key}
      data-default={m.isDefault}
      style={{
        display: 'grid',
        gap: tokens.space[2],
        padding: `${px(tokens.space[3])} 0`,
        borderTop: hairline(),
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <span style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }}>{modelLabel(m)}</span>
        {m.isDefault && <StatusTag value="default" color="blue" label={t('aiModels.default')} />}
        {m.vision && <StatusTag value="vision" color="blue" label={t('aiModels.visionTag')} />}
        {m.configured === false ? (
          <StatusTag value="incomplete" color="orange" dot label={t('aiModels.notConfigured')} />
        ) : m.priced ? (
          <StatusTag value="priced" color="green" dot label={t('aiModels.priced')} />
        ) : (
          <span
            style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[2] }}
            title={t('aiModels.unpricedHint')}
          >
            <StatusTag value="unpriced" color="orange" dot label={t('aiModels.unpriced')} />
            <Link
              data-zk="ai-model-set-price"
              to={`/admin/models/billing?tab=prices&model=${encodeURIComponent(m.model)}`}
            >
              {t('aiModels.setPrice')}
            </Link>
          </span>
        )}
        <span style={{ flex: 1 }} />
        <Button
          size="small"
          data-action="ai-model-test"
          loading={p.testing === m.key}
          disabled={m.configured === false}
          onClick={() => p.onTest(m)}
        >
          {t('aiModels.test')}
        </Button>
        {m.isDefault ? (
          <span style={hint}>{t('aiModels.defaultEditHint')}</span>
        ) : (
          <>
            <Button size="small" data-action="ai-model-edit" onClick={() => p.onEdit(m)}>
              {t('aiModels.edit')}
            </Button>
            <Button
              size="small"
              data-action="ai-model-make-default"
              disabled={p.busy}
              onClick={() => p.onMakeDefault(m)}
            >
              {t('aiModels.makeDefault')}
            </Button>
            <Button size="small" data-action="ai-model-remove" disabled={p.busy} onClick={() => p.onRemove(m)}>
              {t('aiModels.remove')}
            </Button>
          </>
        )}
      </div>
      <div style={{ ...hint, overflowWrap: 'anywhere' }}>
        {[provider, m.model].filter(Boolean).join(' · ')}
        {' · '}
        <span data-zk="ai-model-used-for">
          {used.length > 0
            ? t('aiModels.usedFor', { list: used.map((u) => t(`aiModels.purpose.${u}`)).join('、') })
            : t('aiModels.usedForNone')}
        </span>
      </div>
      {p.tested?.key === m.key && <TestResult r={p.tested.result} />}
    </div>
  )
}

function Routing(p: AiModelsViewProps) {
  const { t } = useTranslation()
  const def = p.data.models.find((m) => m.isDefault)
  const options = [
    { value: '', label: t('aiModels.followDefault', { name: def ? modelLabel(def) : '' }) },
    ...p.data.models.filter((m) => !m.isDefault).map((m) => ({ value: m.key, label: modelLabel(m) })),
  ]
  const set = (patch: Partial<RoutesDraft>) => p.onDraft({ ...p.draft, ...patch })
  return (
    <div data-zk="ai-model-routing" style={{ display: 'grid', gap: tokens.space[3], marginTop: tokens.space[4] }}>
      <div>
        <div style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }}>
          {t('aiModels.routing')}
        </div>
        <div style={hint}>{t('aiModels.routingHint')}</div>
      </div>
      <div
        style={{
          display: 'grid',
          gap: `${px(tokens.space[2])} ${px(tokens.space[4])}`,
          gridTemplateColumns: `minmax(${px(140)}, max-content) minmax(0, ${px(320)})`,
          alignItems: 'center',
        }}
      >
        {AI_MODEL_PURPOSES.map((purpose) => {
          const auto = purpose === 'light' && p.draft.lightAuto && !p.draft.routes.light
          return (
            <FragmentRow key={purpose} label={t(`aiModels.purpose.${purpose}`)} id={`ai-route-${purpose}`}>
              <Select
                id={`ai-route-${purpose}`}
                data-zk={`ai-route-${purpose}`}
                aria-label={t(`aiModels.purpose.${purpose}`)}
                value={p.draft.routes[purpose]}
                options={options}
                style={{ width: '100%' }}
                labelRender={auto ? () => t('aiModels.lightAutoTag') : undefined}
                onChange={(v: string) => set({ routes: { ...p.draft.routes, [purpose]: v } })}
              />
            </FragmentRow>
          )
        })}
      </div>
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: tokens.space[2] }}>
        <Switch
          size="small"
          id="ai-light-auto"
          data-action="ai-light-auto"
          checked={p.draft.lightAuto}
          onChange={(v) => set({ lightAuto: v })}
          style={{ marginTop: tokens.space[1] / 2 }}
        />
        <span>
          <label htmlFor="ai-light-auto" style={{ color: cssVar('color.text'), cursor: 'pointer' }}>
            {t('aiModels.lightAuto')}
          </label>
          <br />
          <span style={hint}>{t('aiModels.lightAutoHint')}</span>
        </span>
      </div>
      <div>
        <Button
          type="primary"
          data-action="ai-routes-save"
          disabled={!p.routesDirty}
          loading={p.busy}
          onClick={p.onSaveRoutes}
        >
          {p.routesDirty ? t('aiModels.saveRouting') : t('aiModels.noChanges')}
        </Button>
      </div>
    </div>
  )
}

function FragmentRow({ label, id, children }: { label: string; id: string; children: ReactNode }) {
  return (
    <>
      <label htmlFor={id} style={{ color: cssVar('color.text') }}>
        {label}
      </label>
      <div style={{ minWidth: 0 }}>{children}</div>
    </>
  )
}

/** 卡片（纯视图）。 */
export function AiModelsView(p: AiModelsViewProps) {
  const { t } = useTranslation()
  const multi = showRouting(p.data)
  return (
    <Section
      title={t('aiModels.title')}
      extra={
        <Button size="small" icon={<PlusOutlined aria-hidden="true" />} data-action="ai-model-add" onClick={p.onAdd}>
          {t('aiModels.add')}
        </Button>
      }
    >
      <div data-zk="ai-models" data-count={p.data.models.length} style={{ maxWidth: tokens.layout.formMaxWidth }}>
        <p style={{ margin: 0, marginBottom: multi ? tokens.space[2] : 0, color: cssVar('color.textSecondary') }}>
          {multi ? t('aiModels.multiHint') : t('aiModels.singleHint')}
        </p>
        {multi && (
          <>
            <div>
              {p.data.models.map((m) => (
                <ModelRow key={m.key} {...p} m={m} />
              ))}
            </div>
            <Routing {...p} />
          </>
        )}
        {!multi && p.tested && <TestResult r={p.tested.result} />}
      </div>
    </Section>
  )
}

function ModelDialog({
  open,
  editing,
  busy,
  onClose,
  onSave,
}: {
  open: boolean
  editing?: AiModelView
  busy: boolean
  onClose: () => void
  onSave: (f: ModelForm) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [form, setForm] = useState<ModelForm>(emptyModelForm)
  const [show, setShow] = useState(false)
  const [testing, setTesting] = useState(false)
  const [result, setResult] = useState<AssistantTestOutput>()
  useEffect(() => {
    if (!open) return
    setForm(editing ? modelFormFrom(editing) : emptyModelForm())
    setShow(false)
    setResult(undefined)
  }, [open, editing])
  const errors: ModelErrors = modelFormErrors(form)
  const shown = show ? errors : {}
  const replace = (next: ModelForm) => {
    setForm(next)
    setResult(undefined)
  }
  const set = (patch: Partial<ModelForm>) => replace({ ...form, ...patch })
  const item = (f: ModelField, extra?: ReactNode) =>
    shown[f]
      ? {
          validateStatus: 'error' as const,
          extra: <span style={{ color: cssVar('color.error') }}>{t(`aiModels.error.${shown[f]}`)}</span>,
        }
      : extra === undefined
        ? {}
        : { extra }
  const ex = EXAMPLES[form.provider]
  const test = () => {
    const blocking = (['baseUrl', 'model', 'apiKey'] as const).filter((f) => errors[f])
    if (blocking.length > 0) {
      setShow(true)
      return
    }
    setTesting(true)
    client
      .call<AssistantTestOutput>('platform.assistant.test', { ...modelTestInput(form, editing?.key) })
      .then(setResult)
      .catch((e: unknown) => setResult({ ok: false, error: { code: 'error', message: errorText(t, e) } }))
      .finally(() => setTesting(false))
  }
  const keyKept = form.existing && !form.replaceKey
  return (
    <Modal
      open={open}
      title={editing ? t('aiModels.dialogEdit') : t('aiModels.dialogAdd')}
      onCancel={onClose}
      destroyOnHidden
      footer={[
        <Button key="test" data-action="ai-model-dialog-test" loading={testing} onClick={test}>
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
        <Form.Item label={t('aiModel.provider')}>
          <Radio.Group
            aria-label={t('aiModel.provider')}
            value={form.provider}
            onChange={(e) => replace(withModelChange(form, { provider: e.target.value }))}
            options={PROVIDERS.map((p) => ({ value: p, label: t(`aiModel.providerName.${p}`) }))}
          />
        </Form.Item>
        <Form.Item
          label={t('aiModel.baseUrl')}
          htmlFor="aim-baseUrl"
          {...item('baseUrl', <span style={hint}>{t('aiModel.baseUrlHint', { example: ex.baseUrl })}</span>)}
        >
          <Input
            id="aim-baseUrl"
            data-field="baseUrl"
            value={form.baseUrl}
            placeholder={ex.baseUrl}
            inputMode="url"
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => set({ baseUrl: e.target.value })}
          />
        </Form.Item>
        <Form.Item label={t('aiModel.apiKey')} htmlFor="aim-apiKey" {...item('apiKey')}>
          {keyKept ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3], flexWrap: 'wrap' }}>
              <StatusTag value="set" color="green" dot label={t('aiModel.apiKeySet')} />
              <Button size="small" data-action="aim-replace-key" onClick={() => set({ replaceKey: true, apiKey: '' })}>
                {t('aiModel.apiKeyReplace')}
              </Button>
            </div>
          ) : (
            <Input.Password
              id="aim-apiKey"
              data-field="apiKey"
              value={form.apiKey}
              autoComplete="new-password"
              placeholder={t('aiModel.apiKeyPlaceholder')}
              onChange={(e) => set({ apiKey: e.target.value })}
            />
          )}
        </Form.Item>
        <Form.Item
          label={t('aiModel.model')}
          htmlFor="aim-model"
          {...item('model', <span style={hint}>{t('aiModel.modelHint', { example: ex.model })}</span>)}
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
        <Form.Item
          label={t('aiModels.vision')}
          htmlFor="aim-vision"
          extra={<span style={hint}>{t('aiModels.visionHint')}</span>}
        >
          <Switch
            id="aim-vision"
            data-field="vision"
            checked={form.vision}
            onChange={(v) => set({ vision: v, visionTouched: true })}
          />
        </Form.Item>
        <Form.Item
          label={t('aiModels.maxOutputTokens')}
          htmlFor="aim-maxOutputTokens"
          {...item('maxOutputTokens', <span style={hint}>{t('aiModels.maxOutputTokensHint')}</span>)}
        >
          <Input
            id="aim-maxOutputTokens"
            data-field="maxOutputTokens"
            className="zk-tabular"
            inputMode="numeric"
            value={form.maxOutputTokens}
            suffix="tokens"
            onChange={(e) => set({ maxOutputTokens: e.target.value })}
          />
        </Form.Item>
        <Form.Item
          label={t('aiModels.contextWindow')}
          htmlFor="aim-contextWindow"
          {...item('contextWindow', <span style={hint}>{t('aiModels.contextWindowHint')}</span>)}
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
        {result && <TestResult r={result} />}
      </Form>
    </Modal>
  )
}

/** 卡片（取数与操作）。后端不支持多模型（旧版本）时不显示。 */
export function AiModelsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { modal } = App.useApp()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: AI_MODELS_KEY,
    queryFn: ({ signal }) => listAiModels(client, { signal }),
    retry: false,
  })
  const initial = useMemo(() => (q.data ? routesDraft(q.data) : undefined), [q.data])
  const [draft, setDraft] = useState<RoutesDraft>()
  useEffect(() => setDraft(initial), [initial])
  const [dialog, setDialog] = useState<{ open: boolean; editing?: AiModelView }>({ open: false })
  const [testing, setTesting] = useState<string>()
  const [tested, setTested] = useState<{ key: string; result: AssistantTestOutput }>()

  if (q.error) {
    const code = (q.error as { code?: string }).code
    if (code === 'not_found') return null
    return (
      <Section title={t('aiModels.title')}>
        <span style={{ color: cssVar('color.error') }}>{errorText(t, q.error)}</span>
      </Section>
    )
  }
  if (!q.data || !draft) {
    return (
      <Section title={t('aiModels.title')}>
        <Skeleton active paragraph={{ rows: 2 }} />
      </Section>
    )
  }
  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: AI_MODELS_KEY }),
      qc.invalidateQueries({ queryKey: ['platform.settings.get'] }),
      qc.invalidateQueries({ queryKey: ['platform.system.status'] }),
    ])
  const routesDirty = JSON.stringify(routesPayload(draft)) !== JSON.stringify(routesPayload(routesDraft(q.data)))
  const test = (m: AiModelView) => {
    setTesting(m.key)
    setTested(undefined)
    client
      .call<AssistantTestOutput>('platform.assistant.test', m.isDefault ? {} : { modelKey: m.key })
      .then((result) => setTested({ key: m.key, result }))
      .catch((e: unknown) =>
        setTested({ key: m.key, result: { ok: false, error: { code: 'error', message: errorText(t, e) } } }),
      )
      .finally(() => setTesting(undefined))
  }
  return (
    <>
      <AiModelsView
        data={q.data}
        draft={draft}
        routesDirty={routesDirty}
        busy={busy}
        {...(testing ? { testing } : {})}
        {...(tested ? { tested } : {})}
        onAdd={() => setDialog({ open: true })}
        onEdit={(m) => setDialog({ open: true, editing: m })}
        onTest={test}
        onMakeDefault={(m) =>
          modal.confirm({
            title: t('aiModels.makeDefaultTitle', { name: modelLabel(m) }),
            content: t('aiModels.makeDefaultBody'),
            okText: t('aiModels.makeDefault'),
            okButtonProps: { 'data-action': 'ai-model-make-default-ok' } as ButtonProps,
            onOk: () =>
              run(async () => {
                await setDefaultAiModel(client, m.key, idem())
                void message.success(t('aiModels.madeDefault'))
                await refresh()
              }),
          })
        }
        onRemove={(m) =>
          modal.confirm({
            title: t('aiModels.removeTitle', { name: modelLabel(m) }),
            content: t('aiModels.removeBody'),
            okText: t('aiModels.remove'),
            okButtonProps: { danger: true, 'data-action': 'ai-model-remove-ok' } as ButtonProps,
            onOk: () =>
              run(async () => {
                await deleteAiModel(client, m.key, idem())
                void message.success(t('aiModels.removed'))
                await refresh()
              }),
          })
        }
        onDraft={setDraft}
        onSaveRoutes={() =>
          void run(async () => {
            await setAiModelRoutes(client, routesPayload(draft), idem())
            void message.success(t('aiModels.routingSaved'))
            await refresh()
          })
        }
      />
      <ModelDialog
        open={dialog.open}
        {...(dialog.editing ? { editing: dialog.editing } : {})}
        busy={busy}
        onClose={() => setDialog({ open: false })}
        onSave={(f) =>
          void run(async () => {
            await saveAiModel(client, modelSaveInput(f, dialog.editing?.key), idem())
            void message.success(t('aiModels.saved'))
            setDialog({ open: false })
            await refresh()
          })
        }
      />
    </>
  )
}
