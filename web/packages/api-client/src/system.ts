// 平台系统用户（规格第 7 章：流程、自动化以它的身份执行；与后端 contract.SystemUserID 相同）。

/** 平台系统用户 ID。 */
export const SYSTEM_USER_ID = '00000000-0000-7000-8000-000000000001'

/** initiatorName：审批发起人的显示名；流程自动发起（发起人为系统用户）时显示 systemLabel。 */
export function initiatorName(
  id: string | null | undefined,
  nameOf: (id: string | null | undefined) => string,
  systemLabel: string,
): string {
  return id === SYSTEM_USER_ID ? systemLabel : nameOf(id)
}
