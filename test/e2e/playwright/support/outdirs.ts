// Playwright 输出目录：每次运行用 test-results/<运行 ID>（见 playwright.config.ts），这里清理旧的运行目录。
import { existsSync, readdirSync, rmSync, statSync } from 'node:fs'
import { join } from 'node:path'

/** pruneRunDirs 只保留 root 下最近 keep 个运行目录（按修改时间），current 总是保留；root 不存在时什么都不做。 */
export function pruneRunDirs(root: string, current: string, keep: number): void {
  if (!existsSync(root)) return
  const dirs = readdirSync(root, { withFileTypes: true })
    .filter((e) => e.isDirectory() && e.name !== current)
    .map((e) => ({ name: e.name, mtime: statSync(join(root, e.name)).mtimeMs }))
    .sort((a, b) => b.mtime - a.mtime)
  for (const d of dirs.slice(keep)) rmSync(join(root, d.name), { recursive: true, force: true })
}
