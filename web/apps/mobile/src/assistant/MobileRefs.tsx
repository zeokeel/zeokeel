// 手机端输入框引用（第 21.14.6 节，ADR-346）：输入框旁的 "@"（应用或记录）与 "#"（工作区文件）按钮，
// 也可直接输入 @ / #；选择在底部弹层中完成，选中后在输入框上方显示为标签，发送时作为 refs 传给后端。

import { useQuery } from '@tanstack/react-query'
import { type ChatRef, chatRefKey, type GlobalSearchOutput, listAssistantFiles } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { AppIcon } from '@zeokeel/ui'
import { List, Popup, SearchBar } from 'antd-mobile'
import { useState } from 'react'
import { useApps } from '../pages/AppsPage.tsx'

export type MobileRefKind = '@' | '#'

/** 输入框左侧的 @ / # 按钮。 */
export function MobileRefButtons({ onOpen }: { onOpen: (kind: MobileRefKind) => void }) {
  const { t } = useTranslation()
  return (
    <span className="m-ref-buttons">
      <button
        type="button"
        className="m-ref-btn"
        data-action="m-ref-at"
        aria-label={t('mobile.assistant.refs.at')}
        onClick={() => onOpen('@')}
      >
        @
      </button>
      <button
        type="button"
        className="m-ref-btn"
        data-action="m-ref-hash"
        aria-label={t('mobile.assistant.refs.hash')}
        onClick={() => onOpen('#')}
      >
        #
      </button>
    </span>
  )
}

/** 已选引用标签；没有时不渲染。 */
export function MobileRefChips({ refs, onRemove }: { refs: readonly ChatRef[]; onRemove: (i: number) => void }) {
  const { t } = useTranslation()
  if (refs.length === 0) return null
  return (
    <div className="m-ref-chips" data-zk="m-ref-chips">
      {refs.map((r, i) => (
        <span key={chatRefKey(r)} className="m-ref-chip" data-zk="m-ref-chip" data-type={r.type}>
          <span className="m-ref-chip-label">{r.label}</span>
          <button
            type="button"
            data-action="m-ref-remove"
            aria-label={t('mobile.assistant.refs.remove', { label: r.label })}
            onClick={() => onRemove(i)}
          >
            ×
          </button>
        </span>
      ))}
    </div>
  )
}

/** 选择弹层：@ 应用 + 记录（platform.search，两个字以上），# 工作区文件。 */
export function MobileRefPicker({
  kind,
  onPick,
  onClose,
}: {
  kind: MobileRefKind | undefined
  onPick: (r: ChatRef) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [q, setQ] = useState('')
  const term = q.trim()
  const apps = useApps()
  const hits = useQuery({
    queryKey: ['platform.search', 'mention', term],
    queryFn: ({ signal }) => client.call<GlobalSearchOutput>('platform.search', { query: term, limit: 8 }, { signal }),
    enabled: kind === '@' && [...term].length >= 2,
  })
  const files = useQuery({
    queryKey: ['platform.assistant.file.list', 'mention'],
    queryFn: ({ signal }) => listAssistantFiles(client, { limit: 200, signal }),
    enabled: kind === '#',
  })
  const kw = term.toLowerCase()
  const appList = (apps.data ?? []).filter((a) => !kw || a.name.toLowerCase().includes(kw)).slice(0, 8)
  const fileList = (files.data?.items ?? []).filter((f) => !kw || f.name.toLowerCase().includes(kw)).slice(0, 30)
  const recordList = kind === '@' && [...term].length >= 2 ? (hits.data?.results ?? []) : []
  const pick = (r: ChatRef) => {
    setQ('')
    onPick(r)
  }
  const close = () => {
    setQ('')
    onClose()
  }
  const empty = kind === '@' ? appList.length + recordList.length === 0 : fileList.length === 0
  return (
    <Popup
      visible={kind !== undefined}
      onMaskClick={close}
      onClose={close}
      bodyStyle={{ maxHeight: '70vh', overflowY: 'auto' }}
    >
      <div data-zk="m-ref-picker" data-kind={kind}>
        <div className="m-pad">
          <SearchBar placeholder={t('mobile.assistant.refs.search')} value={q} onChange={setQ} />
        </div>
        {kind === '@' && appList.length > 0 && (
          <List header={t('mobile.assistant.refs.apps')}>
            {appList.map((a) => (
              <List.Item
                key={a.key}
                data-action="m-ref-option"
                data-key={`app:${a.key}`}
                prefix={
                  <AppIcon
                    name={a.name}
                    icon={a.branding?.icon}
                    logo={a.branding?.logo}
                    color={a.branding?.primaryColor}
                    size={24}
                  />
                }
                onClick={() => pick({ type: 'app', app: a.key, label: a.name })}
              >
                {a.name}
              </List.Item>
            ))}
          </List>
        )}
        {kind === '@' && recordList.length > 0 && (
          <List header={t('mobile.assistant.refs.records')}>
            {recordList.map((h) => {
              const hint = [h.appTitle || h.app, h.objectTitle || h.object].join(' · ')
              return (
                <List.Item
                  key={`${h.app}:${h.object}:${h.id}`}
                  data-action="m-ref-option"
                  data-key={`record:${h.app}:${h.object}:${h.id}`}
                  description={hint}
                  onClick={() =>
                    pick({ type: 'record', app: h.app, object: h.object, id: h.id, label: h.title || h.id, hint })
                  }
                >
                  {h.title || h.id}
                </List.Item>
              )
            })}
          </List>
        )}
        {kind === '@' && [...term].length < 2 && (
          <div className="m-pad m-weak">{t('mobile.assistant.refs.recordHint')}</div>
        )}
        {kind === '#' && fileList.length > 0 && (
          <List header={t('mobile.assistant.refs.files')}>
            {fileList.map((f) => (
              <List.Item
                key={f.path}
                data-action="m-ref-option"
                data-key={`file:${f.path}`}
                description={f.path}
                onClick={() => pick({ type: 'file', path: f.path, label: f.name })}
              >
                {f.name}
              </List.Item>
            ))}
          </List>
        )}
        {empty && !(kind === '@' && [...term].length < 2) && (
          <div className="m-pad m-weak" data-zk="m-ref-empty">
            {t('mobile.assistant.refs.empty')}
          </div>
        )}
      </div>
    </Popup>
  )
}
