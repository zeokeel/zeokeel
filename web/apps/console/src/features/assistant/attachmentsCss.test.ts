import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

const css = readFileSync(new URL('./attachments.css', import.meta.url), 'utf8')
const narrow = css.slice(css.indexOf('@media (max-width: 480px)'))

describe('附件卡片在窄屏（r8 复走查：375 宽下已发送的图片卡片只剩 "w…"，大小折成三行）', () => {
  it('窄屏按半宽排两列只用于输入框里的附件，不作用于已发送消息里的卡片', () => {
    expect(narrow).toMatch(/\.zk-att-area\s+\.zk-att-card\s*\{[^}]*width:\s*calc\(50%/)
    expect(narrow).not.toMatch(/^\s*\.zk-att-card\s*\{/m)
  })
  it('尺寸与大小一行显示，放不下时省略而不是折行', () => {
    expect(css).toMatch(/\.zk-att-sub\s*\{[^}]*white-space:\s*nowrap/)
    expect(css).toMatch(/\.zk-att-sub\s*\{[^}]*text-overflow:\s*ellipsis/)
  })
  it('附件卡按 border-box 计算宽度，窄屏半宽两列不会被 padding 撑成单列', () => {
    expect(css).toMatch(/\.zk-att-card\s*\{[^}]*box-sizing:\s*border-box/)
  })
})
