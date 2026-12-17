import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { appendId, debounce, mergeOptions, optionsFromValue } from './options.ts'

describe('mergeOptions', () => {
  it('按 value 去重，后来者覆盖标签，保持首次出现的顺序', () => {
    expect(
      mergeOptions(
        [
          { value: 'a', label: 'A' },
          { value: 'b', label: 'B' },
        ],
        [
          { value: 'b', label: 'B2' },
          { value: 'c', label: 'C' },
        ],
      ),
    ).toEqual([
      { value: 'a', label: 'A' },
      { value: 'b', label: 'B2' },
      { value: 'c', label: 'C' },
    ])
  })
})

describe('optionsFromValue', () => {
  it('展开后的引用 {id, title} 转为选项；裸 ID 以 ID 作标签', () => {
    expect(optionsFromValue({ id: 'r1', title: '甲' })).toEqual([{ value: 'r1', label: '甲' }])
    expect(optionsFromValue(['u1', { id: 'u2', title: '乙' }])).toEqual([
      { value: 'u1', label: 'u1' },
      { value: 'u2', label: '乙' },
    ])
    expect(optionsFromValue(null)).toEqual([])
  })
})

describe('debounce', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('只执行最后一次调用', () => {
    const fn = vi.fn()
    const d = debounce(fn, 300)
    d('a')
    d('b')
    vi.advanceTimersByTime(299)
    expect(fn).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(fn).toHaveBeenCalledExactlyOnceWith('b')
  })

  it('cancel 取消待执行的调用', () => {
    const fn = vi.fn()
    const d = debounce(fn, 100)
    d('a')
    d.cancel()
    vi.advanceTimersByTime(200)
    expect(fn).not.toHaveBeenCalled()
  })
})

describe('appendId', () => {
  it('在最新值上追加文件 ID（并发上传不互相覆盖）', () => {
    expect(appendId(undefined, 'a')).toEqual(['a'])
    expect(appendId('a', 'b')).toEqual(['a', 'b'])
    expect(appendId(['a', 'b'], 'c')).toEqual(['a', 'b', 'c'])
    expect(appendId(['a'], 'a')).toEqual(['a'])
  })
})
