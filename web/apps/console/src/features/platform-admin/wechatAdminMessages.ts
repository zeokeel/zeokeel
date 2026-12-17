// 「微信 ClawBot」卡片（/admin/assistant，第 21.12.5 节，ADR-306）的文案；由 i18n.lazy.ts 合并。

export const wechatAdminZhCN = {
  wechatChannel: {
    title: '微信 ClawBot',
    desc: '员工在「连接器」页扫码，把自己的助理绑定到微信，在微信里对话、接收提醒，并可以直接回复"同意"完成确认。',
    enable: '允许员工在微信里使用助理',
    enabled: '已开启',
    disabled: '未开启',
    disableHint: '关闭后所有人的微信收发立即停止，绑定保留，重新开启即恢复。',
    statActive: '已绑定',
    statPending: '正在扫码',
    statProblem: '连接异常',
    requirement:
      '前提：服务器能访问腾讯的 ilinkai.weixin.qq.com（只需要出网，不需要公网地址）。完全不能出网的部署无法使用。',
    unavailable: '当前服务没有可用的出站网络客户端，开启后员工也无法绑定。',
    advanced: '高级：接口地址',
    baseUrl: '接口地址',
    baseUrlHint: '留空使用腾讯官方地址；只有经企业中转代理访问时才需要修改。',
    save: '保存',
    saved: '已保存',
  },
}

export const wechatAdminEnUS = {
  wechatChannel: {
    title: 'WeChat ClawBot',
    desc: 'Employees scan a QR code on the Connectors page to bind their own assistant to WeChat, then chat, get reminders and approve confirmations by replying there.',
    enable: 'Allow employees to use their assistant in WeChat',
    enabled: 'On',
    disabled: 'Off',
    disableHint:
      'Turning it off stops WeChat messaging for everyone immediately; bindings are kept and resume when turned on again.',
    statActive: 'Bound',
    statPending: 'Scanning',
    statProblem: 'Connection issues',
    requirement:
      'Requirement: the server must reach Tencent’s ilinkai.weixin.qq.com (outbound only; no public address needed). Fully offline deployments cannot use it.',
    unavailable: 'This service has no outbound network client, so employees cannot bind even if it is on.',
    advanced: 'Advanced: API address',
    baseUrl: 'API address',
    baseUrlHint: 'Leave empty for Tencent’s official address; change it only when going through a corporate relay.',
    save: 'Save',
    saved: 'Saved',
  },
}
