// 测试版 / 正式版成员的纯逻辑（第 12.11.5 节，ADR-231）：邀请只列业务角色；复制成员跳过高权限角色。
import type { AppRoleItem } from '@zeokeel/api-client'
import { isHighRole } from '../app-admin/roleMembers.ts'
import type { CopyRow } from './logic.ts'

/**
 * 邀请下拉可选的角色：只列业务角色。测试版的负责人 / 开发者来自正式版（隐式），后端也拒绝；
 * 正式版的内置角色在 "角色与成员" 页经影响说明与确认单独授予。
 */
export function invitableRoles(roles: readonly AppRoleItem[], _env: 'test' | 'prod'): AppRoleItem[] {
  return roles.filter((r) => !isHighRole(r))
}

/** "复制成员到正式版"：高权限角色（内置角色）的行默认跳过，返回可复制的行与跳过数。 */
export function splitHighCopyRows(
  rows: readonly CopyRow[],
  roles: readonly AppRoleItem[],
): { rows: CopyRow[]; skipped: number } {
  const high = new Set(roles.filter(isHighRole).flatMap((r) => [r.name, r.id]))
  const out = rows.filter((r) => !high.has(r.role))
  return { rows: out, skipped: rows.length - out.length }
}
