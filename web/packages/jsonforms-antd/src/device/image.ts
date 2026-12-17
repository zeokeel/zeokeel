// 拍照（x-zeokeel-ui.widget: camera，ADR-098）：前端 canvas 压缩与水印，原图不上传。
import { formatLocation, type LocationValue } from './geo.ts'

/** 压缩后的长边像素。 */
export const MAX_EDGE = 1920
/** JPEG 质量。 */
export const JPEG_QUALITY = 0.82

/** fitSize：按长边不超过 MAX_EDGE 等比缩小（不放大），至少 1 像素。 */
export function fitSize(width: number, height: number, maxEdge = MAX_EDGE): { width: number; height: number } {
  const w = Math.max(1, Math.round(width))
  const h = Math.max(1, Math.round(height))
  const scale = Math.min(1, maxEdge / Math.max(w, h))
  return { width: Math.max(1, Math.round(w * scale)), height: Math.max(1, Math.round(h * scale)) }
}

export type WatermarkItem = 'time' | 'user' | 'location'

export interface WatermarkContext {
  at: Date
  timeZone: string
  user?: string
  location?: LocationValue
}

const pad = (n: string) => n.padStart(2, '0')

/** 按时区格式化为 "YYYY-MM-DD HH:mm:ss"。 */
function localTime(at: Date, timeZone: string): string {
  const parts = Object.fromEntries(
    new Intl.DateTimeFormat('en-CA', {
      timeZone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
    })
      .formatToParts(at)
      .map((p) => [p.type, p.value]),
  )
  return `${parts.year}-${pad(parts.month ?? '')}-${pad(parts.day ?? '')} ${pad(parts.hour ?? '')}:${pad(parts.minute ?? '')}:${pad(parts.second ?? '')}`
}

/** watermarkLines：按 x-zeokeel-ui.watermark 的顺序生成水印各行；缺少数据的项跳过。 */
export function watermarkLines(items: readonly WatermarkItem[], c: WatermarkContext): string[] {
  const out: string[] = []
  for (const it of items) {
    if (it === 'time') out.push(localTime(c.at, c.timeZone))
    else if (it === 'user' && c.user) out.push(c.user)
    else if (it === 'location' && c.location) out.push(formatLocation(c.location))
  }
  return out
}

/** compressImage：解码图片、按长边缩放、绘制水印，输出 JPEG（浏览器环境）。 */
export async function compressImage(file: Blob, lines: readonly string[] = []): Promise<Blob> {
  const bmp = await createImageBitmap(file)
  const { width, height } = fitSize(bmp.width, bmp.height)
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const g = canvas.getContext('2d')
  if (!g) throw new Error('canvas 2d unavailable')
  g.drawImage(bmp, 0, 0, width, height)
  bmp.close?.()
  if (lines.length > 0) {
    const size = Math.max(14, Math.round(Math.max(width, height) / 60))
    const lh = Math.round(size * 1.35)
    g.font = `${size}px sans-serif`
    g.textBaseline = 'bottom'
    const boxH = lh * lines.length + size / 2
    g.fillStyle = 'rgba(0,0,0,0.45)'
    g.fillRect(0, height - boxH, width, boxH)
    g.fillStyle = '#fff'
    lines.forEach((l, i) => {
      g.fillText(l, size / 2, height - (lines.length - 1 - i) * lh - size / 4)
    })
  }
  return new Promise((resolve, reject) =>
    canvas.toBlob((b) => (b ? resolve(b) : reject(new Error('toBlob failed'))), 'image/jpeg', JPEG_QUALITY),
  )
}
