import { buildDepartmentTree, type Department, type DepartmentNode, type OrgDepartment } from '@zeokeel/api-client'

export interface DeptOption {
  value: string
  title: string
  disabled: boolean
  children?: DeptOption[]
}

export interface DeptRow extends Department {
  key: string
  depth: number
  children?: DeptRow[]
}

/** TreeSelect 选项；已归档的部门不可选；exclude 指定的部门连同下级不出现（department.move 不能移到自身下级）；
 * 给出 allowed 时其外的部门不可选（分级管理员的管理范围，ADR-096）。 */
export function departmentTreeOptions(
  flat: readonly OrgDepartment[],
  exclude?: string,
  allowed?: ReadonlySet<string>,
): DeptOption[] {
  const map = (nodes: DepartmentNode[]): DeptOption[] =>
    nodes
      .filter((n) => n.id !== exclude)
      .map((n) => {
        const o: DeptOption = {
          value: n.id,
          title: n.name,
          disabled: n.status !== 'active' || (allowed !== undefined && !allowed.has(n.id)),
        }
        const children = map(n.children)
        if (children.length) o.children = children
        return o
      })
  return map(buildDepartmentTree(flat))
}

/** 表格的树形数据（antd Table 以 children 展开；叶子不带 children 键，避免出现空的展开按钮）。 */
export function departmentTreeRows(flat: readonly OrgDepartment[]): DeptRow[] {
  const map = (nodes: DepartmentNode[]): DeptRow[] =>
    nodes.map(({ children, members: _m, ...n }) => {
      const r: DeptRow = { ...n, key: n.id }
      if (children.length) r.children = map(children)
      return r
    })
  return map(buildDepartmentTree(flat))
}
