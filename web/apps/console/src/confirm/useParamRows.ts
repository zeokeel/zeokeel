import { useQuery } from '@tanstack/react-query'
import { type AppRoleItem, type ConfirmationViewData, getTimeZone } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  confirmIntro,
  createPickerSource,
  type FieldMeta,
  fieldsOf,
  loadManifest,
  localizeManifest,
  type ParamLookups,
  type UiManifest,
  useApiClient,
  useDepartmentNames,
  useSkillStepLookup,
  useUserNames,
} from '@zeokeel/renderer'
import { useApps } from '../shared/apps.ts'
import { objectOfCapability, type ParamRow, paramRows, roleCapabilityApp } from './params.ts'

/**
 * 确认卡参数的显示行（ADR-217）：应用对象的能力（<app>.<对象>.<操作>）按应用清单取字段标题与类型，
 * 人员显示姓名、关联记录显示标题；清单取不到（无权、平台能力）时只用输入 Schema 的标题，值按纯文本。
 * 更新 / 流转的 `id` 参数视为本对象的记录，显示记录标题。
 */
export function useConfirmParamRows(data: ConfirmationViewData | undefined): ParamRow[] | undefined {
  return useConfirmDisplay(data).rows
}

/**
 * 确认卡的参数行与一句话说明（N1，ADR-373）：参数行同 useConfirmParamRows；技能步骤确认另读 "我的技能"，
 * 显示技能名称与步骤标题，并给出 "技能「xx」执行到第 N 步，需要你确认后继续。"。
 */
export function useConfirmDisplay(data: ConfirmationViewData | undefined): {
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
  if (obj && target && !fields.some((f) => f.name === 'id')) {
    fields.push({
      name: 'id',
      title: t('confirm.record'),
      type: 'ref',
      access: 'read',
      required: false,
      readOnly: true,
      options: [],
      ref: { object: target.object },
      schema: {},
    })
  }
  const values = new Map((data?.params ?? []).map((p) => [p.name, p.value]))
  const idsOf = (f: FieldMeta) =>
    (Array.isArray(values.get(f.name)) ? (values.get(f.name) as unknown[]) : [values.get(f.name)]).filter(
      (x): x is string => typeof x === 'string' && x !== '',
    )
  const userIds = fields.filter((f) => f.type === 'user' || f.type === 'multiuser').flatMap(idsOf)
  // 通用参数（ADR-263）：没有对象字段时按参数名显示人员、部门、应用、角色名称
  const subjectType = values.get('subjectType')
  for (const k of ['userId', 'userIds', 'ownerId', 'assigneeId', ...(subjectType === 'user' ? ['subjectId'] : [])]) {
    const v = values.get(k)
    for (const x of Array.isArray(v) ? v : [v]) if (typeof x === 'string' && x !== '') userIds.push(x)
  }
  const userName = useUserNames(userIds)
  const deptName = useDepartmentNames()
  const apps = useApps()
  const roleApp = data ? roleCapabilityApp(data.capabilityId) : undefined
  const roles = useQuery({
    queryKey: [roleApp, 'role.list'],
    enabled: roleApp !== undefined,
    retry: false,
    staleTime: 300_000,
    queryFn: () => client.call<{ roles: AppRoleItem[] }>(`${roleApp}.role.list`),
  })
  const wanted = fields
    .filter((f) => (f.type === 'ref' || f.type === 'multiref') && f.ref && !f.ref.app)
    .map((f) => ({ field: f.name, object: f.ref?.object ?? '', ids: idsOf(f) }))
    .filter((w) => w.ids.length > 0)
  const refs = useQuery({
    queryKey: ['confirm-ref-titles', target?.app, wanted],
    enabled: target !== undefined && manifest.data !== undefined && wanted.length > 0,
    staleTime: 300_000,
    retry: false,
    queryFn: async ({ signal }) => {
      const source = createPickerSource(client, target?.app ?? '', manifest.data as UiManifest)
      const out = new Map<string, string>()
      await Promise.all(
        wanted.map(async (w) => {
          try {
            for (const o of await source.resolve('record', w.ids, { object: w.object }, signal)) {
              out.set(`${w.field}:${o.value}`, String(o.label))
            }
          } catch {
            // 无权读取关联对象：显示原值
          }
        }),
      )
      return out
    },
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
    refTitle: (field, id) => refs.data?.get(`${field}:${id}`),
    capabilityId: data.capabilityId,
    label: (key, p) => (i18n.exists(key) ? t(key, p ?? {}) : undefined),
    deptName,
    appName: (key) => apps.data?.find((a) => a.key === key)?.name,
    roleTitle: (r) => roles.data?.roles.find((x) => x.name === r || x.id === r)?.title,
    ...(skillStep ? { skillStep } : {}),
  }
  return { rows: paramRows(data.params, fields, fmt, look), intro: confirmIntro(data.params, look) }
}
