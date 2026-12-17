// 技能步骤确认卡（platform.skill.step.confirm，N1，ADR-373）：按 "我的技能" 列表与该技能详情，
// 把技能标识与第几步换成技能名称与步骤标题。控制台与移动端的确认卡共用。

import { useQuery } from '@tanstack/react-query'
import { getMySkill, listMySkills, MY_SKILLS_KEY, mySkillKey } from '@zeokeel/api-client'
import { type ParamLookups, SKILL_STEP_CONFIRM } from './confirmParams.ts'
import { useApiClient } from './context.tsx'

type SkillStepLookup = NonNullable<ParamLookups['skillStep']>

interface SkillRef {
  id: string
  name: string
  title: string
}

/** 纯函数：技能列表 + （可选）某个技能的详情 → 查找函数。 */
export function skillStepLookup(
  items: readonly SkillRef[],
  detail: { id: string; steps?: readonly { title: string }[] } | undefined,
): SkillStepLookup {
  return (skill, step) => {
    const item = items.find((i) => i.name === skill || i.id === skill)
    if (!item) return undefined
    const stepTitle =
      detail?.id === item.id && step !== undefined ? detail.steps?.[step - 1]?.title?.trim() || undefined : undefined
    return stepTitle ? { skillTitle: item.title, stepTitle } : { skillTitle: item.title }
  }
}

/** 确认是技能步骤确认时，读 "我的技能" 列表与该技能详情（与我的技能页共用缓存）；其他确认不发请求。 */
export function useSkillStepLookup(
  data: { capabilityId: string; params: readonly { name: string; value: unknown }[] } | undefined,
): SkillStepLookup | undefined {
  const client = useApiClient()
  const raw = data?.capabilityId === SKILL_STEP_CONFIRM ? data.params.find((p) => p.name === 'skill')?.value : undefined
  const skill = typeof raw === 'string' && raw !== '' ? raw : undefined
  const list = useQuery({
    queryKey: MY_SKILLS_KEY,
    enabled: skill !== undefined,
    staleTime: 60_000,
    retry: false,
    queryFn: ({ signal }) => listMySkills(client, { signal }),
  })
  const item = list.data?.items.find((i) => i.name === skill || i.id === skill)
  const detail = useQuery({
    queryKey: mySkillKey(item?.id ?? ''),
    enabled: item !== undefined && item.source === 'mine',
    staleTime: 60_000,
    retry: false,
    queryFn: ({ signal }) => getMySkill(client, item?.id ?? '', { signal }),
  })
  if (skill === undefined) return undefined
  return skillStepLookup(list.data?.items ?? [], detail.data)
}
