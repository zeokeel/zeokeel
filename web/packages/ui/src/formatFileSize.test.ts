import { describe, expect, it } from 'vitest'
import { formatFileSize } from './formatFileSize.ts'

const KB = 1024
const MB = 1024 * 1024
const GB = 1024 * 1024 * 1024

describe('formatFileSize（默认 preview 风格：保持文件预览既有输出）', () => {
  it.each([
    [0, '0 B'],
    [512, '512 B'],
    [1023, '1023 B'],
    [1024, '1.0 KB'],
    [1536, '1.5 KB'],
    [10 * KB, '10 KB'],
    [20 * 1024, '20 KB'],
    [MB, '1 MB'],
    [1.5 * MB, '1.5 MB'],
    [5 * MB, '5 MB'],
    [20 * MB, '20 MB'],
    [GB, '1 GB'],
    [1.5 * GB, '1.5 GB'],
  ])('%s → %s', (n, want) => {
    expect(formatFileSize(n)).toBe(want)
    expect(formatFileSize(n, { style: 'preview' })).toBe(want)
  })
})

describe('formatFileSize compact 风格（控制台 shared/bytes.ts：最多 1 位小数并省略 .0，支持 TB）', () => {
  it.each([
    [0, '0 B'],
    [300, '300 B'],
    [512, '512 B'],
    [100.6, '101 B'],
    [1024, '1 KB'],
    [1536, '1.5 KB'],
    [MB, '1 MB'],
    [2048, '2 KB'],
    [10 * MB, '10 MB'],
    [1.5 * GB, '1.5 GB'],
    [1024 * GB, '1 TB'],
  ])('%s → %s', (n, want) => {
    expect(formatFileSize(n, { style: 'compact' })).toBe(want)
  })
})

describe('formatFileSize fixed 风格（记录附件 files.ts：KB 起固定 1 位小数）', () => {
  it.each([
    [512, '512 B'],
    [2048, '2.0 KB'],
    [3 * MB, '3.0 MB'],
    [5 * MB, '5.0 MB'],
    [1.5 * GB, '1.5 GB'],
  ])('%s → %s', (n, want) => {
    expect(formatFileSize(n, { style: 'fixed' })).toBe(want)
  })
})

describe('formatFileSize 非法输入', () => {
  it('负数、NaN、Infinity 归为 0 B', () => {
    for (const style of ['preview', 'compact', 'fixed'] as const) {
      expect(formatFileSize(-1, { style })).toBe('0 B')
      expect(formatFileSize(Number.NaN, { style })).toBe('0 B')
      expect(formatFileSize(Number.POSITIVE_INFINITY, { style })).toBe('0 B')
    }
  })
})
