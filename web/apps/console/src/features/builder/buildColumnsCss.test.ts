import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 向导 ② 与 AI 构建页的 "对话 + 草稿变更" 两列（走查：390 宽时对话列被挤到约 20px，草稿变更盖住对话）
const read = (f: string) => readFileSync(fileURLToPath(new URL(f, import.meta.url)), 'utf8')
const css = read('./build.css').replace(/\s+/g, ' ')

describe('对话 + 草稿变更两列的响应式布局', () => {
  it('桌面：对话 3fr + 草稿变更（至少 320px）2fr', () => {
    expect(css).toMatch(
      /\.zk-build-columns \{[^}]*display: grid;[^}]*grid-template-columns: minmax\(0, 3fr\) minmax\(320px, 2fr\)/,
    )
  })

  it('窄屏（< 900）：单列，对话在上', () => {
    const narrow = css.slice(css.indexOf('@media (max-width: 899px)'))
    expect(css).toContain('@media (max-width: 899px)')
    expect(narrow).toMatch(/\.zk-build-columns \{[^}]*grid-template-columns: minmax\(0, 1fr\)/)
  })

  it('向导与 AI 构建页都用这个类，不再内联两列网格', () => {
    for (const f of ['./WizardPage.tsx', './StudioPages.tsx']) {
      const src = read(f)
      expect(src).toContain("import './build.css'")
      expect(src).toContain('className="zk-build-columns"')
      expect(src).not.toMatch(/gridTemplateColumns: `minmax\(0, 3fr\)/)
    }
  })
})
