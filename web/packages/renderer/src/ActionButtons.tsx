// 自定义动作按钮与执行流程（Action，规格第 5.9.1 节、第 12.3.4 节，ADR-050）：
// 参数表单 → 确认 → 调用能力 → 结果 / 失败提示（ADR-041）。详情页与列表选中操作栏共用。
import { useTranslation } from '@zeokeel/i18n'
import { SchemaForm } from '@zeokeel/jsonforms-antd'
import { errorText } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { App, Button, Descriptions, List, Modal, Space, Tooltip, Typography } from 'antd'
import { type ReactNode, useState } from 'react'
import {
  actionArgs,
  type BulkResult,
  canRunOn,
  confirmMessage,
  type NamedAction,
  needsInput,
  outputItems,
  runEach,
  summarizeBulk,
} from './actions.ts'
import { ConversionDialog } from './ConversionDialog.tsx'
import { useApiClient } from './context.tsx'
import { capabilityId } from './data.ts'
import { formatValue } from './format.ts'
import type { UiManifest } from './manifest.ts'
import { isPendingApproval } from './submit.ts'
import { useFormatOptions } from './useFormat.ts'

export interface ActionButtonsProps {
  actions: readonly NamedAction[]
  onRun: (a: NamedAction) => void
  /** 选中的记录数（列表）；省略时为详情页（一条记录）。 */
  selected?: number
  /** 正在执行的动作名。 */
  running?: string | undefined
  /** 记录审批锁定中等原因整体禁用。 */
  disabled?: boolean
  /** 当前记录状态下不可用的动作（单据转换的 when 为假）：禁用并提示。 */
  unavailable?: ReadonlySet<string>
}

/** 动作按钮：次要按钮，按 manifest / 视图顺序；列表中按选中条数判定能否执行（ui.bulk）。 */
export function ActionButtons({ actions, onRun, selected, running, disabled, unavailable }: ActionButtonsProps) {
  const { t } = useTranslation()
  if (actions.length === 0) return null
  return (
    <Space wrap>
      {actions.map((a) => {
        const notNow = unavailable?.has(a.name) === true
        const blocked = (selected !== undefined && !canRunOn(a, selected)) || notNow
        const button = (
          <Button
            key={a.name}
            data-action-name={a.name}
            autoInsertSpace={false}
            danger={a.risk === 'high' || a.risk === 'critical'}
            disabled={disabled || blocked}
            loading={running === a.name}
            onClick={() => onRun(a)}
          >
            {a.title}
          </Button>
        )
        return blocked && !disabled ? (
          <Tooltip
            key={a.name}
            title={notNow ? t('lines.convertNotNow', { action: a.title }) : t('runtime.action.singleOnly')}
          >
            {button}
          </Tooltip>
        ) : (
          button
        )
      })}
    </Space>
  )
}

interface Pending {
  action: NamedAction
  ids: string[]
  values: Record<string, unknown>
}

type Stage =
  | { kind: 'input'; p: Pending }
  | { kind: 'confirm'; p: Pending; text: string }
  | { kind: 'convert'; action: NamedAction; id: string }

type Report =
  | { kind: 'output'; action: NamedAction; result: unknown }
  | { kind: 'bulk'; action: NamedAction; result: BulkResult }

export interface ActionRunnerOptions {
  app: string
  object: string
  /** 执行后刷新（成功或部分成功）。 */
  onDone: () => void
  /** 记录的显示名（多条执行的失败列表用）。 */
  labelOf?: (id: string) => string
  /** manifest：单据转换对话框读取源单据与明细（ADR-066）。 */
  m?: UiManifest
  /** 单据转换成功后打开生成的单据。 */
  onOpen?: (object: string, id: string) => void
}

/** useActionRunner：start(动作, 记录 ID) 启动执行流程；element 为需要渲染的对话框。 */
export function useActionRunner({ app, object, onDone, labelOf, m, onOpen }: ActionRunnerOptions): {
  start: (a: NamedAction, ids: readonly string[]) => void
  running: string | undefined
  element: ReactNode
} {
  const { t } = useTranslation()
  const { message } = App.useApp()
  const client = useApiClient()
  const [stage, setStage] = useState<Stage | null>(null)
  const [report, setReport] = useState<Report | null>(null)
  const [running, setRunning] = useState<string>()

  const call = (a: NamedAction, id: string, values: Record<string, unknown>) =>
    client.call(
      capabilityId(app, object, a.name),
      actionArgs(id, values),
      a.kind === 'mutation' ? { idempotencyKey: crypto.randomUUID() } : {},
    )

  const execute = async ({ action: a, ids, values }: Pending) => {
    setStage(null)
    setRunning(a.name)
    try {
      if (ids.length === 1) {
        const id = ids[0] as string
        try {
          const r = await call(a, id, values)
          if (isPendingApproval(r)) void message.info(t('form.approvalSubmitted'))
          else if (outputItems(a, r).length > 0) setReport({ kind: 'output', action: a, result: r })
          else void message.success(t('runtime.action.done', { action: a.title }))
          onDone()
        } catch (e) {
          void message.error(errorText(t, e))
        }
        return
      }
      const r = await runEach(ids, (id) => call(a, id, values))
      const n = summarizeBulk(r)
      if (n.failed === 0) void message.success(t('runtime.action.bulkDone', { action: a.title, ...n }))
      else setReport({ kind: 'bulk', action: a, result: r })
      if (n.ok > 0) onDone()
    } finally {
      setRunning(undefined)
    }
  }

  const afterInput = (p: Pending) => {
    const text = confirmMessage(p.action, (action) => t('runtime.action.confirmGeneric', { action }))
    if (text) setStage({ kind: 'confirm', p, text })
    else void execute(p)
  }

  const start = (action: NamedAction, ids: readonly string[]) => {
    if (ids.length === 0 || running) return
    if (action.kind === 'conversion') {
      if (m) setStage({ kind: 'convert', action, id: ids[0] as string })
      return
    }
    const p: Pending = { action, ids: [...ids], values: {} }
    if (needsInput(action)) setStage({ kind: 'input', p })
    else afterInput(p)
  }

  const element = (
    <>
      {stage?.kind === 'input' && (
        <ActionInputDialog
          object={object}
          action={stage.p.action}
          onCancel={() => setStage(null)}
          onSubmit={(values) => afterInput({ ...stage.p, values })}
        />
      )}
      {stage?.kind === 'confirm' && (
        <Modal
          open
          title={t('runtime.action.confirmTitle')}
          okText={stage.p.action.title}
          okButtonProps={{ danger: true, 'data-action': 'action-confirm' }}
          onCancel={() => setStage(null)}
          onOk={() => void execute(stage.p)}
        >
          <Typography.Paragraph data-action-confirm-text>{stage.text}</Typography.Paragraph>
          {stage.p.ids.length > 1 && (
            <Typography.Text type="secondary">
              {t('runtime.action.selected', { count: stage.p.ids.length })}
            </Typography.Text>
          )}
        </Modal>
      )}
      {stage?.kind === 'convert' && m && (
        <ConversionDialog
          app={app}
          m={m}
          action={stage.action}
          id={stage.id}
          onCancel={() => setStage(null)}
          onDone={(to, id) => {
            setStage(null)
            const title = m.objects[to]?.title ?? to
            void message.success(t('lines.convertSucceeded', { target: title }))
            onDone()
            if (id && onOpen) onOpen(to, id)
          }}
        />
      )}
      {report && <ActionReport report={report} labelOf={labelOf} onClose={() => setReport(null)} />}
    </>
  )
  return { start, running, element }
}

function ActionInputDialog({
  object,
  action,
  onCancel,
  onSubmit,
}: {
  object: string
  action: NamedAction
  onCancel: () => void
  onSubmit: (values: Record<string, unknown>) => void
}) {
  const { t } = useTranslation()
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [errs, setErrs] = useState<ErrorObject[]>([])
  const [tried, setTried] = useState(false)
  const schema = action.input ?? { type: 'object' as const }
  return (
    <Modal
      open
      title={action.title}
      okText={t('runtime.action.run')}
      okButtonProps={{ 'data-action': 'action-submit' }}
      onCancel={onCancel}
      onOk={() => {
        setTried(true)
        if (errs.length === 0) onSubmit(values)
      }}
    >
      {action.description && <Typography.Paragraph type="secondary">{action.description}</Typography.Paragraph>}
      <SchemaForm
        schema={schema}
        data={values}
        config={{ object, mode: 'edit' }}
        validationMode={tried ? 'ValidateAndShow' : 'ValidateAndHide'}
        onChange={(d, e) => {
          setValues(d)
          setErrs(e)
        }}
      />
    </Modal>
  )
}

function ActionReport({
  report,
  labelOf,
  onClose,
}: {
  report: Report
  labelOf?: ((id: string) => string) | undefined
  onClose: () => void
}) {
  const { t } = useTranslation()
  const fmt = useFormatOptions()
  const a = report.action
  return (
    <Modal
      open
      title={t('runtime.action.resultTitle', { action: a.title })}
      onCancel={onClose}
      footer={
        <Button type="primary" data-action="action-report-close" onClick={onClose}>
          {t('runtime.action.close')}
        </Button>
      }
    >
      {report.kind === 'output' ? (
        <Descriptions column={1} size="small" data-action-output>
          {outputItems(a, report.result).map(({ field, value }) => (
            <Descriptions.Item key={field.name} label={field.title}>
              {formatValue(field, value, fmt) || '—'}
            </Descriptions.Item>
          ))}
        </Descriptions>
      ) : (
        <>
          <Typography.Paragraph data-action-bulk-summary>
            {t('runtime.action.bulkDone', { action: a.title, ...summarizeBulk(report.result) })}
          </Typography.Paragraph>
          <Typography.Text strong>{t('runtime.action.bulkFailures')}</Typography.Text>
          <List
            size="small"
            dataSource={report.result.failures}
            renderItem={(f) => (
              <List.Item key={f.id} data-action-failure={f.id}>
                <Typography.Text>{labelOf?.(f.id) ?? f.id}</Typography.Text>
                <Typography.Text type="danger">{errorText(t, f.error)}</Typography.Text>
              </List.Item>
            )}
          />
        </>
      )}
    </Modal>
  )
}
