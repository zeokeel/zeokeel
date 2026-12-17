import { keepPreviousData, useQuery } from '@tanstack/react-query'
import type { AppItemV2, MePermissions, TemplateItem, TemplateListOutput } from '@zeokeel/api-client'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import { useCapabilities } from '../features/useNav.ts'
import { useApps } from '../shared/apps.ts'
import { type ConsoleIdentity, isPortalUser, isStaff } from './consoleNav.ts'

export interface ConsoleContext extends ConsoleIdentity {
  /** 权限集、能力、应用列表是否已加载完（未加载完时不切换为门户，避免闪烁）。 */
  ready: boolean
  portal: boolean
  apps: AppItemV2[]
  /** platform.me.permissions（未加载时 undefined）。 */
  perms: MePermissions | undefined
  /** 全局构建入口：模板库、构建者工作台、新建向导（权限集 build，ADR-229）。 */
  canBuild: boolean
  /** 顶栏 / 工作台 "新建应用"（权限集 app.create）。 */
  canCreate: boolean
  /** 管理概览：平台状态、AI 配置提示（权限集 admin.overview）。 */
  overview: boolean
  /** 管理员或构建者（首页判定，第 21.3.2 节）。 */
  staff: boolean
}

/** 控制台外壳与工作台共用的身份判断（第 12.11.1、12.11.2 节）：只读平台权限集，不看角色名（ADR-232）。 */
export function useConsoleContext(): ConsoleContext {
  const perms = usePermissionSet()
  const caps = useCapabilities()
  const apps = useApps()
  const list = (apps.data ?? []) as AppItemV2[]
  const abilities = perms?.abilities ?? []
  const hasAssistant = caps?.has('platform.assistant.personal.chat') ?? false
  const ready = perms !== undefined && caps !== undefined && !apps.isPending
  return {
    ready,
    abilities,
    hasAssistant,
    perms,
    canBuild: abilities.includes('build'),
    canCreate: abilities.includes('app.create'),
    overview: abilities.includes('admin.overview'),
    staff: isStaff(abilities),
    portal: ready && isPortalUser({ abilities, hasAssistant }),
    apps: list,
  }
}

export const TEMPLATES_QUERY_KEY = ['platform.template.list'] as const

/** platform.template.list（v2）；后端尚未提供时为空列表，不报错。 */
export function useTemplates(enabled = true) {
  const client = useApiClient()
  return useQuery({
    queryKey: TEMPLATES_QUERY_KEY,
    enabled,
    retry: false,
    staleTime: 5 * 60_000,
    queryFn: async (): Promise<TemplateItem[]> => {
      try {
        return (await client.call<TemplateListOutput>('platform.template.list', {})).items ?? []
      } catch {
        return []
      }
    },
  })
}

/**
 * AI 是否已配置（决定工作台快速新建以 "描述需求" 还是 "从模板开始" 为主）。平台级没有专门的能力（见第 19 章待定项），
 * 取第一个可构建应用的 <app>.assistant.status；没有可用的应用或能力时视为未配置。
 */
export function useAiConfigured(apps: readonly AppItemV2[], enabled: boolean) {
  const client = useApiClient()
  const probe = apps.find(
    (a) => a.status === 'active' && (a.myAccess ? (a.myAccess.develop ?? a.myAccess.admin) : true),
  )
  return useQuery({
    queryKey: ['assistant.configured', probe?.key ?? ''],
    enabled,
    retry: false,
    staleTime: 5 * 60_000,
    // 应用列表返回后 probe 变化、查询键随之变化：沿用上一个结果而不是回到加载态，否则使用方（新建向导）
    // 会把整个表单换成骨架屏再重建，用户正在键入的需求描述随之丢失
    placeholderData: keepPreviousData,
    queryFn: async (): Promise<boolean> => {
      try {
        const s = await client.call<{ enabled?: boolean; configured?: boolean }>('platform.assistant.status', {})
        return !!s.configured
      } catch {}
      if (!probe) return false
      try {
        const caps = new Set((await client.capabilities(probe.key)).map((c) => c.id))
        if (!caps.has(`${probe.key}.assistant.status`)) return false
        const s = await client.call<{ configured?: boolean }>(`${probe.key}.assistant.status`, {})
        return !!s.configured
      } catch {
        return false
      }
    },
  })
}
