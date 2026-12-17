/** 登录表单里可被重置的字段（antd Form 实例的最小子集）。 */
export interface ResetForm {
  setFieldValue: (name: string, value: unknown) => void
}

/** 可聚焦的输入框（antd Input 的 ref 最小子集）。 */
export interface Focusable {
  focus: () => void
}

/**
 * 登录失败后清空敏感字段并把焦点放回该输入框（第八轮审计：密码错误后密码仍留在输入框里、焦点丢失）。
 * 只清密码 / 验证码，保留用户名；没有表单实例或输入框时不报错。
 */
export function resetAfterFail(form: ResetForm | undefined, field: string, input: Focusable | null | undefined): void {
  form?.setFieldValue(field, '')
  input?.focus()
}
