import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const css = readFileSync(fileURLToPath(new URL('./styles.css', import.meta.url)), 'utf8')
const flat = css.replace(/\s+/g, ' ')

// 手机上的点击目标（第八轮审计）：文字按钮与消息操作 ≥ 44×44
describe('移动端点击目标', () => {
  it('antd-mobile 按钮（含 mini / 文字按钮）至少 44 高', () => {
    expect(flat).toMatch(/\.adm-button \{ min-height: 44px; \}/)
  })
  it('自定义文字按钮与消息操作至少 44 高', () => {
    expect(flat).toMatch(/\.m-batch-link, \.m-text-button, \.m-link-button, \.m-step-link \{[^}]*min-height: 44px;/)
    expect(flat).toMatch(/\.m-message-actions \.zk-msg-btn \{[^}]*min-width: 44px; height: 44px;/)
  })
})
