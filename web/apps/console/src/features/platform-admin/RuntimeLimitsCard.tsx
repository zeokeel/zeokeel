// "运行环境" 页 "资源限额" 标签与员工 "资源限额" 抽屉（第 20.2.7 节，ADR-462）。
// 只有平台管理员可见（RuntimePage 已做角色守卫；人员页按 admin.overview 显示入口）；分级管理员不能调整。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, ErrorState, tokens } from '@zeokeel/ui'
import { Button, Card, Checkbox, Divider, InputNumber, Skeleton, Space, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  clearUserRuntimeLimits,
  coresOf,
  defaultsForm,
  type EffectiveLimits,
  gbOf,
  getRuntimeLimitDefaults,
  getUserRuntimeLimits,
  LIMIT_FIELDS,
  type LimitField,
  type LimitsForm,
  limitErrors,
  limitRange,
  RUNTIME_LIMITS_QUERY_KEY,
  type RuntimeCapacity,
  setRuntimeLimitDefaults,
  setUserRuntimeLimits,
  USER_LIMIT_FIELDS,
  type UserLimitField,
  type UserLimitsForm,
  userForm,
  userRuntimeLimitsKey,
} from './runtimeLimits.ts'
import { WorkspaceUploadMax } from './WorkspaceUploadMax.tsx'

function useRangeHint() {
  const { t } = useTranslation()
  return (f: LimitField, capacity: RuntimeCapacity) => {
    const r = limitRange(f, capacity)
    if (f === 'cpu') return t('runtimeLimits.cpuMax', { n: r.max })
    if (f === 'memory') return t('runtimeLimits.memoryMax', { n: r.max })
    return t('runtimeLimits.rangeGB', { min: r.min, max: r.max })
  }
}

function LimitInput({
  field,
  value,
  capacity,
  bad,
  disabled,
  onChange,
}: {
  field: LimitField
  value: number | null
  capacity: RuntimeCapacity
  bad: boolean
  disabled?: boolean
  onChange: (v: number | null) => void
}) {
  const { t } = useTranslation()
  const r = limitRange(field, capacity)
  return (
    <InputNumber
      aria-label={t(`runtimeLimits.${field}`)}
      min={r.min}
      max={r.max}
      step={field === 'cpu' ? 0.25 : 0.5}
      precision={2}
      status={bad ? 'error' : undefined}
      disabled={disabled}
      suffix={field === 'cpu' ? t('runtimeLimits.unitCores') : t('runtimeLimits.unitGB')}
      style={{ width: tokens.control.width.md }}
      value={value}
      onChange={(v) => onChange(typeof v === 'number' ? v : null)}
    />
  )
}

/** 全员默认限额与本机容量（默认卡片与员工抽屉共用一个查询）。 */
function useRuntimeLimitDefaults() {
  const client = useApiClient()
  return useQuery({
    queryKey: RUNTIME_LIMITS_QUERY_KEY,
    queryFn: ({ signal }) => getRuntimeLimitDefaults(client, { signal }),
    retry: false,
  })
}

export interface RuntimeLimitsViewProps {
  form: LimitsForm
  capacity: RuntimeCapacity
  errors: readonly LimitField[]
  dirty: boolean
  busy: boolean
  onChange: (field: LimitField, value: number | null) => void
  onSave: () => void
}

export function RuntimeLimitsView({ form, capacity, errors, dirty, busy, onChange, onSave }: RuntimeLimitsViewProps) {
  const { t } = useTranslation()
  const hint = useRangeHint()
  return (
    <div data-zk="runtime-limits" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t('runtimeLimits.intro')}
      </Typography.Paragraph>
      {LIMIT_FIELDS.map((f) => {
        const bad = errors.includes(f)
        return (
          <div key={f} data-field={f} style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
            <span style={{ fontWeight: tokens.font.weight.medium }}>{t(`runtimeLimits.${f}`)}</span>
            <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
              {t(`runtimeLimits.${f}Desc`)}
            </Typography.Text>
            <LimitInput field={f} value={form[f]} capacity={capacity} bad={bad} onChange={(v) => onChange(f, v)} />
            <Typography.Text type={bad ? 'danger' : 'secondary'} style={{ fontSize: tokens.font.size.xs }}>
              {bad ? `${t('runtimeLimits.invalid')}（${hint(f, capacity)}）` : hint(f, capacity)}
            </Typography.Text>
          </div>
        )
      })}
      <Space>
        <Button
          type="primary"
          data-action="runtime-limits-save"
          disabled={!dirty || errors.length > 0}
          loading={busy}
          onClick={onSave}
        >
          {t('runtimeLimits.save')}
        </Button>
      </Space>
    </div>
  )
}

export function RuntimeLimitsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const q = useRuntimeLimitDefaults()
  const savedKey = q.data ? JSON.stringify(defaultsForm(q.data)) : ''
  const [form, setForm] = useState<LimitsForm>({ cpu: null, memory: null, workspace: null, scratch: null })
  useEffect(() => {
    if (savedKey) setForm(JSON.parse(savedKey) as LimitsForm)
  }, [savedKey])
  const capacity = q.data?.capacity ?? { cpuMillis: 0, memoryMB: 0 }
  const save = () =>
    void run(async () => {
      await setRuntimeLimitDefaults(client, form, idem())
      void message.success(t('runtimeLimits.saved'))
      void qc.invalidateQueries({ queryKey: RUNTIME_LIMITS_QUERY_KEY })
    })
  return (
    <Card data-zk="runtime-limits-card" title={t('runtimeLimits.title')}>
      {q.isPending ? (
        <Skeleton active title={false} paragraph={{ rows: 4 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RuntimeLimitsView
          form={form}
          capacity={capacity}
          errors={limitErrors(form, capacity)}
          dirty={JSON.stringify(form) !== savedKey}
          busy={busy}
          onChange={(f, v) => setForm((cur) => ({ ...cur, [f]: v }))}
          onSave={save}
        />
      )}
      <Divider />
      <WorkspaceUploadMax />
    </Card>
  )
}

export interface UserRuntimeLimitsViewProps {
  form: UserLimitsForm
  effective: EffectiveLimits
  capacity: RuntimeCapacity
  errors: readonly UserLimitField[]
  dirty: boolean
  busy: boolean
  onChange: (field: UserLimitField, value: number | null) => void
  onSave: () => void
  onClear: () => void
}

export function UserRuntimeLimitsView({
  form,
  effective,
  capacity,
  errors,
  dirty,
  busy,
  onChange,
  onSave,
  onClear,
}: UserRuntimeLimitsViewProps) {
  const { t } = useTranslation()
  const hint = useRangeHint()
  const effectiveText = (f: UserLimitField) =>
    f === 'cpu'
      ? t('runtimeLimits.cores', { n: coresOf(effective.cpuMillis) })
      : t('runtimeLimits.gb', { n: gbOf(f === 'memory' ? effective.memoryMB : effective.workspaceMB) })
  const fallback = (f: UserLimitField) =>
    f === 'cpu' ? coresOf(effective.cpuMillis) : gbOf(f === 'memory' ? effective.memoryMB : effective.workspaceMB)
  return (
    <div data-zk="user-runtime-limits" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t('runtimeLimits.userIntro')}
      </Typography.Paragraph>
      {USER_LIMIT_FIELDS.map((f) => {
        const bad = errors.includes(f)
        const useDefault = form[f] === null
        return (
          <div key={f} data-field={f} style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
            <span style={{ fontWeight: tokens.font.weight.medium }}>{t(`runtimeLimits.${f}`)}</span>
            <Space wrap size={tokens.space[3]}>
              <Checkbox checked={useDefault} onChange={(e) => onChange(f, e.target.checked ? null : fallback(f))}>
                {t('runtimeLimits.useDefault')}
              </Checkbox>
              <LimitInput
                field={f}
                value={useDefault ? fallback(f) : form[f]}
                capacity={capacity}
                bad={bad}
                disabled={useDefault}
                onChange={(v) => onChange(f, v ?? fallback(f))}
              />
            </Space>
            <Typography.Text type={bad ? 'danger' : 'secondary'} style={{ fontSize: tokens.font.size.xs }}>
              {bad
                ? `${t('runtimeLimits.invalid')}（${hint(f, capacity)}）`
                : t('runtimeLimits.effective', { v: effectiveText(f) })}
            </Typography.Text>
          </div>
        )
      })}
      <Space wrap>
        <Button
          type="primary"
          data-action="user-runtime-limits-save"
          disabled={!dirty || errors.length > 0}
          loading={busy}
          onClick={onSave}
        >
          {t('runtimeLimits.save')}
        </Button>
        <ConfirmButton
          data-action="user-runtime-limits-clear"
          disabled={busy}
          confirm={{ title: t('runtimeLimits.clearConfirm') }}
          onConfirm={onClear}
        >
          {t('runtimeLimits.clear')}
        </ConfirmButton>
      </Space>
    </div>
  )
}

/** 员工资源限额（人员页抽屉）。 */
export function UserRuntimeLimits({ userId }: { userId: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const q = useQuery({
    queryKey: userRuntimeLimitsKey(userId),
    queryFn: ({ signal }) => getUserRuntimeLimits(client, userId, { signal }),
    retry: false,
  })
  const capQ = useRuntimeLimitDefaults()
  const savedKey = q.data ? JSON.stringify(userForm(q.data.override)) : ''
  const [form, setForm] = useState<UserLimitsForm>({ cpu: null, memory: null, workspace: null })
  useEffect(() => {
    if (savedKey) setForm(JSON.parse(savedKey) as UserLimitsForm)
  }, [savedKey])
  const capacity = capQ.data?.capacity ?? { cpuMillis: 0, memoryMB: 0 }
  const refresh = () => void qc.invalidateQueries({ queryKey: userRuntimeLimitsKey(userId) })
  if (q.isPending || capQ.isPending) return <Skeleton active title={false} paragraph={{ rows: 4 }} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  if (capQ.isError) return <ErrorState error={capQ.error} onRetry={() => void capQ.refetch()} />
  return (
    <UserRuntimeLimitsView
      form={form}
      effective={q.data.effective}
      capacity={capacity}
      errors={limitErrors(form, capacity, true)}
      dirty={JSON.stringify(form) !== savedKey}
      busy={busy}
      onChange={(f, v) => setForm((cur) => ({ ...cur, [f]: v }))}
      onSave={() =>
        void run(async () => {
          await setUserRuntimeLimits(client, userId, form, idem())
          void message.success(t('runtimeLimits.saved'))
          refresh()
        })
      }
      onClear={() =>
        void run(async () => {
          await clearUserRuntimeLimits(client, userId, idem())
          void message.success(t('runtimeLimits.saved'))
          refresh()
        })
      }
    />
  )
}
