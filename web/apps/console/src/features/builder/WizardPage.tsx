// /new：新建应用向导（第 14.6 节）与分步构建（第 14.7 节）。

import { CheckOutlined, RightOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ApiError,
  type AppCreateOutput,
  type AppCreateV2Input,
  type AppItemV2,
  appKeyProblem,
  type TemplateItem,
} from '@zeokeel/api-client'
import { AssistantPanel } from '@zeokeel/assistant'
import { brandIds } from '@zeokeel/brand'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, hairline, LinkButton, px, Section, StepWizard, tokens } from '@zeokeel/ui'
import { App, Button, Form, Input, Result, Skeleton, Space, Spin, Typography } from 'antd'
import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, Navigate, useNavigate, useSearchParams } from 'react-router'
import { useStore } from 'zustand'
import { APPS_QUERY_KEY } from '../../shared/apps.ts'
import { usePreferences } from '../../shared/preferences.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { useAiConfigured, useConsoleContext, useTemplates } from '../../shell/useConsole.ts'
import { AssistantDrawer } from '../assistant/AssistantLauncher.tsx'
import { useAssistantPanel } from '../assistant/useAssistantPanel.tsx'
import { builderKeys, rememberStep, useDraft, useDraftValidation, useTestEnv } from './api.ts'
import { DraftChanges } from './DraftChanges.tsx'
import {
  type AskTarget,
  autoAppKey,
  autoAppName,
  firstMessage,
  generateStart,
  STEPS_SUBSTEPS,
  type StepsSubstep,
  templateDescription,
  wizardStep,
} from './logic.ts'
import { InviteMembers } from './Members.tsx'
import { type AskAiHandler, DraftPreview } from './Preview.tsx'
import { PublishPanel } from './PublishPanel.tsx'
import { StepsBuilder } from './StepsBuilder.tsx'
import { TestEnvPanel } from './TestEnvPanel.tsx'
import './build.css'

const enc = encodeURIComponent
const STEP_KEYS = ['describe', 'generate', 'preview', 'try', 'publish'] as const

/** 选模板时预填进需求描述的自动文本："基于<模板>：<对象>、<对象>…"（第 14.6 节第 ① 步）。 */
type TFn = ReturnType<typeof useTranslation>['t']

function templateAutoText(t: TFn, tp: Pick<TemplateItem, 'title' | 'objectTitles'>): string {
  const objects = tp.objectTitles ?? []
  return objects.length
    ? t('builder.wizard.templateAuto', { title: tp.title, objects: objects.join(t('builder.wizard.objectSep')) })
    : t('builder.wizard.templateAutoBare', { title: tp.title })
}

/** 由模板标题生成默认的应用 key 候选（模板名本身符合 key 规则时直接用）。 */
function keyFromTemplate(name: string): string {
  const k = name
    .toLowerCase()
    .replace(/[^a-z0-9]/g, '')
    .slice(0, 24)
  return appKeyProblem(k) ? '' : k
}

// ---------- ① 描述需求 / 选模板 ----------

function DescribeStep({ onCreated }: { onCreated: (key: string, steps: boolean) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const ctx = useConsoleContext()
  const [params] = useSearchParams()
  const ai = useAiConfigured(ctx.apps, true)
  const templates = useTemplates()
  const stepsMode = params.get('mode') === 'steps'
  const [form] = Form.useForm<{ description: string; name: string; key: string }>()
  const [template, setTemplate] = useState<string | undefined>(params.get('template') ?? undefined)
  const [creating, setCreating] = useState(false)
  const [failed, setFailed] = useState<unknown>()
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const tp = templates.data?.find((x) => x.name === template)
  const aiMode = !!ai.data && !stepsMode
  const taken = useMemo(() => new Set(ctx.apps.map((a) => a.key)), [ctx.apps])

  useEffect(() => {
    const d = params.get('description')
    if (d) form.setFieldValue('description', d)
  }, [params, form])
  // 选 / 换 / 取消模板：预填应用名称、标识与需求描述（只替换自动填入的内容，不覆盖用户输入）
  const prevTp = useRef<TemplateItem | undefined>(undefined)
  useEffect(() => {
    const prev = prevTp.current
    prevTp.current = tp
    if (aiMode) {
      const next = templateDescription(
        form.getFieldValue('description') ?? '',
        prev ? templateAutoText(t, prev) : undefined,
        tp ? templateAutoText(t, tp) : undefined,
      )
      if (next !== undefined) form.setFieldValue('description', next)
    }
    if (!tp) {
      if (!prev) return
      if (!form.isFieldTouched('name') && form.getFieldValue('name') === prev.title) form.setFieldValue('name', '')
      if (!form.isFieldTouched('key') && form.getFieldValue('key') === keyFromTemplate(prev.name))
        form.setFieldValue('key', '')
      return
    }
    if (!form.isFieldTouched('name')) form.setFieldValue('name', tp.title)
    if (!form.isFieldTouched('key')) {
      const templateKey = keyFromTemplate(tp.name)
      form.setFieldValue('key', templateKey && !taken.has(templateKey) ? templateKey : '')
    }
  }, [tp, form, aiMode, t, taken])

  const submit = async (v: { description?: string; name?: string; key?: string }) => {
    setCreating(true)
    setFailed(undefined)
    const description = v.description?.trim() ?? ''
    const name = (v.name ?? '').trim() || autoAppName(description, tp?.title, t('builder.wizard.untitledApp'))
    let key = (v.key ?? '').trim()
    // AI 主路径不要求用户填写名称与标识：留空即自动生成；模板预填的标识若已被占用也自动回退（ADR-555）
    if (!key) key = autoAppKey(template, taken)
    else if (taken.has(key) && tp && key === keyFromTemplate(tp.name)) key = autoAppKey(template, taken)
    const problem = appKeyProblem(key)
    if (problem || taken.has(key)) {
      setCreating(false)
      setAdvancedOpen(true)
      form.setFields([
        {
          name: 'key',
          value: key,
          errors: [problem ? t(`builder.wizard.keyProblem.${problem}`) : t('builder.wizard.keyTaken')],
        },
      ])
      return
    }
    const input: AppCreateV2Input = {
      key,
      name,
      stage: 'draft',
      ...(description ? { description } : {}),
      ...(template ? { template } : {}),
      ...(aiMode && description && !template ? { origin: 'ai' as const } : {}),
    }
    try {
      await client.call<AppCreateOutput>('platform.app.create', { ...input }, idem())
      // 等待 status = active（通常数秒）
      for (let i = 0; i < 120; i++) {
        const a = await client.call<AppItemV2>('platform.app.get', { key })
        if (a.status === 'active') break
        if (a.status === 'failed') throw new Error(t('builder.wizard.createFailed'))
        await new Promise((r) => setTimeout(r, 1000))
      }
      await qc.invalidateQueries({ queryKey: APPS_QUERY_KEY })
      onCreated(key, stepsMode || !ai.data)
    } catch (e) {
      if (e instanceof ApiError && e.code === 'conflict') {
        setAdvancedOpen(true)
        form.setFields([{ name: 'key', value: key, errors: [e.message || t('builder.wizard.keyTaken')] }])
      } else setFailed(e)
    } finally {
      setCreating(false)
    }
  }

  if (ai.isPending) return <Skeleton active />
  const shownTemplates = (templates.data ?? []).slice(0, 8)
  const identityFields = (
    <div
      style={{
        display: 'grid',
        gridTemplateColumns: `repeat(auto-fit, minmax(${px(240)}, 1fr))`,
        gap: tokens.space[4],
      }}
    >
      <Form.Item
        name="name"
        label={t('builder.wizard.name')}
        rules={aiMode ? [] : [{ required: true, whitespace: true, message: t('builder.wizard.nameRequired') }]}
      >
        <Input maxLength={64} />
      </Form.Item>
      <Form.Item
        name="key"
        label={t('builder.wizard.key')}
        extra={t('builder.wizard.keyHint')}
        rules={[
          ...(aiMode ? [] : [{ required: true, message: t('builder.wizard.keyProblem.required') }]),
          {
            validator: async (_, v: string | undefined) => {
              const k = (v ?? '').trim()
              if (!k && aiMode) return // 留空由提交时自动生成
              const p = appKeyProblem(k)
              if (p) throw new Error(t(`builder.wizard.keyProblem.${p}`))
              if (taken.has(k)) throw new Error(t('builder.wizard.keyTaken'))
            },
          },
        ]}
      >
        <Input maxLength={24} style={{ fontFamily: tokens.font.familyMono }} autoComplete="off" spellCheck={false} />
      </Form.Item>
    </div>
  )
  return (
    <Form
      form={form}
      layout="vertical"
      requiredMark={false}
      onFinish={(v) => void submit(v)}
      disabled={creating}
      data-zk="describe"
    >
      {aiMode && (
        <Form.Item
          name="description"
          label={t('builder.wizard.description')}
          extra={t('builder.wizard.descriptionHint')}
        >
          <Input.TextArea
            autoSize={{ minRows: 4, maxRows: 10 }}
            placeholder={t('builder.wizard.descriptionPlaceholder')}
            style={{ fontSize: tokens.font.size.md }}
          />
        </Form.Item>
      )}
      <Form.Item label={aiMode ? t('builder.wizard.orTemplate') : t('builder.wizard.template')}>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
          {[...shownTemplates, ...(tp && !shownTemplates.includes(tp) ? [tp] : [])].map((x) => {
            const on = template === x.name
            return (
              <button
                key={x.name}
                type="button"
                className="zk-chip"
                aria-pressed={on}
                onClick={() => setTemplate(on ? undefined : x.name)}
              >
                {on && <CheckOutlined className="zk-chip-check" data-zk="chip-check" aria-hidden="true" />}
                {x.title}
              </button>
            )
          })}
        </div>
        {(tp || !aiMode) && (
          <Typography.Paragraph type="secondary" style={{ margin: 0, marginTop: tokens.space[2] }}>
            {tp ? t('builder.wizard.templateChosen', { title: tp.title }) : t('builder.wizard.blankHint')}
          </Typography.Paragraph>
        )}
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[5], marginTop: tokens.space[3] }}>
          <Link to="/templates" className="zk-text-link">
            {t('workbench.browseTemplates')}
            <RightOutlined aria-hidden="true" style={{ fontSize: '0.75em' }} />
          </Link>
          {!aiMode && !stepsMode && (
            <Link to="/new?mode=steps" className="zk-text-link">
              {t('workbench.fromBlank')}
              <RightOutlined aria-hidden="true" style={{ fontSize: '0.75em' }} />
            </Link>
          )}
        </div>
      </Form.Item>
      {aiMode ? (
        <details
          data-zk="identity-advanced"
          open={advancedOpen}
          onToggle={(e) => setAdvancedOpen(e.currentTarget.open)}
          style={{
            marginBottom: tokens.space[4],
            padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
            border: hairline(cssVar('color.border')),
            borderRadius: tokens.radius.control,
          }}
        >
          <summary
            style={{ cursor: 'pointer', color: cssVar('color.textSecondary'), fontSize: tokens.font.size.compact }}
          >
            {t('builder.wizard.identityAdvanced')}
          </summary>
          <Typography.Paragraph type="secondary" style={{ margin: `${px(tokens.space[2])} 0 ${px(tokens.space[3])}` }}>
            {t('builder.wizard.identityAutoHint')}
          </Typography.Paragraph>
          {identityFields}
        </details>
      ) : (
        identityFields
      )}
      {failed !== undefined && <ErrorState error={failed} />}
      <Space>
        <Button type="primary" size="large" htmlType="submit" loading={creating} data-action="create">
          {creating ? t('builder.wizard.creating') : t('builder.wizard.start')}
        </Button>
      </Space>
    </Form>
  )
}

// ---------- ② AI 生成与追问 ----------

function GenerateStep({ app, info }: { app: string; info: AppItemV2 }) {
  const { t } = useTranslation()
  const b = useAssistantPanel(app)
  const templates = useTemplates()
  const status = useStore(b.store, (s) => s.status)
  const empty = useStore(b.store, (s) => s.messages.length === 0 && !s.conversationId)
  const tplName = info.origin?.startsWith('template:') ? info.origin.slice('template:'.length) : undefined
  const tplItem = tplName ? templates.data?.find((x) => x.name === tplName) : undefined
  const tplTitle = tplName ? (tplItem?.title ?? tplName) : undefined
  const tplAuto = tplItem ? templateAutoText(t, tplItem) : undefined
  const description = info.description?.trim() ?? ''
  const historyLoaded = useStore(b.store, (s) => s.historyLoaded)
  const conversations = useStore(b.store, (s) => s.conversations)
  // 进入本步骤只决定一次：之后用户点 "新对话" 清空对话区时不再自动打开或发送
  const started = useRef(false)
  useEffect(() => {
    if (started.current || (tplName && templates.isPending)) return
    const k = brandIds.storageKey(`wizard.${app}.sent`)
    const next = generateStart({
      status,
      empty,
      historyLoaded,
      conversations,
      description,
      sent: !!sessionStorage.getItem(k),
    })
    if (next.kind === 'wait') return
    started.current = true
    if (next.kind === 'open') void b.store.getState().open(next.id).catch(b.onError)
    else if (next.kind === 'send') {
      sessionStorage.setItem(k, '1')
      void b.store.getState().send(firstMessage(description, tplTitle, tplAuto))
    }
  }, [
    status,
    empty,
    historyLoaded,
    conversations,
    description,
    tplName,
    tplTitle,
    tplAuto,
    templates.isPending,
    app,
    b,
  ])
  return (
    <div className="zk-build-columns" style={{ gap: tokens.layout.cardGap }}>
      <div
        style={{
          display: 'flex',
          flexDirection: 'column',
          height: `calc(100vh - ${px(360)})`,
          minHeight: 460,
          padding: tokens.space[4],
          background: cssVar('color.bgContainer'),
          border: hairline(cssVar('color.border')),
          borderRadius: tokens.radius.card,
        }}
      >
        <AssistantPanel store={b.store} actions={b.actions} settingsHref={b.settingsHref} onError={b.onError} />
      </div>
      <Section title={t('builder.overview.changes')} flush>
        <DraftChanges app={app} />
      </Section>
    </div>
  )
}

/**
 * 分步构建与预览中的 "让 AI 帮我"：先把输入上下文（文字 + 目标资源）写进本应用共享的助手 store，
 * 再打开抽屉；输入框挂载时从 store 读取并填入（不依赖延时）。
 */
function useAskAiDrawer(app: string, enabled: boolean) {
  const b = useAssistantPanel(app)
  const [open, setOpen] = useState(false)
  const ask = useCallback<AskAiHandler>(
    (text, target) => {
      if (text !== '') b.store.getState().setInputContext(text, target)
      setOpen(true)
    },
    [b.store],
  )
  const drawer = enabled ? (
    <AssistantDrawer open={open} onClose={() => setOpen(false)}>
      {open && <AssistantPanel store={b.store} actions={b.actions} settingsHref={b.settingsHref} onError={b.onError} />}
    </AssistantDrawer>
  ) : null
  return { ask: enabled ? ask : undefined, drawer, store: b.store }
}

// ---------- 向导 ----------

function WizardForApp({ app, stepsMode }: { app: string; stepsMode: boolean }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const { modal } = App.useApp()
  const { run } = useAction()
  const ctx = useConsoleContext()
  const ai = useAiConfigured(ctx.apps, true)
  const info = useQuery({
    queryKey: builderKeys.app(app),
    queryFn: () => client.call<AppItemV2>('platform.app.get', { key: app }),
    refetchInterval: (q) => (q.state.data?.status === 'provisioning' ? 1500 : false),
  })
  const active = info.data?.status === 'active'
  const draft = useDraft(app, active)
  const validation = useDraftValidation(app, draft.data?.version.contentHash, draft.data?.fromDraft)
  const te = useTestEnv(app, active)
  const prefs = usePreferences()
  const remembered = prefs.data?.[`wizard.${app}.step`]
  const [step, setStep] = useState<number>()
  const [sub, setSub] = useState<StepsSubstep>('objects')
  const [subDone, setSubDone] = useState(false)
  const useSteps = stepsMode || ai.data === false
  const asker = useAskAiDrawer(app, !!ai.data)

  const loading =
    info.isPending ||
    (active && (draft.isPending || prefs.isPending || ai.isPending || (draft.data?.fromDraft && validation.isPending)))
  const derived = useMemo(
    () =>
      info.data && draft.data
        ? wizardStep({
            app: info.data,
            draft: { exists: draft.data.fromDraft, valid: draft.data.fromDraft && (validation.data?.valid ?? false) },
            ...(te.data ? { testenv: te.data } : {}),
            ...(typeof remembered === 'number' ? { remembered } : {}),
          })
        : undefined,
    [info.data, draft.data, validation.data, te.data, remembered],
  )
  // 进入向导时由状态推导一次当前步骤（第 14.6 节）；之后由用户点 "下一步" 前进，不因草稿变化自动跳步
  const ready = !loading && typeof derived === 'number'
  useEffect(() => {
    if (ready && step === undefined && typeof derived === 'number') setStep(derived)
  }, [ready, step, derived])

  if (info.error) return <ErrorState error={info.error} onRetry={() => void info.refetch()} />
  if (info.data && !active && info.data.status !== 'provisioning')
    return <Result status="warning" title={t('builder.wizard.notActive', { status: info.data.status })} />
  if (info.data?.status === 'provisioning')
    return (
      <div style={{ padding: tokens.space[10], textAlign: 'center' }}>
        <Spin description={t('builder.wizard.creating')} />
      </div>
    )
  if (loading || derived === undefined) return <Skeleton active />
  if (derived === 'done' && step === undefined) return <Navigate to={`/studio/${enc(app)}`} replace />

  const current = step ?? (derived === 'done' ? 4 : derived)
  const draftOk = !!draft.data?.fromDraft && !!validation.data?.valid
  const synced = te.data?.status === 'ready' && te.data.inSync
  const go = (n: number) => {
    setStep(n)
    void rememberStep(client, app, n)
  }
  const discard = () =>
    modal.confirm({
      title: t('builder.wizard.discardTitle'),
      content: t('builder.wizard.discardConfirm', { name: info.data?.name ?? app }),
      okText: t('builder.wizard.discard'),
      okButtonProps: { danger: true },
      cancelText: t('common.cancel'),
      onOk: () =>
        run(async () => {
          await client.call('platform.app.discard', { key: app }, idem())
          void rememberStep(client, app, null)
          navigate('/')
        }),
    })

  const subIndex = STEPS_SUBSTEPS.indexOf(sub)
  let body: ReactNode
  let next: { onNext?: () => void; nextLabel?: string; nextDisabled?: boolean } = {}
  switch (current) {
    case 1:
      if (useSteps) {
        body = (
          <StepsBuilder
            app={app}
            step={sub}
            onStep={setSub}
            onDone={setSubDone}
            {...(asker.ask ? { onAskAi: asker.ask } : {})}
          />
        )
        const last = subIndex === STEPS_SUBSTEPS.length - 1
        next = {
          onNext: () => (last ? go(2) : setSub(STEPS_SUBSTEPS[subIndex + 1] ?? 'pages')),
          nextLabel: last
            ? t('builder.wizard.nextPreview')
            : t('builder.wizard.nextSub', { step: t(`builder.steps.${STEPS_SUBSTEPS[subIndex + 1]}`) }),
          nextDisabled: !subDone || (last && !draftOk),
        }
      } else {
        body = <GenerateStep app={app} info={info.data as AppItemV2} />
        next = { onNext: () => go(2), nextLabel: t('builder.wizard.nextPreview'), nextDisabled: !draftOk }
      }
      break
    case 2:
      body = draft.data ? (
        <DraftPreview
          app={app}
          source={draft.data.version.source ?? ''}
          content={draft.data.version.content}
          {...(ai.data
            ? {
                onAskAi: (text: string, target?: AskTarget) => {
                  if (useSteps) asker.ask?.(text, target)
                  else {
                    // 对话步骤与此处共用同一 store：先写输入上下文，再切回对话，输入框挂载时填入
                    asker.store.getState().setInputContext(text, target)
                    go(1)
                  }
                },
              }
            : {})}
        />
      ) : null
      next = { onNext: () => go(3), nextLabel: t('builder.wizard.nextTry'), nextDisabled: !draftOk }
      break
    case 3:
      body = (
        <TestEnvPanel
          app={app}
          {...(ai.data
            ? {
                onAiSeed: () => {
                  void asker.store.getState().send(t('builder.test.aiSeedMessage'), { allowTestWrites: true })
                  asker.ask?.('')
                },
                // 让助手修复测试版问题（ADR-468）：失败原因作为消息发给搭建助手
                onAiFix: (message: string) => {
                  void asker.store.getState().send(message)
                  asker.ask?.('')
                },
              }
            : {})}
        >
          <Section title={t('builder.wizard.inviteTesters')}>
            <Typography.Paragraph type="secondary">{t('builder.wizard.roleView')}</Typography.Paragraph>
            <InviteMembers app={app} env="test" />
          </Section>
        </TestEnvPanel>
      )
      next = { onNext: () => go(4), nextLabel: t('builder.wizard.nextPublish'), nextDisabled: !synced }
      break
    default:
      body = (
        <PublishPanel
          app={app}
          onLaunched={() => {
            void rememberStep(client, app, null)
            navigate(`/studio/${enc(app)}`)
          }}
        />
      )
  }
  return (
    <div className="zk-container-wide" data-page="new-app" data-step={current}>
      <StepWizard
        steps={STEP_KEYS.map((k, i) => ({
          key: k,
          title: t(`builder.wizard.step.${i === 1 && useSteps ? 'steps' : k}`),
        }))}
        current={current}
        onStepClick={(i) => i > 0 && go(i)}
        heading={t(`builder.wizard.heading.${current === 1 && useSteps ? 'steps' : STEP_KEYS[current]}`)}
        subheading={info.data?.name}
        {...(current > 1 ? { onPrev: () => go(current - 1) } : {})}
        {...next}
        toolbar={
          <Space>
            <LinkButton to="/">{t('builder.wizard.later')}</LinkButton>
            {!info.data?.launchedAt && (
              <Button danger onClick={discard} data-action="discard">
                {t('builder.wizard.discard')}
              </Button>
            )}
          </Space>
        }
      >
        {body}
      </StepWizard>
      {asker.drawer}
    </div>
  )
}

export function WizardPage() {
  const { t } = useTranslation()
  const [params, setParams] = useSearchParams()
  const app = params.get('app') ?? ''
  const stepsMode = params.get('mode') === 'steps'
  if (app) return <WizardForApp key={app} app={app} stepsMode={stepsMode} />
  return (
    <div className="zk-container" data-page="new-app">
      <StepWizard
        steps={STEP_KEYS.map((k, i) => ({
          key: k,
          title: t(`builder.wizard.step.${i === 1 && stepsMode ? 'steps' : k}`),
        }))}
        current={0}
        heading={t('builder.wizard.heading.describe')}
        subheading={t(stepsMode ? 'builder.wizard.stepsHint' : 'builder.wizard.describeHint')}
        toolbar={<LinkButton to="/">{t('common.cancel')}</LinkButton>}
      >
        <DescribeStep onCreated={(key, steps) => setParams(steps ? { app: key, mode: 'steps' } : { app: key })} />
      </StepWizard>
    </div>
  )
}
