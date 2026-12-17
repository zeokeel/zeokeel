// 确认卡参数的业务化显示（第 12.4 节、ADR-217、ADR-263）：逻辑在 @zeokeel/renderer 的 confirmParams，控制台与移动端共用。
export {
  objectOfCapability,
  type ParamLookups,
  type ParamRow,
  paramRows,
  plainParam as plain,
  roleCapabilityApp,
} from '@zeokeel/renderer'
