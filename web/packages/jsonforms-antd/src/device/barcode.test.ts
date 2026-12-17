import { describe, expect, it } from 'vitest'
import { BARCODE_FORMATS, barcodeSupport, detectOnce } from './barcode.ts'

describe('BarcodeDetector 封装（ADR-098）', () => {
  it('全局没有 BarcodeDetector 时不可用（如 iOS），由界面降级为手工输入', async () => {
    expect(await barcodeSupport({})).toEqual({ available: false })
  })
  it('有 BarcodeDetector 时取支持的格式交集', async () => {
    const Fake = Object.assign(function fake() {}, { getSupportedFormats: async () => ['qr_code', 'ean_13', 'aztec'] })
    expect(await barcodeSupport({ BarcodeDetector: Fake })).toEqual({ available: true, formats: ['qr_code', 'ean_13'] })
  })
  it('支持格式与需要的格式无交集时不可用', async () => {
    const Fake = Object.assign(function fake() {}, { getSupportedFormats: async () => ['aztec'] })
    expect(await barcodeSupport({ BarcodeDetector: Fake })).toEqual({ available: false })
  })
  it('detectOnce 返回第一个识别结果的 rawValue；无结果为 undefined', async () => {
    const formats: string[][] = []
    class Fake {
      constructor(o: { formats: string[] }) {
        formats.push(o.formats)
      }
      detect = async () => [{ rawValue: 'AS-0001' }, { rawValue: 'x' }]
    }
    expect(await detectOnce({ BarcodeDetector: Fake }, {} as ImageBitmapSource)).toBe('AS-0001')
    expect(formats[0]).toEqual([...BARCODE_FORMATS])
    class Empty {
      detect = async () => []
    }
    expect(await detectOnce({ BarcodeDetector: Empty }, {} as ImageBitmapSource)).toBeUndefined()
  })
})
