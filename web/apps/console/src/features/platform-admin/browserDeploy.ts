// 浏览器插件企业统一部署（第 21.10.1 节，ADR-475）：按 platform.browser.policy.get 的 deploy 字段
// 生成给 IT 的组策略片段（Windows 注册表、Linux 策略文件、ExtensionSettings、托管配置）。
import { brandIds } from '@zeokeel/brand'

/** platform.browser.policy.get 的 deploy 字段（企业统一部署的公开信息）。 */
export interface BrowserDeployInfo {
  /** 平台已配置签名私钥，提供 update.xml 与签名包。 */
  available: boolean
  /** 不可用的原因（给管理员看）。 */
  reason?: string
  extensionId?: string
  version: string
  updateUrl?: string
  crxUrl?: string
  /** 平台地址（server.public_url），写入托管配置 platformUrl。 */
  platformUrl: string
}

export type PolicyBrowser = 'chrome' | 'edge'

const REG_ROOT: Record<PolicyBrowser, string> = {
  chrome: 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Google\\Chrome',
  edge: 'HKEY_LOCAL_MACHINE\\SOFTWARE\\Policies\\Microsoft\\Edge',
}

function forceEntry(info: BrowserDeployInfo): string {
  return `${info.extensionId};${info.updateUrl}`
}

function regString(s: string): string {
  return `"${s.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`
}

/** Windows 注册表文件：强制安装 + 托管配置 platformUrl（"1" 若已被其他扩展占用，请改成未用的序号）。 */
export function windowsRegistry(info: BrowserDeployInfo, browser: PolicyBrowser): string {
  const root = REG_ROOT[browser]
  return [
    'Windows Registry Editor Version 5.00',
    '',
    `[${root}\\ExtensionInstallForcelist]`,
    `"1"=${regString(forceEntry(info))}`,
    '',
    `[${root}\\3rdparty\\extensions\\${info.extensionId}\\policy]`,
    `"platformUrl"=${regString(info.platformUrl)}`,
    '',
  ].join('\r\n')
}

/** ExtensionSettings 策略的值（JSON）：强制安装并固定到工具栏。 */
export function extensionSettingsJson(info: BrowserDeployInfo): string {
  return `${JSON.stringify(
    {
      [info.extensionId ?? '']: {
        installation_mode: 'force_installed',
        update_url: info.updateUrl,
        toolbar_pin: 'force_pinned',
      },
    },
    null,
    2,
  )}\n`
}

/** Linux 策略文件（Chrome：/etc/opt/chrome/policies/managed/；Edge：/etc/opt/edge/policies/managed/）。 */
export function linuxPolicyJson(info: BrowserDeployInfo): string {
  return `${JSON.stringify(
    {
      ExtensionInstallForcelist: [forceEntry(info)],
      '3rdparty': { extensions: { [info.extensionId ?? '']: { platformUrl: info.platformUrl } } },
    },
    null,
    2,
  )}\n`
}

/** 托管配置（chrome.storage.managed）的内容：macOS 配置描述文件、Intune 等按此填写。 */
export function managedConfigJson(info: BrowserDeployInfo): string {
  return `${JSON.stringify({ platformUrl: info.platformUrl }, null, 2)}\n`
}

export type DeployFileKey = 'chromeReg' | 'edgeReg' | 'linuxJson' | 'settingsJson' | 'managedJson'

export interface DeployFile {
  key: DeployFileKey
  name: string
  mime: string
  content: string
}

/** 可下载的策略片段；未配置签名私钥（没有扩展 ID）时为空。 */
export function deployFiles(info: BrowserDeployInfo): DeployFile[] {
  if (!info.available || !info.extensionId || !info.updateUrl) return []
  const p = `${brandIds.id}-browser`
  const json = 'application/json;charset=utf-8'
  return [
    {
      key: 'chromeReg',
      name: `${p}-chrome.reg`,
      mime: 'text/plain;charset=utf-8',
      content: windowsRegistry(info, 'chrome'),
    },
    { key: 'edgeReg', name: `${p}-edge.reg`, mime: 'text/plain;charset=utf-8', content: windowsRegistry(info, 'edge') },
    { key: 'linuxJson', name: `${p}-policy.json`, mime: json, content: linuxPolicyJson(info) },
    { key: 'settingsJson', name: `${p}-extension-settings.json`, mime: json, content: extensionSettingsJson(info) },
    { key: 'managedJson', name: `${p}-managed.json`, mime: json, content: managedConfigJson(info) },
  ]
}
