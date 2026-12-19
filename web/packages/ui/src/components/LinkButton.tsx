import { Button, type ButtonProps } from 'antd'
import type { MouseEvent } from 'react'
import { spaClick, useZkHref, useZkNavigate } from './nav.tsx'

export interface LinkButtonProps extends Omit<ButtonProps, 'href' | 'onClick'> {
  /** 站内地址。 */
  to: string
  /** 导航前执行（如关闭所在抽屉）；调用 preventDefault 可取消导航。 */
  onClick?: (e: MouseEvent<HTMLElement>) => void
}

/**
 * 按钮样式的站内链接（第 12.10.4 节 "按钮与操作区"）：渲染为一个带 href 的 <a class="ant-btn">，
 * 单击单页导航、可在新标签页打开；替代 <Link tabIndex={-1}><Button/></Link> 的嵌套写法与页头里的文字链接。
 */
export function LinkButton({ to, target, onClick, ...rest }: LinkButtonProps) {
  const navigate = useZkNavigate()
  const href = useZkHref(to)
  return <Button {...rest} href={href} target={target} onClick={spaClick(navigate, to, target, onClick)} />
}
