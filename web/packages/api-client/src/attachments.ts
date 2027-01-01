// 输入框附件（第 21.14.7 节，ADR-431、ADR-432）：图片识别、超限压缩、数量上限与提示。控制台与移动端共用。
// 浏览器相关部分（量尺寸、canvas 压缩）可注入，便于测试。
import { MESSAGE_ATTACHMENTS_MAX, MESSAGE_IMAGES_TO_MODEL_MAX, type MessageAttachment } from './personalAssistant.ts'

const IMAGE_EXT = /\.(png|jpe?g|gif|webp)$/i
const IMAGE_MIME = /^image\/(png|jpeg|gif|webp)$/i

/** 能交给模型看的图片（PNG / JPEG / GIF / WebP）。 */
export function isImageFile(name: string, type: string): boolean {
  if (type.startsWith('image/svg')) return false
  return IMAGE_MIME.test(type) || IMAGE_EXT.test(name)
}

const EXT_MIME: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
}

/** 输入框里的本地缩略图：站点 CSP 的 img-src 只允许 data:（第 16.2 节），所以用上传时已有的 base64 拼 data: 地址。 */
export function thumbnailDataUrl(name: string, type: string, base64: string): string | undefined {
  if (!isImageFile(name, type)) return undefined
  const mime = type.startsWith('image/') ? type : EXT_MIME[name.split('.').pop()?.toLowerCase() ?? '']
  return mime ? `data:${mime};base64,${base64}` : undefined
}

/** 压缩阈值：超过 2 MB 或长边超过 4096 像素。 */
export const IMAGE_COMPRESS_BYTES = 2 * 1024 * 1024
export const IMAGE_COMPRESS_SIDE = 4096
/** 压缩后的长边上限与 JPEG 质量。 */
export const IMAGE_TARGET_SIDE = 2048
export const IMAGE_JPEG_QUALITY = 0.85

export function imageNeedsCompress(bytes: number, width: number, height: number): boolean {
  return bytes > IMAGE_COMPRESS_BYTES || Math.max(width, height) > IMAGE_COMPRESS_SIDE
}

/** 按长边 ≤ maxSide 等比缩放（不放大）。 */
export function compressedSize(
  width: number,
  height: number,
  maxSide = IMAGE_TARGET_SIDE,
): { width: number; height: number } {
  const long = Math.max(width, height)
  if (long <= maxSide || long <= 0) return { width, height }
  const k = maxSide / long
  return { width: Math.max(1, Math.round(width * k)), height: Math.max(1, Math.round(height * k)) }
}

export function jpgName(name: string): string {
  const i = name.lastIndexOf('.')
  return `${i > 0 ? name.slice(0, i) : name}.jpg`
}

/** 添加一个附件：超过上限时不添加，full = true。 */
export function addAttachment<T>(list: readonly T[], item: T): { list: T[]; full: boolean } {
  if (list.length >= MESSAGE_ATTACHMENTS_MAX) return { list: [...list], full: true }
  return { list: [...list, item], full: false }
}

/** 附件区提示：能看图时图片超过 5 张；明确不能看图时有图片。seesImages 未知时不提示。 */
export function attachmentHints(
  items: readonly { kind?: string | undefined }[],
  seesImages: boolean | undefined,
): { tooManyImages: boolean; noVision: boolean } {
  const images = items.filter((a) => a.kind === 'image').length
  return {
    tooManyImages: seesImages === true && images > MESSAGE_IMAGES_TO_MODEL_MAX,
    noVision: seesImages === false && images > 0,
  }
}

export class UploadPrepareError extends Error {
  constructor(readonly reason: 'tooLarge' | 'tooLargeAfterCompress') {
    super(reason)
  }
}

export interface PrepareUploadDeps {
  maxBytes: number
  measure?: (file: File) => Promise<{ width: number; height: number }>
  compress?: (file: File, size: { width: number; height: number }) => Promise<File>
}

/** 浏览器中量图片尺寸。 */
export async function measureImage(file: File): Promise<{ width: number; height: number }> {
  const bmp = await createImageBitmap(file)
  const out = { width: bmp.width, height: bmp.height }
  bmp.close()
  return out
}

/** 浏览器中用 canvas 缩放并转为 JPEG。 */
export async function compressImageFile(file: File, size: { width: number; height: number }): Promise<File> {
  const bmp = await createImageBitmap(file)
  const canvas = document.createElement('canvas')
  canvas.width = size.width
  canvas.height = size.height
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('canvas unavailable')
  ctx.fillStyle = '#fff' // 透明 PNG 转 JPEG 时底色为白
  ctx.fillRect(0, 0, size.width, size.height)
  ctx.drawImage(bmp, 0, 0, size.width, size.height)
  bmp.close()
  const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/jpeg', IMAGE_JPEG_QUALITY))
  if (!blob) throw new Error('compress failed')
  return new File([blob], jpgName(file.name), { type: 'image/jpeg' })
}

/**
 * 上传前处理：图片超过 2 MB 或长边超过 4096 时压缩（长边 ≤ 2048、JPEG 0.85）；
 * 普通文件超过上限、或压缩后仍超过上限时抛出 UploadPrepareError。量尺寸失败时按原文件处理。
 */
export async function prepareUpload(file: File, deps: PrepareUploadDeps): Promise<{ file: File; compressed: boolean }> {
  if (!isImageFile(file.name, file.type)) {
    if (file.size > deps.maxBytes) throw new UploadPrepareError('tooLarge')
    return { file, compressed: false }
  }
  const measure = deps.measure ?? measureImage
  const compress = deps.compress ?? compressImageFile
  let dim: { width: number; height: number } | undefined
  try {
    dim = await measure(file)
  } catch {
    dim = undefined
  }
  if (!dim) {
    if (file.size > deps.maxBytes) throw new UploadPrepareError('tooLarge')
    return { file, compressed: false }
  }
  if (!imageNeedsCompress(file.size, dim.width, dim.height)) return { file, compressed: false }
  let out: File
  try {
    out = await compress(file, compressedSize(dim.width, dim.height))
  } catch {
    if (file.size > deps.maxBytes) throw new UploadPrepareError('tooLarge')
    return { file, compressed: false }
  }
  if (out.size > deps.maxBytes) throw new UploadPrepareError('tooLargeAfterCompress')
  return { file: out, compressed: true }
}

// ---------- 输入框附件状态（上传中 / 已上传 / 失败） ----------

export interface ComposerAttachment {
  /** 本地 ID（上传前即有）。 */
  id: string
  name: string
  size: number
  kind: 'image' | 'file'
  status: 'uploading' | 'done' | 'failed'
  /** 工作区路径（上传完成后）。 */
  path?: string | undefined
  /** 图片的本地缩略图地址（objectURL）。 */
  previewUrl?: string | undefined
}

export type ComposerAttachmentAction =
  | { type: 'add'; item: ComposerAttachment }
  /** 预处理完成（压缩 / 读出缩略图）：更新占位卡片的名称、大小、类型与本地预览图，顺序保持不变。 */
  | {
      type: 'prepared'
      id: string
      name: string
      size: number
      kind: 'image' | 'file'
      previewUrl?: string | undefined
    }
  | { type: 'uploaded'; id: string; path: string; name: string }
  | { type: 'failed'; id: string }
  | { type: 'remove'; id: string }
  | { type: 'clear' }

export function composerAttachmentsReducer(
  s: readonly ComposerAttachment[],
  a: ComposerAttachmentAction,
): ComposerAttachment[] {
  switch (a.type) {
    case 'add':
      return [...s, a.item]
    case 'prepared':
      return s.map((x) =>
        x.id === a.id ? { ...x, name: a.name, size: a.size, kind: a.kind, previewUrl: a.previewUrl } : x,
      )
    case 'uploaded':
      return s.map((x) => (x.id === a.id ? { ...x, status: 'done', path: a.path, name: a.name } : x))
    case 'failed':
      return s.map((x) => (x.id === a.id ? { ...x, status: 'failed' } : x))
    case 'remove':
      return s.filter((x) => x.id !== a.id)
    case 'clear':
      return []
  }
}

/** 发送时带上的附件：只含已上传完成的。 */
export function attachmentsForSend(s: readonly ComposerAttachment[]): MessageAttachment[] {
  return s
    .filter((x) => x.status === 'done' && x.path)
    .map((x) => ({ path: x.path as string, name: x.name, size: x.size, kind: x.kind }))
}

/**
 * 发送成功后输入框的内容：仍是发出的文字时清空；发送等待期间员工已经输入了下一句时保留，
 * 不能把新输入的文字吞掉。
 */
export function textAfterSend(current: string, sent: string): string {
  return current === sent ? '' : current
}

/** 能否发送：有文字或已上传的附件；有附件仍在上传时不能发送。 */
export function canSendWith(text: string, s: readonly ComposerAttachment[]): boolean {
  if (s.some((x) => x.status === 'uploading')) return false
  return text.trim() !== '' || attachmentsForSend(s).length > 0
}
