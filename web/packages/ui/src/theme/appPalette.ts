/**
 * 应用图标缺省配色的调色板（ADR-289）：没有设置主色与 Logo 的应用按名称从这里取色。
 * 每色与白字对比度 ≥ 4.5:1（components/appColor.test 校验），明暗主题共用。
 */
export const APP_COLOR_PALETTE = [
  '#3358D4', // 蓝
  '#0F7B6C', // 青绿
  '#2E7D32', // 绿
  '#B0461A', // 橙褐
  '#C2185B', // 玫红
  '#7B3FC4', // 紫
  '#00738A', // 湖蓝
  '#4E5BA6', // 靛
] as const
