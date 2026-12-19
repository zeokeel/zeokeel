import { AppstoreAddOutlined, MessageOutlined, RobotOutlined, SearchOutlined } from '@ant-design/icons'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import {
  type AppItemV2,
  type GlobalSearchOutput,
  groupSearchHits,
  listAssistantConversations,
  type MePermissions,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import { AppIcon, appStage, cssVar, tokens, useDebounced } from '@zeokeel/ui'
import { AutoComplete, Input, type InputRef } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { navHref } from '../features/nav.ts'
import type { NavItem } from '../features/types.ts'
import { useCapabilities, useNav } from '../features/useNav.ts'
import { appAccessOf, appDisplayName, searchConsole } from '../shared/workbenchLogic.ts'
import {
  askHref,
  askValue,
  conversationHref,
  conversationSearchEnabled,
  firstSearchValue,
  hitPath,
  recordSearchAvailable,
  recordSearchEnabled as recordSearchLength,
  recordSnippet,
  type SearchPage,
  SnippetText,
  searchPages,
} from './globalSearchModel.tsx'
import { useTemplates } from './useConsole.ts'

/** 搜索结果中应用的目标：负责人 / 开发者打开构建中的应用时进入工作室，其余进入应用站点（ADR-232）。 */
export function appHref(a: AppItemV2, perms: MePermissions | undefined): string {
  const key = encodeURIComponent(a.key)
  return appAccessOf(a, perms).develop && appStage(a) === 'building' ? `/studio/${key}` : `/a/${key}`
}

/** 下拉中最多显示的应用、模板数：记录组排在模板之前，留出空间（复查第 2 项）。 */
const APPS_SHOWN = 5
const TEMPLATES_SHOWN = 3
/** 下拉中最多显示的功能页数（ADR-489）。 */
const PAGES_SHOWN = 5

/** 功能页：主导航、个人设置与管理后台中当前用户可见的导航项（按权限过滤后的同一份 nav）。 */
function usePages(): Array<SearchPage & { group: NavItem['group'] }> {
  const { t } = useTranslation()
  const items = [...useNav('main'), ...useNav('me'), ...useNav('platform-admin')]
  return items.map((i) => ({
    key: `${i.group}:${i.key}`,
    group: i.group,
    label: t(i.label),
    desc: i.group === 'platform-admin' ? t(`adminEntry.desc.${i.key}`, { defaultValue: '' }) : undefined,
    href: navHref(i),
  }))
}

/** 下拉中最多显示的对话数（侧栏唯一的搜索也搜本人对话，ADR-424）。 */
const CONVERSATIONS_SHOWN = 5

function isTyping(el: Element | null): boolean {
  if (!el) return false
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || (el as HTMLElement).isContentEditable
}

/**
 * 全局搜索（左侧栏品牌下方，ADR-424；侧栏只有这一个搜索）：应用名、功能页（导航项名称与说明，ADR-489）、本人对话（能用个人助理时，按标题）、模板名（前端过滤 platform.app.list / platform.template.list）；
 * 输入至少两个字后另搜各应用的记录（platform.search，ADR-094），按应用分组。按 "/" 聚焦。
 */
export function GlobalSearch({
  apps,
  withTemplates,
  canAsk = false,
}: {
  apps: readonly AppItemV2[]
  withTemplates: boolean
  /** 能用个人助理：下拉末尾加 "问助理：<输入>"（P2-7）。 */
  canAsk?: boolean
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [q, setQ] = useState('')
  const ref = useRef<InputRef>(null)
  const perms = usePermissionSet()
  const templates = useTemplates(withTemplates).data ?? []
  const r = searchConsole(q, apps, withTemplates ? templates : [])
  const pages = searchPages(q, usePages()).slice(0, PAGES_SHOWN)
  const client = useApiClient()
  const caps = useCapabilities()
  // 记录检索：输入够长且部署开启了全文检索
  const recordSearchEnabled = (v: string) => recordSearchAvailable(caps) && recordSearchLength(v)
  const term = useDebounced(q.trim(), 300)
  const recordsOn = recordSearchEnabled(term) && recordSearchEnabled(q)
  const records = useQuery({
    queryKey: ['platform.search', term],
    enabled: recordsOn,
    retry: false,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
    queryFn: ({ signal }) => client.call<GlobalSearchOutput>('platform.search', { query: term, limit: 20 }, { signal }),
  })
  // 本人对话（能用个人助理时）：按标题包含匹配，单独一组 "对话"
  const convOn = canAsk && conversationSearchEnabled(term) && conversationSearchEnabled(q)
  const conversations = useQuery({
    queryKey: ['platform.assistant.conversation.list', 'search', term],
    enabled: convOn,
    retry: false,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
    queryFn: ({ signal }) => listAssistantConversations(client, { q: term, limit: CONVERSATIONS_SHOWN, signal }),
  })
  const convItems =
    convOn && conversations.data && !conversations.isPlaceholderData
      ? conversations.data.items.slice(0, CONVERSATIONS_SHOWN)
      : []
  const typingRecords = recordSearchEnabled(q) && (q.trim() !== term || records.isFetching)
  const [pendingEnter, setPendingEnter] = useState(false)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === '/' && !e.metaKey && !e.ctrlKey && !isTyping(document.activeElement)) {
        e.preventDefault()
        ref.current?.focus()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const label = (icon: React.ReactNode, title: string, sub: string) => (
    <span style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], minWidth: 0 }}>
      {icon}
      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{title}</span>
      <span style={{ marginLeft: 'auto', color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
        {sub}
      </span>
    </span>
  )
  const options = [
    ...(r.apps.length
      ? [
          {
            label: t('shell.searchApps'),
            options: r.apps.slice(0, APPS_SHOWN).map((a) => ({
              value: `app:${a.key}`,
              label: label(
                <AppIcon
                  name={appDisplayName(a)}
                  icon={a.branding?.icon}
                  logo={a.branding?.logo}
                  color={a.branding?.primaryColor}
                  size={20}
                />,
                appDisplayName(a),
                a.key,
              ),
            })),
          },
        ]
      : []),
    ...(pages.length
      ? [
          {
            label: t('globalSearch.pages'),
            options: pages.map((p) => ({
              value: `nav:${p.href}`,
              label: (
                <span data-zk="search-page">
                  {label(
                    <AppstoreAddOutlined />,
                    p.label,
                    p.group === 'platform-admin'
                      ? t('globalSearch.pageAdmin')
                      : p.group === 'me'
                        ? t('globalSearch.pageMe')
                        : '',
                  )}
                </span>
              ),
            })),
          },
        ]
      : []),
    ...(convItems.length
      ? [
          {
            label: t('globalSearch.conversations'),
            options: convItems.map((c) => ({
              value: `cnv:${c.id}`,
              label: (
                <span data-zk="search-conversation">
                  {label(<MessageOutlined />, c.title || t('globalSearch.untitled'), '')}
                </span>
              ),
            })),
          },
        ]
      : []),
    ...(recordSearchEnabled(q) && records.data && !records.isPlaceholderData
      ? groupSearchHits(records.data.results).map((g) => ({
          label: (
            <span>
              {g.title} · {t('globalSearch.records')}
            </span>
          ),
          options: g.hits.flatMap((h) => {
            const path = hitPath(h)
            if (!path) return []
            const snip = recordSnippet(h)
            return [
              {
                value: `rec:${path}`,
                label: (
                  <span data-zk="search-record" style={{ display: 'block', minWidth: 0 }}>
                    {label(null, h.title, h.objectTitle || h.object)}
                    {snip && (
                      <span
                        className="zk-ellipsis"
                        style={{
                          display: 'block',
                          fontSize: tokens.font.size.xs,
                          color: cssVar('color.textSecondary'),
                        }}
                      >
                        <SnippetText text={snip} />
                      </span>
                    )}
                  </span>
                ),
              },
            ]
          }),
        }))
      : []),
    ...(r.templates.length
      ? [
          {
            label: t('shell.searchTemplates'),
            options: r.templates.slice(0, TEMPLATES_SHOWN).map((tp) => ({
              value: `tpl:${tp.name}`,
              label: label(
                <AppIcon name={tp.title} icon={tp.icon} color={tp.color} size={20} />,
                tp.title,
                t(`zk.template.category.${tp.category}`, { defaultValue: tp.category }),
              ),
            })),
          },
        ]
      : []),
    ...(typingRecords
      ? [{ value: '__searching', disabled: true, label: <span>{t('globalSearch.searching')}</span> }]
      : recordSearchEnabled(q) && records.data?.partial
        ? [
            {
              value: '__partial',
              disabled: true,
              label: <span data-zk="search-partial">{t('globalSearch.partial')}</span>,
            },
          ]
        : []),
  ]

  const ask = canAsk ? askValue(q) : undefined
  if (ask)
    options.push({
      label: t('searchAsk.group'),
      options: [
        {
          value: ask,
          label: <span data-zk="search-ask">{label(<RobotOutlined />, t('searchAsk.item', { q: q.trim() }), '')}</span>,
        },
      ],
    })

  /** 选中下拉项（或回车打开第一项）。 */
  function go(v: string) {
    setQ('')
    setPendingEnter(false)
    const [kind, key] = [v.slice(0, 4), v.slice(4)]
    if (kind === 'rec:' || kind === 'nav:') navigate(key)
    else if (kind === 'cnv:') navigate(conversationHref(key))
    else if (kind === 'ask:') navigate(askHref(key))
    else if (kind === 'app:') {
      const a = apps.find((x) => x.key === key)
      if (a) navigate(appHref(a, perms))
    } else navigate(`/templates/${encodeURIComponent(key)}`)
  }
  const recordHits = recordSearchEnabled(q) && records.data && !records.isPlaceholderData ? records.data.results : []
  const first = firstSearchValue(
    r.apps.map((a) => a.key),
    r.templates.map((tp) => tp.name),
    recordHits,
    convItems.map((c) => c.id),
    pages.map((p) => p.href),
  )
  // 回车时记录还在搜索：结果返回后打开第一项；用户继续输入则取消
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在结果变化时检查
  useEffect(() => {
    if (pendingEnter && !typingRecords && first) go(first)
    else if (pendingEnter && !typingRecords) setPendingEnter(false)
  }, [pendingEnter, typingRecords, first])

  return (
    <AutoComplete
      value={q}
      options={options}
      onChange={(v: string) => {
        setQ(v)
        setPendingEnter(false)
      }}
      notFoundContent={q.trim() && !typingRecords ? t('shell.searchEmpty') : null}
      onSelect={go}
      // 默认高亮第一项：直接回车即打开它（AutoComplete 默认不高亮，回车只会关闭下拉，复查第 3 项）
      defaultActiveFirstOption
      listHeight={420}
      style={{ width: '100%' }}
      // 下拉比 260px 侧栏输入框宽（第八轮审计：230px 太窄，记录结果被截断）
      popupMatchSelectWidth={false}
      styles={{ popup: { root: { minWidth: 320, maxWidth: 460 } } }}
    >
      <Input
        ref={ref}
        role="searchbox"
        aria-label={t('shell.search')}
        placeholder={t('shell.search')}
        prefix={<SearchOutlined style={{ color: cssVar('color.textTertiary') }} />}
        suffix={<kbd className="zk-kbd">/</kbd>}
        variant="filled"
        allowClear={false}
        onPressEnter={() => {
          // 下拉中已有可打开的项时由下拉处理回车（defaultActiveFirstOption 高亮第一项）；
          // 还没有可打开的项、记录还在搜索时，等结果返回后打开第一项
          if (!first && typingRecords) setPendingEnter(true)
        }}
      />
    </AutoComplete>
  )
}
