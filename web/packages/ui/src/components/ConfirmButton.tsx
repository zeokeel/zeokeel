import { App, Button, type ButtonProps, Popconfirm } from 'antd'
import type { ReactNode } from 'react'

export interface ConfirmSpec {
  /** 问句："删除日历 '2027 年'？" */
  title: ReactNode
  /** 后果："已引用它的服务时限改用默认日历"。危险操作应写明。 */
  description?: ReactNode
  /** 确认按钮文字；缺省与操作同名（"删除"），不用笼统的 "确定"。 */
  okText?: ReactNode
}

/**
 * 二次确认的统一规则（第 12.10.4 节 "确认与危险操作"）：
 * 危险操作（删除、清空、重置、撤销、停用）用对话框 + 红色确认按钮；普通操作用气泡确认。
 * 确认按钮文字缺省与操作同名。
 */
export function confirmPlan(p: { danger?: boolean; label: ReactNode; okText?: ReactNode }): {
  mode: 'modal' | 'popconfirm'
  okDanger: boolean
  okText: ReactNode | undefined
} {
  const okText = p.okText ?? (typeof p.label === 'string' ? p.label : undefined)
  return { mode: p.danger ? 'modal' : 'popconfirm', okDanger: !!p.danger, okText }
}

export interface ConfirmButtonProps extends Omit<ButtonProps, 'onClick'> {
  confirm: ConfirmSpec
  /** 用户确认后执行；返回 Promise 时对话框的确认按钮在完成前显示加载中。 */
  onConfirm: () => unknown
  /** 按钮文字；只有图标的按钮可省略，此时应给 confirm.okText 与 aria-label。 */
  children?: ReactNode
}

/** 需要二次确认的按钮：替代各页手写的 Popconfirm + Button / modal.confirm。 */
export function ConfirmButton({ confirm, onConfirm, children, danger, disabled, ...button }: ConfirmButtonProps) {
  const { modal } = App.useApp()
  const plan = confirmPlan({ danger, label: children, okText: confirm.okText })
  const btn = (onClick?: () => void) => (
    <Button {...button} danger={danger} disabled={disabled} onClick={onClick}>
      {children}
    </Button>
  )
  if (plan.mode === 'modal') {
    return btn(() => {
      void modal.confirm({
        title: confirm.title,
        ...(confirm.description ? { content: confirm.description } : {}),
        ...(plan.okText ? { okText: plan.okText } : {}),
        okButtonProps: { danger: true },
        onOk: async () => {
          await onConfirm()
        },
      })
    })
  }
  return (
    <Popconfirm
      title={confirm.title}
      description={confirm.description}
      disabled={disabled}
      {...(plan.okText ? { okText: plan.okText } : {})}
      onConfirm={() => onConfirm()}
    >
      {btn()}
    </Popconfirm>
  )
}
