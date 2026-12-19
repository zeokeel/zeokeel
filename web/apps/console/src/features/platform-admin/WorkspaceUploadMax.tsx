// "资源限额" 卡里的单个文件上传上限（agent.workspace.upload_max，ADR-481）：员工在 "我的文件" 与对话输入框上传的单个文件上限。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, tokens } from '@zeokeel/ui'
import { Button, InputNumber, Skeleton, Space, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import {
  getWorkspaceUploadMax,
  saveWorkspaceUploadMax,
  UPLOAD_MAX_KEY,
  UPLOAD_MAX_QUERY_KEY,
  UPLOAD_MAX_RANGE,
  uploadMaxFrom,
  uploadMaxValid,
} from './workspaceUpload.ts'

export interface WorkspaceUploadMaxViewProps {
  value: number
  dirty: boolean
  busy: boolean
  onChange: (v: number) => void
  onSave: () => void
}

export function WorkspaceUploadMaxView({ value, dirty, busy, onChange, onSave }: WorkspaceUploadMaxViewProps) {
  const { t } = useTranslation()
  const bad = !uploadMaxValid(value)
  return (
    <div data-zk="workspace-upload-max" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
      <span style={{ fontWeight: tokens.font.weight.medium }}>{t('runtimeLimits.uploadMax')}</span>
      <Space wrap>
        <InputNumber
          data-field={UPLOAD_MAX_KEY}
          aria-label={t('runtimeLimits.uploadMax')}
          min={UPLOAD_MAX_RANGE.min}
          max={UPLOAD_MAX_RANGE.max}
          precision={0}
          suffix="MB"
          status={bad ? 'error' : undefined}
          value={value}
          onChange={(n) => onChange(typeof n === 'number' ? n : Number.NaN)}
        />
        <Button data-action="workspace-upload-max-save" disabled={!dirty || bad} loading={busy} onClick={onSave}>
          {t('runtimeLimits.save')}
        </Button>
      </Space>
      <Typography.Text type={bad ? 'danger' : 'secondary'} style={{ fontSize: tokens.font.size.xs }}>
        {bad
          ? `${t('runtimeLimits.invalid')}（${UPLOAD_MAX_RANGE.min}–${UPLOAD_MAX_RANGE.max} MB）`
          : t('runtimeLimits.uploadMaxDesc')}
      </Typography.Text>
    </div>
  )
}

export function WorkspaceUploadMax() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const q = useQuery({
    queryKey: UPLOAD_MAX_QUERY_KEY,
    queryFn: ({ signal }) => getWorkspaceUploadMax(client, { signal }),
  })
  const saved = uploadMaxFrom(q.data?.settings)
  const [value, setValue] = useState(saved)
  useEffect(() => setValue(saved), [saved])
  if (q.isPending) return <Skeleton active title={false} paragraph={{ rows: 1 }} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const save = () =>
    void run(async () => {
      await saveWorkspaceUploadMax(client, value, idem())
      void message.success(t('runtimeLimits.saved'))
      void qc.invalidateQueries({ queryKey: UPLOAD_MAX_QUERY_KEY })
    })
  return <WorkspaceUploadMaxView value={value} dirty={value !== saved} busy={busy} onChange={setValue} onSave={save} />
}
