// /assistant/memory「助理记得什么」（第 21.14.3 节，ADR-257～259、345）：长期记忆（按类别筛选、按时间分组）/ 工作日志、
// 搜索、新增、编辑、删除、全部清除（收进 "⋯"，没有记忆时不显示，B10）、记忆功能与自动记忆开关。只有员工本人能看到。

import { DeleteOutlined, EditOutlined, EllipsisOutlined, PlusOutlined, SettingOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AGENT_MEMORY_KEY,
  AGENT_MEMORY_MAX,
  AGENT_PROFILE_KEY,
  type AgentMemoryItem,
  clearAgentMemory,
  createAgentMemory,
  deleteAgentMemory,
  listAgentMemory,
  memorySourceKey,
  updateAgentMemory,
  updateAgentProfile,
  worklogPlainText,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, hairline, PageHeader, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Dropdown, Input, Popconfirm, Segmented, Skeleton, Switch, Tabs } from 'antd'
import { useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { idem } from '../../shared/useAction.ts'
import { useAgentProfile } from './AgentAvatar.tsx'
import { AssistantSettingsDrawer } from './AssistantSettingsDrawer.tsx'
import { canClearMemory, memoryDayLabel, memoryTimeGroups } from './persona.ts'

type Tab = 'long_term' | 'daily'
type Filter = 'all' | 'fact' | 'preference'

export function AssistantMemoryPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message, modal } = App.useApp()
  const profile = useAgentProfile()
  const [tab, setTab] = useState<Tab>('long_term')
  const [filter, setFilter] = useState<Filter>('all')
  const [query, setQuery] = useState('')
  const [adding, setAdding] = useState(false)
  const [settings, setSettings] = useState(false)
  const q = useQuery({
    queryKey: [...AGENT_MEMORY_KEY, tab, tab === 'daily' ? 'all' : filter, query.trim()],
    queryFn: ({ signal }) =>
      listAgentMemory(client, { kind: tab === 'daily' || filter === 'all' ? tab : filter, query }, { signal }),
  })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: AGENT_MEMORY_KEY })
    void qc.invalidateQueries({ queryKey: AGENT_PROFILE_KEY })
  }
  const enabled = profile.data?.memoryEnabled !== false
  const auto = profile.data?.memoryAuto !== false
  const counts = profile.data?.memory
  const [autoBusy, setAutoBusy] = useState(false)

  const turnOn = async () => {
    try {
      const next = await updateAgentProfile(client, { memoryEnabled: true }, idem())
      qc.setQueryData(AGENT_PROFILE_KEY, next)
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }
  const setAuto = async (on: boolean) => {
    setAutoBusy(true)
    try {
      const next = await updateAgentProfile(client, { memoryAuto: on }, idem())
      qc.setQueryData(AGENT_PROFILE_KEY, next)
      void message.success(t(on ? 'assistantPersona.page.autoSaved' : 'assistantPersona.page.autoSavedOff'))
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setAutoBusy(false)
    }
  }
  const clearAll = () =>
    modal.confirm({
      title: t('assistantPersona.page.clearTitle'),
      content: t('assistantPersona.page.clearBody'),
      okText: t('assistantPersona.page.clearOk'),
      okButtonProps: { danger: true, 'data-action': 'assistant-memory-clear-ok' } as never,
      onOk: async () => {
        try {
          const r = await clearAgentMemory(client, undefined, idem())
          void message.success(t('assistantPersona.page.cleared', { count: r.deleted }))
          refresh()
        } catch (e) {
          void message.error(errorText(t, e))
        }
      },
    })

  const items = q.data?.items ?? []
  const searching = query.trim() !== ''
  return (
    <div data-zk="assistant-memory-page">
      <PageHeader
        title={t('assistantPersona.page.title')}
        description={t('assistantPersona.page.subtitle')}
        actions={
          <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
            <Button
              icon={<SettingOutlined />}
              data-action="assistant-memory-settings"
              onClick={() => setSettings(true)}
            >
              {t('assistantPersona.page.settings')}
            </Button>
            {canClearMemory(counts) && (
              <Dropdown
                trigger={['click']}
                placement="bottomRight"
                menu={{
                  items: [
                    {
                      key: 'clear',
                      danger: true,
                      icon: <DeleteOutlined />,
                      label: <span data-action="assistant-memory-clear">{t('assistantPersona.page.clear')}</span>,
                      onClick: clearAll,
                    },
                  ],
                }}
              >
                <Button
                  icon={<EllipsisOutlined />}
                  data-action="assistant-memory-more"
                  aria-label={t('assistantPersona.page.more')}
                  title={t('assistantPersona.page.more')}
                />
              </Dropdown>
            )}
          </div>
        }
      />
      {!enabled && (
        <Alert
          type="warning"
          showIcon
          data-zk="assistant-memory-off"
          style={{ marginBottom: tokens.space[4] }}
          message={t('assistantPersona.page.off')}
          action={
            <Button size="small" data-action="assistant-memory-on" onClick={() => void turnOn()}>
              {t('assistantPersona.page.turnOn')}
            </Button>
          }
        />
      )}
      {enabled && profile.data && (
        <div
          data-zk="assistant-memory-auto"
          style={{
            display: 'flex',
            alignItems: 'flex-start',
            gap: tokens.space[3],
            padding: tokens.space[3],
            marginBottom: tokens.space[4],
            border: hairline(cssVar('color.border')),
            borderRadius: tokens.radius.card,
          }}
        >
          <Switch
            checked={auto}
            loading={autoBusy}
            data-action="assistant-memory-auto"
            aria-label={t('assistantPersona.page.auto')}
            onChange={(v) => void setAuto(v)}
            style={{ marginTop: 2 }}
          />
          <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1], minWidth: 0 }}>
            <span style={{ fontWeight: tokens.font.weight.medium }}>{t('assistantPersona.page.auto')}</span>
            <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
              {t(auto ? 'assistantPersona.page.autoOn' : 'assistantPersona.page.autoOff')}
            </span>
            <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
              {t('assistantPersona.page.howItWorks')}
            </span>
          </div>
        </div>
      )}
      <Tabs
        activeKey={tab}
        onChange={(k) => {
          setTab(k as Tab)
          setAdding(false)
        }}
        items={[
          {
            key: 'long_term',
            label: `${t('assistantPersona.page.longTerm')}${counts ? ` · ${counts.longTerm}` : ''}`,
          },
          { key: 'daily', label: `${t('assistantPersona.page.daily')}${counts ? ` · ${counts.daily}` : ''}` },
        ]}
      />
      <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap', marginBottom: tokens.space[4] }}>
        <Input.Search
          allowClear
          data-zk="assistant-memory-search"
          placeholder={t('assistantPersona.page.search')}
          style={{ flex: 1, minWidth: 200, maxWidth: 420 }}
          onSearch={(v) => setQuery(v)}
        />
        {tab === 'long_term' && (
          <Segmented
            value={filter}
            data-zk="assistant-memory-filter"
            onChange={(v) => setFilter(v as Filter)}
            options={(['all', 'fact', 'preference'] as const).map((k) => ({
              value: k,
              label: t(`assistantPersona.page.filter.${k}`),
            }))}
          />
        )}
        {tab === 'long_term' && !adding && (
          <Button
            type="primary"
            icon={<PlusOutlined />}
            data-action="assistant-memory-add"
            onClick={() => setAdding(true)}
          >
            {t('assistantPersona.page.add')}
          </Button>
        )}
      </div>
      {adding && (
        <AddMemory
          onDone={(saved) => {
            setAdding(false)
            if (saved) refresh()
          }}
        />
      )}
      {q.isPending ? (
        <Skeleton active />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState
          illustration={searching ? 'search' : 'inbox'}
          title={
            searching
              ? t('assistantPersona.page.emptySearch')
              : t(tab === 'daily' ? 'assistantPersona.page.emptyDaily' : 'assistantPersona.page.emptyLong')
          }
          size="compact"
        />
      ) : tab === 'daily' ? (
        <ul data-zk="assistant-memory-list" style={{ listStyle: 'none', margin: 0, padding: 0 }}>
          {items.map((m) => (
            <MemoryRow key={m.id} item={m} onChanged={refresh} />
          ))}
        </ul>
      ) : (
        <div data-zk="assistant-memory-list">
          {memoryTimeGroups(items).map((g) => (
            <section key={g.key} data-zk="assistant-memory-group" data-group={g.key}>
              <h3
                style={{
                  margin: `${px(tokens.space[4])} 0 0`,
                  fontSize: tokens.font.size.xs,
                  fontWeight: tokens.font.weight.medium,
                  color: cssVar('color.textTertiary'),
                }}
              >
                {t(`assistantPersona.page.group.${g.key}`)}
              </h3>
              <ul style={{ listStyle: 'none', margin: 0, padding: 0 }}>
                {g.items.map((m) => (
                  <MemoryRow key={m.id} item={m} onChanged={refresh} />
                ))}
              </ul>
            </section>
          ))}
        </div>
      )}
      <AssistantSettingsDrawer open={settings} onClose={() => setSettings(false)} />
    </div>
  )
}

// 字数计数放在操作行左侧（B10，ADR-369）：antd 的 showCount 浮在输入框右下方，会压到紧跟其后的按钮上。
const editorActionsStyle = {
  display: 'flex',
  gap: tokens.space[2],
  alignItems: 'center',
  justifyContent: 'flex-end',
} as const

function CharCount({ value, max }: { value: string; max: number }) {
  return (
    <span
      data-zk="assistant-memory-count"
      style={{
        marginRight: 'auto',
        fontSize: tokens.font.size.xs,
        color: [...value].length >= max ? cssVar('color.warning') : cssVar('color.textTertiary'),
        fontVariantNumeric: 'tabular-nums',
      }}
    >
      {`${[...value].length} / ${max}`}
    </span>
  )
}

export function AddMemory({ onDone }: { onDone: (saved: boolean) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [kind, setKind] = useState<'fact' | 'preference'>('fact')
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const save = async () => {
    if (!text.trim()) return
    setBusy(true)
    try {
      await createAgentMemory(client, { kind, content: text.trim() }, idem())
      onDone(true)
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div
      data-zk="assistant-memory-add-form"
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        padding: tokens.space[3],
        marginBottom: tokens.space[4],
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
      }}
    >
      <Segmented
        value={kind}
        onChange={(v) => setKind(v as 'fact' | 'preference')}
        options={[
          { value: 'fact', label: t('assistantPersona.page.kind.fact') },
          { value: 'preference', label: t('assistantPersona.page.kind.preference') },
        ]}
        style={{ alignSelf: 'flex-start' }}
      />
      <Input.TextArea
        autoFocus
        data-zk="assistant-memory-add-input"
        value={text}
        maxLength={AGENT_MEMORY_MAX}
        autoSize={{ minRows: 2, maxRows: 6 }}
        placeholder={t('assistantPersona.page.addPlaceholder')}
        onChange={(e) => setText(e.target.value)}
      />
      <div data-zk="assistant-memory-add-actions" style={editorActionsStyle}>
        <CharCount value={text} max={AGENT_MEMORY_MAX} />
        <Button onClick={() => onDone(false)}>{t('assistantPersona.cancel')}</Button>
        <Button
          type="primary"
          data-action="assistant-memory-add-save"
          loading={busy}
          disabled={!text.trim()}
          onClick={() => void save()}
        >
          {t('assistantPersona.page.addConfirm')}
        </Button>
      </div>
    </div>
  )
}

const SOURCE_TONE = { user: 'default', conversation: 'blue', external: 'orange' } as const

export function MemoryRow({ item, onChanged }: { item: AgentMemoryItem; onChanged: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const dt = useDateTime()
  const [editing, setEditing] = useState(false)
  const [text, setText] = useState(item.content)
  const [busy, setBusy] = useState(false)
  const source = memorySourceKey(item.source)
  const daily = item.kind === 'daily'
  const dayLabel = item.day ? memoryDayLabel(item.day) : undefined

  const save = async () => {
    setBusy(true)
    try {
      await updateAgentMemory(client, { id: item.id, content: text.trim() }, idem())
      setEditing(false)
      onChanged()
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  const remove = async () => {
    try {
      await deleteAgentMemory(client, item.id, idem())
      void message.success(t('assistantPersona.page.deleted'))
      onChanged()
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }
  return (
    <li
      data-zk="assistant-memory-row"
      data-kind={item.kind}
      data-source={source}
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        padding: `${px(tokens.space[3])} 0`,
        borderBottom: hairline(cssVar('color.split')),
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
        {daily ? (
          <span style={{ fontWeight: tokens.font.weight.medium }}>
            {dayLabel === 'today' || dayLabel === 'yesterday' ? t(`assistantPersona.page.${dayLabel}`) : item.day}
          </span>
        ) : (
          <StatusTag color={item.kind === 'preference' ? 'purple' : 'green'}>
            {t(`assistantPersona.page.kind.${item.kind}`)}
          </StatusTag>
        )}
        <StatusTag color={SOURCE_TONE[source]}>{t(`assistantPersona.page.source.${source}`)}</StatusTag>
        <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
          {t('assistantPersona.page.updated', { time: dt(item.updatedAt) })}
        </span>
        <span style={{ flex: 1 }} />
        {!editing && (
          // 编辑与删除始终同一行（窄屏不拆开）
          <span style={{ display: 'inline-flex', flex: 'none', marginInlineStart: 'auto' }}>
            <Button
              size="small"
              type="text"
              icon={<EditOutlined />}
              data-action="assistant-memory-edit"
              aria-label={t('assistantPersona.page.edit')}
              title={t('assistantPersona.page.edit')}
              onClick={() => {
                setText(item.content)
                setEditing(true)
              }}
            />
            <Popconfirm
              title={t('assistantPersona.page.deleteConfirm')}
              okButtonProps={{ danger: true }}
              onConfirm={() => void remove()}
            >
              <Button
                size="small"
                type="text"
                danger
                icon={<DeleteOutlined />}
                data-action="assistant-memory-delete"
                aria-label={t('assistantPersona.page.delete')}
                title={t('assistantPersona.page.delete')}
              />
            </Popconfirm>
          </span>
        )}
      </div>
      {editing ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
          <Input.TextArea
            autoFocus
            data-zk="assistant-memory-edit-input"
            value={text}
            maxLength={daily ? 4000 : AGENT_MEMORY_MAX}
            autoSize={{ minRows: 2, maxRows: daily ? 14 : 6 }}
            onChange={(e) => setText(e.target.value)}
          />
          <div data-zk="assistant-memory-edit-actions" style={editorActionsStyle}>
            <CharCount value={text} max={daily ? 4000 : AGENT_MEMORY_MAX} />
            <Button onClick={() => setEditing(false)}>{t('assistantPersona.cancel')}</Button>
            <Button
              type="primary"
              data-action="assistant-memory-edit-save"
              loading={busy}
              disabled={!text.trim()}
              onClick={() => void save()}
            >
              {t('assistantPersona.page.editSave')}
            </Button>
          </div>
        </div>
      ) : (
        <div
          data-zk="assistant-memory-content"
          style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', color: cssVar('color.text') }}
        >
          {/* 工作日志里的旧回答可能是 Markdown 原文：显示为文字（U7，ADR-367） */}
          {daily ? worklogPlainText(item.content) : item.content}
        </div>
      )}
      {source === 'external' && (
        <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.warning') }}>
          {t('assistantPersona.page.externalHint')}
        </span>
      )}
    </li>
  )
}
