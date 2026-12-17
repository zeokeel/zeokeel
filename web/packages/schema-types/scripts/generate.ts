import { writeFileSync } from 'node:fs'
import { generateAll, schemasDir } from './lib.ts'

const out = await generateAll(schemasDir)
for (const [file, src] of out) {
  writeFileSync(new URL(`../src/generated/${file}`, import.meta.url), src)
}
console.log(`生成 ${out.size} 个文件`)
