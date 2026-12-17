import type { useTranslation } from '@zeokeel/i18n'

type TFunc = ReturnType<typeof useTranslation>['t']

/** 范围业务化：部门级带归属部门名；未知层级归「其他」，不展示原始枚举值。 */
function scopeText(
  t: TFunc,
  level: string,
  ownerDeptId: string | null | undefined,
  deptName: (id: string) => string,
): string {
  if (level === 'builtin') return t('skillsAdmin.scope.builtin')
  if (level === 'org') return t('skillsAdmin.scope.org')
  if (level === 'department') {
    return ownerDeptId ? t('skillsAdmin.scopeDept', { name: deptName(ownerDeptId) }) : t('skillsAdmin.scope.department')
  }
  return t('skillsAdmin.scope.other')
}

function subjectTypeLabel(t: TFunc, type: string): string {
  return type === 'user' || type === 'group' || type === 'department'
    ? t(`subject.${type}`)
    : t('skillsAdmin.grants.unknownSubject')
}

export { scopeText, subjectTypeLabel, type TFunc }
