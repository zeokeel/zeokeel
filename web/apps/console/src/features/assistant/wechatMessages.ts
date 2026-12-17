// 微信 ClawBot（第 21.12.5 节，ADR-303～306；推送范围 ADR-429）员工侧文案：助理设置抽屉 "在微信里使用助理"。由 i18n.lazy.ts 合并。

export const wechatZhCN = {
  assistantWechat: {
    title: '在微信里使用助理',
    intro: '绑定后，直接在微信里给助理发消息，助理就在微信里回你；需要你确认的事和定时任务的结果也能发到微信。',
    safety: '在微信里收到待确认的事时，直接回复"同意"或"取消"就行；内容较多时可以点链接回平台看全文。',
    bind: '绑定微信',
    rebind: '重新绑定',
    unbind: '解除绑定',
    unbindConfirm: '解除后，在微信里发的消息不再转给助理。确定解除？',
    unbound: '已解除微信绑定',
    bound: '已绑定微信',
    boundAt: '{{time}} 绑定',
    lastActive: '最近收到消息：{{time}}',
    notify: '在微信里提醒我',
    notifyHint: '需要你确认的事和定时任务的结果也发到微信。在网页或手机上发起的对话不会发到微信，回平台查看即可。',
    paused: '管理员已暂停微信助理，暂时收不到微信消息。',
    notEnabled: '管理员还没有开启微信助理。开启后，可以在这里扫码绑定微信，在微信里和助理对话、接收提醒。',
    problem: {
      qr_expired: '上次的二维码已过期，请重新获取。',
      bound_elsewhere: '这个微信已经绑定过助理。请在微信里删除原来的助理后再试。',
      session_expired: '微信连接已失效，请重新绑定。',
      need_message: '提醒发不出去：请先在微信里给助理发一条消息（微信要求 24 小时内有过对话）。',
      connection: '最近连接微信不太顺利，会自动重试。',
    },
    dialogTitle: '用微信扫码绑定',
    scanWait: '用微信扫一扫，然后在手机上确认',
    scanDone: '已扫码，请在手机上确认',
    scanVerify: '请按手机微信上的提示完成验证',
    qrExpires: '二维码 5 分钟内有效，过期会自动刷新',
    cancel: '取消',
    success: '绑定好了，在微信里给助理发一条消息试试',
    tryIt: '在微信里找到刚绑定的助理，发一句 "你好" 试试。',
    loadFailed: '读取微信绑定失败',
  },
}

export const wechatEnUS = {
  assistantWechat: {
    title: 'Use your assistant in WeChat',
    intro:
      'After binding, message your assistant directly in WeChat and it replies there. Things that need your confirmation and scheduled task results can also be sent to WeChat.',
    safety:
      'When something needs your confirmation in WeChat, just reply "同意" (agree) or "取消" (cancel). For long content, open the link to read it on the platform.',
    bind: 'Bind WeChat',
    rebind: 'Bind again',
    unbind: 'Unbind',
    unbindConfirm: 'After unbinding, messages you send in WeChat no longer reach your assistant. Unbind?',
    unbound: 'WeChat unbound',
    bound: 'WeChat bound',
    boundAt: 'Bound {{time}}',
    lastActive: 'Last message: {{time}}',
    notify: 'Remind me in WeChat',
    notifyHint:
      'Also send things that need your confirmation and scheduled task results to WeChat. Conversations started on the web or phone are not sent to WeChat; check them on the platform.',
    paused: 'Your administrator has paused WeChat for assistants; WeChat messages are not received for now.',
    notEnabled:
      'Your administrator has not turned on WeChat for assistants yet. Once it is on, scan a QR code here to chat with your assistant and get reminders in WeChat.',
    problem: {
      qr_expired: 'The last QR code expired. Please get a new one.',
      bound_elsewhere: 'This WeChat account is already bound. Remove the old assistant in WeChat and try again.',
      session_expired: 'The WeChat connection expired. Please bind again.',
      need_message:
        'Reminders cannot be delivered: send your assistant a message in WeChat first (WeChat requires a conversation within 24 hours).',
      connection: 'Connecting to WeChat has been unreliable recently; it will retry automatically.',
    },
    dialogTitle: 'Scan with WeChat to bind',
    scanWait: 'Scan with WeChat, then confirm on your phone',
    scanDone: 'Scanned. Please confirm on your phone',
    scanVerify: 'Follow the prompt in WeChat on your phone to verify',
    qrExpires: 'The QR code is valid for 5 minutes and refreshes automatically',
    cancel: 'Cancel',
    success: 'Bound. Try sending your assistant a message in WeChat',
    tryIt: 'Find the assistant you just bound in WeChat and say “hello”.',
    loadFailed: 'Failed to load WeChat binding',
  },
}
