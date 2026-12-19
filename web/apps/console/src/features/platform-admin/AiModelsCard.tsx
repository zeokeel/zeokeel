// "模型与用途" 页的 "渠道与模型" 区块（第 21.15 节，ADR-279、ADR-280、ADR-491）：每个渠道一张卡片（默认渠道在前），
// 卡片里是渠道下的模型（默认、用途、价目），可添加 / 编辑 / 删除渠道与模型、测试连接、设为默认、就地设置价目；
// 有多个模型时下方是 "按用途选用"。密钥永不回显；员工侧没有任何模型选择。

import { PlusOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AI_MODEL_PURPOSES,
  type AiChannelView,
  type AiModelListOutput,
  type AiModelView,
  type AssistantTestOutput,
  deleteAiChannel,
  deleteAiModel,
  listAiModels,
  saveAiChannel,
  saveAiModel,
  setAiModelRoutes,
  setDefaultAiModel,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, formatMoney, hairline, px, Section, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, type ButtonProps, Select, Skeleton, Switch } from 'antd'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { ChannelDialog, DefaultChannelDialog, ModelDialog } from './AiModelDialogs.tsx'
import { TestResult } from './AiTestResult.tsx'
import type { SavedAi } from './aiModel.ts'
import {
  activePrice,
  type ChannelGroup,
  channelGroups,
  channelName,
  channelSaveInput,
  defaultModelForm,
  defaultModelPayload,
  emptyModelForm,
  type ModelForm,
  modelFormFrom,
  modelLabel,
  modelSaveInput,
  type RoutesDraft,
  routesDraft,
  routesPayload,
  showRouting,
  testBase,
} from './aiModelList.ts'
import { PriceDialog } from './billing/PriceDialog.tsx'
import { BILLING_PRICES_KEY, type BillingPrice, fetchBillingPrices } from './billingLogic.ts'

export const AI_MODELS_KEY = ['platform.ai_model.list'] as const

const hint = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }
const rowWrap = { display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' } as const

export interface AiModelsViewProps {
  data: AiModelListOutput
  /** 价目列表（platform.billing.price.list）；读不到时省略，按模型的 priced 显示。 */
  prices?: readonly BillingPrice[]
  draft: RoutesDraft
  routesDirty: boolean
  busy: boolean
  /** 正在测试的模型 key 与测试结果。 */
  testing?: string
  tested?: { key: string; result: AssistantTestOutput }
  onAddChannel: () => void
  onEditChannel: (ch: AiChannelView) => void
  onRemoveChannel: (ch: AiChannelView) => void
  onAddModel: (g: ChannelGroup) => void
  onEdit: (m: AiModelView, g: ChannelGroup) => void
  onTest: (m: AiModelView) => void
  onMakeDefault: (m: AiModelView) => void
  onRemove: (m: AiModelView) => void
  /** 设置或修改价目（price 为当前生效价目）。 */
  onSetPrice: (m: AiModelView, price?: BillingPrice) => void
  onDraft: (d: RoutesDraft) => void
  onSaveRoutes: () => void
}

function PriceLine(p: AiModelsViewProps & { m: AiModelView }) {
  const { t } = useTranslation()
  const { m } = p
  const price = activePrice(p.prices, m.model)
  const money = (v: number, c: string) => formatMoney(v, c, { unitPrice: true })
  let text: ReactNode
  if (price) {
    text = (
      <span className="zk-tabular" style={{ color: cssVar('color.text') }}>
        {t('aiModels.price', {
          input: money(price.inputPerMtok, price.currency),
          output: money(price.outputPerMtok, price.currency),
        })}
      </span>
    )
  } else if (!p.prices && m.priced) {
    text = <StatusTag value="priced" color="green" dot label={t('aiModels.priced')} />
  } else {
    text = (
      <span title={t('aiModels.unpricedHint')}>
        <StatusTag value="unpriced" color="orange" dot label={t('aiModels.noPrice')} />
      </span>
    )
  }
  return (
    <div
      data-zk="ai-model-price"
      data-priced={price !== undefined || m.priced === true}
      style={{ ...rowWrap, ...hint }}
    >
      {text}
      <Button
        type="link"
        size="small"
        data-action="ai-model-set-price"
        style={{ paddingInline: 0, height: 'auto' }}
        onClick={() => p.onSetPrice(m, price)}
      >
        {price ? t('aiModels.changePrice') : t('aiModels.setPrice')}
      </Button>
    </div>
  )
}

function ModelRow(p: AiModelsViewProps & { m: AiModelView; g: ChannelGroup; first: boolean }) {
  const { t } = useTranslation()
  const { m } = p
  const used = m.usedFor ?? []
  return (
    <div
      data-zk="ai-model-row"
      data-key={m.key}
      data-default={m.isDefault}
      style={{
        display: 'grid',
        gap: tokens.space[1],
        padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
        ...(p.first ? {} : { borderTop: hairline() }),
      }}
    >
      <div style={rowWrap}>
        <span style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text'), overflowWrap: 'anywhere' }}>
          {modelLabel(m)}
        </span>
        {m.isDefault && <StatusTag value="default" color="blue" label={t('aiModels.default')} />}
        {m.vision && <StatusTag value="vision" color="blue" label={t('aiModels.visionTag')} />}
        {m.configured === false && (
          <StatusTag value="incomplete" color="orange" dot label={t('aiModels.notConfigured')} />
        )}
        <span style={{ flex: 1 }} />
        <span style={{ ...rowWrap, gap: tokens.space[1] }}>
          <Button size="small" data-action="ai-model-edit" onClick={() => p.onEdit(m, p.g)}>
            {t('aiModels.edit')}
          </Button>
          {!m.isDefault && (
            <Button
              size="small"
              data-action="ai-model-make-default"
              disabled={p.busy}
              onClick={() => p.onMakeDefault(m)}
            >
              {t('aiModels.makeDefault')}
            </Button>
          )}
          <Button
            size="small"
            data-action="ai-model-test"
            loading={p.testing === m.key}
            disabled={m.configured === false}
            onClick={() => p.onTest(m)}
          >
            {t('aiModels.test')}
          </Button>
          {!m.isDefault && (
            <Button size="small" data-action="ai-model-remove" disabled={p.busy} onClick={() => p.onRemove(m)}>
              {t('aiModels.remove')}
            </Button>
          )}
        </span>
      </div>
      <div style={{ ...rowWrap, ...hint }}>
        {m.model && m.model !== modelLabel(m) && (
          <span style={{ fontFamily: tokens.font.familyMono, overflowWrap: 'anywhere' }}>{m.model}</span>
        )}
        <span data-zk="ai-model-used-for" style={{ ...rowWrap, gap: tokens.space[1] }}>
          {used.length > 0
            ? used.map((u) => <StatusTag key={u} value={u} label={t(`aiModels.purpose.${u}`)} />)
            : t('aiModels.usedForNone')}
        </span>
      </div>
      <PriceLine {...p} />
      {p.tested?.key === m.key && <TestResult r={p.tested.result} />}
    </div>
  )
}

function ChannelCard(p: AiModelsViewProps & { g: ChannelGroup }) {
  const { t } = useTranslation()
  const { channel: ch, models } = p.g
  const name = channelName(ch) ?? t('aiModels.defaultChannel')
  const blocked = models.length > 0 || ch.models > 0
  const provider = ch.provider ? t(`aiModels.providerShort.${ch.provider}`) : ''
  return (
    <div
      data-zk="ai-channel"
      data-key={ch.key}
      data-default={ch.isDefault}
      style={{
        border: hairline(),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
        minWidth: 0,
      }}
    >
      <div
        style={{
          display: 'grid',
          gap: tokens.space[1],
          padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
          borderBottom: hairline(),
          background: cssVar('color.bgLayout'),
          borderStartStartRadius: tokens.radius.card,
          borderStartEndRadius: tokens.radius.card,
        }}
      >
        <div style={rowWrap}>
          <span
            style={{ fontWeight: tokens.font.weight.semibold, color: cssVar('color.text'), overflowWrap: 'anywhere' }}
          >
            {name}
          </span>
          {ch.isDefault && <span style={hint}>{t('aiModels.defaultChannelHint')}</span>}
          <span style={{ flex: 1 }} />
          <span style={{ ...rowWrap, gap: tokens.space[1] }}>
            <Button size="small" data-action="ai-channel-edit" onClick={() => p.onEditChannel(ch)}>
              {t('aiModels.editChannel')}
            </Button>
            {!ch.isDefault && (
              <span title={blocked ? t('aiModels.removeChannelBlocked') : undefined}>
                <Button
                  size="small"
                  data-action="ai-channel-remove"
                  disabled={blocked || p.busy}
                  onClick={() => p.onRemoveChannel(ch)}
                >
                  {t('aiModels.removeChannel')}
                </Button>
              </span>
            )}
            <Button
              size="small"
              icon={<PlusOutlined aria-hidden="true" />}
              data-action="ai-model-add"
              onClick={() => p.onAddModel(p.g)}
            >
              {t('aiModels.add')}
            </Button>
          </span>
        </div>
        <div style={{ ...rowWrap, ...hint }}>
          {provider && <span>{provider}</span>}
          <span style={{ fontFamily: tokens.font.familyMono, overflowWrap: 'anywhere' }}>{ch.baseUrl}</span>
          <StatusTag
            value={ch.apiKeySet ? 'key-set' : 'key-missing'}
            color={ch.apiKeySet ? 'green' : 'orange'}
            dot
            label={ch.apiKeySet ? t('aiModels.keySet') : t('aiModels.keyMissing')}
          />
        </div>
        {!ch.isDefault && blocked && <div style={hint}>{t('aiModels.removeChannelBlocked')}</div>}
      </div>
      {models.length > 0 ? (
        models.map((m, i) => <ModelRow key={m.key} {...p} m={m} first={i === 0} />)
      ) : (
        <div style={{ ...hint, padding: `${px(tokens.space[3])} ${px(tokens.space[4])}` }}>
          {t('aiModels.channelEmpty')}
        </div>
      )}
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

/** 区块（纯视图）。 */
export function AiModelsView(p: AiModelsViewProps) {
  const { t } = useTranslation()
  const multi = showRouting(p.data)
  const groups = channelGroups(p.data)
  return (
    <Section
      title={t('aiModels.title')}
      extra={
        <Button
          size="small"
          icon={<PlusOutlined aria-hidden="true" />}
          data-action="ai-channel-add"
          onClick={p.onAddChannel}
        >
          {t('aiModels.addChannel')}
        </Button>
      }
    >
      <div data-zk="ai-models" data-count={p.data.models.length} style={{ display: 'grid', gap: tokens.space[3] }}>
        <p style={{ margin: 0, color: cssVar('color.textSecondary') }}>
          {multi ? t('aiModels.multiHint') : t('aiModels.singleHint')} {t('aiModels.channelIntro')}
        </p>
        {groups.map((g) => (
          <ChannelCard key={g.channel.key} {...p} g={g} />
        ))}
        {multi && (
          <div style={{ maxWidth: tokens.layout.formMaxWidth }}>
            <Routing {...p} />
          </div>
        )}
      </div>
    </Section>
  )
}

type ModelDialogState = { group: ChannelGroup; editing?: AiModelView; initial: ModelForm }

/** 区块（取数与操作）。saved：assistant.* 设置（默认渠道与默认模型经 platform.settings.update 修改）。后端不支持多模型（旧版本）时不显示。 */
export function AiModelsCard({ saved }: { saved: SavedAi }) {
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
  const prices = useQuery({
    queryKey: BILLING_PRICES_KEY,
    queryFn: ({ signal }) => fetchBillingPrices(client, { signal }),
    retry: false,
  })
  const initial = useMemo(() => (q.data ? routesDraft(q.data) : undefined), [q.data])
  const [draft, setDraft] = useState<RoutesDraft>()
  useEffect(() => setDraft(initial), [initial])
  const [channelDialog, setChannelDialog] = useState<{ open: boolean; editing?: AiChannelView }>({ open: false })
  const [defaultOpen, setDefaultOpen] = useState(false)
  const [modelDialog, setModelDialog] = useState<ModelDialogState>()
  const [priceDialog, setPriceDialog] = useState<{ model: string; price: BillingPrice | null }>()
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
      qc.invalidateQueries({ queryKey: BILLING_PRICES_KEY }),
      qc.invalidateQueries({ queryKey: ['platform.settings.get'] }),
      qc.invalidateQueries({ queryKey: ['platform.system.status'] }),
      qc.invalidateQueries({ queryKey: ['assistant.configured'] }),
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
  const providerOf = (g: ChannelGroup) => (g.channel.provider === 'anthropic' ? 'anthropic' : 'openai_compatible')
  const openModel = (g: ChannelGroup, m?: AiModelView) => {
    let form: ModelForm
    if (m?.isDefault) form = defaultModelForm(saved)
    else if (m) form = { ...modelFormFrom(m), provider: providerOf(g) }
    else form = emptyModelForm(providerOf(g))
    setModelDialog({ group: g, initial: form, ...(m ? { editing: m } : {}) })
  }
  const saveModel = (f: ModelForm) => {
    const d = modelDialog
    if (!d) return
    void run(async () => {
      if (d.editing?.isDefault) {
        const payload = defaultModelPayload(f, saved)
        if (payload) await client.call('platform.settings.update', { ...payload }, idem())
        void message.success(t('aiModel.saved'))
      } else {
        await saveAiModel(client, modelSaveInput(f, d.group.channel.key, d.editing?.key), idem())
        void message.success(t('aiModels.saved'))
      }
      setModelDialog(undefined)
      await refresh()
    })
  }
  const base = modelDialog ? testBase(modelDialog.group, modelDialog.editing) : undefined
  const groupName = (g: ChannelGroup) => channelName(g.channel) ?? t('aiModels.defaultChannel')
  return (
    <>
      <AiModelsView
        data={q.data}
        {...(prices.data ? { prices: prices.data.items } : {})}
        draft={draft}
        routesDirty={routesDirty}
        busy={busy}
        {...(testing ? { testing } : {})}
        {...(tested ? { tested } : {})}
        onAddChannel={() => setChannelDialog({ open: true })}
        onEditChannel={(ch) => (ch.isDefault ? setDefaultOpen(true) : setChannelDialog({ open: true, editing: ch }))}
        onRemoveChannel={(ch) =>
          modal.confirm({
            title: t('aiModels.removeChannelTitle', { name: channelName(ch) ?? ch.key }),
            content: t('aiModels.removeChannelBody'),
            okText: t('aiModels.removeChannel'),
            okButtonProps: { danger: true, 'data-action': 'ai-channel-remove-ok' } as ButtonProps,
            onOk: () =>
              run(async () => {
                await deleteAiChannel(client, ch.key, idem())
                void message.success(t('aiModels.channelRemoved'))
                await refresh()
              }),
          })
        }
        onAddModel={(g) => openModel(g)}
        onEdit={(m, g) => openModel(g, m)}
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
        onSetPrice={(m, price) => setPriceDialog({ model: m.model, price: price ?? null })}
        onDraft={setDraft}
        onSaveRoutes={() =>
          void run(async () => {
            await setAiModelRoutes(client, routesPayload(draft), idem())
            void message.success(t('aiModels.routingSaved'))
            await refresh()
          })
        }
      />
      <ChannelDialog
        open={channelDialog.open}
        {...(channelDialog.editing ? { editing: channelDialog.editing } : {})}
        busy={busy}
        onClose={() => setChannelDialog({ open: false })}
        onSave={(f) =>
          void run(async () => {
            await saveAiChannel(client, channelSaveInput(f, channelDialog.editing?.key), idem())
            void message.success(t('aiModels.channelSaved'))
            setChannelDialog({ open: false })
            await refresh()
          })
        }
      />
      <DefaultChannelDialog
        open={defaultOpen}
        saved={saved}
        busy={busy}
        onClose={() => setDefaultOpen(false)}
        onSave={(payload) =>
          void run(async () => {
            await client.call('platform.settings.update', { ...payload }, idem())
            void message.success(t('aiModel.saved'))
            setDefaultOpen(false)
            await refresh()
          })
        }
      />
      <ModelDialog
        open={modelDialog !== undefined}
        title={
          modelDialog?.editing
            ? t('aiModels.dialogEdit')
            : t('aiModels.dialogAddIn', { channel: modelDialog ? groupName(modelDialog.group) : '' })
        }
        initial={modelDialog?.initial ?? emptyModelForm()}
        isDefault={modelDialog?.editing?.isDefault === true}
        base={base?.ok ? (base.key ? { key: base.key } : {}) : undefined}
        busy={busy}
        onClose={() => setModelDialog(undefined)}
        onSave={saveModel}
      />
      {priceDialog && (
        <PriceDialog
          price={priceDialog.price}
          initialModel={priceDialog.model}
          lockModel
          onClose={() => setPriceDialog(undefined)}
          onSaved={() => void refresh()}
        />
      )}
    </>
  )
}
