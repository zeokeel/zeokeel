import {
  AppstoreOutlined,
  BranchesOutlined,
  ControlOutlined,
  DatabaseOutlined,
  LayoutOutlined,
  SafetyCertificateOutlined,
} from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import {
  type ChangeGroup,
  type ChangeItem,
  cssVar,
  EmptyState,
  groupChanges,
  hairline,
  px,
  StatusTag,
  toggleChange,
  tokens,
  useColorScheme,
} from '@zeokeel/ui'
import { Button, Checkbox, Modal, Skeleton } from 'antd'
import { lazy, type ReactNode, Suspense, useState } from 'react'

const DslDiffEditor = lazy(async () => ({ default: (await import('@zeokeel/dsl-editor')).DslDiffEditor }))

const GROUP_ICON: Record<ChangeGroup, ReactNode> = {
  model: <DatabaseOutlined />,
  permission: <SafetyCertificateOutlined />,
  flow: <BranchesOutlined />,
  ui: <LayoutOutlined />,
  settings: <ControlOutlined />,
  integration: <AppstoreOutlined />,
}

const CHANGE_COLOR = { added: 'green', modified: 'blue', removed: 'red' } as const

export interface ChangeListProps<T extends ChangeItem = ChangeItem> {
  items: readonly T[]
  /** 勾选状态（受控）；省略时不显示复选框（只读清单）。 */
  selected?: ReadonlySet<string>
  onSelectedChange?: (next: Set<string>) => void
  /** 只读（例如已过期的提议）：显示复选框但不可操作。 */
  disabled?: boolean
  /** 每项右侧的状态（如 "已接受"）。 */
  renderStatus?: (item: T) => ReactNode
  /** 每项右侧的操作（如 "撤销"）。 */
  renderActions?: (item: T) => ReactNode
  /** 清单为空时的说明。 */
  empty?: ReactNode
}

/**
 * 变更清单（第 12.10.4 节、第 14.3.3 节）：按 数据模型 / 权限 / 流程 / 界面 / 设置 / 集成 分组，
 * 每项含资源类型图标、显示名、变更类型、复选框与 "查看差异"；勾选时自动勾选依赖并提示。
 */
export function ChangeList<T extends ChangeItem>({
  items,
  selected,
  onSelectedChange,
  disabled,
  renderStatus,
  renderActions,
  empty,
}: ChangeListProps<T>) {
  const { t } = useTranslation()
  const [notice, setNotice] = useState<string>()
  const [diff, setDiff] = useState<T>()
  const scheme = useColorScheme()
  const selectable = selected !== undefined
  const byId = new Map(items.map((i) => [i.id, i]))
  const label = (i: ChangeItem) => i.title || i.name

  if (items.length === 0) {
    return (
      <EmptyState
        size="compact"
        illustration="list"
        title={t('zk.change.empty')}
        description={empty ?? t('zk.change.emptyHint')}
      />
    )
  }

  const toggle = (id: string, checked: boolean) => {
    if (!selected || !onSelectedChange) return
    const r = toggleChange(items, selected, id, checked)
    onSelectedChange(r.selected)
    const names = [...r.autoChanged]
      .map((x) => byId.get(x))
      .filter(Boolean)
      .map((x) => label(x as T))
    setNotice(
      names.length === 0
        ? undefined
        : t(checked ? 'zk.change.autoChecked' : 'zk.change.autoUnchecked', { names: names.join('、') }),
    )
  }
  const allChecked = selectable && items.every((i) => selected.has(i.id))
  const someChecked = selectable && items.some((i) => selected.has(i.id))
  const f = tokens.font

  return (
    <div data-zk="change-list" className="zk-section" style={{ overflow: 'hidden' }}>
      {selectable && (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: tokens.space[3],
            padding: `${px(tokens.space[2] + 2)} ${px(tokens.space[4])}`,
            background: cssVar('color.bgSider'),
          }}
        >
          <Checkbox
            checked={allChecked}
            indeterminate={!allChecked && someChecked}
            disabled={disabled}
            onChange={(e) => {
              onSelectedChange?.(e.target.checked ? new Set(items.map((i) => i.id)) : new Set())
              setNotice(undefined)
            }}
          >
            {t('zk.change.selectAll')}
          </Checkbox>
          <span
            className="zk-tabular"
            style={{ marginLeft: 'auto', fontSize: f.size.xs, color: cssVar('color.textTertiary') }}
          >
            {t('zk.change.selected', { count: items.filter((i) => selected.has(i.id)).length, total: items.length })}
          </span>
        </div>
      )}
      {notice && (
        <div
          role="status"
          style={{
            padding: `${px(tokens.space[2])} ${px(tokens.space[4])}`,
            borderTop: hairline(cssVar('color.split')),
            background: cssVar('color.primaryBgSubtle'),
            color: cssVar('color.text'),
            fontSize: f.size.xs,
          }}
        >
          {notice}
        </div>
      )}
      {groupChanges(items).map((g) => (
        <section key={g.group} aria-label={t(`zk.change.group.${g.group}`)}>
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: tokens.space[2],
              padding: `${px(tokens.space[3])} ${px(tokens.space[4])} ${px(tokens.space[1])}`,
              borderTop: hairline(cssVar('color.split')),
              fontSize: f.size.xs,
              fontWeight: f.weight.medium,
              color: cssVar('color.textTertiary'),
            }}
          >
            <span aria-hidden="true">{GROUP_ICON[g.group]}</span>
            {t(`zk.change.group.${g.group}`)}
            <span className="zk-tabular">· {g.items.length}</span>
          </div>
          {g.items.map((i) => {
            const checked = selected?.has(i.id) ?? true
            const reqs = (i.requires ?? []).map((r) => byId.get(r)).filter((x): x is T => !!x)
            return (
              <div key={i.id} className="zk-change-row" data-checked={String(checked)} data-change={i.change}>
                {selectable && (
                  <Checkbox
                    checked={checked}
                    disabled={disabled}
                    aria-label={label(i)}
                    onChange={(e) => toggle(i.id, e.target.checked)}
                  />
                )}
                <div style={{ flex: 1, minWidth: 0 }}>
                  <div
                    className="zk-change-title"
                    title={label(i)}
                    style={{
                      fontWeight: f.weight.medium,
                      color: cssVar('color.text'),
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                      textDecoration: i.change === 'removed' ? 'line-through' : undefined,
                    }}
                  >
                    {label(i)}
                  </div>
                  {/* 资源标识单独一行：窄列（草稿变更）中与标题同行时会挤掉标题、溢出压在标签上 */}
                  <div
                    data-zk="change-ref"
                    title={`${i.kind}/${i.name}`}
                    style={{
                      fontSize: f.size.xs,
                      color: cssVar('color.textTertiary'),
                      fontFamily: f.familyMono,
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                  >
                    {i.kind}/{i.name}
                  </div>
                  {reqs.length > 0 && (
                    <div style={{ fontSize: f.size.xs, color: cssVar('color.textTertiary') }}>
                      {t('zk.change.requires', { names: reqs.map(label).join('、') })}
                    </div>
                  )}
                </div>
                <StatusTag value={i.change} color={CHANGE_COLOR[i.change]} label={t(`zk.change.${i.change}`)} />
                {renderStatus?.(i)}
                {(i.before !== undefined || i.after !== undefined) && (
                  <Button size="small" type="link" onClick={() => setDiff(i)}>
                    {t('zk.change.viewDiff')}
                  </Button>
                )}
                {renderActions?.(i)}
              </div>
            )
          })}
        </section>
      ))}
      <Modal
        open={diff !== undefined}
        onCancel={() => setDiff(undefined)}
        footer={null}
        width={1120}
        style={{ maxWidth: '92vw' }}
        title={diff ? t('zk.change.diffTitle', { title: label(diff) }) : undefined}
        destroyOnHidden
      >
        {diff && (
          <>
            <div
              style={{
                display: 'grid',
                gridTemplateColumns: '1fr 1fr',
                fontSize: f.size.xs,
                color: cssVar('color.textTertiary'),
                marginBottom: tokens.space[2],
              }}
            >
              <span>{t('zk.change.before')}</span>
              <span>{t('zk.change.after')}</span>
            </div>
            <Suspense fallback={<Skeleton active paragraph={{ rows: 8 }} />}>
              <DslDiffEditor before={diff.before ?? ''} after={diff.after ?? ''} height="60vh" theme={scheme} />
            </Suspense>
          </>
        )}
      </Modal>
    </div>
  )
}
