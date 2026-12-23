// "运行环境" 页 "同时执行数"（第 20.3.6 节，ADR-524）：自动（按本机内存 × 80%）或手动设置。
// 只有平台管理员可见（RuntimePage 已做角色守卫）。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, tokens } from '@zeokeel/ui'
import { Button, Card, InputNumber, Radio, Skeleton, Space, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  CONCURRENCY_MAX,
  CONCURRENCY_MIN,
  concurrencyError,
  getRuntimeConcurrency,
  memoryGB,
  RUNTIME_CONCURRENCY_QUERY_KEY,
  type RuntimeConcurrency,
  setRuntimeConcurrency,
} from './runtimeConcurrency.ts'

export type ConcurrencyMode = 'auto' | 'manual'

export interface RuntimeConcurrencyViewProps {
  data: RuntimeConcurrency
  mode: ConcurrencyMode
  value: number | null
  busy: boolean
  onMode: (m: ConcurrencyMode) => void
  onValue: (v: number | null) => void
  onSave: () => void
}

export function RuntimeConcurrencyView({
  data,
  mode,
  value,
  busy,
  onMode,
  onValue,
  onSave,
}: RuntimeConcurrencyViewProps) {
  const { t } = useTranslation()
  const bad = mode === 'manual' && concurrencyError(value)
  const savedMode: ConcurrencyMode = data.value === null ? 'auto' : 'manual'
  const dirty = mode !== savedMode || (mode === 'manual' && value !== data.value)
  return (
    <div data-zk="runtime-concurrency" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
        {t('runtimeConcurrency.intro')}
      </Typography.Paragraph>
      <div style={{ display: 'flex', alignItems: 'baseline', gap: tokens.space[2] }}>
        <span style={{ fontWeight: tokens.font.weight.medium }}>{t('runtimeConcurrency.current')}</span>
        <span data-field="effective" style={{ fontSize: tokens.font.size.lg, fontWeight: tokens.font.weight.semibold }}>
          {data.effective}
        </span>
        <Typography.Text type="secondary">
          {data.value === null ? t('runtimeConcurrency.sourceAuto') : t('runtimeConcurrency.sourceManual')}
        </Typography.Text>
      </div>
      <Radio.Group value={mode} onChange={(e) => onMode(e.target.value as ConcurrencyMode)}>
        <Space direction="vertical">
          <Radio value="auto" data-mode="auto">
            {t('runtimeConcurrency.auto', { n: data.auto, gb: memoryGB(data.memoryMB) })}
          </Radio>
          <Radio value="manual" data-mode="manual">
            {t('runtimeConcurrency.manual')}
          </Radio>
        </Space>
      </Radio.Group>
      {mode === 'manual' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
          <InputNumber
            aria-label={t('runtimeConcurrency.title')}
            min={CONCURRENCY_MIN}
            max={CONCURRENCY_MAX}
            precision={0}
            status={bad ? 'error' : undefined}
            style={{ width: tokens.control.width.md }}
            value={value}
            onChange={(v) => onValue(typeof v === 'number' ? v : null)}
          />
          <Typography.Text type={bad ? 'danger' : 'secondary'} style={{ fontSize: tokens.font.size.xs }}>
            {t('runtimeConcurrency.range', { min: CONCURRENCY_MIN, max: CONCURRENCY_MAX })}
          </Typography.Text>
        </div>
      )}
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('runtimeConcurrency.note')}
      </Typography.Text>
      <Space>
        <Button
          type="primary"
          data-action="runtime-concurrency-save"
          disabled={!dirty || bad}
          loading={busy}
          onClick={onSave}
        >
          {t('runtimeLimits.save')}
        </Button>
      </Space>
    </div>
  )
}

export function RuntimeConcurrencyCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const q = useQuery({
    queryKey: RUNTIME_CONCURRENCY_QUERY_KEY,
    queryFn: ({ signal }) => getRuntimeConcurrency(client, { signal }),
    retry: false,
  })
  const [mode, setMode] = useState<ConcurrencyMode>('auto')
  const [value, setValue] = useState<number | null>(null)
  const saved = q.data?.value ?? null
  const auto = q.data?.auto ?? null
  useEffect(() => {
    setMode(saved === null ? 'auto' : 'manual')
    setValue(saved ?? auto)
  }, [saved, auto])
  const save = () =>
    void run(async () => {
      await setRuntimeConcurrency(client, mode === 'auto' ? null : value, idem())
      void message.success(t('runtimeLimits.saved'))
      void qc.invalidateQueries({ queryKey: RUNTIME_CONCURRENCY_QUERY_KEY })
    })
  return (
    <Card data-zk="runtime-concurrency-card" title={t('runtimeConcurrency.title')}>
      {q.isPending ? (
        <Skeleton active title={false} paragraph={{ rows: 3 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <RuntimeConcurrencyView
          data={q.data}
          mode={mode}
          value={value}
          busy={busy}
          onMode={setMode}
          onValue={setValue}
          onSave={save}
        />
      )}
    </Card>
  )
}
