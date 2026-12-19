// /me/memory：手机端 "助理记得什么"（第 21.14.3 节，ADR-345）：查看（按类别筛选、按时间分组）、搜索、新增、编辑、删除、
// 全部清除（没有记忆时不显示，B10）、记忆功能与自动记忆开关。只有员工本人能看到。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AGENT_MEMORY_KEY,
  AGENT_MEMORY_MAX,
  AGENT_PROFILE_KEY,
  type AgentMemoryItem,
  type AgentProfile,
  clearAgentMemory,
  createAgentMemory,
  deleteAgentMemory,
  getAgentProfile,
  listAgentMemory,
  memorySourceKey,
  updateAgentMemory,
  updateAgentProfile,
  worklogPlainText,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Button, CapsuleTabs, Dialog, List, SearchBar, Switch, TextArea, Toast } from 'antd-mobile'
import { useState } from 'react'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { memoryGroups } from './model.ts'

type Filter = 'all' | 'fact' | 'preference' | 'daily'

const SOURCE_TONE = { user: 'neutral', conversation: 'processing', external: 'warning' } as const

export function MobileMemoryPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const f = useDateTimeFormat()
  const [filter, setFilter] = useState<Filter>('all')
  const [query, setQuery] = useState('')
  const [adding, setAdding] = useState(false)
  const [editing, setEditing] = useState<string | undefined>()
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const profile = useQuery<AgentProfile>({
    queryKey: AGENT_PROFILE_KEY,
    queryFn: ({ signal }) => getAgentProfile(client, { signal }),
  })
  const q = useQuery({
    queryKey: [...AGENT_MEMORY_KEY, 'm', filter, query.trim()],
    queryFn: ({ signal }) =>
      listAgentMemory(client, { kind: filter === 'all' ? 'long_term' : filter, query }, { signal }),
  })
  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: AGENT_MEMORY_KEY })
    await qc.invalidateQueries({ queryKey: AGENT_PROFILE_KEY })
  }
  const run = async (fn: () => Promise<unknown>, ok?: string) => {
    setBusy(true)
    try {
      await fn()
      if (ok) Toast.show({ icon: 'success', content: ok })
      await refresh()
      return true
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
      return false
    } finally {
      setBusy(false)
    }
  }
  const p = profile.data
  const enabled = p?.memoryEnabled !== false
  const auto = p?.memoryAuto !== false
  const total = p ? p.memory.longTerm + p.memory.daily : 0
  const setProfile = (patch: { memoryEnabled?: boolean; memoryAuto?: boolean }) =>
    run(async () => qc.setQueryData(AGENT_PROFILE_KEY, await updateAgentProfile(client, patch, idem())))
  const clearAll = async () => {
    if (!(await Dialog.confirm({ content: t('mobileMe.memoryClearConfirm') }))) return
    let n = 0
    await run(async () => {
      n = (await clearAgentMemory(client, undefined, idem())).deleted
    })
    Toast.show({ icon: 'success', content: t('mobileMe.memoryCleared', { count: n }) })
  }
  const remove = async (m: AgentMemoryItem) => {
    if (!(await Dialog.confirm({ content: t('mobileMe.memoryDeleteConfirm') }))) return
    await run(() => deleteAgentMemory(client, m.id, idem()), t('mobileMe.memoryDeleted'))
  }
  const save = async () => {
    const text = draft.trim()
    if (!text) return
    const ok = editing
      ? await run(() => updateAgentMemory(client, { id: editing, content: text }, idem()), t('mobileMe.memorySaved'))
      : await run(() => createAgentMemory(client, { kind: 'fact', content: text }, idem()), t('mobileMe.memorySaved'))
    if (ok) {
      setEditing(undefined)
      setAdding(false)
      setDraft('')
    }
  }
  const editor = (
    <div
      className="m-pad"
      data-zk="m-memory-editor"
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
    >
      <TextArea
        autoFocus
        value={draft}
        maxLength={AGENT_MEMORY_MAX}
        showCount
        autoSize={{ minRows: 2, maxRows: 6 }}
        placeholder={t('mobileMe.memoryAddPlaceholder')}
        onChange={setDraft}
      />
      <div style={{ display: 'flex', gap: tokens.space[2], justifyContent: 'flex-end' }}>
        <Button
          size="small"
          onClick={() => {
            setEditing(undefined)
            setAdding(false)
          }}
        >
          {t('common.cancel')}
        </Button>
        <Button
          size="small"
          color="primary"
          loading={busy}
          disabled={!draft.trim()}
          data-action="m-memory-save"
          onClick={() => void save()}
        >
          {t('mobileMe.memorySave')}
        </Button>
      </div>
    </div>
  )
  const items = q.data?.items ?? []
  const searching = query.trim() !== ''
  return (
    <Page
      title={t('mobileMe.memory')}
      right={
        enabled && !adding ? (
          <Button
            size="mini"
            fill="none"
            data-action="m-memory-add"
            onClick={() => {
              setEditing(undefined)
              setDraft('')
              setAdding(true)
            }}
          >
            {t('mobileMe.memoryAdd')}
          </Button>
        ) : null
      }
    >
      <div data-zk="m-memory">
        <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
          {t('mobileMe.memoryIntro')}
        </div>
        {p && !enabled && (
          <List>
            <List.Item
              data-zk="m-memory-off"
              extra={
                <Button
                  size="mini"
                  color="primary"
                  data-action="m-memory-on"
                  onClick={() => void setProfile({ memoryEnabled: true })}
                >
                  {t('mobileMe.memoryTurnOn')}
                </Button>
              }
            >
              {t('mobileMe.memoryOff')}
            </List.Item>
          </List>
        )}
        {p && enabled && (
          <List>
            <List.Item
              data-zk="m-memory-auto"
              description={t(auto ? 'mobileMe.memoryAutoOn' : 'mobileMe.memoryAutoOff')}
              extra={
                <Switch
                  checked={auto}
                  data-action="m-memory-auto"
                  onChange={(v) => void setProfile({ memoryAuto: v })}
                />
              }
            >
              {t('mobileMe.memoryAuto')}
            </List.Item>
          </List>
        )}
        <CapsuleTabs activeKey={filter} onChange={(k) => setFilter(k as Filter)}>
          {(['all', 'fact', 'preference', 'daily'] as const).map((k) => (
            <CapsuleTabs.Tab key={k} title={t(`mobileMe.memoryFilter.${k}`)} />
          ))}
        </CapsuleTabs>
        <div className="m-pad" style={{ paddingTop: 0 }}>
          <SearchBar placeholder={t('mobileMe.memorySearch')} onSearch={setQuery} onClear={() => setQuery('')} />
        </div>
        {adding && editor}
        {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
        {q.isPending ? (
          <Loading />
        ) : items.length === 0 ? (
          <EmptyState
            illustration={searching ? 'search' : 'inbox'}
            size="compact"
            title={searching ? t('mobileMe.memoryEmptySearch') : t('mobileMe.memoryEmpty')}
          />
        ) : (
          memoryGroups(items).map((g) => (
            <List key={g.key} header={t(`mobileMe.memoryGroup.${g.key}`)} data-zk="m-memory-group">
              {g.items.map((m) =>
                editing === m.id ? (
                  <List.Item key={m.id}>{editor}</List.Item>
                ) : (
                  <List.Item
                    key={m.id}
                    data-zk="m-memory-row"
                    description={
                      <span
                        style={{ display: 'inline-flex', gap: tokens.space[2], flexWrap: 'wrap', alignItems: 'center' }}
                      >
                        <StatusTag tone="neutral">{t(`mobileMe.memoryKind.${m.kind}`)}</StatusTag>
                        <StatusTag tone={SOURCE_TONE[memorySourceKey(m.source)]}>
                          {t(`mobileMe.memorySource.${memorySourceKey(m.source)}`)}
                        </StatusTag>
                        <span>{m.day ?? f.dateTime(m.updatedAt)}</span>
                      </span>
                    }
                    extra={
                      <span style={{ display: 'inline-flex', gap: tokens.space[1] }}>
                        <Button
                          size="mini"
                          fill="none"
                          data-action="m-memory-edit"
                          onClick={() => {
                            setAdding(false)
                            setDraft(m.content)
                            setEditing(m.id)
                          }}
                        >
                          {t('mobileMe.memoryEdit')}
                        </Button>
                        <Button
                          size="mini"
                          fill="none"
                          color="danger"
                          data-action="m-memory-delete"
                          onClick={() => void remove(m)}
                        >
                          {t('mobileMe.memoryDelete')}
                        </Button>
                      </span>
                    }
                  >
                    <span style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
                      {m.kind === 'daily' ? worklogPlainText(m.content) : m.content}
                    </span>
                  </List.Item>
                ),
              )}
            </List>
          ))
        )}
        {/* 全部清除放在列表最后、弱化显示；没有记忆时不显示（B10） */}
        {total > 0 && (
          <div className="m-pad" style={{ marginTop: tokens.space[6] }}>
            <Button block fill="none" color="danger" data-action="m-memory-clear" onClick={() => void clearAll()}>
              {t('mobileMe.memoryClear')}
            </Button>
          </div>
        )}
      </div>
    </Page>
  )
}
