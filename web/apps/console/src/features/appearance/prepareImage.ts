import { tokens } from '@zeokeel/ui'

/** 上传前的长边上限：浏览器先缩小再上传（请求体 ≤ 4 MB），服务端再校验并缩到 1920（ADR-437）。 */
export const UPLOAD_MAX_SIDE = 2560
const FILE_MAX = 20 * 1024 * 1024
/** 服务端解码后的上限是 3 MB；data URI 的 base64 约为 4/3。 */
const DATA_URI_MAX = 3.9 * 1024 * 1024

export function fitWithin(w: number, h: number, max: number): { width: number; height: number } {
  const s = Math.min(1, max / Math.max(w, h))
  return { width: Math.round(w * s), height: Math.round(h * s) }
}

export function checkImageFile(f: { type: string; size: number }): 'type' | 'large' | undefined {
  if (!f.type.startsWith('image/')) return 'type'
  if (f.size > FILE_MAX) return 'large'
  return undefined
}

function readDataUrl(file: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(String(r.result))
    r.onerror = () => reject(r.error)
    r.readAsDataURL(file)
  })
}

function loadImage(src: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image()
    img.onload = () => resolve(img)
    img.onerror = () => reject(new Error('图片无法解码'))
    img.src = src
  })
}

/**
 * 浏览器内把任意可显示的图片（含 WebP、HEIC 等）转为 JPEG data URI：长边 ≤ 2560，白底，质量 0.9（过大时降低）。
 * 用 data URI 而不是 blob 地址（CSP 的 img-src 只允许 self 与 data:）。
 */
export async function prepareImage(file: File): Promise<string> {
  const img = await loadImage(await readDataUrl(file))
  const { width, height } = fitWithin(img.naturalWidth, img.naturalHeight, UPLOAD_MAX_SIDE)
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('浏览器不支持图片处理')
  ctx.fillStyle = tokens.color.bgContainer
  ctx.fillRect(0, 0, width, height)
  ctx.drawImage(img, 0, 0, width, height)
  for (const q of [0.9, 0.8, 0.7, 0.6]) {
    const out = canvas.toDataURL('image/jpeg', q)
    if (out.length <= DATA_URI_MAX) return out
  }
  return canvas.toDataURL('image/jpeg', 0.5)
}
