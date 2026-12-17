import { EllipsisOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { App, Button, Dropdown, type MenuProps } from 'antd'
import type { ReactNode } from 'react'
import { cssVar, tokens } from '../theme/index.ts'

/** 表格行内的一个操作。 */
export interface RowAction {
  key: string
  label: ReactNode
  onClick?: () => void
  /** 危险操作（删除、停用等不可轻易撤销的）：只出现在 "更多" 菜单中，红字；应同时给出 confirm。 */
  danger?: boolean
  /** 执行前二次确认。 */
  confirm?: { title: ReactNode; description?: ReactNode; okText?: ReactNode }
  /** 不可用的原因：有值时操作不可点，并在菜单中显示原因（不在行内显示灰块）。 */
  disabledReason?: ReactNode
  /** 暂时不可用（例如请求进行中），不需要说明原因。 */
  disabled?: boolean
  /** 不显示（没有权限、状态不适用）。 */
  hidden?: boolean
  /** data-action，供端到端测试定位。 */
  action?: string
}

/** 最多外露的操作数（第 12.10.4 节 DataTable 约定：最多 2 个可见，其余收进 "更多"）。 */
const MAX_INLINE = 2

/**
 * splitRowActions：外露 inline 个（默认 1、最多 2）可用的普通操作；
 * 不可用的、超出数量的进菜单，危险操作一律进菜单并排在最后。
 */
export function splitRowActions(
  actions: readonly RowAction[],
  inline = 1,
): { inline: RowAction[]; menu: RowAction[]; placeholders: RowAction[] } {
  const limit = Math.max(0, Math.min(inline, MAX_INLINE))
  const visible = actions.filter((a) => !a.hidden)
  const out: RowAction[] = []
  const rest: RowAction[] = []
  for (const a of visible) {
    if (a.danger) continue
    if (out.length < limit && !a.disabledReason && !a.disabled) out.push(a)
    else rest.push(a)
  }
  // 对齐（ADR-140）：本行的外露位因操作隐藏 / 不可用而空出时，用同名的不可见占位撑住宽度，"⋯" 与其他行对齐
  const slots = Math.min(limit, actions.filter((a) => !a.danger).length)
  const placeholders = actions.filter((a) => !a.danger && !out.includes(a)).slice(0, Math.max(0, slots - out.length))
  return { inline: out, menu: [...rest, ...visible.filter((a) => a.danger)], placeholders }
}

export interface RowActionsProps {
  actions: readonly RowAction[]
  /** 外露的操作数：默认 1，最多 2。 */
  inline?: number
}

/**
 * 表格行内操作：1–2 个高频操作以文字链接外露，其余（含删除等危险操作）收进 "⋯" 菜单；
 * 危险操作执行前二次确认，不可用的操作在菜单里说明原因。
 */
export function RowActions({ actions, inline = 1 }: RowActionsProps) {
  const { t } = useTranslation()
  const { modal } = App.useApp()
  const split = splitRowActions(actions, inline)
  if (split.inline.length === 0 && split.menu.length === 0) return null

  const run = (a: RowAction) => {
    if (!a.onClick) return
    if (!a.confirm) {
      a.onClick()
      return
    }
    void modal.confirm({
      title: a.confirm.title,
      ...(a.confirm.description ? { content: a.confirm.description } : {}),
      ...(a.confirm.okText ? { okText: a.confirm.okText } : {}),
      okButtonProps: { danger: !!a.danger },
      onOk: () => a.onClick?.(),
    })
  }

  const items: MenuProps['items'] = split.menu.flatMap((a, i) => {
    const off = !!a.disabledReason || !!a.disabled
    const item = {
      key: a.key,
      danger: !!a.danger && !off,
      disabled: off,
      label: (
        <span data-action={a.action} style={{ display: 'block' }}>
          {a.label}
          {a.disabledReason && (
            <span
              style={{
                display: 'block',
                fontSize: tokens.font.size.xs,
                color: cssVar('color.textTertiary'),
                whiteSpace: 'normal',
                maxWidth: 240,
              }}
            >
              {a.disabledReason}
            </span>
          )}
        </span>
      ),
      onClick: () => run(a),
    }
    // 危险操作与其上方的普通操作之间加分隔线
    const prev = split.menu[i - 1]
    return a.danger && prev && !prev.danger ? [{ type: 'divider' as const, key: `${a.key}-divider` }, item] : [item]
  })

  return (
    <span
      data-zk="row-actions"
      style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[2], whiteSpace: 'nowrap' }}
    >
      {split.placeholders.length > 0 &&
        split.menu.length > 0 &&
        split.placeholders.map((a) => (
          <span
            key={`placeholder-${a.key}`}
            data-zk="row-action-placeholder"
            aria-hidden="true"
            style={{ visibility: 'hidden' }}
          >
            {a.label}
          </span>
        ))}
      {split.inline.map((a) => (
        <Button key={a.key} type="link" data-action={a.action} onClick={() => run(a)} style={{ paddingInline: 0 }}>
          {a.label}
        </Button>
      ))}
      {split.menu.length > 0 && (
        <Dropdown menu={{ items }} trigger={['click']} placement="bottomRight">
          <Button
            type="text"
            icon={<EllipsisOutlined />}
            aria-label={t('zk.rowActions.more')}
            title={t('zk.rowActions.more')}
            data-action="row-more"
          />
        </Dropdown>
      )}
    </span>
  )
}
