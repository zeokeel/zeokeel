import { useQuery } from '@tanstack/react-query'
import type { ApiClient, OrgSearchOutput, OrgTreeOutput, UserDepartment } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { tokens } from '@zeokeel/ui'
import { Select, Space, TreeSelect } from 'antd'
import { useState } from 'react'
import { departmentTreeOptions } from '../features/platform-admin/tree.ts'

export const ORG_TREE_KEY = 'platform.org.tree'

export function useOrgTree(includeArchived = false) {
  const client = useApiClient()
  return useQuery({
    queryKey: [ORG_TREE_KEY, includeArchived],
    queryFn: ({ signal }) => client.call<OrgTreeOutput>('platform.org.tree', { includeArchived }, { signal }),
  })
}

interface DeptSelectProps {
  value?: string | string[] | null
  onChange?: (v: string | string[] | undefined) => void
  multiple?: boolean
  exclude?: string
  /** 只有这些部门可选（分级管理员的管理范围，ADR-096）。 */
  allowed?: ReadonlySet<string>
  placeholder?: string
  allowClear?: boolean
  'aria-label'?: string
  /** Form.Item 注入的 id，使标签与控件关联。 */
  id?: string
}

/** 部门选择（platform.org.tree）。 */
export function DepartmentSelect({
  value,
  onChange,
  multiple,
  exclude,
  allowed,
  placeholder,
  allowClear,
  ...rest
}: DeptSelectProps) {
  const tree = useOrgTree()
  return (
    <TreeSelect
      id={rest.id}
      aria-label={rest['aria-label']}
      style={{ width: '100%', minWidth: 200 }}
      treeData={departmentTreeOptions(tree.data?.departments ?? [], exclude, allowed)}
      value={value ?? undefined}
      onChange={(v) => onChange?.(v ?? undefined)}
      multiple={multiple}
      allowClear={allowClear}
      placeholder={placeholder}
      treeDefaultExpandAll
      showSearch
      treeNodeFilterProp="title"
      loading={tree.isPending}
    />
  )
}

/** 人员选择的候选项（第 12.2 节）：有关键词时按姓名搜索；未输入时先列本人主部门（没有时取第一个部门）
 *  及下级部门的成员，去重，最多 20 位；没有部门或部门没人时按姓名列前 20 位在职人员。 */
export async function loadUserOptions(
  client: ApiClient,
  query: string,
  myDepartments: readonly UserDepartment[],
  signal?: AbortSignal,
): Promise<Array<{ value: string; label: string }>> {
  const o = signal ? { signal } : {}
  if (!query) {
    const dept = (myDepartments.find((d) => d.isPrimary) ?? myDepartments[0])?.id
    if (dept) {
      const t = await client.call<OrgTreeOutput>('platform.org.tree', { rootId: dept, includeMembers: true }, o)
      const out = new Map<string, { value: string; label: string }>()
      for (const d of t.departments)
        for (const m of d.members ?? []) if (!out.has(m.id)) out.set(m.id, { value: m.id, label: m.displayName })
      if (out.size > 0) return [...out.values()].slice(0, USER_LIMIT)
    }
  }
  const r = await client.call<OrgSearchOutput>('platform.org.search', { query, limit: USER_LIMIT }, o)
  return r.users.map((u) => ({ value: u.id, label: u.displayName }))
}

const USER_LIMIT = 20

/** 打开下拉框后才取候选项；未输入时给出默认人员（loadUserOptions）。 */
function useUserOptions(query: string, open: boolean) {
  const client = useApiClient()
  const me = useMe({ enabled: open && query === '' })
  const departments = me.data?.departments ?? []
  return useQuery({
    queryKey: ['platform.org.search', query, query === '' ? departments.map((d) => d.id) : null],
    enabled: query.length > 0 || (open && !me.isPending),
    queryFn: ({ signal }) => loadUserOptions(client, query, departments, signal),
  })
}

/** 人员选择：按姓名搜索在职人员（platform.org.search）。initialLabel 为已选人员的显示名。 */
export function UserSearchSelect({
  value,
  onChange,
  initialLabel,
  placeholder,
  width = '100%',
  ...rest
}: {
  value?: string | null
  /** label：所选人员的显示名（清空时为 undefined）。 */
  onChange?: (v: string | undefined, label?: string) => void
  initialLabel?: string
  placeholder?: string
  width?: number | string
  'aria-label'?: string
  id?: string
}) {
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  const q = useUserOptions(query, open)
  const options = [...(q.data ?? [])]
  if (value && initialLabel && !options.some((o) => o.value === value)) options.unshift({ value, label: initialLabel })
  return (
    <Select
      id={rest.id}
      aria-label={rest['aria-label']}
      style={{ width }}
      showSearch={{ filterOption: false, onSearch: (s) => setQuery(s.trim()) }}
      onOpenChange={setOpen}
      value={value ?? undefined}
      onChange={(v) => onChange?.(v ?? undefined, options.find((o) => o.value === v)?.label)}
      options={options}
      allowClear
      placeholder={placeholder}
      loading={q.isFetching}
    />
  )
}

/** 用户组选择（platform.group.list，按名称搜索）。 */
export function GroupSelect({
  value,
  onChange,
  placeholder,
  ...rest
}: {
  value?: string | null
  onChange?: (v: string | undefined) => void
  placeholder?: string
  'aria-label'?: string
  id?: string
}) {
  const client = useApiClient()
  const [query, setQuery] = useState('')
  const q = useQuery({
    // 'search' 判别：搜索词恰为 names 时不与 ['platform.group.list', 'names'] 的全量缓存相撞（ADR-219）
    queryKey: ['platform.group.list', 'search', query],
    queryFn: ({ signal }) =>
      client.call<{ items: Array<{ id: string; name: string }> }>(
        'platform.group.list',
        { query, limit: 20 },
        { signal },
      ),
  })
  return (
    <Select
      id={rest.id}
      aria-label={rest['aria-label']}
      style={{ width: '100%' }}
      showSearch={{ filterOption: false, onSearch: (s) => setQuery(s.trim()) }}
      value={value ?? undefined}
      onChange={(v) => onChange?.(v ?? undefined)}
      options={(q.data?.items ?? []).map((g) => ({ value: g.id, label: g.name }))}
      allowClear
      placeholder={placeholder}
      loading={q.isFetching}
    />
  )
}

export type SubjectType = 'user' | 'group' | 'department'

/** 主体选择：先选类型（用户 / 用户组 / 部门），再选具体对象。types 限定可选类型。 */
export function SubjectPicker({
  types,
  value,
  onChange,
}: {
  types: readonly SubjectType[]
  value: { subjectType: SubjectType; subjectId?: string | undefined }
  onChange: (v: { subjectType: SubjectType; subjectId?: string | undefined }) => void
}) {
  const { t } = useTranslation()
  return (
    <Space.Compact style={{ width: '100%' }}>
      {/* 只有一种成员类型时不显示类型选择 */}
      {types.length > 1 && (
        <Select
          aria-label={t('subject.type')}
          style={{ width: tokens.control.width.sm }}
          value={value.subjectType}
          options={types.map((s) => ({ value: s, label: t(`subject.${s}`) }))}
          onChange={(s) => onChange({ subjectType: s })}
        />
      )}
      <div style={{ flex: 1 }}>
        {value.subjectType === 'user' && (
          <UserSearchSelect
            aria-label={t('subject.user')}
            placeholder={t('subject.userPlaceholder')}
            value={value.subjectId ?? null}
            onChange={(id) => onChange({ ...value, subjectId: id })}
          />
        )}
        {value.subjectType === 'group' && (
          <GroupSelect
            aria-label={t('subject.group')}
            value={value.subjectId ?? null}
            onChange={(id) => onChange({ ...value, subjectId: id })}
          />
        )}
        {value.subjectType === 'department' && (
          <DepartmentSelect
            aria-label={t('subject.department')}
            value={value.subjectId ?? null}
            onChange={(id) => onChange({ ...value, subjectId: typeof id === 'string' ? id : undefined })}
          />
        )}
      </div>
    </Space.Compact>
  )
}

/**
 * 多人选择：按姓名搜索在职人员（platform.org.search，与 UserSearchSelect 相同的数据来源）。
 * 已选人员的显示名在搜索词变化后仍保留；onChange 同时给出 ID 与显示名。
 */
export function UsersSearchSelect({
  value,
  onChange,
  placeholder,
  width = '100%',
  ...rest
}: {
  value?: readonly string[]
  onChange?: (ids: string[], labels: Record<string, string>) => void
  placeholder?: string
  width?: number | string
  'aria-label'?: string
  id?: string
}) {
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  const [known, setKnown] = useState<Record<string, string>>({})
  const q = useUserOptions(query, open)
  const found = q.data ?? []
  const options = [
    ...(value ?? [])
      .filter((id) => !found.some((o) => o.value === id))
      .map((id) => ({ value: id, label: known[id] ?? id })),
    ...found,
  ]
  return (
    <Select
      id={rest.id}
      aria-label={rest['aria-label']}
      mode="multiple"
      style={{ width }}
      showSearch={{ filterOption: false, onSearch: (s) => setQuery(s.trim()) }}
      onOpenChange={setOpen}
      value={value ? [...value] : []}
      onChange={(ids: string[]) => {
        const next = { ...known }
        for (const o of found) if (ids.includes(o.value)) next[o.value] = o.label
        setKnown(next)
        onChange?.(ids, next)
      }}
      options={options}
      placeholder={placeholder}
      loading={q.isFetching}
    />
  )
}
