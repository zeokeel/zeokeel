// 组织关系（规格第 5.15.2 节 isSubordinateOf / inDepartment / deptUnder）。前端通过注入的组织数据求值。

/** 同步的组织关系查询。 */
export interface OrgResolver {
  /** userId 是否是 managerId 的（直接或间接）下属；自己不是自己的下属。 */
  isSubordinateOf(userId: string, managerId: string): boolean
  /** userId 是否属于 deptId 或其下级部门。 */
  inDepartment(userId: string, deptId: string): boolean
  /** deptId 是否是 ancestorId 本身或其下级部门（ADR-077）。 */
  deptUnder(deptId: string, ancestorId: string): boolean
}

/** 组织数据：用户 → 直接上级、部门 → 上级部门（空字符串表示根）、用户 → 所属部门。 */
export interface OrgData {
  managers: Readonly<Record<string, string>>
  departments: Readonly<Record<string, string>>
  members: Readonly<Record<string, readonly string[]>>
}

// 沿父链收集祖先（不含自身）；遇到环停止
function ancestors(start: string, parent: Readonly<Record<string, string>>): Set<string> {
  const out = new Set<string>()
  let cur = Object.hasOwn(parent, start) ? parent[start] : undefined
  while (cur && !out.has(cur)) {
    out.add(cur)
    cur = Object.hasOwn(parent, cur) ? parent[cur] : undefined
  }
  return out
}

/** createStaticOrg 由静态组织数据构造闭包查询（语义同后端 org_closure，第 4 章）。 */
export function createStaticOrg(data: OrgData): OrgResolver {
  const mgrCache = new Map<string, Set<string>>()
  const deptCache = new Map<string, Set<string>>()
  const cached = (cache: Map<string, Set<string>>, k: string, parent: Readonly<Record<string, string>>) => {
    let s = cache.get(k)
    if (!s) {
      s = ancestors(k, parent)
      cache.set(k, s)
    }
    return s
  }
  return {
    isSubordinateOf(u, m) {
      if (u === m) return false
      return cached(mgrCache, u, data.managers).has(m)
    },
    inDepartment(u, d) {
      const depts = Object.hasOwn(data.members, u) ? (data.members[u] ?? []) : []
      return depts.some((x) => x === d || cached(deptCache, x, data.departments).has(d))
    },
    deptUnder(d, a) {
      // 只认组织数据中的部门（与后端闭包表一致：未知部门没有自身行）
      if (!Object.hasOwn(data.departments, d)) return false
      return d === a || cached(deptCache, d, data.departments).has(a)
    },
  }
}
