// 扫码（x-zeokeel-ui.widget: scan，ADR-098）：浏览器原生 BarcodeDetector 封装，不引入第三方解码库。
// 不支持时（如 iOS Safari）由界面降级为手工输入。

/** 识别的码制：二维码、Code 128、EAN-13。 */
export const BARCODE_FORMATS = ['qr_code', 'code_128', 'ean_13'] as const

interface DetectorInstance {
  detect(source: ImageBitmapSource): Promise<Array<{ rawValue: string }>>
}
interface DetectorClass {
  new (o: { formats: string[] }): DetectorInstance
  getSupportedFormats?: () => Promise<string[]>
}

/** 提供 BarcodeDetector 的全局对象（默认 globalThis，测试中替换）。 */
export type BarcodeHost = { BarcodeDetector?: unknown }

const host = (): BarcodeHost => globalThis as BarcodeHost

export type BarcodeSupport = { available: false } | { available: true; formats: string[] }

/** barcodeSupport：能力检测；没有 BarcodeDetector 或不支持任何需要的码制时不可用。 */
export async function barcodeSupport(g: BarcodeHost = host()): Promise<BarcodeSupport> {
  const D = g.BarcodeDetector as DetectorClass | undefined
  if (typeof D !== 'function') return { available: false }
  let supported: string[] = [...BARCODE_FORMATS]
  try {
    if (D.getSupportedFormats) supported = await D.getSupportedFormats()
  } catch {
    return { available: false }
  }
  const formats = BARCODE_FORMATS.filter((f) => supported.includes(f))
  return formats.length > 0 ? { available: true, formats } : { available: false }
}

/** detectOnce：识别一帧（视频帧、图片），返回第一个结果；无结果时为 undefined。 */
export async function detectOnce(g: BarcodeHost, source: ImageBitmapSource): Promise<string | undefined> {
  const D = g.BarcodeDetector as DetectorClass | undefined
  if (typeof D !== 'function') return undefined
  const r = await new D({ formats: [...BARCODE_FORMATS] }).detect(source)
  return r[0]?.rawValue
}

/** detectBarcode：用全局 BarcodeDetector 识别一帧。 */
export function detectBarcode(source: ImageBitmapSource): Promise<string | undefined> {
  return detectOnce(host(), source)
}
