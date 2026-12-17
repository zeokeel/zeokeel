import { REVEAL_FIELD_EVENT } from '@zeokeel/jsonforms-antd'
import type { ErrorObject } from 'ajv'
import { describe, expect, it } from 'vitest'
import { errorField, findField, firstFieldIn, focusField } from './formFocus.ts'

const err = (instancePath: string, extra: Partial<ErrorObject> = {}): ErrorObject => ({
  instancePath,
  keyword: 'x',
  schemaPath: '',
  params: {},
  message: 'm',
  ...extra,
})

/** 极简 DOM 替身：只实现 formFocus 用到的方法。 */
class FakeEl {
  attrs: Record<string, string>
  children: FakeEl[]
  log: string[]
  constructor(attrs: Record<string, string>, children: FakeEl[] = [], log: string[] = []) {
    this.attrs = attrs
    this.children = children
    this.log = log
  }
  getAttribute(k: string) {
    return this.attrs[k] ?? null
  }
  hasAttribute(k: string) {
    return k in this.attrs
  }
  setAttribute(k: string, v: string) {
    this.attrs[k] = v
  }
  /** 支持 `[attr]`、`.class` 与以逗号分隔的列表。 */
  matches(sel: string): boolean {
    return sel.split(',').some((one) => {
      const s = one.trim().replace(/:not\([^)]*\)/g, '')
      if (s.startsWith('.')) return (this.attrs.class ?? '').split(' ').includes(s.slice(1))
      const m = /^\[([\w-]+)\]$/.exec(s)
      if (m) return m[1] !== undefined && m[1] in this.attrs
      return this.attrs.tag === s
    })
  }
  all(): FakeEl[] {
    return this.children.flatMap((c) => [c, ...c.all()])
  }
  querySelectorAll(sel: string) {
    return this.all().filter((e) => e.matches(sel))
  }
  querySelector(sel: string) {
    return this.querySelectorAll(sel)[0] ?? null
  }
  dispatchEvent(e: Event) {
    this.log.push(`event:${e.type}:${e.bubbles ? 'bubbles' : 'local'}`)
    return true
  }
  scrollIntoView(o: ScrollIntoViewOptions) {
    this.log.push(`scroll:${this.attrs['data-field'] ?? this.attrs.tag}:${o.block}`)
  }
  focus(o?: FocusOptions) {
    this.log.push(`focus:${this.attrs.tag ?? this.attrs['data-field']}:${o?.preventScroll ? 'nos' : 'scroll'}`)
  }
}

describe('errorField（错误 → 字段路径）', () => {
  it('instancePath 的段用点连接（与 JSON Forms 的 path 一致）', () => {
    expect(errorField(err('/name'))).toBe('name')
    expect(errorField(err('/addr/city'))).toBe('addr.city')
  })
  it('原始 ajv required 错误：取 missingProperty', () => {
    expect(errorField(err('', { keyword: 'required', params: { missingProperty: 'code' } }))).toBe('code')
  })
  it('对象级错误没有字段', () => {
    expect(errorField(err(''))).toBeUndefined()
  })
})

describe('定位与聚焦字段', () => {
  const log: string[] = []
  const input = new FakeEl({ tag: 'input' }, [], log)
  const nameField = new FakeEl({ 'data-field': 'name' }, [new FakeEl({ tag: 'label' }, [], log)], log)
  const codeField = new FakeEl(
    { 'data-field': 'code' },
    [input, new FakeEl({ role: 'alert', class: 'err' }, [], log)],
    log,
  )
  const bare = new FakeEl({ 'data-field': 'bare' }, [new FakeEl({ class: 'err' }, [], log)], log)
  const root = new FakeEl({}, [nameField, codeField, bare], log) as unknown as ParentNode

  it('findField 按 data-field 精确匹配', () => {
    expect(findField(root, 'code')).toBe(codeField)
    expect(findField(root, 'nope')).toBeNull()
  })

  it('firstFieldIn：按 DOM 顺序（而不是错误列表顺序）取第一个出错的字段', () => {
    expect(firstFieldIn(root, new Set(['bare', 'code']))).toBe(codeField)
    expect(firstFieldIn(root, new Set(['bare', 'name']))).toBe(nameField)
    expect(firstFieldIn(root, new Set(['ghost']))).toBeNull()
  })

  it('focusField：先让所在页签切换为可见，再滚到视口中部（避开顶部固定栏与底部操作栏），然后聚焦第一个可输入元素', () => {
    log.length = 0
    focusField(codeField as unknown as Element)
    expect(log).toEqual([`event:${REVEAL_FIELD_EVENT}:bubbles`, 'scroll:code:center', 'focus:input:nos'])
  })

  it('字段内没有可聚焦元素时让字段本身可聚焦（tabindex=-1）并聚焦', () => {
    log.length = 0
    focusField(bare as unknown as Element)
    expect(bare.attrs.tabindex).toBe('-1')
    expect(log).toEqual([`event:${REVEAL_FIELD_EVENT}:bubbles`, 'scroll:bare:center', 'focus:bare:nos'])
  })

  it('字段尚不可见（页签切换还没提交）时等下一帧再滚动和聚焦', () => {
    const frames: Array<() => void> = []
    const raf = globalThis.requestAnimationFrame
    globalThis.requestAnimationFrame = ((cb: () => void) => frames.push(cb)) as typeof requestAnimationFrame
    try {
      log.length = 0
      let visible = false
      const f = Object.assign(new FakeEl({ 'data-field': 'late' }, [new FakeEl({ tag: 'input' }, [], log)], log), {
        getClientRects: () => (visible ? [{}] : []),
      })
      focusField(f as unknown as Element)
      expect(log).toEqual([`event:${REVEAL_FIELD_EVENT}:bubbles`])
      visible = true
      frames.shift()?.()
      expect(log).toEqual([`event:${REVEAL_FIELD_EVENT}:bubbles`, 'scroll:late:center', 'focus:input:nos'])
    } finally {
      globalThis.requestAnimationFrame = raf
    }
  })
})
