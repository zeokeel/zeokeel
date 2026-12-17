import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { ErrorState } from '@zeokeel/ui'
import { Button, Card, Form, Input, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { useAction } from '../../shared/useAction.ts'
import { useDraft, useSaveDraft } from './api.ts'
import {
  applyBasicInfo,
  type BasicInfo,
  basicInfoErrors,
  basicInfoOf,
  DESCRIPTION_MAX,
  TITLE_MAX,
} from './basicInfo.ts'

/** 设置 · 基本信息：应用名称与描述（写入草稿，发布后生效；第 12.2 节）。 */
export function BasicInfoCard({ app }: { app: string }) {
  const { t } = useTranslation()
  const draft = useDraft(app)
  const { save } = useSaveDraft(app)
  const { busy, run, message } = useAction()
  const [edited, setEdited] = useState<BasicInfo>()
  if (draft.error) return <ErrorState error={draft.error} onRetry={() => void draft.refetch()} />
  if (!draft.data) return <Skeleton active paragraph={{ rows: 2 }} />
  const source = draft.data.version.source ?? ''
  const saved = basicInfoOf(source)
  const v = edited ?? saved
  const errors = basicInfoErrors(v)
  const changed = v.title.trim() !== saved.title || v.description.trim() !== saved.description
  const status = (k: keyof BasicInfo) =>
    errors[k]
      ? {
          validateStatus: 'error' as const,
          help: t(`builder.basicInfo.error.${errors[k]}`, { max: k === 'title' ? TITLE_MAX : DESCRIPTION_MAX }),
        }
      : {}
  const submit = () =>
    run(async () => {
      try {
        await save({ source: applyBasicInfo(source, v), ifContentHash: draft.data?.version.contentHash })
      } catch (e) {
        if (e instanceof ApiError && e.code === 'conflict') throw new Error(t('builder.changes.conflict'))
        throw e
      }
      setEdited(undefined)
      void message.success(t('builder.basicInfo.saved'))
    })
  return (
    <Card title={t('builder.basicInfo.title')} size="small" data-zk="basic-info">
      <Typography.Paragraph type="secondary">{t('builder.basicInfo.hint')}</Typography.Paragraph>
      <Form layout="vertical" style={{ maxWidth: 560 }}>
        <Form.Item label={t('builder.basicInfo.name')} required {...status('title')}>
          <Input
            value={v.title}
            maxLength={TITLE_MAX + 1}
            onChange={(e) => setEdited({ ...v, title: e.target.value })}
            data-field="title"
          />
        </Form.Item>
        <Form.Item label={t('builder.basicInfo.description')} {...status('description')}>
          <Input.TextArea
            value={v.description}
            autoSize={{ minRows: 2, maxRows: 6 }}
            placeholder={t('builder.basicInfo.descriptionPlaceholder')}
            onChange={(e) => setEdited({ ...v, description: e.target.value })}
            data-field="description"
          />
        </Form.Item>
        <Button
          type="primary"
          loading={busy}
          disabled={!changed || Object.keys(errors).length > 0}
          onClick={() => void submit()}
          data-action="save-basic-info"
        >
          {t('builder.basicInfo.save')}
        </Button>
      </Form>
    </Card>
  )
}
