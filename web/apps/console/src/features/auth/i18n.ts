// 登录页品牌区与表单区文案（平台级，不含任何应用信息，第 12.12.1 节）。
// 品牌区的标语来自品牌目录 brand/i18n/*.json（@zeokeel/i18n 的 brandCopy）。
import { brandCopy } from '@zeokeel/i18n'

export const messages = {
  'zh-CN': {
    loginPage: {
      heroTitle: brandCopy['zh-CN'].tagline,
      heroSubtitle: brandCopy['zh-CN'].subTagline,
      point1: '贴合企业现有的流程，不用让流程去迁就软件',
      point2: '测试版与正式版分离，放心试用',
      point3: '私有化部署，数据留在企业内部',
      welcome: '欢迎回来',
      hint: '使用企业账号登录',
      success: '登录成功，正在进入…',
      copyright: '© {{year}} {{product}}',
    },
  },
  'en-US': {
    loginPage: {
      heroTitle: brandCopy['en-US'].tagline,
      heroSubtitle: brandCopy['en-US'].subTagline,
      point1: 'Fits the processes you already have, instead of bending them to software',
      point2: 'Separate test and production versions',
      point3: 'Self-hosted: your data stays in-house',
      welcome: 'Welcome back',
      hint: 'Sign in with your company account',
      success: 'Signed in. Opening…',
      copyright: '© {{year}} {{product}}',
    },
  },
}
