import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { GroupListOutput, MutationWarning, ShareItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { shortId, useApiClient, useDepartmentNames, useUserNames } from '@zeokeel/renderer'
import { ConfirmButton, errorText, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, DatePicker, List, Modal, Select, Space, Tag, Typography } from 'antd'
import { useState } from 'react'
import { SubjectPicker, type SubjectType } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { groupNameMap, shareSubjectName } from './logic.ts'

/** 共享列表视图。 */
export function ShareList({
  items,
  name,
  busy,
  onUnshare,
}: {
  items: ShareItem[]
  name: (s: ShareItem) => string
  busy?: boolean
  onUnshare: (s: ShareItem) => void
}) {
  const { t } = useTranslation()
  return (
    <List
      size="small"
      dataSource={items}
      locale={{ emptyText: t('share.empty') }}
      renderItem={(s) => (
        <List.Item
          key={`${s.subject_type}/${s.subject_id}`}
          actions={[
            <ConfirmButton
              key="u"
              size="small"
              danger
              disabled={busy}
              confirm={{ title: t('share.unshareConfirm') }}
              onConfirm={() => onUnshare(s)}
            >
              {t('ops.remove')}
            </ConfirmButton>,
          ]}
        >
          <Space>
            <Tag>{t(`subject.${s.subject_type}`)}</Tag>
            {name(s)}
            <StatusTag tone={s.level === 'edit' ? 'warning' : 'processing'}>{t(`share.levels.${s.level}`)}</StatusTag>
            <Typography.Text type="secondary">
              {t('share.expiresAt')}: {s.expires_at ?? t('share.never')}
            </Typography.Text>
          </Space>
        </List.Item>
      )}
    />
  )
}

/** 共享对话框（<app>.<obj>.share / unshare / shares，第 8.9 节）。 */
export function ShareDialog({
  app,
  object,
  id,
  onClose,
}: {
  app: string
  object: string
  id: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [subject, setSubject] = useState<{ subjectType: SubjectType; subjectId?: string | undefined }>({
    subjectType: 'user',
  })
  const [level, setLevel] = useState<'read' | 'edit'>('read')
  const [expires, setExpires] = useState<{ toISOString(): string } | null>(null)
  const userName = useUserNames()
  const deptName = useDepartmentNames()
  const groups = useQuery({
    queryKey: ['platform.group.list', 'names'],
    staleTime: 300_000,
    retry: false,
    queryFn: ({ signal }) => client.call<GroupListOutput>('platform.group.list', { limit: 200 }, { signal }),
  })
  // platform.group.list 只对平台管理员与应用管理员开放；无权时显示 ID 前 8 位
  const groupMap = groupNameMap(groups.data?.items ?? [])
  const groupName = (gid: string) => groupMap.get(gid) ?? shortId(gid)
  const key = [app, `${object}.shares`, id]
  const q = useQuery({
    queryKey: key,
    queryFn: () => client.call<{ items: ShareItem[] }>(`${app}.${object}.shares`, { id }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: key })
  const add = () =>
    void run(async () => {
      const r = await client.call<{ warnings?: MutationWarning[] }>(
        `${app}.${object}.share`,
        {
          id,
          subject_type: subject.subjectType,
          subject_id: subject.subjectId,
          level,
          ...(expires ? { expires_at: expires.toISOString() } : {}),
        },
        idem(),
      )
      if (r?.warnings?.some((w) => w.code === 'share_ineffective')) void message.warning(t('share.ineffective'))
      else void message.success(t('ops.saved'))
      setSubject({ subjectType: subject.subjectType })
      await refresh()
    })
  return (
    <Modal open title={t('share.title')} footer={null} width={720} onCancel={onClose}>
      <Space orientation="vertical" style={{ width: '100%' }}>
        <SubjectPicker types={['user', 'group', 'department']} value={subject} onChange={setSubject} />
        <Space>
          <Select
            aria-label={t('share.level')}
            value={level}
            onChange={setLevel}
            style={{ width: tokens.control.width.sm }}
            options={(['read', 'edit'] as const).map((l) => ({ value: l, label: t(`share.levels.${l}`) }))}
          />
          <DatePicker
            aria-label={t('share.expiresAt')}
            placeholder={t('share.expiresAt')}
            showTime
            onChange={(d) => setExpires(d ?? null)}
          />
          <Button type="primary" disabled={!subject.subjectId} loading={busy} onClick={add}>
            {t('share.add')}
          </Button>
        </Space>
        {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
        <ShareList
          items={q.data?.items ?? []}
          name={(s) => shareSubjectName(s, { user: userName, department: deptName, group: groupName })}
          busy={busy}
          onUnshare={(s) =>
            void run(async () => {
              await client.call(
                `${app}.${object}.unshare`,
                { id, subject_type: s.subject_type, subject_id: s.subject_id },
                idem(),
              )
              await refresh()
            })
          }
        />
      </Space>
    </Modal>
  )
}
