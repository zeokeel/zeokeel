/** 变更分组（第 14.3.3 节）。 */
export type ChangeGroup = 'model' | 'permission' | 'flow' | 'ui' | 'settings' | 'integration'

export const CHANGE_GROUPS: readonly ChangeGroup[] = ['model', 'permission', 'flow', 'ui', 'settings', 'integration']

const KIND_GROUP: Readonly<Record<string, ChangeGroup>> = {
  Object: 'model',
  Role: 'permission',
  Workflow: 'flow',
  Approval: 'flow',
  Action: 'flow',
  Script: 'flow',
  Form: 'ui',
  View: 'ui',
  Navigation: 'ui',
  Application: 'settings',
  Prompt: 'integration',
  Connector: 'integration',
}

/** 变更项：AI 提议的 items 或草稿相对正式版的变更（每项对应一个资源）。 */
export interface ChangeItem {
  id: string
  kind: string
  name: string
  /** 显示名（资源的 title；没有时界面用 name）。 */
  title?: string
  group?: ChangeGroup
  change: 'added' | 'modified' | 'removed'
  /** 资源完整 YAML（新增项没有 before，删除项没有 after）。 */
  before?: string
  after?: string
  /** 依赖的其他项 id。 */
  requires?: readonly string[]
}

export function groupOf(i: Pick<ChangeItem, 'kind' | 'group'>): ChangeGroup {
  return i.group ?? KIND_GROUP[i.kind] ?? 'settings'
}

/** 按组归类（组按 CHANGE_GROUPS 顺序，组内保持输入顺序；空组省略）。 */
export function groupChanges<T extends ChangeItem>(items: readonly T[]): Array<{ group: ChangeGroup; items: T[] }> {
  return CHANGE_GROUPS.map((group) => ({ group, items: items.filter((i) => groupOf(i) === group) })).filter(
    (g) => g.items.length > 0,
  )
}

export interface ToggleResult {
  selected: Set<string>
  /** 因依赖关系被自动勾选（或自动取消）的项（不含操作项本身与原本就处于目标状态的项）。 */
  autoChanged: Set<string>
}

/**
 * 勾选 / 取消一项（第 14.3.3 节）：勾选时连带勾选其依赖（传递），取消时连带取消依赖它的项（传递）。
 * 不修改输入集合。
 */
export function toggleChange(
  items: readonly ChangeItem[],
  selected: ReadonlySet<string>,
  id: string,
  checked: boolean,
): ToggleResult {
  const ids = new Set(items.map((i) => i.id))
  const next = new Set(selected)
  const auto = new Set<string>()
  const edges = (x: string): string[] =>
    checked
      ? (items.find((i) => i.id === x)?.requires ?? []).filter((r) => ids.has(r))
      : items.filter((i) => i.requires?.includes(x)).map((i) => i.id)
  const seen = new Set<string>()
  const stack = [id]
  while (stack.length > 0) {
    const x = stack.pop() as string
    if (seen.has(x)) continue
    seen.add(x)
    if (x !== id && next.has(x) !== checked) auto.add(x)
    if (checked) next.add(x)
    else next.delete(x)
    stack.push(...edges(x))
  }
  return { selected: next, autoChanged: auto }
}
