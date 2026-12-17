// 平台用户与权限的共享查询工厂（ADR-219）：控制台与移动端同一查询键、同一 queryFn 形状。

import { useQuery } from '@tanstack/react-query'
import {
  type ApiClient,
  EMPTY_PERMISSIONS,
  fetchMePermissions,
  type MePermissions,
  type OrgDepartment,
  type OrgTreeOutput,
  type PlatformUser,
} from '@zeokeel/api-client'
import { useApiClient } from './context.tsx'

/** platform.user.me 的查询键。 */
export const ME_KEY = ['platform.user.me'] as const

/** 当前用户（platform.user.me）；平台框架、导航过滤、个人设置与移动端共用同一查询。 */
export function useMe(opts: { enabled?: boolean; staleTime?: number } = {}) {
  const client = useApiClient()
  return useQuery({
    queryKey: ME_KEY,
    queryFn: ({ signal }) => client.call<PlatformUser>('platform.user.me', {}, { signal }),
    retry: false,
    ...(opts.enabled !== undefined ? { enabled: opts.enabled } : {}),
    ...(opts.staleTime !== undefined ? { staleTime: opts.staleTime } : {}),
  })
}

/** 组织树（含成员）：人员姓名与部门名称共用一个查询（确认页参数也用，ADR-263）。 */
export function useOrgMembers() {
  const client = useApiClient()
  return useQuery({
    queryKey: ['platform.org.tree', 'members'],
    staleTime: 300_000,
    queryFn: ({ signal }) => client.call<OrgTreeOutput>('platform.org.tree', { includeMembers: true }, { signal }),
  })
}

/** 组织树成员 → 用户 ID → 显示名（同名取第一个）。 */
export function userNameMap(departments: readonly OrgDepartment[]): Map<string, string> {
  const m = new Map<string, string>()
  for (const d of departments) for (const u of d.members ?? []) if (!m.has(u.id)) m.set(u.id, u.displayName)
  return m
}

/** 短 ID（未知用户 / 部门显示 ID 前 8 位）。 */
export const shortId = (id: string) => id.slice(0, 8)

/** lookupIds：需要按 ID 查显示名的用户（不在 known 中；去重排序，最多 200 个，platform.user.lookup 的上限）。 */
export function lookupIds(ids: readonly (string | null | undefined)[], known: ReadonlyMap<string, string>): string[] {
  return [...new Set(ids.filter((x): x is string => !!x && !known.has(x)))].sort().slice(0, 200)
}

/**
 * 用户 ID → 显示名（取自组织树成员；未知用户用 platform.user.lookup 批量取，仍未知时显示 ID 前 8 位）。
 * ids：组织树中可能没有的用户（如代审批的原审批人），组织树对任何登录用户可用（第 8.11 节）。
 */
export function useUserNames(
  ids: readonly (string | null | undefined)[] = [],
): (id: string | null | undefined) => string {
  const client = useApiClient()
  const q = useOrgMembers()
  const map = q.data ? userNameMap(q.data.departments) : undefined
  const missing = [...new Set(ids.filter((x): x is string => !!x && !map?.has(x)))].sort().slice(0, 200)
  const lk = useQuery({
    queryKey: ['platform.user.lookup', missing],
    enabled: q.isFetched && missing.length > 0,
    staleTime: 300_000,
    retry: false,
    queryFn: ({ signal }) =>
      client.call<{ items: Array<{ id: string; displayName: string }> }>(
        'platform.user.lookup',
        { ids: missing },
        { signal },
      ),
  })
  const extra = new Map((lk.data?.items ?? []).map((u) => [u.id, u.displayName]))
  return (id) => (id ? (map?.get(id) ?? extra.get(id) ?? shortId(id)) : '')
}

/** 部门 ID → 名称；未知部门显示 ID 前 8 位。 */
export function useDepartmentNames(): (id: string) => string {
  const q = useOrgMembers()
  const map = new Map((q.data?.departments ?? []).map((d) => [d.id, d.name]))
  return (id) => map.get(id) ?? shortId(id)
}

/** 用户 ID → 所在部门 ID（组织树中的第一个部门；用量排行显示部门列用）。 */
export function useUserDepartments(): (id: string) => string | undefined {
  const q = useOrgMembers()
  const m = new Map<string, string>()
  for (const d of q.data?.departments ?? []) for (const u of d.members ?? []) if (!m.has(u.id)) m.set(u.id, d.id)
  return (id) => m.get(id)
}

/** platform.me.permissions 的查询键：缓存中保存 normalizePermissions 后的 MePermissions（ADR-219：只经本工厂读写）。 */
export const PERMISSIONS_QUERY_KEY = ['platform.me.permissions'] as const

/** 统一权限集（第 12.11.5 节，ADR-232）：会话内缓存，角色变化后下次加载生效。 */
export function permissionsQuery(client: Pick<ApiClient, 'call'>) {
  return {
    queryKey: PERMISSIONS_QUERY_KEY,
    queryFn: ({ signal }: { signal?: AbortSignal }) => fetchMePermissions(client, signal ? { signal } : {}),
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: Number.POSITIVE_INFINITY,
    retry: false,
  }
}

/** 当前用户的权限集；导航、路由守卫、按钮共用。 */
export function usePermissions() {
  return useQuery(permissionsQuery(useApiClient()))
}

/** 已加载的权限集（加载失败按最小权限处理：只有 undefined 表示仍在加载）。 */
export function usePermissionSet(): MePermissions | undefined {
  const q = usePermissions()
  if (q.isError) return EMPTY_PERMISSIONS
  return q.data
}
