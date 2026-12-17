// 按部门授予的角色：绑定成员时选择负责的部门（可含下级，ADR-071）。应用管理的角色页与测试版 / 正式版成员页共用。
import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Alert, Checkbox, Form } from 'antd'
import { DepartmentSelect } from './pickers.tsx'
import type { RoleScope } from './roleScope.ts'

export function RoleScopeFields({ value, onChange }: { value: RoleScope; onChange: (v: RoleScope) => void }) {
  const { t } = useTranslation()
  return (
    <div data-zk="role-scope">
      <Alert type="info" showIcon title={t('appRoles.scopeHint')} style={{ marginBottom: tokens.space[3] }} />
      <Form layout="vertical" component="div">
        <Form.Item label={t('appRoles.scopeDepartment')} required>
          <DepartmentSelect
            aria-label={t('appRoles.scopeDepartment')}
            placeholder={t('appRoles.scopeRequired')}
            value={value.departmentId}
            onChange={(v) => onChange({ ...value, departmentId: typeof v === 'string' ? v : undefined })}
          />
        </Form.Item>
        <Checkbox
          checked={value.includeChildren}
          onChange={(e) => onChange({ ...value, includeChildren: e.target.checked })}
        >
          {t('appRoles.scopeIncludeChildren')}
        </Checkbox>
      </Form>
    </div>
  )
}

/** 成员行上的部门说明：负责 X（及下级部门）；不是按部门的绑定时为空串。 */
export function useScopeLabel() {
  const { t } = useTranslation()
  return (m: { scopeDepartmentName?: string; scopeDepartmentId?: string | null; scopeIncludeChildren?: boolean }) => {
    if (!m.scopeDepartmentId) return ''
    const dept = m.scopeDepartmentName || m.scopeDepartmentId.slice(0, 8)
    return t(m.scopeIncludeChildren ? 'appRoles.scopeOfWithChildren' : 'appRoles.scopeOf', { dept })
  }
}
