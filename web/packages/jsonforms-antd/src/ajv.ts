// 表单客户端校验：ajv/dist/2020 + ajv-formats（规格第 12.3.3 节、第 5.5.2 节）。
import Ajv2020 from 'ajv/dist/2020.js'
import addFormats from 'ajv-formats'

/** 只断言第 5.5.2 节列出的格式（与后端 AssertFormat() 一致）。 */
export const ASSERTED_FORMATS = ['date', 'date-time', 'time', 'uuid', 'email', 'uri'] as const

/** 平台的 time 语义：HH:MM:SS，不带时区与小数秒（第 5.5.4 节；后端 internal/jsonfmt 相同）。 */
export const PLATFORM_TIME = /^([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]$/

export type Ajv = InstanceType<typeof Ajv2020>

/**
 * createAjv 创建 JSON Forms 使用的 ajv 实例：2020-12 方言、收集全部错误、verbose（JSON Forms 依赖 parentSchema 映射错误），
 * 允许 x-zeokeel-* 等未知关键字（strict: false）。
 */
export function createAjv(): Ajv {
  const ajv = new Ajv2020({ allErrors: true, verbose: true, strict: false, addUsedSchema: false })
  addFormats(
    ajv,
    ASSERTED_FORMATS.filter((f) => f !== 'time'),
  )
  ajv.addFormat('time', PLATFORM_TIME)
  return ajv
}
