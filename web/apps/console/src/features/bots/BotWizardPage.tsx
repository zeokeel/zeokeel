// /admin/integrations/bots/new：新建企业机器人向导（第 23 章 5.7.5，ADR-394）。
// 四步：基本信息 → 绑定知识库 → 渠道 → 试用。第二步结束时保存机器人（未启用），渠道与试用都在已保存的机器人上进行。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { BOT_LIST_KEY, botKey, createBot, getBot, updateBot } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, PageHeader, StepWizard } from '@zeokeel/ui'
import { Button, Form, Skeleton, Space } from 'antd'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { BotBasicFields, ChannelsPanel, KbNotice, KbPicker, TrialChat } from './BotParts.tsx'
import { type BotDraft, emptyDraft, wizardCreateInput } from './botLogic.ts'

const P = 'botsPage'
const W = `${P}.wizard`

export function BotWizardPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { busy, run, message } = useAction()
  const [form] = Form.useForm<BotDraft>()
  const [step, setStep] = useState(0)
  const [draft, setDraft] = useState<BotDraft>(() => emptyDraft(t(`${P}.form.fallbackDefault`)))
  const [botId, setBotId] = useState<string | undefined>()
  const detail = useQuery({
    queryKey: botKey(botId ?? ''),
    queryFn: ({ signal }) => getBot(client, botId ?? '', { signal }),
    enabled: !!botId && step >= 2,
  })
  const steps = (['basic', 'kbs', 'channels', 'trial'] as const).map((k) => ({ key: k, title: t(`${W}.steps.${k}`) }))
  const heading = [t(`${W}.basicHeading`), t(`${W}.kbsHeading`), t(`${W}.channelsHeading`), t(`${W}.trialHeading`)][
    step
  ]
  const sub = [t(`${W}.basicSub`), t(`${W}.kbsSub`), t(`${W}.channelsSub`), t(`${W}.trialSub`)][step]

  const nextFromBasic = async () => {
    const v = await form.validateFields()
    setDraft((d) => ({ ...d, ...v, departmentId: v.departmentId ?? undefined }))
    setStep(1)
  }
  // 第二步结束：新建（或回退修改后更新）机器人，保持未启用
  const save = () =>
    run(async () => {
      const input = wizardCreateInput(draft)
      if (botId) {
        await updateBot(client, { ...input, id: botId, departmentId: draft.departmentId ?? null }, idem())
      } else {
        const bot = await createBot(client, input, idem())
        setBotId(bot.id)
      }
      void message.success(t(`${W}.created`))
      void qc.invalidateQueries({ queryKey: BOT_LIST_KEY })
      if (botId) void qc.invalidateQueries({ queryKey: botKey(botId) })
      setStep(2)
    })
  const finish = (enable: boolean) =>
    run(async () => {
      if (!botId) return
      if (enable) await updateBot(client, { id: botId, enabled: true }, idem())
      void qc.invalidateQueries({ queryKey: BOT_LIST_KEY })
      void qc.invalidateQueries({ queryKey: botKey(botId) })
      navigate(`/admin/integrations/bots/${botId}`)
    })

  let body = null
  if (step === 0) {
    body = (
      <Form form={form} layout="vertical" initialValues={draft} style={{ maxWidth: 640 }} data-zk="bot-basic-form">
        <BotBasicFields models={[]} />
      </Form>
    )
  } else if (step === 1) {
    body = (
      <Space direction="vertical" size="large" style={{ width: '100%' }}>
        <KbPicker value={draft.kbIds} onChange={(kbIds) => setDraft((d) => ({ ...d, kbIds }))} />
        <KbNotice audience={draft.audience} count={draft.kbIds.length} />
      </Space>
    )
  } else if (detail.isPending) {
    body = <Skeleton active paragraph={{ rows: 6 }} />
  } else if (detail.isError) {
    body = <ErrorState error={detail.error} onRetry={() => void detail.refetch()} />
  } else {
    body = step === 2 ? <ChannelsPanel detail={detail.data} /> : <TrialChat detail={detail.data} />
  }

  return (
    <div data-zk="bot-wizard">
      <PageHeader
        title={t(`${W}.title`)}
        breadcrumb={[
          { key: 'bots', title: t('bots.title') },
          { key: 'new', title: t(`${W}.title`) },
        ]}
      />
      <StepWizard
        steps={steps}
        current={step}
        onStepClick={(i) => setStep(i)}
        heading={heading}
        subheading={sub}
        onPrev={step > 0 ? () => setStep(step - 1) : undefined}
        prevLabel={t(`${W}.prev`)}
        onNext={
          step === 0
            ? () => void nextFromBasic()
            : step === 1
              ? () => void save()
              : step === 2
                ? () => setStep(3)
                : () => void finish(true)
        }
        nextLabel={step === 1 ? t(`${W}.createAndNext`) : step === 3 ? t(`${W}.enableAndFinish`) : t(`${W}.next`)}
        nextLoading={busy}
        footerExtra={
          step === 2 ? (
            <Button type="link" onClick={() => setStep(3)}>
              {t(`${W}.later`)}
            </Button>
          ) : step === 3 ? (
            <Button type="link" onClick={() => void finish(false)} data-action="bot-wizard-finish">
              {t(`${W}.finish`)}
            </Button>
          ) : undefined
        }
      >
        {body}
      </StepWizard>
    </div>
  )
}
