// 设置与授权（第 22.1 节）：基本信息、谁可以查看（员工 / 用户组 / 部门含下级 / 全体员工，只读）、
// 知识库管理员（只有平台管理员可改）、删除知识库（只有平台管理员）。

import { ApartmentOutlined, CloseOutlined, GlobalOutlined, TeamOutlined, UserOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import {
  deleteKnowledgeBase,
  KB_LIST_KEY,
  type KbDetail,
  type KbGrant,
  type KbPerson,
  kbKey,
  setKbAdmins,
  setKbGrants,
  updateKnowledgeBase,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, hairline, px, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, Form, Input, Switch } from 'antd'
import { type ReactNode, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { SubjectPicker, type SubjectType } from '../../../shared/pickers.tsx'
import { idem } from '../../../shared/useAction.ts'
import { KbAdminsEditor } from './KbAdminsEditor.tsx'
import { grantKey, mergeGrant } from './kbLogic.ts'

function Section({ title, hint, children, zk }: { title: string; hint?: string; children: ReactNode; zk: string }) {
  return (
    <section
      data-zk={zk}
      style={{
        padding: px(tokens.space[5]),
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
      }}
    >
      <h3 style={{ margin: 0, fontSize: tokens.font.size.md }}>{title}</h3>
      {hint && (
        <p
          style={{
            margin: `${px(tokens.space[1])} 0 ${px(tokens.space[3])}`,
            color: cssVar('color.textTertiary'),
            fontSize: tokens.font.size.xs,
          }}
        >
          {hint}
        </p>
      )}
      <div style={{ marginTop: hint ? 0 : tokens.space[3] }}>{children}</div>
    </section>
  )
}

export function KbSettingsTab({ detail, platformAdmin }: { detail: KbDetail; platformAdmin: boolean }) {
  const { t } = useTranslation()
  return (
    <div
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4], maxWidth: tokens.layout.formMaxWidth }}
    >
      <InfoSection detail={detail} />
      <Section zk="kb-grants" title={t('knowledgeBase.settings.grants')} hint={t('knowledgeBase.settings.grantsHint')}>
        <GrantsEditor detail={detail} platformAdmin={platformAdmin} />
      </Section>
      <Section
        zk="kb-admins"
        title={t('knowledgeBase.settings.admins')}
        hint={platformAdmin ? t('knowledgeBase.form.adminsHint') : t('knowledgeBase.settings.adminsHint')}
      >
        <AdminsSection detail={detail} platformAdmin={platformAdmin} />
      </Section>
      {(detail.bots?.length ?? 0) > 0 && (
        <Section zk="kb-bots" title={t('kbBots.title')} hint={t('kbBots.hint')}>
          <KbBotsList detail={detail} platformAdmin={platformAdmin} />
        </Section>
      )}
      {platformAdmin && <DangerSection detail={detail} />}
    </div>
  )
}

/** 绑定了本库的企业机器人（只读；平台管理员可点进机器人详情，ADR-393）。 */
function KbBotsList({ detail, platformAdmin }: { detail: KbDetail; platformAdmin: boolean }) {
  const { t } = useTranslation()
  return (
    <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
      {(detail.bots ?? []).map((b) => (
        <span
          key={b.id}
          data-bot={b.name}
          style={{ display: 'inline-flex', gap: tokens.space[1], alignItems: 'center' }}
        >
          {platformAdmin ? <Link to={`/admin/integrations/bots/${b.id}`}>{b.name}</Link> : <span>{b.name}</span>}
          {b.audience === 'external' && <StatusTag tone="accent" label={t('kbBots.external')} />}
          {!b.enabled && <StatusTag tone="neutral" label={t('kbBots.disabled')} />}
        </span>
      ))}
    </div>
  )
}

function InfoSection({ detail }: { detail: KbDetail }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [name, setName] = useState(detail.kb.name)
  const [desc, setDesc] = useState(detail.kb.description)
  const [busy, setBusy] = useState(false)
  const dirty = name !== detail.kb.name || desc !== detail.kb.description
  const save = async () => {
    setBusy(true)
    try {
      await updateKnowledgeBase(client, { id: detail.kb.id, name: name.trim(), description: desc.trim() }, idem())
      void message.success(t('knowledgeBase.form.saved'))
      void qc.invalidateQueries({ queryKey: kbKey(detail.kb.id) })
      void qc.invalidateQueries({ queryKey: KB_LIST_KEY })
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Section zk="kb-info" title={t('knowledgeBase.settings.info')}>
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
        <Form.Item layout="vertical" label={t('knowledgeBase.form.name')} style={{ marginBottom: 0 }}>
          <Input value={name} maxLength={60} onChange={(e) => setName(e.target.value)} />
        </Form.Item>
        <Form.Item layout="vertical" label={t('knowledgeBase.form.description')} style={{ marginBottom: 0 }}>
          <Input.TextArea
            value={desc}
            maxLength={500}
            autoSize={{ minRows: 2, maxRows: 4 }}
            placeholder={t('knowledgeBase.form.descriptionPlaceholder')}
            onChange={(e) => setDesc(e.target.value)}
          />
        </Form.Item>
        <div>
          <Button type="primary" disabled={!dirty || !name.trim()} loading={busy} onClick={() => void save()}>
            {t('knowledgeBase.form.save')}
          </Button>
        </div>
      </div>
    </Section>
  )
}

const GRANT_ICON: Record<KbGrant['type'], ReactNode> = {
  user: <UserOutlined aria-hidden />,
  group: <TeamOutlined aria-hidden />,
  department: <ApartmentOutlined aria-hidden />,
  all: <GlobalOutlined aria-hidden />,
}

function GrantsEditor({ detail, platformAdmin }: { detail: KbDetail; platformAdmin: boolean }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [grants, setGrants] = useState<KbGrant[]>(detail.grants ?? [])
  const [picking, setPicking] = useState<{ subjectType: SubjectType; subjectId?: string | undefined }>({
    subjectType: 'user',
  })
  const [busy, setBusy] = useState(false)
  const all = grants.some((g) => g.type === 'all')
  // 普通知识库管理员不能列出用户组（平台用户组只对管理员开放），只按员工与部门授权。
  // 顺序与用词统一为 "员工 / 用户组 / 部门 / 全体员工"（U6，ADR-370）
  const types: SubjectType[] = platformAdmin ? ['user', 'group', 'department'] : ['user', 'department']
  // 增删即保存（少一步「保存」，名称由服务端回填）
  const save = async (next: KbGrant[]) => {
    setBusy(true)
    try {
      const r = await setKbGrants(client, detail.kb.id, next, idem())
      setGrants(r.grants)
      void message.success(t('knowledgeBase.settings.grantsSaved'))
      void qc.invalidateQueries({ queryKey: kbKey(detail.kb.id) })
      return true
    } catch (e) {
      void message.error(errorText(t, e))
      return false
    } finally {
      setBusy(false)
    }
  }
  const add = async () => {
    if (!picking.subjectId) return
    if (await save(mergeGrant(grants, { type: picking.subjectType, id: picking.subjectId })))
      setPicking({ subjectType: picking.subjectType })
  }
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
        <Switch
          id="kb-grant-all"
          checked={all}
          loading={busy}
          data-zk="kb-grant-all"
          onChange={(on) =>
            void save(on ? mergeGrant(grants, { type: 'all' }) : grants.filter((g) => g.type !== 'all'))
          }
        />
        <label htmlFor="kb-grant-all">{t('knowledgeBase.settings.grantAll')}</label>
      </div>
      {!all && (
        <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
          <div style={{ flex: 1, minWidth: 0 }}>
            <SubjectPicker types={types} value={picking} onChange={setPicking} />
          </div>
          <Button data-action="kb-grant-add" disabled={!picking.subjectId} loading={busy} onClick={() => void add()}>
            {t('knowledgeBase.settings.addGrant')}
          </Button>
        </div>
      )}
      {grants.length === 0 ? (
        <div data-zk="kb-grants-empty" style={{ color: cssVar('color.textTertiary') }}>
          {t('knowledgeBase.settings.noGrants')}
        </div>
      ) : (
        <ul
          data-zk="kb-grant-list"
          style={{
            listStyle: 'none',
            margin: 0,
            padding: 0,
            display: 'flex',
            flexDirection: 'column',
            gap: tokens.space[1],
          }}
        >
          {grants.map((g) => (
            <li
              key={grantKey(g)}
              data-grant={grantKey(g)}
              style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}
            >
              {GRANT_ICON[g.type]}
              <span>
                {g.type === 'all'
                  ? t('knowledgeBase.settings.all')
                  : g.name || t(`knowledgeBase.settings.type.${g.type}`)}
              </span>
              {g.type !== 'all' && (
                <span style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
                  {t(`knowledgeBase.settings.type.${g.type}`)}
                </span>
              )}
              <Button
                size="small"
                type="text"
                style={{ marginLeft: 'auto' }}
                icon={<CloseOutlined />}
                disabled={busy}
                aria-label={t('knowledgeBase.settings.remove')}
                onClick={() => void save(grants.filter((x) => grantKey(x) !== grantKey(g)))}
              />
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function AdminsSection({ detail, platformAdmin }: { detail: KbDetail; platformAdmin: boolean }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [admins, setAdmins] = useState<KbPerson[]>(detail.admins ?? [])
  const [dirty, setDirty] = useState(false)
  const [busy, setBusy] = useState(false)
  const save = async () => {
    setBusy(true)
    try {
      const r = await setKbAdmins(
        client,
        detail.kb.id,
        admins.map((a) => a.id),
        idem(),
      )
      setAdmins(r.admins)
      setDirty(false)
      void message.success(t('knowledgeBase.settings.adminsSaved'))
      void qc.invalidateQueries({ queryKey: kbKey(detail.kb.id) })
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  if (!platformAdmin && admins.length === 0)
    return <div style={{ color: cssVar('color.textTertiary') }}>{t('knowledgeBase.settings.noAdmins')}</div>
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      <KbAdminsEditor
        value={admins}
        disabled={!platformAdmin}
        onChange={(v) => {
          setAdmins(v)
          setDirty(true)
        }}
      />
      {platformAdmin && (
        <div>
          <Button
            type="primary"
            disabled={!dirty}
            loading={busy}
            data-action="kb-admins-save"
            onClick={() => void save()}
          >
            {t('knowledgeBase.settings.saveAdmins')}
          </Button>
        </div>
      )}
    </div>
  )
}

function DangerSection({ detail }: { detail: KbDetail }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { message, modal } = App.useApp()
  const del = () =>
    modal.confirm({
      title: t('knowledgeBase.settings.deleteConfirm', { name: detail.kb.name }),
      content: t('knowledgeBase.settings.deleteHint'),
      okText: t('knowledgeBase.settings.danger'),
      okButtonProps: { danger: true, 'data-action': 'kb-delete-ok' } as never,
      onOk: async () => {
        try {
          await deleteKnowledgeBase(client, detail.kb.id, idem())
          void message.success(t('knowledgeBase.settings.deleted'))
          void qc.invalidateQueries({ queryKey: KB_LIST_KEY })
          navigate('/assistant/knowledge')
        } catch (e) {
          void message.error(errorText(t, e))
        }
      },
    })
  return (
    <Section zk="kb-danger" title={t('knowledgeBase.settings.danger')} hint={t('knowledgeBase.settings.deleteHint')}>
      <Button danger data-action="kb-delete" onClick={del}>
        {t('knowledgeBase.settings.danger')}
      </Button>
    </Section>
  )
}
