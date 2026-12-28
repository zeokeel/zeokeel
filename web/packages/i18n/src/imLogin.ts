import type { Widen } from './widen.ts'

// 企业微信 / 钉钉 / 飞书登录与登录失败提示（规格第 9.2.5、12.6 节，ADR-083）。
export const imLoginZhCN = {
  imLogin: {
    scan: { wecom: '企业微信扫码登录', dingtalk: '钉钉扫码登录', feishu: '飞书扫码登录' },
    mobile: { wecom: '企业微信登录', dingtalk: '钉钉登录', feishu: '飞书登录' },
    redirecting: '正在通过{{name}}登录…',
    kinds: { wecom: '企业微信', dingtalk: '钉钉', feishu: '飞书' },
    errors: {
      im_failed: '没有登录成功，请重新扫码，或改用账号密码登录',
      oidc_failed: '单点登录没有成功，请重试，或改用账号密码登录',
      not_allowed: '这个账号还不能登录本系统，请联系管理员开通',
      idp_unavailable: '暂时连不上公司统一登录，请稍后重试，或请管理员检查身份源的地址与证书',
      access_denied: '已取消登录授权',
      generic: '登录没有成功，请重试',
    },
  },
}

export const imLoginEnUS: Widen<typeof imLoginZhCN> = {
  imLogin: {
    scan: { wecom: 'Sign in with WeCom', dingtalk: 'Sign in with DingTalk', feishu: 'Sign in with Feishu' },
    mobile: { wecom: 'Sign in with WeCom', dingtalk: 'Sign in with DingTalk', feishu: 'Sign in with Feishu' },
    redirecting: 'Signing in with {{name}}…',
    kinds: { wecom: 'WeCom', dingtalk: 'DingTalk', feishu: 'Feishu' },
    errors: {
      im_failed: 'Sign-in did not complete. Scan again or use your password.',
      oidc_failed: 'Single sign-on did not complete. Try again or use your password.',
      not_allowed: 'This account cannot sign in yet. Ask your administrator for access.',
      idp_unavailable:
        'Company sign-in cannot be reached right now. Try again later, or ask your administrator to check the identity provider address and certificate.',
      access_denied: 'Sign-in was cancelled.',
      generic: 'Sign-in did not complete. Please try again.',
    },
  },
}
