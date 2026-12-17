import { cssVar } from '../theme/cssVars.ts'
import { px } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'

/** iOS 的 "分享" 图标（方框 + 向上箭头），让用户在工具栏里认出要点的按钮。 */
function ShareIcon() {
  return (
    <svg
      data-zk="ios-share-icon"
      width="18"
      height="18"
      viewBox="0 0 24 24"
      aria-hidden="true"
      style={{ verticalAlign: 'text-bottom', marginInline: 2, color: cssVar('color.primary') }}
    >
      <path
        d="M12 3v12M8 7l4-4 4 4M7 11H5.5A1.5 1.5 0 0 0 4 12.5v7A1.5 1.5 0 0 0 5.5 21h13a1.5 1.5 0 0 0 1.5-1.5v-7a1.5 1.5 0 0 0-1.5-1.5H17"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  )
}

/**
 * 浏览器没有安装接口时的手工步骤（第 12.14 节，ADR-433）：iPhone / iPad 为 "分享 → 添加到主屏幕"，
 * Mac 上的 Safari 为 "文件 → 添加到程序坞"。由各端放进自己的对话框（桌面 antd Modal、移动端 antd-mobile Dialog），
 * 步骤文案（pwa.guide.<mode>1～3）由调用方给出。
 */
export function InstallSteps({ mode, steps }: { mode: 'ios' | 'mac'; steps: readonly string[] }) {
  return (
    <ol
      style={{
        margin: 0,
        paddingInlineStart: px(tokens.space[5]),
        display: 'grid',
        gap: tokens.space[2],
        color: cssVar('color.text'),
        lineHeight: px(tokens.font.lineHeight.base),
      }}
    >
      {steps.map((s, i) => (
        <li key={s}>
          {s}
          {mode === 'ios' && i === 0 && <ShareIcon />}
        </li>
      ))}
    </ol>
  )
}
