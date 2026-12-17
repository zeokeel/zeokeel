#!/usr/bin/env node
// 用法：node src/cli.ts <web 工作区根目录>。发现禁止、未知或未登记的有条件许可证时退出码为 1（规格第 2.5 节）。
import { resolve } from 'node:path'
import { checkLicenses } from './check.ts'

const root = resolve(process.argv[2] ?? '.')
const r = checkLicenses(root)
for (const p of r.problems) {
  console.error(`${p.category}\t${p.name}@${p.version}\t${p.license ?? '(无 license 字段)'}`)
}
console.log(`检查了 ${r.checked} 个包，${r.problems.length} 个问题，${r.skipped.length} 个本平台未安装的可选依赖跳过`)
process.exitCode = r.ok ? 0 : 1
