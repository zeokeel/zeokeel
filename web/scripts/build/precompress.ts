// 构建时预压缩（第 12.2 节）：在构建产物旁生成同名 .gz，Go 服务端（internal/web）对接受 gzip 的请求直接发送它，
// 启动与请求时都不必压缩。规则与 internal/web/compress.go 一致：可压缩类型、不小于 1 KB、压缩后至少小 10%。
// 桌面端与移动端（apps/mobile/vite.config.ts）共用本插件。
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { extname, join, resolve, sep } from 'node:path'
import { constants, gzipSync } from 'node:zlib'
import type { Plugin } from 'vite'

const COMPRESSIBLE = new Set(['.js', '.mjs', '.css', '.html', '.svg', '.json', '.txt', '.xml', '.wasm', '.map'])
const MIN_SIZE = 1024

export interface PrecompressResult {
  files: number
  rawBytes: number
  gzipBytes: number
}

/** 压缩目录中的全部可压缩文件；skip 为相对 dir 的子目录（如桌面端构建时跳过移动端的 m/）。 */
export function precompressDir(dir: string, opts: { skip?: readonly string[] } = {}): PrecompressResult {
  const out: PrecompressResult = { files: 0, rawBytes: 0, gzipBytes: 0 }
  const skip = new Set(opts.skip ?? [])
  for (const name of readdirSync(dir, { recursive: true, encoding: 'utf8' })) {
    const rel = name.split(sep).join('/')
    if (skip.has(rel.split('/')[0] ?? '') || !COMPRESSIBLE.has(extname(rel))) continue
    const full = join(dir, name)
    if (!statSync(full).isFile()) continue
    const raw = readFileSync(full)
    if (raw.length < MIN_SIZE) continue
    const gz = gzipSync(raw, { level: constants.Z_BEST_COMPRESSION })
    if (gz.length >= raw.length * 0.9) continue
    writeFileSync(`${full}.gz`, gz)
    out.files += 1
    out.rawBytes += raw.length
    out.gzipBytes += gz.length
  }
  return out
}

/** vite 插件：构建完成（含 public/ 复制与 worker）后压缩实际输出目录（build.outDir，命令行 --outDir 优先）。 */
export function precompress(opts: { skip?: readonly string[] } = {}): Plugin {
  let outDir = ''
  return {
    name: 'zeokeel-precompress',
    apply: 'build',
    configResolved(config) {
      outDir = resolve(config.root, config.build.outDir)
    },
    closeBundle() {
      const r = precompressDir(outDir, opts)
      const kb = (n: number) => `${(n / 1024).toFixed(0)} KB`
      this.info(`gzip 预压缩 ${r.files} 个文件：${kb(r.rawBytes)} → ${kb(r.gzipBytes)}（${outDir}）`)
    },
  }
}
