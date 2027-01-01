// 界面文案（规格第 12.7 节）。DSL 中的显示名不在这里，来自 metadata.titles / title。
// 按区域拆分：core（本文件）、pages.ts（平台页面）、render.ts（渲染器与表单）、analytics.ts（仪表盘与保存的视图）、assistant.ts（AI 配置助手）、mobile.ts（移动端 H5）。

import { analyticsEnUS, analyticsZhCN } from './analytics.ts'
import { approvalFlowEnUS, approvalFlowZhCN } from './approvalFlow.ts'
import { approvalOpsEnUS, approvalOpsZhCN } from './approvalOps.ts'
import { assistantEnUS, assistantZhCN } from './assistant.ts'
import { assistantFilePreviewEnUS, assistantFilePreviewZhCN } from './assistantFilePreview.ts'
import { assistantFilesEnUS, assistantFilesZhCN } from './assistantFiles.ts'
import { assistantFileToolsEnUS, assistantFileToolsZhCN } from './assistantFileTools.ts'
import { assistantProcessEnUS, assistantProcessZhCN } from './assistantProcess.ts'
import { assistantStepsEnUS, assistantStepsZhCN } from './assistantSteps.ts'
import { assistantStreamEnUS, assistantStreamZhCN } from './assistantStream.ts'
import { batchConfirmEnUS, batchConfirmZhCN } from './batchConfirm.ts'
import { brandCopy } from './brand.ts'
import { chatCardsEnUS, chatCardsZhCN } from './chatCards.ts'
import { designEnUS, designZhCN } from './design.ts'
import { imLoginEnUS, imLoginZhCN } from './imLogin.ts'
import { integrationEnUS, integrationZhCN } from './integration.ts'
import { linesEnUS, linesZhCN } from './lines.ts'
import { mobileEnUS, mobileZhCN } from './mobile.ts'
import { mobileDeviceEnUS, mobileDeviceZhCN } from './mobileDevice.ts'
import { mobileMeEnUS, mobileMeZhCN } from './mobileMe.ts'
import { onboardEnUS, onboardZhCN } from './onboard.ts'
import { pagesEnUS, pagesZhCN } from './pages.ts'
import { printEnUS, printZhCN } from './print.ts'
import { recordOpsEnUS, recordOpsZhCN } from './recordOps.ts'
import { releaseEnUS, releaseZhCN } from './release.ts'
import { renderEnUS, renderZhCN } from './render.ts'
import { statesEnUS, statesZhCN } from './states.ts'
import { todoEnUS, todoZhCN } from './todo.ts'
import { toolStatusEnUS, toolStatusZhCN } from './toolStatus.ts'
import { transferEnUS, transferZhCN } from './transfer.ts'
import { validationEnUS, validationZhCN } from './validation.ts'
import { viewsM4EnUS, viewsM4ZhCN } from './viewsM4.ts'
import type { Widen } from './widen.ts'
import { workspaceTidyEnUS, workspaceTidyZhCN } from './workspaceTidy.ts'
import { worktimeEnUS, worktimeZhCN } from './worktime.ts'

const coreZhCN = {
  common: {
    yes: '是',
    no: '否',
    loading: '加载中',
    loadMore: '加载更多',
    retry: '重试',
    save: '保存',
    /** 新建类对话框的确认按钮（ADR-472）。 */
    create: '创建',
    /** 只读结果（密钥只显示一次等）对话框的关闭按钮。 */
    done: '完成',
    cancel: '取消',
    empty: '暂无数据',
    notFound: '页面不存在',
    back: '返回',
    skipToMain: '跳到主要内容',
    unknownError: '操作失败，请稍后重试',
  },
  app: {
    title: brandCopy['zh-CN'].product,
    tagline: brandCopy['zh-CN'].tagline,
    subTagline: brandCopy['zh-CN'].subTagline,
    home: '首页',
    myApps: '我的应用',
    admin: '平台管理',
    appAdmin: '应用管理',
    approvals: '我的待办',
    me: '个人设置',
    logout: '退出登录',
    migrating: '应用正在迁移，部分功能可能暂时不可用',
    noApps: '还没有可用的应用',
    noPages: '这个应用还没有你可以访问的页面',
    noPagesHint: '如需使用，请联系应用管理员为你分配角色。',
  },
  login: {
    title: '登录',
    username: '用户名',
    password: '密码',
    submit: '登录',
    mfaTitle: '两步验证',
    mfaCode: '验证码',
    mfaSubmit: '验证',
    failed: '用户名或密码错误',
    sso: '其他登录方式',
    account: '账号类型',
    localAccount: '平台账号',
    directoryAccount: '使用 {{name}} 账号登录',
    adminLogin: '平台管理员登录',
    adminHint: '账号密码登录已关闭，这里仅供平台管理员使用',
    adminBack: '返回其他登录方式',
  },
  confirm: {
    title: '确认操作',
    capability: '操作',
    app: '所属应用',
    client: '发起方',
    risk: '风险',
    riskWithLevel: '风险：{{level}}',
    params: '参数',
    preview: '预览',
    summary: '影响',
    details: '技术详情',
    internalParams: '内部参数',
    record: '记录',
    expiresIn: '剩余 {{time}}',
    approve: '确认执行',
    reject: '拒绝',
    reauthHint: '此操作风险极高，请先重新验证身份',
    reauth: '重新验证',
    reauthWith: '通过{{name}}重新验证',
    reauthOr: '或使用密码',
    reauthFailed: '重新验证没有成功，请重试。如果换了账号登录，请用当前账号验证',
    reauthNoAuthTime:
      '公司统一登录没有返回登录时间（auth_time），无法确认你刚刚重新登录过。请改用通行密钥验证，或请管理员让身份源在 ID Token 中返回 auth_time',
    reauthUnavailable: '暂时连不上公司统一登录，请稍后重试，或请管理员检查身份源的地址与证书',
    reauthPasskey: '用通行密钥验证',
    status: {
      pending: '等待确认',
      approved: '正在执行',
      executed: '已执行',
      rejected: '已拒绝',
      expired: '已过期',
      failed: '执行失败',
    },
    riskLevel: {
      low: '低',
      medium: '中',
      high: '高',
      critical: '极高',
    },
  },
  consent: {
    title: '授权访问',
    client: '客户端',
    clientDomain: '客户端域名',
    redirectHost: '回调地址',
    scopes: '申请的权限',
    resource: '访问的资源',
    localhostWarning: '该客户端运行在本机，无法验证其发布者',
    approve: '允许',
    deny: '拒绝',
  },
  dsl: {
    title: 'DSL 编辑器',
    save: '保存草稿',
    validate: '校验',
    saved: '草稿已保存',
    valid: '校验通过',
  },
  object: {
    list: '列表',
    detail: '详情',
    truncated: '内容已截断',
  },
  // 统一错误显示（第 12.10.6 节、ADR-041；@zeokeel/api-client 的 describeError 归类）
  error: {
    defect: '平台内部错误，已记录，编号 {{ref}}',
    defectNoRef: '平台内部错误，已记录',
    copyRef: '复制编号',
    copiedRef: '已复制',
    copyRefFailed: '复制失败',
    technicalDetails: '技术详情',
  },
} as const

export const zhCN = {
  ...coreZhCN,
  ...pagesZhCN,
  ...renderZhCN,
  ...transferZhCN,
  ...linesZhCN,
  ...approvalFlowZhCN,
  ...approvalOpsZhCN,
  ...validationZhCN,
  ...analyticsZhCN,
  ...chatCardsZhCN,
  ...batchConfirmZhCN,
  ...toolStatusZhCN,
  ...assistantFilesZhCN,
  ...workspaceTidyZhCN,
  ...assistantFilePreviewZhCN,
  ...assistantFileToolsZhCN,
  ...assistantStepsZhCN,
  ...assistantProcessZhCN,
  ...assistantStreamZhCN,
  ...assistantZhCN,
  ...mobileZhCN,
  ...designZhCN,
  ...viewsM4ZhCN,
  ...printZhCN,
  ...imLoginZhCN,
  ...integrationZhCN,
  ...mobileDeviceZhCN,
  ...mobileMeZhCN,
  ...releaseZhCN,
  ...todoZhCN,
  ...worktimeZhCN,
  ...recordOpsZhCN,
  ...statesZhCN,
  ...onboardZhCN,
}
export type Messages = Widen<typeof zhCN>

const coreEnUS: Widen<typeof coreZhCN> = {
  common: {
    yes: 'Yes',
    no: 'No',
    loading: 'Loading',
    loadMore: 'Load more',
    retry: 'Retry',
    save: 'Save',
    create: 'Create',
    done: 'Done',
    cancel: 'Cancel',
    empty: 'No data',
    notFound: 'Page not found',
    back: 'Back',
    skipToMain: 'Skip to main content',
    unknownError: 'Something went wrong. Please try again later',
  },
  app: {
    title: brandCopy['en-US'].product,
    tagline: brandCopy['en-US'].tagline,
    subTagline: brandCopy['en-US'].subTagline,
    home: 'Home',
    myApps: 'My apps',
    admin: 'Administration',
    appAdmin: 'App settings',
    approvals: 'My to-dos',
    me: 'My settings',
    logout: 'Sign out',
    migrating: 'This app is being migrated; some features may be temporarily unavailable',
    noApps: 'No apps available yet',
    noPages: 'This app has no pages you can access yet',
    noPagesHint: 'Ask the app admin to assign you a role.',
  },
  login: {
    title: 'Sign in',
    username: 'Username',
    password: 'Password',
    submit: 'Sign in',
    mfaTitle: 'Two-step verification',
    mfaCode: 'Verification code',
    mfaSubmit: 'Verify',
    failed: 'Incorrect username or password',
    sso: 'Other sign-in options',
    account: 'Account type',
    localAccount: 'Platform account',
    directoryAccount: 'Sign in with your {{name}} account',
    adminLogin: 'Platform admin sign-in',
    adminHint: 'Password sign-in is turned off. This form is for platform admins only.',
    adminBack: 'Back to other sign-in options',
  },
  confirm: {
    title: 'Confirm operation',
    capability: 'Operation',
    app: 'App',
    client: 'Requested by',
    risk: 'Risk',
    riskWithLevel: 'Risk: {{level}}',
    params: 'Parameters',
    preview: 'Preview',
    summary: 'Impact',
    details: 'Technical details',
    internalParams: 'Internal parameters',
    record: 'Record',
    expiresIn: '{{time}} left',
    approve: 'Confirm',
    reject: 'Reject',
    reauthHint: 'This operation is critical. Please verify your identity first',
    reauth: 'Verify identity',
    reauthWith: 'Verify with {{name}}',
    reauthOr: 'Or use your password',
    reauthFailed: 'Verification did not succeed. Please try again with the account you are signed in with',
    reauthNoAuthTime:
      'Your company sign-in did not return the login time (auth_time), so a fresh sign-in cannot be confirmed. Use a passkey instead, or ask your administrator to have the identity provider include auth_time in the ID token',
    reauthUnavailable:
      'Your company sign-in cannot be reached right now. Try again later, or ask your administrator to check the identity provider address and certificate',
    reauthPasskey: 'Verify with a passkey',
    status: {
      pending: 'Waiting for confirmation',
      approved: 'Executing',
      executed: 'Executed',
      rejected: 'Rejected',
      expired: 'Expired',
      failed: 'Failed',
    },
    riskLevel: {
      low: 'Low',
      medium: 'Medium',
      high: 'High',
      critical: 'Critical',
    },
  },
  consent: {
    title: 'Authorize access',
    client: 'Client',
    clientDomain: 'Client domain',
    redirectHost: 'Redirect host',
    scopes: 'Requested permissions',
    resource: 'Resource',
    localhostWarning: 'This client runs on your computer; its publisher cannot be verified',
    approve: 'Allow',
    deny: 'Deny',
  },
  dsl: {
    title: 'DSL editor',
    save: 'Save draft',
    validate: 'Validate',
    saved: 'Draft saved',
    valid: 'Validation passed',
  },
  object: {
    list: 'List',
    detail: 'Details',
    truncated: 'Content truncated',
  },
  error: {
    defect: 'Internal platform error (logged, reference {{ref}})',
    defectNoRef: 'Internal platform error (logged)',
    copyRef: 'Copy reference',
    copiedRef: 'Copied',
    copyRefFailed: 'Copy failed',
    technicalDetails: 'Technical details',
  },
}

export const enUS: Messages = {
  ...coreEnUS,
  ...pagesEnUS,
  ...renderEnUS,
  ...transferEnUS,
  ...linesEnUS,
  ...approvalFlowEnUS,
  ...approvalOpsEnUS,
  ...validationEnUS,
  ...analyticsEnUS,
  ...chatCardsEnUS,
  ...batchConfirmEnUS,
  ...toolStatusEnUS,
  ...assistantFilesEnUS,
  ...workspaceTidyEnUS,
  ...assistantFilePreviewEnUS,
  ...assistantFileToolsEnUS,
  ...assistantStepsEnUS,
  ...assistantProcessEnUS,
  ...assistantStreamEnUS,
  ...assistantEnUS,
  ...mobileEnUS,
  ...designEnUS,
  ...viewsM4EnUS,
  ...printEnUS,
  ...imLoginEnUS,
  ...integrationEnUS,
  ...mobileDeviceEnUS,
  ...mobileMeEnUS,
  ...releaseEnUS,
  ...todoEnUS,
  ...worktimeEnUS,
  ...recordOpsEnUS,
  ...statesEnUS,
  ...onboardEnUS,
}
