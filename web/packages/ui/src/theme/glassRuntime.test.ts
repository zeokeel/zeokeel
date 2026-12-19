import { describe, expect, it } from 'vitest'
import { GLASS_HOSTS } from './glass.ts'
import { glassTier, LensCache, lensKey, lensMapPixels, lensSupported, pointerVars, slowFrames } from './glassRuntime.ts'

// 液态玻璃运行时（ADR-478）：边缘透镜位移图、性能分档、指针光。只测纯函数；DOM 部分由端到端截图验收。

const px = (d: Uint8ClampedArray, w: number, x: number, y: number) => {
  const k = (y * w + x) * 4
  return [d[k] as number, d[k + 1] as number, d[k + 2] as number, d[k + 3] as number]
}

describe('边缘透镜位移图（圆角矩形，越靠近边缘位移越大）', () => {
  const w = 200
  const h = 120
  const d = lensMapPixels(w, h, 24, 20)
  it('尺寸正确、不透明', () => {
    expect(d.length).toBe(w * h * 4)
    expect(px(d, w, 100, 60)[3]).toBe(255)
  })
  it('中部无位移（R = G = 128），玻璃中间通透不变形', () => {
    expect(px(d, w, 100, 60).slice(0, 2)).toEqual([128, 128])
    expect(px(d, w, 50, 60).slice(0, 2)).toEqual([128, 128])
  })
  it('左边缘向内（向右）取样：R > 128；右边缘 R < 128；上边缘 G > 128；下边缘 G < 128', () => {
    expect(px(d, w, 0, 60)[0]).toBeGreaterThan(200)
    expect(px(d, w, w - 1, 60)[0]).toBeLessThan(56)
    expect(px(d, w, 100, 0)[1]).toBeGreaterThan(200)
    expect(px(d, w, 100, h - 1)[1]).toBeLessThan(56)
    // 直边上不产生另一方向的位移
    expect(px(d, w, 0, 60)[1]).toBe(128)
  })
  it('位移从边缘向内单调减弱，超过位移带为 0', () => {
    const r = [0, 4, 8, 12, 16, 19, 20, 30].map((x) => px(d, w, x, 60)[0] as number)
    for (let i = 1; i < r.length; i++) expect(r[i]).toBeLessThanOrEqual(r[i - 1] as number)
    expect(r[r.length - 1]).toBe(128)
  })
  it('圆角处沿对角方向位移（两个分量都有）', () => {
    const [r, g] = px(d, w, 10, 10)
    expect(r).toBeGreaterThan(140)
    expect(g).toBeGreaterThan(140)
  })
  it('圆角外（元素形状以外）不位移', () => {
    expect(px(d, w, 0, 0).slice(0, 2)).toEqual([128, 128])
  })
})

describe('透镜缓存', () => {
  it('同尺寸同参数共用一个滤镜；键值按整数像素', () => {
    expect(lensKey(200.4, 120.2, 24, 20, 18)).toBe(lensKey(200, 120, 24, 20, 18))
    expect(lensKey(200, 120, 24, 20, 18)).not.toBe(lensKey(201, 120, 24, 20, 18))
  })
  it('引用计数归零后按最近最少使用淘汰，超出容量时淘汰最旧的', () => {
    const made: string[] = []
    const dropped: string[] = []
    const c = new LensCache(
      2,
      (k) => made.push(k),
      (k) => dropped.push(k),
    )
    const a = c.acquire('a')
    c.acquire('a')
    expect(made).toEqual(['a'])
    c.acquire('b')
    c.release('b')
    c.acquire('c')
    c.release('c')
    // 容量 2：a 仍被使用；b 最旧且无人使用 → 淘汰
    expect(dropped).toEqual(['b'])
    expect(a).toBe(c.acquire('a'))
  })
})

describe('性能分档（参照鸿蒙 systemMaterialEffect 的 NONE / ADAPTIVE / IMMERSIVE）', () => {
  const strong = { glass: true, cores: 8, memory: 8, lens: true, slow: false }
  it('玻璃关闭（减少透明度、系统设置、不支持、低性能）为 off', () => {
    expect(glassTier({ ...strong, glass: false })).toBe('off')
  })
  it('算力充足且能渲染透镜为 immersive', () => {
    expect(glassTier(strong)).toBe('immersive')
    expect(glassTier({ ...strong, memory: undefined })).toBe('immersive')
  })
  it('≤ 4 核、≤ 4 GB、不能渲染透镜或帧率探测偏慢时为 adaptive（只用轻模糊与高光）', () => {
    expect(glassTier({ ...strong, cores: 4 })).toBe('adaptive')
    expect(glassTier({ ...strong, memory: 4 })).toBe('adaptive')
    expect(glassTier({ ...strong, lens: false })).toBe('adaptive')
    expect(glassTier({ ...strong, slow: true })).toBe('adaptive')
  })
  it('帧率探测：平均帧间隔 > 22ms（约 45fps 以下）为偏慢', () => {
    expect(slowFrames([16, 17, 16, 17])).toBe(false)
    expect(slowFrames([30, 34, 28, 33])).toBe(true)
    expect(slowFrames([])).toBe(false)
  })
  it('透镜只在 Chromium 上、且支持 backdrop-filter: url() 时开启', () => {
    expect(lensSupported(() => true, [{ brand: 'Chromium' }])).toBe(true)
    expect(lensSupported(() => false, [{ brand: 'Chromium' }])).toBe(false)
    expect(lensSupported(() => true, undefined)).toBe(false)
  })
})

describe('指针光与边缘流光', () => {
  it('指针位置换算为元素内百分比；边缘高光朝向指针（左上为 -45° 附近）', () => {
    const v = pointerVars(10, 10, { left: 0, top: 0, width: 200, height: 100 })
    expect(v['--zk-glass-px']).toBe('5.0%')
    expect(v['--zk-glass-py']).toBe('10.0%')
    const deg = Number.parseFloat(v['--zk-glass-angle'])
    expect(deg).toBeGreaterThan(-90)
    expect(deg).toBeLessThan(0)
    const right = Number.parseFloat(
      pointerVars(200, 50, { left: 0, top: 0, width: 200, height: 100 })['--zk-glass-angle'],
    )
    expect(right).toBeCloseTo(90, 0)
  })
})

describe('玻璃宿主选择器（样式与运行时共用一份）', () => {
  it('三种尺寸都有选择器；内容层（卡片、表格、输入框）不在其中', () => {
    for (const size of ['control', 'nav', 'overlay'] as const) expect(GLASS_HOSTS[size].length).toBeGreaterThan(0)
    const all = Object.values(GLASS_HOSTS).join(',')
    expect(all).toContain('.zk-shell-sider')
    expect(all).toContain('.ant-modal-container')
    for (const content of ['.zk-card', '.ant-card', '.ant-table', '.ant-input', '.zk-section'])
      expect(all).not.toContain(content)
  })
})
