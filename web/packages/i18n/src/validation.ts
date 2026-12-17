import type { Widen } from './widen.ts'

// 表单校验（ajv 关键字）错误文案（规格第 12.7 节）。字段名由表单外壳显示，这里只描述问题。
export const validationZhCN = {
  validation: {
    required: '必填',
    type: '类型不正确',
    pattern: '格式不正确',
    format: '格式不正确',
    formats: {
      email: '邮箱格式不正确',
      uri: '网址格式不正确',
      date: '日期格式不正确',
      'date-time': '日期时间格式不正确',
      time: '时间格式不正确',
      uuid: '标识格式不正确',
    },
    minLength: '至少 {{limit}} 个字符',
    maxLength: '最多 {{limit}} 个字符',
    minimum: '不能小于 {{limit}}',
    maximum: '不能大于 {{limit}}',
    exclusiveMinimum: '必须大于 {{limit}}',
    exclusiveMaximum: '必须小于 {{limit}}',
    multipleOf: '必须是 {{limit}} 的倍数',
    minItems: '至少选择 {{limit}} 项',
    maxItems: '最多选择 {{limit}} 项',
    uniqueItems: '不能有重复项',
    enum: '不是允许的选项',
    const: '不是允许的值',
    additionalProperties: '包含不允许的字段',
    invalid: '值不正确',
  },
}

export const validationEnUS: Widen<typeof validationZhCN> = {
  validation: {
    required: 'Required',
    type: 'Invalid type',
    pattern: 'Invalid format',
    format: 'Invalid format',
    formats: {
      email: 'Invalid email address',
      uri: 'Invalid URL',
      date: 'Invalid date',
      'date-time': 'Invalid date and time',
      time: 'Invalid time',
      uuid: 'Invalid identifier',
    },
    minLength: 'At least {{limit}} characters',
    maxLength: 'At most {{limit}} characters',
    minimum: 'Must be at least {{limit}}',
    maximum: 'Must be at most {{limit}}',
    exclusiveMinimum: 'Must be greater than {{limit}}',
    exclusiveMaximum: 'Must be less than {{limit}}',
    multipleOf: 'Must be a multiple of {{limit}}',
    minItems: 'Select at least {{limit}} items',
    maxItems: 'Select at most {{limit}} items',
    uniqueItems: 'Items must be unique',
    enum: 'Not an allowed option',
    const: 'Not an allowed value',
    additionalProperties: 'Contains fields that are not allowed',
    invalid: 'Invalid value',
  },
}
