// 企业机器人的网页嵌入与微信服务号渠道（第 23.6.3.2 节，ADR-409～411）。管理员界面。
export const messages = {
  'zh-CN': {
    botEmbed: {
      noKey: '启用并保存后，会生成专属的访问链接和嵌入代码。',
      loadFailed: '读取嵌入信息失败，请刷新页面重试。',
      channelOff: '网页渠道还没启用：访客打开链接会看到"暂时停用"。打开开关并保存后即可使用。',
      botOff: '机器人还没启用：访客打开链接会看到"暂时停用"。',
      link: '访问链接',
      copyLink: '复制链接',
      preview: '预览',
      code: '嵌入代码（iframe）',
      copyCode: '复制代码',
      codeHint: '把这段代码交给网站管理员，放到网页里需要显示对话窗口的位置；高度可按页面调整。',
      visitorNote: '访客不需要登录，打开即可提问；每位访客每分钟最多提问 10 次。对话记录在"对话记录"页签里查看。',
      reset: '重置访问密钥',
      resetTitle: '重置访问密钥？',
      resetConfirm: '重置后，旧链接和已经放到网站上的嵌入代码会立即失效，需要换成新的。',
      resetOk: '重置',
      cancel: '取消',
      resetDone: '已生成新的访问链接，记得更新网站上的嵌入代码',
      previewTitle: '预览：{{name}}',
      previewHint: '与访客看到的完全一样；在这里提问会计入对话记录。',
      mobile: '手机',
      desktop: '电脑',
      copied: '已复制',
      copyFailed: '浏览器不允许自动复制，请手动选中后复制',
      copyFailedShort: '请手动复制',
      mp: {
        loadFailed: '读取服务号信息失败，请刷新页面重试。',
        publicTitle: '需要公网可访问的地址',
        publicText:
          '微信服务器要能从外网访问下面的服务器地址（只支持 80 或 443 端口），服务号才能收到消息。纯内网部署的平台无法使用这个渠道。',
        status: '连通状态',
        state: {
          off: '未启用',
          unreachable: '未连通',
          waiting: '等待微信验证',
          connected: '已连通',
          error: '出错',
        },
        hint: {
          off: '填好令牌后保存，再到公众平台提交服务器配置。',
          waiting: '在公众平台「服务器配置」点"提交"后，微信会来验证这个地址，验证通过就会变为"已连通"。',
          connected: '已收到微信服务器的请求，关注服务号的人可以直接提问。',
        },
        errorUnknown: '出错了，原因未知：请检查令牌和密钥是否与公众平台一致。',
        unreachableHelp:
          '请让运维为平台配置一个公网可以访问的域名（server.public_url），或在公网入口做反向代理到平台。',
        url: '服务器地址（URL）',
        urlHint: '复制这个地址，填到公众平台「设置与开发 → 基本配置 → 服务器配置」的 URL。',
        copy: '复制',
        terms: {
          token: { title: '令牌（Token）', text: '自己设定 3–32 位英文字母或数字，在这里和公众平台填写同一个。' },
          aesKey: {
            title: '消息加解密密钥（EncodingAESKey）',
            text: '在公众平台点"随机生成"得到 43 位密钥，复制到这里。选明文模式时可以不填。',
          },
          mode: { title: '消息加解密方式', text: '推荐"安全模式"；明文模式、兼容模式也都支持。' },
          ip: {
            title: 'IP 白名单',
            text: '把平台服务器访问外网的出口 IP 加到公众平台「基本配置 → IP 白名单」，否则答案发不出去。',
          },
        },
      },
    },
  },
  'en-US': {
    botEmbed: {
      noKey: 'A dedicated link and embed code are generated after you turn this on and save.',
      loadFailed: 'Could not load the embed details. Refresh the page and try again.',
      channelOff:
        'The web channel is off: visitors who open the link see "temporarily unavailable". Turn it on and save to use it.',
      botOff: 'The bot is not enabled yet: visitors who open the link see "temporarily unavailable".',
      link: 'Link',
      copyLink: 'Copy link',
      preview: 'Preview',
      code: 'Embed code (iframe)',
      copyCode: 'Copy code',
      codeHint:
        'Give this code to your web administrator to place where the chat window should appear; adjust the height as needed.',
      visitorNote:
        'Visitors do not need to sign in; each visitor can ask up to 10 questions a minute. See the Conversations tab for the history.',
      reset: 'Reset access key',
      resetTitle: 'Reset the access key?',
      resetConfirm:
        'The old link and any embed code already on websites stop working immediately and must be replaced.',
      resetOk: 'Reset',
      cancel: 'Cancel',
      resetDone: 'A new link was generated. Remember to update the embed code on your website.',
      previewTitle: 'Preview: {{name}}',
      previewHint: 'Exactly what visitors see; questions asked here appear in the conversation history.',
      mobile: 'Phone',
      desktop: 'Desktop',
      copied: 'Copied',
      copyFailed: 'The browser blocked copying. Select the text and copy it manually.',
      copyFailedShort: 'Copy manually',
      mp: {
        loadFailed: 'Could not load the WeChat account details. Refresh the page and try again.',
        publicTitle: 'Requires an address reachable from the internet',
        publicText:
          'WeChat servers must be able to reach the server address below from the internet (port 80 or 443 only). Platforms deployed only on an internal network cannot use this channel.',
        status: 'Connection',
        state: {
          off: 'Off',
          unreachable: 'Not reachable',
          waiting: 'Waiting for WeChat',
          connected: 'Connected',
          error: 'Error',
        },
        hint: {
          off: 'Save the token here, then submit the server configuration on the WeChat Official Accounts Platform.',
          waiting:
            'After you click "Submit" in the server configuration, WeChat verifies this address and the status changes to "Connected".',
          connected: 'Requests from WeChat are arriving; followers can ask questions directly.',
        },
        errorUnknown: 'Something went wrong. Check that the token and key match the WeChat platform.',
        unreachableHelp:
          'Ask your operations team to give the platform a public domain name (server.public_url), or reverse-proxy a public entry point to the platform.',
        url: 'Server address (URL)',
        urlHint:
          'Copy this address into Settings & Development → Basic configuration → Server configuration → URL on the WeChat platform.',
        copy: 'Copy',
        terms: {
          token: {
            title: 'Token',
            text: 'Choose 3–32 letters or digits and enter the same value here and on the WeChat platform.',
          },
          aesKey: {
            title: 'EncodingAESKey',
            text: 'Click "Randomly generate" on the WeChat platform to get a 43-character key and paste it here. Not needed in plaintext mode.',
          },
          mode: {
            title: 'Encryption mode',
            text: 'Safe mode is recommended; plaintext and compatible modes also work.',
          },
          ip: {
            title: 'IP allowlist',
            text: "Add your server's outbound IP to Basic configuration → IP allowlist on the WeChat platform, otherwise answers cannot be sent.",
          },
        },
      },
    },
  },
}
