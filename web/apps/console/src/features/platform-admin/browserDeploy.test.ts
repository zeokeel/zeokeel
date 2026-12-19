import { brandIds } from '@zeokeel/brand'
import { describe, expect, it } from 'vitest'
import {
  type BrowserDeployInfo,
  deployFiles,
  extensionSettingsJson,
  linuxPolicyJson,
  managedConfigJson,
  windowsRegistry,
} from './browserDeploy.ts'

const info: BrowserDeployInfo = {
  available: true,
  extensionId: 'abcdefghijklmnopabcdefghijklmnop',
  version: '0.4.0',
  updateUrl: 'https://paas.example.com/browser/ext/update.xml',
  crxUrl: 'https://paas.example.com/browser/ext/zeokeel-browser-0.4.0.crx',
  platformUrl: 'https://paas.example.com',
}

describe('浏览器插件组策略片段（ADR-475）', () => {
  it('Windows 注册表：强制安装（扩展 ID;更新地址）并预置平台地址，Chrome 与 Edge 路径不同', () => {
    const chrome = windowsRegistry(info, 'chrome')
    expect(chrome.startsWith('Windows Registry Editor Version 5.00\r\n')).toBe(true)
    expect(chrome).toContain('[HKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Google\\Chrome\\ExtensionInstallForcelist]')
    expect(chrome).toContain(`"1"="${info.extensionId};${info.updateUrl}"`)
    expect(chrome).toContain(
      `[HKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Google\\Chrome\\3rdparty\\extensions\\${info.extensionId}\\policy]`,
    )
    expect(chrome).toContain('"platformUrl"="https://paas.example.com"')
    const edge = windowsRegistry(info, 'edge')
    expect(edge).toContain('SOFTWARE\\Policies\\Microsoft\\Edge\\ExtensionInstallForcelist')
    expect(edge).toContain(`Microsoft\\Edge\\3rdparty\\extensions\\${info.extensionId}\\policy`)
  })

  it('ExtensionSettings：强制安装、固定到工具栏；Linux 策略文件含强制安装与托管配置', () => {
    expect(JSON.parse(extensionSettingsJson(info))).toEqual({
      [info.extensionId as string]: {
        installation_mode: 'force_installed',
        update_url: info.updateUrl,
        toolbar_pin: 'force_pinned',
      },
    })
    const linux = JSON.parse(linuxPolicyJson(info))
    expect(linux.ExtensionInstallForcelist).toEqual([`${info.extensionId};${info.updateUrl}`])
    expect(linux['3rdparty'].extensions[info.extensionId as string]).toEqual({ platformUrl: info.platformUrl })
    expect(JSON.parse(managedConfigJson(info))).toEqual({ platformUrl: info.platformUrl })
  })

  it('下载文件：文件名带品牌标识；未配置签名私钥时不提供策略片段', () => {
    const files = deployFiles(info)
    expect(files.map((f) => f.key)).toEqual(['chromeReg', 'edgeReg', 'linuxJson', 'settingsJson', 'managedJson'])
    for (const f of files) expect(f.name.startsWith(`${brandIds.id}-`)).toBe(true)
    expect(files[0]?.name.endsWith('.reg')).toBe(true)
    expect(deployFiles({ available: false, version: '0.4.0', platformUrl: '', reason: '未配置' })).toEqual([])
  })
})
