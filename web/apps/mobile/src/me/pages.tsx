import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type ApprovalDelegate,
  delegateState,
  idem,
  type NotificationChannel,
  type NotificationKind,
  type NotificationPreferencesOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { errorText, StatusTag, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Button, DatePicker, Dialog, Form, Input, List, Popup, SearchBar, Switch, TextArea, Toast } from 'antd-mobile'
import { type ReactNode, useState } from 'react'
import { useNavigate } from 'react-router'
import { useCapabilities } from '../hooks.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import {
  type DelegateDraft,
  delegateDraftInput,
  delegateDraftProblem,
  meSettingsEntries,
  passwordProblem,
  toggleChannel,
} from './model.ts'

function useDateText() {
  const f = useDateTimeFormat()
  return (iso: string | Date | undefined) => (iso ? f.dateTime(iso) : '')
}

/** "我的" 页中的个人设置入口（ADR-121）。 */
export function MeSettingsList() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const caps = useCapabilities('')
  const session = useQuery({ queryKey: ['auth.session'], queryFn: () => client.auth.session() })
  const entries = meSettingsEntries({
    canDelegate: caps?.has('platform.delegate.set') ?? false,
    localPassword: session.data?.localPassword,
    canAutoRules: caps?.has('platform.assistant.auto_rule.list') ?? false,
    canMemory: caps?.has('platform.agent.memory.list') ?? false,
    canSkills: caps?.has('platform.skill.mine.list') ?? false,
    canKb: caps?.has('platform.kb.list') ?? false,
    canMcp: caps?.has('platform.federation.mine.list') ?? false,
    canConnectors: caps?.has('platform.connector.mine') ?? false,
  })
  return (
    <List header={t('mobileMe.settings')} data-zk="me-settings">
      {entries.map((e) => (
        <List.Item key={e.key} arrowIcon onClick={() => navigate(e.path)}>
          {t(e.label)}
        </List.Item>
      ))}
    </List>
  )
}

const KEY = ['platform.delegate.list', 'mine']

/** /me/delegate：我的委托（platform.delegate.list / set / revoke，ADR-075）；移动端只设置全部应用。 */
export function MobileDelegatePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const dateText = useDateText()
  const [creating, setCreating] = useState(false)
  const list = useQuery({
    queryKey: KEY,
    queryFn: () => client.call<{ items: ApprovalDelegate[] }>('platform.delegate.list', {}),
  })
  const ids = [...new Set((list.data?.items ?? []).map((d) => d.delegateId))]
  const names = useQuery({
    queryKey: ['platform.user.lookup', ids],
    enabled: ids.length > 0,
    queryFn: () => client.call<{ items: Array<{ id: string; displayName: string }> }>('platform.user.lookup', { ids }),
  })
  const nameOf = (id: string) => names.data?.items.find((u) => u.id === id)?.displayName ?? ''
  const revoke = async (d: ApprovalDelegate) => {
    if (!(await Dialog.confirm({ content: t('mobileMe.delegateRevokeConfirm') }))) return
    try {
      await client.call('platform.delegate.revoke', { id: d.id }, idem())
      Toast.show({ icon: 'success', content: t('mobileMe.delegateRevoked') })
      await qc.invalidateQueries({ queryKey: KEY })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    }
  }
  const now = new Date()
  const items = [...(list.data?.items ?? [])].sort(
    (a, b) =>
      ['active', 'upcoming', 'ended'].indexOf(delegateState(a, now)) -
        ['active', 'upcoming', 'ended'].indexOf(delegateState(b, now)) || a.startsAt.localeCompare(b.startsAt),
  )
  return (
    <Page title={t('mobileMe.delegate')}>
      <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
        {t('mobileMe.delegateIntro')}
      </div>
      {list.error && <ErrorView error={list.error} onRetry={() => void list.refetch()} />}
      {list.isPending ? (
        <Loading />
      ) : (
        <List header={t('mobileMe.delegateList')}>
          {items.length === 0 && <List.Item>{t('mobileMe.delegateEmpty')}</List.Item>}
          {items.map((d) => {
            const st = delegateState(d, now)
            return (
              <List.Item
                key={d.id}
                data-zk="delegate-item"
                description={
                  <>
                    {t('mobileMe.delegateRange', { from: dateText(d.startsAt), to: dateText(d.endsAt) })}
                    {d.reason ? ` · ${d.reason}` : ''}
                  </>
                }
                extra={
                  st === 'ended' ? null : (
                    <Button size="mini" color="danger" fill="outline" onClick={() => void revoke(d)}>
                      {t('mobileMe.delegateRevoke')}
                    </Button>
                  )
                }
              >
                {t('mobileMe.delegateTo', { name: nameOf(d.delegateId) })}{' '}
                <StatusTag tone={st === 'active' ? 'success' : st === 'upcoming' ? 'processing' : 'neutral'}>
                  {t(`mobileMe.delegateState.${st}`)}
                </StatusTag>
              </List.Item>
            )
          })}
        </List>
      )}
      <div className="m-pad">
        <Button block color="primary" onClick={() => setCreating(true)} data-action="new-delegate">
          {t('mobileMe.delegateNew')}
        </Button>
      </div>
      <Popup
        visible={creating}
        onMaskClick={() => setCreating(false)}
        bodyStyle={{ maxHeight: '90vh', overflow: 'auto' }}
      >
        {creating && (
          <DelegateForm
            onDone={() => {
              setCreating(false)
              void qc.invalidateQueries({ queryKey: KEY })
            }}
          />
        )}
      </Popup>
    </Page>
  )
}

function DelegateForm({ onDone }: { onDone: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const dateText = useDateText()
  const me = useMe()
  const [draft, setDraft] = useState<DelegateDraft>({})
  const [who, setWho] = useState('')
  const [q, setQ] = useState('')
  const [picking, setPicking] = useState<'start' | 'end' | null>(null)
  const [busy, setBusy] = useState(false)
  const found = useQuery({
    queryKey: ['platform.org.search', q],
    enabled: q.trim().length > 0,
    queryFn: () =>
      client.call<{ users: Array<{ id: string; displayName: string }> }>('platform.org.search', { query: q.trim() }),
  })
  const problem = delegateDraftProblem(draft, me.data?.id)
  // 结束时间默认为开始后 7 天
  const pickerValue =
    picking === 'end' && !draft.end && draft.start
      ? new Date(draft.start.getTime() + 7 * 86_400_000)
      : picking
        ? draft[picking]
        : undefined
  const save = async () => {
    if (problem) {
      Toast.show({ content: t(`mobileMe.problem.${problem}`) })
      return
    }
    setBusy(true)
    try {
      await client.call('platform.delegate.set', { ...delegateDraftInput(draft) }, idem())
      Toast.show({ icon: 'success', content: t('mobileMe.delegateSaved') })
      onDone()
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="m-pad">
      <List header={t('mobileMe.delegateNew')}>
        <List.Item title={t('mobileMe.delegatePick')} description={who || undefined}>
          <SearchBar
            placeholder={t('mobileMe.delegateSearch')}
            value={q}
            onChange={setQ}
            aria-label={t('mobileMe.delegatePick')}
          />
        </List.Item>
        {q.trim() &&
          (found.data?.users ?? []).map((u) => (
            <List.Item
              key={u.id}
              data-zk="delegate-candidate"
              onClick={() => {
                setDraft((d) => ({ ...d, delegateId: u.id }))
                setWho(u.displayName)
                setQ('')
              }}
            >
              {u.displayName}
            </List.Item>
          ))}
        {q.trim() && found.data && found.data.users.length === 0 && (
          <List.Item>{t('mobileMe.delegateNoMatch')}</List.Item>
        )}
        <List.Item title={t('mobileMe.delegateStart')} arrowIcon onClick={() => setPicking('start')}>
          {dateText(draft.start) || '—'}
        </List.Item>
        <List.Item title={t('mobileMe.delegateEnd')} arrowIcon onClick={() => setPicking('end')}>
          {dateText(draft.end) || '—'}
        </List.Item>
        <List.Item title={t('mobileMe.delegateReason')}>
          <TextArea
            placeholder={t('mobileMe.delegateReasonPlaceholder')}
            value={draft.reason ?? ''}
            onChange={(v) => setDraft((d) => ({ ...d, reason: v }))}
            autoSize
            maxLength={200}
          />
        </List.Item>
      </List>
      <div style={{ color: 'var(--adm-color-weak)', padding: '8px 0' }}>{t('mobileMe.delegateAllApps')}</div>
      <Button block color="primary" loading={busy} onClick={() => void save()} data-action="save-delegate">
        {t('mobileMe.delegateSave')}
      </Button>
      <DatePicker
        visible={picking !== null}
        precision="minute"
        min={new Date(Date.now() - 86_400_000)}
        {...(pickerValue ? { value: pickerValue } : {})}
        onClose={() => setPicking(null)}
        onConfirm={(v) => {
          const k = picking
          if (k) setDraft((d) => ({ ...d, [k]: v }))
        }}
      />
    </div>
  )
}

const PREFS_KEY = ['platform.notification.preferences']

/** /me/notification-settings：通知设置（platform.notification.preferences.*，ADR-093），切换即保存。 */
export function MobileNotificationSettingsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const [saving, setSaving] = useState<string | null>(null)
  const q = useQuery({
    queryKey: PREFS_KEY,
    queryFn: () => client.call<NotificationPreferencesOutput>('platform.notification.preferences.get', {}),
  })
  const toggle = async (kind: NotificationKind, channel: NotificationChannel, on: boolean) => {
    if (!q.data) return
    setSaving(`${kind}/${channel}`)
    try {
      const out = await client.call<NotificationPreferencesOutput>('platform.notification.preferences.set', {
        ...toggleChannel(q.data.items, kind, channel, on),
      })
      qc.setQueryData(PREFS_KEY, out)
      Toast.show({ content: t('notifySettings.saved') })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    } finally {
      setSaving(null)
    }
  }
  const kindName = (k: string) => t(`notification.kind.${k}`, { defaultValue: k })
  return (
    <Page title={t('mobileMe.notify')}>
      <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
        {t('mobileMe.notifyIntro')}
      </div>
      {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
      {q.isPending && <Loading />}
      {q.data?.items.map((p) => (
        <List key={p.kind} header={kindName(p.kind)} data-zk={`pref-${p.kind}`}>
          {(['email', 'im'] as const).map((c) => (
            <List.Item
              key={c}
              extra={
                <Switch
                  checked={p.channels.includes(c)}
                  loading={saving === `${p.kind}/${c}`}
                  aria-label={`${kindName(p.kind)} · ${t(`notifySettings.${c}`)}`}
                  onChange={(on) => void toggle(p.kind, c, on)}
                />
              }
            >
              {t(`notifySettings.${c}`)}
            </List.Item>
          ))}
        </List>
      ))}
    </Page>
  )
}

/** /me/password：修改本人密码（POST /auth/password，ADR-120）。 */
export function MobilePasswordPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const [f, setF] = useState({ current: '', next: '', confirm: '' })
  const [error, setError] = useState<ReactNode>(null)
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    const p = passwordProblem(f)
    if (p) {
      setError(t(`mobileMe.passwordProblem.${p}`))
      return
    }
    setBusy(true)
    setError(null)
    try {
      await client.auth.changePassword({ currentPassword: f.current, newPassword: f.next })
      Toast.show({ icon: 'success', content: t('mobileMe.passwordSaved') })
      navigate(-1)
    } catch (e) {
      setError(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  const field = (k: keyof typeof f, label: string, autoComplete: string) => (
    <Form.Item label={label}>
      <Input
        type="password"
        aria-label={label}
        autoComplete={autoComplete}
        value={f[k]}
        onChange={(v) => setF((x) => ({ ...x, [k]: v }))}
      />
    </Form.Item>
  )
  return (
    <Page title={t('mobileMe.password')}>
      <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
        {t('mobileMe.passwordIntro')}
      </div>
      <Form layout="vertical" footer={null}>
        {field('current', t('mobileMe.passwordCurrent'), 'current-password')}
        {field('next', t('mobileMe.passwordNew'), 'new-password')}
        {field('confirm', t('mobileMe.passwordConfirm'), 'new-password')}
      </Form>
      <div className="m-pad">
        <div style={{ color: 'var(--adm-color-weak)', marginBottom: tokens.space[2] }}>
          {t('mobileMe.passwordHint')}
        </div>
        {error && (
          <div role="alert" style={{ color: 'var(--adm-color-danger)', marginBottom: tokens.space[2] }}>
            {error}
          </div>
        )}
        <Button block color="primary" loading={busy} onClick={() => void submit()} data-action="change-password">
          {t('mobileMe.passwordSave')}
        </Button>
      </div>
    </Page>
  )
}
