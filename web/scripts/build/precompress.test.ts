import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { gunzipSync } from 'node:zlib'
import { describe, expect, it } from 'vitest'
import { precompressDir } from './precompress.ts'

describe('precompressDir（构建时预压缩，第 12.2 节）', () => {
  it('为可压缩的大文件生成同名 .gz；小文件、已压缩格式与跳过的子目录不生成', () => {
    const dir = mkdtempSync(join(tmpdir(), 'precompress-'))
    mkdirSync(join(dir, 'assets'))
    mkdirSync(join(dir, 'm', 'assets'), { recursive: true })
    const js = 'export const a = "hello";\n'.repeat(200)
    writeFileSync(join(dir, 'assets', 'index-abc.js'), js)
    writeFileSync(join(dir, 'assets', 'index-abc.css'), 'body{margin:0}\n'.repeat(200))
    writeFileSync(join(dir, 'assets', 'tiny.js'), 'x')
    writeFileSync(join(dir, 'assets', 'logo.png'), Buffer.alloc(4096, 1))
    writeFileSync(join(dir, 'm', 'assets', 'app.js'), js)
    writeFileSync(join(dir, 'index.html'), `<!doctype html>${'<!-- x -->'.repeat(200)}`)

    const r = precompressDir(dir, { skip: ['m'] })

    expect(gunzipSync(readFileSync(join(dir, 'assets', 'index-abc.js.gz'))).toString()).toBe(js)
    expect(existsSync(join(dir, 'assets', 'index-abc.css.gz'))).toBe(true)
    expect(existsSync(join(dir, 'index.html.gz'))).toBe(true)
    expect(existsSync(join(dir, 'assets', 'tiny.js.gz'))).toBe(false)
    expect(existsSync(join(dir, 'assets', 'logo.png.gz'))).toBe(false)
    expect(existsSync(join(dir, 'm', 'assets', 'app.js.gz'))).toBe(false)
    expect(r.files).toBe(3)
    expect(r.gzipBytes).toBeLessThan(r.rawBytes)

    // 再次运行不会压缩 .gz 本身
    expect(precompressDir(dir, { skip: ['m'] }).files).toBe(3)
    expect(existsSync(join(dir, 'assets', 'index-abc.js.gz.gz'))).toBe(false)
  })
})
