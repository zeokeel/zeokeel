import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { BrowserDeployCard, BrowserDeployView } from './BrowserDeployCard.tsx'
import type { BrowserDeployInfo } from './browserDeploy.ts'

const ready: BrowserDeployInfo = {
  available: true,
  extensionId: 'abcdefghijklmnopabcdefghijklmnop',
  version: '0.4.0',
  updateUrl: 'https://paas.example.com/browser/ext/update.xml',
  crxUrl: 'https://paas.example.com/browser/ext/zeokeel-browser-0.4.0.crx',
  platformUrl: 'https://paas.example.com',
}

describe('浏览器插件企业统一部署卡片（ADR-475）', () => {
  it('已配置签名私钥：展示扩展 ID、更新地址、签名包下载与策略片段下载', async () => {
    const html = await renderHtml(<BrowserDeployView data={ready} />)
    expect(html).toContain('abcdefghijklmnopabcdefghijklmnop')
    expect(html).toContain('https://paas.example.com/browser/ext/update.xml')
    expect(html).toContain('href="https://paas.example.com/browser/ext/zeokeel-browser-0.4.0.crx"')
    for (const k of ['chromeReg', 'edgeReg', 'linuxJson', 'settingsJson', 'managedJson']) {
      expect(html).toContain(`data-action="download-${k}"`)
    }
    expect(html).toContain('data-action="copy-extension-id"')
    expect(html).not.toContain('browser-deploy-unavailable')
  })

  it('未配置签名私钥：说明原因与配置步骤，不提供策略片段', async () => {
    const html = await renderHtml(
      <BrowserDeployView
        data={{ available: false, version: '0.4.0', platformUrl: '', reason: '未配置插件签名私钥' }}
      />,
    )
    expect(html).toContain('browser-deploy-unavailable')
    expect(html).toContain('未配置插件签名私钥')
    expect(html).toContain('browser.extension_key_file')
    expect(html).not.toContain('data-action="download-chromeReg"')
  })

  it('卡片：旧平台没有 deploy 字段时给出配置说明；英文界面有对应文案', async () => {
    const en = await renderHtml(<BrowserDeployCard deploy={ready} />, 'en-US')
    expect(en).toContain('Enterprise deployment (group policy)')
    expect(en).toContain('abcdefghijklmnopabcdefghijklmnop')
    const none = await renderHtml(<BrowserDeployCard />)
    expect(none).toContain('browser.extension_key_file')
  })
})
