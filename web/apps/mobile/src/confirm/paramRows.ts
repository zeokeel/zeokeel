import { useQuery } from '@tanstack/react-query'
import { type AppRoleItem, type ConfirmationViewData, getTimeZone } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  confirmIntro,
  type FieldMeta,
  fieldsOf,
  loadManifest,
  localizeManifest,
  objectOfCapability,
  type ParamLookups,
  type ParamRow,
  paramRows,
  roleCapabilityApp,
  useApiClient,
  useOrgMembers,
  useSkillStepLookup,
  useUserNames,
} from '@zeokeel/renderer'
import { useApps } from '../pages/AppsPage.tsx'

/**
 * 移动端确认页参数的显示行（第 12.4 节、ADR-263）：与桌面同一 paramRows——对象能力按应用清单字段类型格式化，
 * 平台能力与角色能力按常见参数名显示人员、部门、应用、角色名称。
 */
export function useMobileParamRows(data: ConfirmationViewData | undefined): ParamRow[] | undefined {
  return useMobileConfirmDisplay(data).rows
}

/** 参数行与一句话说明（技能步骤确认显示技能名称与步骤标题，N1，ADR-373）。 */
export function useMobileConfirmDisplay(data: ConfirmationViewData | undefined): {
  rows: ParamRow[] | undefined
  intro: string | undefined
} {
  const client = useApiClient()
  const { t, i18n } = useTranslation()
  const target = data ? objectOfCapability(data.capabilityId) : undefined
  const manifest = useQuery({
    queryKey: ['confirm-manifest', target?.app, i18n.language],
    enabled: target !== undefined,
    staleTime: 300_000,
    retry: false,
    queryFn: async ({ signal }) =>
      localizeManifest(await loadManifest(client, target?.app ?? '', signal), i18n.language),
  })
  const obj = target && manifest.data ? manifest.data.objects[target.object] : undefined
  const fields: FieldMeta[] = obj ? fieldsOf(obj.schema) : []
  const values = new Map((data?.params ?? []).map((p) => [p.name, p.value]))
  const userIds: string[] = []
  const userKeys = [
    'userId',
    'userIds',
    'ownerId',
    'assigneeId',
    ...(values.get('subjectType') === 'user' ? ['subjectId'] : []),
  ]
  for (const f of fields) if (f.type === 'user' || f.type === 'multiuser') userKeys.push(f.name)
  for (const k of userKeys) {
    const v = values.get(k)
    for (const x of Array.isArray(v) ? v : [v]) if (typeof x === 'string' && x !== '') userIds.push(x)
  }
  const userName = useUserNames(userIds)
  const org = useOrgMembers()
  const apps = useApps()
  const roleApp = data ? roleCapabilityApp(data.capabilityId) : undefined
  const roles = useQuery({
    queryKey: [roleApp, 'role.list'],
    enabled: roleApp !== undefined,
    retry: false,
    staleTime: 300_000,
    queryFn: () => client.call<{ roles: AppRoleItem[] }>(`${roleApp}.role.list`),
  })
  const skillStep = useSkillStepLookup(data)
  if (!data) return { rows: undefined, intro: undefined }
  const fmt = {
    locale: i18n.language,
    timeZone: getTimeZone(),
    yes: t('common.yes'),
    no: t('common.no'),
  }
  const look: ParamLookups = {
    userName,
    capabilityId: data.capabilityId,
    label: (key, p) => (i18n.exists(key) ? t(key, p ?? {}) : undefined),
    deptName: (id) => org.data?.departments.find((d) => d.id === id)?.name,
    appName: (key) => apps.data?.find((a) => a.key === key)?.name,
    roleTitle: (r) => roles.data?.roles.find((x) => x.name === r || x.id === r)?.title,
    ...(skillStep ? { skillStep } : {}),
  }
  return { rows: paramRows(data.params, fields, fmt, look), intro: confirmIntro(data.params, look) }
}
