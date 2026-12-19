// "浏览器" 页 "企业统一部署" 卡片文案（第 21.10.1 节，ADR-475）。由 i18n.lazy.ts 合并。

export const browserDeployZhCN = {
  browserDeploy: {
    title: '企业统一部署（组策略）',
    intro:
      '用 Chrome / Edge 的组策略给员工电脑统一安装插件并预置平台地址：员工不用下载安装包，打开浏览器后插件自动安装，在插件里点「打开平台连接页面」确认一次即可连接。',
    unavailable: '暂未提供签名安装包',
    unavailableHint:
      '在部署环境中用 go run ./tools/extcrx -genkey <文件> 生成签名私钥（妥善保管，不要提交到代码仓库；换私钥会改变扩展 ID），配置 browser.extension_key_file（或环境变量）指向该文件后重启平台。',
    extensionId: '扩展 ID',
    version: '插件版本',
    updateUrl: '更新地址（update.xml）',
    crx: '签名安装包',
    crxDownload: '下载 .crx',
    platformUrl: '预置的平台地址',
    copy: '复制',
    copied: '已复制',
    downloadsTitle: '策略片段',
    chromeReg: 'Chrome 注册表（.reg）',
    edgeReg: 'Edge 注册表（.reg）',
    linuxJson: 'Linux 策略文件',
    settingsJson: 'ExtensionSettings（JSON）',
    managedJson: '托管配置（JSON）',
    steps:
      '1. 下载对应浏览器的策略片段；2. Windows 在组策略管理或 Intune 中下发（也可在单台电脑上双击 .reg 导入），Linux 把策略文件放到 /etc/opt/chrome/policies/managed/（Edge 为 /etc/opt/edge/policies/managed/）；3. 员工重启浏览器后插件自动安装，工具栏图标已固定。',
    note: 'Windows 与 macOS 只对加入域或由 MDM 管理的电脑生效；注册表片段占用强制安装列表的序号 "1"，已有其他强制安装的扩展时请改成未用的序号。连接时员工仍需在插件里确认（ADR-191）。',
  },
}

export const browserDeployEnUS = {
  browserDeploy: {
    title: 'Enterprise deployment (group policy)',
    intro:
      'Install the extension on employee computers with Chrome / Edge group policy and preset the platform address. Employees do not download anything: the extension installs itself and they confirm the connection once with "Open platform connect page".',
    unavailable: 'Signed package not available',
    unavailableHint:
      'Generate a signing key with go run ./tools/extcrx -genkey <file> (keep it safe and out of the repository; a new key changes the extension ID), point browser.extension_key_file (or its environment variable) to it and restart the platform.',
    extensionId: 'Extension ID',
    version: 'Extension version',
    updateUrl: 'Update URL (update.xml)',
    crx: 'Signed package',
    crxDownload: 'Download .crx',
    platformUrl: 'Preset platform address',
    copy: 'Copy',
    copied: 'Copied',
    downloadsTitle: 'Policy snippets',
    chromeReg: 'Chrome registry (.reg)',
    edgeReg: 'Edge registry (.reg)',
    linuxJson: 'Linux policy file',
    settingsJson: 'ExtensionSettings (JSON)',
    managedJson: 'Managed configuration (JSON)',
    steps:
      '1. Download the snippet for your browser; 2. On Windows deploy it with Group Policy Management or Intune (or double-click the .reg on a single computer); on Linux copy the policy file to /etc/opt/chrome/policies/managed/ (Edge: /etc/opt/edge/policies/managed/); 3. After restarting the browser the extension installs and is pinned to the toolbar.',
    note: 'On Windows and macOS this only works on domain-joined or MDM-managed computers. The registry snippet uses index "1" of the force-install list; change it if other extensions are already force-installed. Employees still confirm the connection in the extension (ADR-191).',
  },
}
