// /assistant/knowledge「知识库」（第 22 章，ADR-355～358）：员工看到被授权的知识库（只读）；
// 平台管理员看到全部并可新建；知识库管理员看到「可管理」。

import { PlusOutlined, ReadOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createKnowledgeBase,
  KB_LIST_KEY,
  type KbPerson,
  type KnowledgeBase,
  listKnowledgeBases,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, hairline, PageHeader, px, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, Form, Input, Modal, Skeleton } from 'antd'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { idem } from '../../../shared/useAction.ts'
import { KbAdminsEditor } from './KbAdminsEditor.tsx'
import { compileTone } from './kbLogic.ts'

export function KnowledgeBaseListPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const [creating, setCreating] = useState(false)
  const q = useQuery({ queryKey: KB_LIST_KEY, queryFn: ({ signal }) => listKnowledgeBases(client, { signal }) })
  const canCreate = q.data?.canCreate === true
  const items = q.data?.items ?? []
  return (
    <div data-zk="kb-list-page">
      <PageHeader
        title={t('knowledgeBase.title')}
        description={t(canCreate ? 'knowledgeBase.adminSubtitle' : 'knowledgeBase.subtitle')}
        actions={
          canCreate ? (
            <Button type="primary" icon={<PlusOutlined />} data-action="kb-create" onClick={() => setCreating(true)}>
              {t('knowledgeBase.create')}
            </Button>
          ) : undefined
        }
      />
      {q.isPending ? (
        <Skeleton active />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState
          illustration="inbox"
          title={t(canCreate ? 'knowledgeBase.emptyAdmin' : 'knowledgeBase.empty')}
          description={t(canCreate ? 'knowledgeBase.emptyAdminHint' : 'knowledgeBase.emptyHint')}
          action={
            canCreate ? (
              <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreating(true)}>
                {t('knowledgeBase.create')}
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div
          data-zk="kb-list"
          style={{
            display: 'grid',
            gridTemplateColumns: `repeat(auto-fill, minmax(${px(260)}, 1fr))`,
            gap: tokens.space[4],
          }}
        >
          {items.map((k) => (
            <KbCard key={k.id} kb={k} />
          ))}
        </div>
      )}
      {creating && <CreateKbModal onClose={() => setCreating(false)} />}
    </div>
  )
}

function KbCard({ kb }: { kb: KnowledgeBase }) {
  const { t } = useTranslation()
  const admin = kb.role === 'admin'
  const busy = kb.compileStatus === 'queued' || kb.compileStatus === 'running' || kb.compileStatus === 'failed'
  return (
    <Link
      to={`/assistant/knowledge/${kb.id}`}
      data-zk="kb-card"
      data-kb={kb.name}
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        padding: px(tokens.space[4]),
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
        color: 'inherit',
        textDecoration: 'none',
        minHeight: 132,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
        <span
          aria-hidden
          style={{
            display: 'inline-flex',
            alignItems: 'center',
            justifyContent: 'center',
            width: 32,
            height: 32,
            borderRadius: tokens.radius.control,
            background: cssVar('color.primaryBgSubtle'),
            color: cssVar('color.primary'),
            flex: 'none',
          }}
        >
          <ReadOutlined />
        </span>
        <strong
          style={{
            fontSize: tokens.font.size.md,
            flex: 1,
            minWidth: 0,
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap',
          }}
        >
          {kb.name}
        </strong>
        {admin && <StatusTag tone="accent" label={t('knowledgeBase.roleAdmin')} />}
      </div>
      <div
        style={{
          color: cssVar('color.textSecondary'),
          fontSize: tokens.font.size.base,
          flex: 1,
          display: '-webkit-box',
          WebkitLineClamp: 2,
          WebkitBoxOrient: 'vertical',
          overflow: 'hidden',
        }}
      >
        {kb.description || t('knowledgeBase.noDescription')}
      </div>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: tokens.space[2],
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textTertiary'),
        }}
      >
        <span>{t('knowledgeBase.pages', { count: kb.pages })}</span>
        {admin && <span>· {t('knowledgeBase.sources', { count: kb.sources })}</span>}
        {admin && busy && (
          <StatusTag
            style={{ marginLeft: 'auto' }}
            tone={compileTone(kb.compileStatus)}
            label={t(`knowledgeBase.compile.${kb.compileStatus}`)}
          />
        )}
      </div>
    </Link>
  )
}

function CreateKbModal({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { message } = App.useApp()
  const [name, setName] = useState('')
  const [desc, setDesc] = useState('')
  const [admins, setAdmins] = useState<KbPerson[]>([])
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<string>()
  const submit = async () => {
    if (!name.trim()) {
      setErr(t('knowledgeBase.form.namePlaceholder'))
      return
    }
    setBusy(true)
    try {
      const kb = await createKnowledgeBase(
        client,
        { name: name.trim(), description: desc.trim(), adminIds: admins.map((a) => a.id) },
        idem(),
      )
      void qc.invalidateQueries({ queryKey: KB_LIST_KEY })
      void message.success(t('knowledgeBase.form.created'))
      onClose()
      navigate(`/assistant/knowledge/${kb.id}`)
    } catch (e) {
      setErr(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      title={t('knowledgeBase.form.title')}
      onCancel={onClose}
      onOk={() => void submit()}
      okText={t('knowledgeBase.form.save')}
      okButtonProps={{ loading: busy, 'data-action': 'kb-create-ok' } as never}
      destroyOnHidden
    >
      <div data-zk="kb-create-form" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
        <Form.Item layout="vertical" label={t('knowledgeBase.form.name')} style={{ marginBottom: 0 }}>
          <Input
            autoFocus
            maxLength={60}
            value={name}
            status={err && !name.trim() ? 'error' : undefined}
            placeholder={t('knowledgeBase.form.namePlaceholder')}
            onChange={(e) => {
              setName(e.target.value)
              setErr(undefined)
            }}
          />
        </Form.Item>
        <Form.Item layout="vertical" label={t('knowledgeBase.form.description')} style={{ marginBottom: 0 }}>
          <Input.TextArea
            maxLength={500}
            autoSize={{ minRows: 2, maxRows: 4 }}
            value={desc}
            placeholder={t('knowledgeBase.form.descriptionPlaceholder')}
            onChange={(e) => setDesc(e.target.value)}
          />
        </Form.Item>
        <div>
          <div style={{ marginBottom: tokens.space[1] }}>{t('knowledgeBase.form.admins')}</div>
          <KbAdminsEditor value={admins} onChange={setAdmins} />
          <div
            style={{ marginTop: tokens.space[1], fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}
          >
            {t('knowledgeBase.form.adminsHint')}
          </div>
        </div>
        {err && (
          <div role="alert" style={{ color: cssVar('color.error') }}>
            {err}
          </div>
        )}
      </div>
    </Modal>
  )
}
