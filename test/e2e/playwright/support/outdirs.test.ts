// node --test support/*.test.ts（Node 内置测试运行器，不新增依赖）
import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, readdirSync, utimesSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { pruneRunDirs } from './outdirs.ts'

test('pruneRunDirs 只保留最近 keep 次运行的输出目录（当前运行除外，不动其他文件）', () => {
  const root = mkdtempSync(join(tmpdir(), 'outdirs-'))
  for (let i = 0; i < 8; i++) {
    const d = join(root, `run${i}`)
    mkdirSync(d)
    utimesSync(d, 1_000 + i, 1_000 + i)
  }
  mkdirSync(join(root, 'current'))
  utimesSync(join(root, 'current'), 1, 1)
  pruneRunDirs(root, 'current', 3)
  assert.deepEqual(readdirSync(root).sort(), ['current', 'run5', 'run6', 'run7'])
  pruneRunDirs(join(root, 'missing'), 'x', 3) // 目录不存在时什么都不做
})
