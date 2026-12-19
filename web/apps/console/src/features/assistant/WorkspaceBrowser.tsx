import { FolderOpenOutlined, FolderOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import {
  buildWorkspaceTree,
  type FileChangeInfo,
  filterTreeChanged,
  listAssistantFiles,
  type WorkspaceTreeNode,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, px, tokens, useMediaQuery } from '@zeokeel/ui'
import { Alert, Checkbox, Drawer, Skeleton, Tree } from 'antd'
import type { DataNode } from 'antd/es/tree'
import { useMemo, useState } from 'react'
import { ChangeTag, type PreviewTarget } from './FilePreviewDrawer.tsx'
import { FileTypeIcon } from './FileTypeIcon.tsx'
import { FILES_KEY } from './useAssistantThread.ts'
import { ProcessFileTag } from './WorkspaceTidy.tsx'
import { formatBytes } from './workbench.ts'

function toTreeData(nodes: readonly WorkspaceTreeNode[], t: ReturnType<typeof useTranslation>['t']): DataNode[] {
  return nodes.map((n) =>
    n.kind === 'dir'
      ? {
          key: `d:${n.path}`,
          title: (
            <span
              data-zk="workspace-dir"
              data-path={n.path}
              style={{ display: 'inline-flex', gap: tokens.space[2], alignItems: 'center' }}
            >
              {n.name}
              {(n.changed ?? 0) > 0 && (
                <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.primary') }}>
                  {t('filePreview.folderChanged', { count: n.changed })}
                </span>
              )}
            </span>
          ),
          icon: ({ expanded }: { expanded?: boolean }) => (expanded ? <FolderOpenOutlined /> : <FolderOutlined />),
          children: toTreeData(n.children ?? [], t),
        }
      : {
          key: `f:${n.path}`,
          isLeaf: true,
          icon: <FileTypeIcon name={n.name} />,
          title: (
            <span
              data-zk="workspace-file"
              data-path={n.path}
              style={{ display: 'inline-flex', gap: tokens.space[2], alignItems: 'center', minWidth: 0 }}
            >
              <span style={{ overflowWrap: 'anywhere' }}>{n.name}</span>
              <ChangeTag change={n.change} />
              {n.file?.role === 'process' && <ProcessFileTag />}
              <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
                {formatBytes(n.file?.bytes ?? 0)}
              </span>
            </span>
          ),
        },
  )
}

function dirKeys(nodes: readonly WorkspaceTreeNode[], onlyChanged: boolean): string[] {
  const out: string[] = []
  for (const n of nodes) {
    if (n.kind !== 'dir') continue
    if (!onlyChanged || (n.changed ?? 0) > 0) out.push(`d:${n.path}`)
    out.push(...dirKeys(n.children ?? [], onlyChanged))
  }
  return out
}

/**
 * 工作区目录树（第 21.11.7 节，ADR-348）：文件夹在前、按名称排序；本对话改动过的文件带 "新建 / 已修改" 标记，
 * 可只看本对话改动；点文件打开预览侧栏。
 */
export function WorkspaceBrowser({
  open,
  onClose,
  changes,
  onOpenFile,
}: {
  open: boolean
  onClose: () => void
  /** 本对话的改动；不给时（我的文件页）不显示 "只看本对话改动"。 */
  changes?: ReadonlyMap<string, FileChangeInfo> | undefined
  onOpenFile: (t: PreviewTarget) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const narrow = !useMediaQuery(`(min-width: ${px(tokens.breakpoint.narrow)})`)
  const hasChanges = (changes?.size ?? 0) > 0
  const [onlyChanged, setOnlyChanged] = useState(false)
  // 默认不列助理过程文件（ADR-362），可勾选显示
  const [showAll, setShowAll] = useState(false)
  const q = useQuery({
    queryKey: showAll ? [...FILES_KEY, 'tree', 'everything'] : [...FILES_KEY, 'tree'],
    enabled: open,
    queryFn: ({ signal }) => listAssistantFiles(client, { limit: 500, all: showAll, signal }),
  })
  const [hiddenSeen, setHiddenSeen] = useState(0)
  const hidden = q.data?.hiddenCount ?? 0
  if (!showAll && hidden !== hiddenSeen) setHiddenSeen(hidden)
  const tree = useMemo(() => {
    const full = buildWorkspaceTree(q.data?.items ?? [], changes ?? new Map())
    return onlyChanged ? filterTreeChanged(full) : full
  }, [q.data, changes, onlyChanged])
  const data = useMemo(() => toTreeData(tree, t), [tree, t])
  const expandAll = useMemo(() => dirKeys(tree, hasChanges && !onlyChanged), [tree, hasChanges, onlyChanged])
  const available = q.data?.workspace.available !== false

  return (
    <Drawer
      open={open}
      onClose={onClose}
      placement="right"
      size={narrow ? '100%' : 420}
      title={t('filePreview.workspaceTitle')}
      closable={{ 'aria-label': t('filePreview.close') }}
      data-zk="workspace-browser"
    >
      {hasChanges && (
        <Checkbox
          checked={onlyChanged}
          onChange={(e) => setOnlyChanged(e.target.checked)}
          data-action="workspace-only-changed"
          style={{ marginBottom: tokens.space[3] }}
        >
          {t('filePreview.onlyChanged')}
        </Checkbox>
      )}
      {(showAll || hiddenSeen > 0) && (
        <Checkbox
          checked={showAll}
          onChange={(e) => setShowAll(e.target.checked)}
          data-action="workspace-show-process"
          style={{ marginBottom: tokens.space[3], marginInlineStart: 0, display: 'flex' }}
        >
          {t('workspaceTidy.browserShowProcess', { count: hiddenSeen })}
        </Checkbox>
      )}
      {q.isPending ? (
        <Skeleton active paragraph={{ rows: 8 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : !available ? (
        <Alert type="info" showIcon title={t('filePreview.workspaceUnavailable')} />
      ) : tree.length === 0 ? (
        <EmptyState
          size="inline"
          title={onlyChanged ? t('filePreview.workspaceNoChanges') : t('filePreview.workspaceEmpty')}
        />
      ) : (
        <>
          {q.data?.truncated && (
            <Alert
              type="info"
              showIcon
              style={{ marginBottom: tokens.space[3] }}
              title={t('filePreview.workspaceTruncated', { count: q.data.items.length })}
            />
          )}
          <Tree.DirectoryTree
            key={`${onlyChanged}`}
            data-zk="workspace-tree"
            treeData={data}
            defaultExpandedKeys={expandAll}
            expandAction="click"
            selectable
            onSelect={(_, info) => {
              const key = String(info.node.key)
              if (!key.startsWith('f:')) return
              const path = key.slice(2)
              const ch = changes?.get(path)
              onOpenFile({
                path,
                name: path.split('/').at(-1) ?? path,
                change: ch?.change,
                diffs: ch?.diffs,
              })
            }}
          />
        </>
      )}
    </Drawer>
  )
}
