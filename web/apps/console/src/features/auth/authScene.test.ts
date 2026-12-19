import { compositeHex, contrastRatio, darkTokens, GLASS, saturateHex, tokens } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import { AUTH_SCENE, fillAlpha, glassErrorText, sceneBounds, sceneTexts, sceneVars, successDelay } from './authScene.ts'

// 登录 / 确认 / 授权页的液态玻璃场景（第 12.10.7 节的材质用在认证页上）：
// 玻璃卡片叠在流动光斑上，卡片里的文字在 "卡片底色叠在背后最深 / 最浅颜色上" 的合成色上都要 ≥ 4.5:1。
describe('认证页场景的对比度', () => {
  for (const scheme of ['light', 'dark'] as const) {
    const t = scheme === 'dark' ? darkTokens : tokens
    const p = AUTH_SCENE[scheme]
    const [darkest, lightest] = sceneBounds(scheme)

    it(`${scheme}：卡片里的正文、次要文字、链接与错误提示（错误色混入正文色）≥ 4.5:1`, () => {
      for (const behind of [darkest, lightest]) {
        // 背后的颜色先被 saturate 提升饱和度，再叠卡片底色，最后叠指针高光（最坏情况：高光正好在文字下）
        const glass = compositeHex(t.color.bgContainer, saturateHex(behind, p.saturate), p.cardAlpha)
        // 顶部镜面渐变与指针高光各用一次 highlight，最坏情况两层叠在一起
        const lit = compositeHex('#FFFFFF', compositeHex('#FFFFFF', glass, p.highlight), p.highlight)
        for (const surface of [glass, lit]) {
          for (const fg of [t.color.text, t.color.textSecondary, t.color.primary, glassErrorText(scheme)]) {
            expect(contrastRatio(fg, surface), `${fg} on ${surface}`).toBeGreaterThanOrEqual(4.5)
          }
        }
      }
    })

    it(`${scheme}：直接压在环境光上的品牌文字（标语、要点、版权）≥ 4.5:1`, () => {
      for (const behind of sceneBounds(scheme, 'scene')) {
        for (const fg of sceneTexts(scheme)) {
          expect(contrastRatio(fg, behind), `${fg} on ${behind}`).toBeGreaterThanOrEqual(4.5)
        }
      }
    })
  }

  it('品牌区大标题（≥ 24px，WCAG 大字 3:1）可用正文色到主色的渐变', () => {
    for (const behind of sceneBounds('light', 'scene')) {
      expect(contrastRatio(tokens.color.primary, behind)).toBeGreaterThanOrEqual(3)
    }
  })

  it('透镜为主、模糊为辅：卡片背后的光斑透过中部清晰可见（文字区不透明度低、模糊轻），外沿更透', () => {
    expect(AUTH_SCENE.light.cardAlpha).toBeLessThanOrEqual(60)
    expect(AUTH_SCENE.dark.cardAlpha).toBeLessThanOrEqual(70)
    for (const p of [AUTH_SCENE.light, AUTH_SCENE.dark]) {
      expect(p.blur).toBeLessThanOrEqual(10)
      expect(p.edgeAlpha).toBeLessThanOrEqual(30)
      expect(p.lens.bezel).toBeGreaterThanOrEqual(20)
      expect(p.lens.scale).toBeGreaterThanOrEqual(30)
    }
  })

  it('饱和度与指针光强度与全站玻璃材质一致（GLASS）', () => {
    for (const s of ['light', 'dark'] as const) {
      expect(AUTH_SCENE[s].saturate).toBe(GLASS[s].saturate)
      const glow = Number(GLASS[s].glow.match(/,\s*([\d.]+)\)$/)?.[1]) * 100
      expect(AUTH_SCENE[s].highlight).toBeGreaterThanOrEqual(Math.round(glow))
    }
  })

  it('深色单独调参：卡片不透明度单独取值，饱和度更低、高光更弱', () => {
    expect(AUTH_SCENE.dark.cardAlpha).not.toBe(AUTH_SCENE.light.cardAlpha)
    expect(AUTH_SCENE.dark.saturate).toBeLessThan(AUTH_SCENE.light.saturate)
    expect(AUTH_SCENE.dark.highlight).toBeLessThan(AUTH_SCENE.light.highlight)
  })

  it('外沿更透（看得见折射），内层填充叠上去后文字区的不透明度正好是 cardAlpha', () => {
    for (const p of [AUTH_SCENE.light, AUTH_SCENE.dark]) {
      expect(p.edgeAlpha).toBeLessThan(p.cardAlpha - 20)
      const combined = 100 - ((100 - p.edgeAlpha) * (100 - fillAlpha(p))) / 100
      expect(Math.abs(combined - p.cardAlpha)).toBeLessThan(0.1)
    }
    expect(sceneVars('light')['--zk-auth-fill-alpha']).toBe(`${fillAlpha(AUTH_SCENE.light)}%`)
  })

  it('场景颜色以 CSS 变量交给样式表（样式表不写死颜色）', () => {
    const v = sceneVars('light')
    expect(v['--zk-auth-base-from']).toBe(AUTH_SCENE.light.base[0])
    expect(v['--zk-auth-card-alpha']).toBe(`${AUTH_SCENE.light.cardAlpha}%`)
    expect(Object.keys(v).filter((k) => k.startsWith('--zk-auth-blob-'))).toHaveLength(4)
    expect(sceneVars('dark')['--zk-auth-base-from']).not.toBe(v['--zk-auth-base-from'])
  })
})

describe('动效开关', () => {
  it('登录成功：有过渡时稍等离场动画结束再跳转；减少动效时立即跳转', () => {
    expect(successDelay(false)).toBeGreaterThan(200)
    expect(successDelay(false)).toBeLessThanOrEqual(500)
    expect(successDelay(true)).toBe(0)
  })
})
