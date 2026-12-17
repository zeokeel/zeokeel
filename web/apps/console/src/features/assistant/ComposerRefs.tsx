// 输入框 / @ # 引用（第 21.14.6 节，ADR-346）：标签条与选择弹层。独立于 Composer 的停止按钮（r6stream）与附件区（r6files）。
// 弹层的键盘操作由 Composer 的 onKeyDown 经 handle.handleKey 转交（焦点始终留在输入框）。

import {
  AppstoreOutlined,
  CloseOutlined,
  FileTextOutlined,
  ProfileOutlined,
  ThunderboltOutlined,
  ToolOutlined,
} from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import {
  type AppItemV2,
  type ChatRef,
  type ChatRefTrigger,
  chatRefKey,
  type GlobalSearchOutput,
  listAssistantFiles,
  type SlashSource,
  skillSlashSource,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { AppIcon, useDebounced } from '@zeokeel/ui'
import { type ReactNode, type RefObject, useImperativeHandle, useLayoutEffect, useRef, useState } from 'react'
import { useCapabilities } from '../useNav.ts'
import { buildRefOptions, pickerKey, type RefGroup, type RefOption } from './composerRefs.ts'
import './composerRefs.css'

/** 弹层上方至少需要的空间（max-height 320 + 顶栏余量）。 */
const PICKER_ROOM = 400

const KIND_ICON: Record<ChatRef['type'], ReactNode> = {
  app: <AppstoreOutlined />,
  record: <ProfileOutlined />,
  file: <FileTextOutlined />,
  skill: <ToolOutlined />,
}

/** 已选引用的标签条（输入框上方）；没有引用时不渲染。 */
export function RefChips({ refs, onRemove }: { refs: readonly ChatRef[]; onRemove: (index: number) => void }) {
  const { t } = useTranslation()
  if (refs.length === 0) return null
  return (
    <ul
      className="zk-ref-chips"
      data-zk="assistant-ref-chips"
      aria-label={t('assistantWorkbench.mention.refsLabel')}
      style={{ listStyle: 'none', margin: 0 }}
    >
      {refs.map((r, i) => (
        <li
          key={chatRefKey(r)}
          className="zk-ref-chip"
          data-zk="assistant-ref-chip"
          data-type={r.type}
          title={'hint' in r && r.hint ? `${r.label}（${r.hint}）` : r.label}
        >
          <span className="zk-ref-chip-kind" aria-hidden="true">
            {KIND_ICON[r.type]}
          </span>
          <span className="zk-ref-chip-label">{r.label}</span>
          <button
            type="button"
            data-action="assistant-ref-remove"
            aria-label={t('assistantWorkbench.mention.remove', { label: r.label })}
            onClick={() => onRemove(i)}
          >
            <CloseOutlined style={{ fontSize: 10 }} />
          </button>
        </li>
      ))}
    </ul>
  )
}

export interface RefPickerHandle {
  /** 弹层打开时处理按键；返回 true 表示已处理（调用方应 preventDefault）。 */
  handleKey: (key: string) => boolean
}

const GROUP_ICON: Record<RefGroup, ReactNode> = {
  command: <ThunderboltOutlined />,
  skill: <ToolOutlined />,
  app: <AppstoreOutlined />,
  record: <ProfileOutlined />,
  file: <FileTextOutlined />,
}

const RECORD_MIN = 2

export interface RefPickerProps {
  trigger: ChatRefTrigger
  apps: readonly AppItemV2[]
  onPick: (opt: RefOption) => void
  onClose: () => void
  handle?: RefObject<RefPickerHandle | null>
  /** 技能数据源（默认读 "我的技能" platform.skill.mine.list，ADR-336）。 */
  slashSource?: SlashSource
  /** 助理电脑明确未开启：# 只给说明。 */
  filesOff?: boolean
}

/** 选择弹层：/ 技能与常用指令；@ 应用与记录（platform.search）；# 工作区文件。 */
export function RefPicker({
  trigger,
  apps,
  onPick,
  onClose,
  handle,
  slashSource = skillSlashSource,
  filesOff,
}: RefPickerProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [active, setActive] = useState(0)
  const query = trigger.query.trim()
  const term = useDebounced(query, 200)
  const skills = useQuery({
    queryKey: ['platform.skill.mine.list', 'slash'],
    queryFn: ({ signal }) => slashSource(client, '', { signal }),
    enabled: trigger.char === '/',
    staleTime: 60_000,
  })
  const caps = useCapabilities()
  const recordSearch = trigger.char === '@' && [...term].length >= RECORD_MIN && (caps?.has('platform.search') ?? false) // 部署没开全文检索时不请求（r8 复走查）
  const hits = useQuery({
    queryKey: ['platform.search', 'mention', term],
    queryFn: ({ signal }) => client.call<GlobalSearchOutput>('platform.search', { query: term, limit: 8 }, { signal }),
    enabled: recordSearch,
    staleTime: 30_000,
  })
  const files = useQuery({
    queryKey: ['platform.assistant.file.list', 'mention'],
    queryFn: ({ signal }) => listAssistantFiles(client, { limit: 200, signal }),
    enabled: trigger.char === '#' && !filesOff,
    staleTime: 30_000,
  })
  const options = buildRefOptions(trigger, {
    apps,
    skills: skills.data ?? [],
    hits: recordSearch ? (hits.data?.results ?? []) : [],
    files: files.data?.items ?? [],
    t,
  })
  // 查询变化时回到第一项
  const optKey = `${trigger.char}|${query}`
  const [seenKey, setSeenKey] = useState(optKey)
  if (seenKey !== optKey) {
    setSeenKey(optKey)
    setActive(0)
  }
  const index = options.length === 0 ? 0 : Math.min(active, options.length - 1)
  useImperativeHandle(
    handle,
    () => ({
      handleKey: (key: string) => {
        const r = pickerKey(key, index, options.length)
        if (!r) return false
        if (r.action === 'close') onClose()
        else if (r.action === 'move') setActive(r.index)
        else {
          const opt = options[index]
          if (opt) onPick(opt)
        }
        return true
      },
    }),
    [index, options, onClose, onPick],
  )
  // 默认在输入框上方弹出；输入框靠近页面顶部（首屏）上方放不下时改到下方，避免被顶栏遮住
  const box = useRef<HTMLDivElement>(null)
  const [place, setPlace] = useState<'above' | 'below'>('above')
  useLayoutEffect(() => {
    const anchor = box.current?.parentElement
    if (!anchor) return
    setPlace(anchor.getBoundingClientRect().top < PICKER_ROOM ? 'below' : 'above')
  }, [])
  const loading =
    (trigger.char === '/' && skills.isPending) ||
    (recordSearch && hits.isPending) ||
    (trigger.char === '#' && !filesOff && files.isPending)
  const emptyKey = trigger.char === '/' ? 'slash' : trigger.char === '@' ? 'at' : 'hash'
  let lastGroup: RefGroup | undefined
  return (
    <div
      ref={box}
      className="zk-ref-picker"
      data-zk="assistant-ref-picker"
      data-trigger={trigger.char}
      data-place={place}
    >
      <div role="listbox" id="assistant-ref-listbox" aria-label={t('assistantWorkbench.mention.hint')}>
        {options.map((o, i) => {
          const head = o.group !== lastGroup
          lastGroup = o.group
          return (
            <div key={o.key}>
              {head && (
                <div className="zk-ref-group" role="presentation">
                  {t(`assistantWorkbench.mention.group.${o.group}`)}
                </div>
              )}
              <button
                type="button"
                role="option"
                id={`assistant-ref-opt-${i}`}
                aria-selected={i === index}
                className="zk-ref-option"
                data-action="assistant-ref-option"
                data-group={o.group}
                data-key={o.key}
                // 不让输入框失焦
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setActive(i)}
                onClick={() => onPick(o)}
              >
                {o.app ? (
                  <AppIcon
                    name={o.app.name}
                    icon={o.app.branding?.icon}
                    logo={o.app.branding?.logo}
                    color={o.app.branding?.primaryColor}
                    size={20}
                  />
                ) : (
                  <span aria-hidden="true" style={{ color: 'var(--zk-color-text-tertiary)' }}>
                    {GROUP_ICON[o.group]}
                  </span>
                )}
                <span className="zk-ref-option-label">{o.label}</span>
                {o.hint && <span className="zk-ref-option-hint">{o.hint}</span>}
              </button>
            </div>
          )
        })}
      </div>
      {trigger.char === '#' && filesOff ? (
        <div className="zk-ref-note" data-zk="assistant-ref-note">
          {t('assistantWorkbench.mention.filesOff')}
        </div>
      ) : loading ? (
        <div className="zk-ref-note">{t('assistantWorkbench.mention.loading')}</div>
      ) : options.length === 0 ? (
        <div className="zk-ref-note" data-zk="assistant-ref-empty">
          {t(`assistantWorkbench.mention.empty.${emptyKey}`)}
        </div>
      ) : null}
      {trigger.char === '@' && [...query].length < RECORD_MIN && (
        <div className="zk-ref-note">{t('assistantWorkbench.mention.recordHint')}</div>
      )}
      <div className="zk-ref-note zk-ref-keys" aria-hidden="true">
        {t('assistantWorkbench.mention.keys')}
      </div>
    </div>
  )
}
