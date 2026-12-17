/**
 * cel-js 与 cel-go 之间无法消除的已知差异（规格第 17.1 节一致性测试）：用例名 → 原因。
 * 一致性测试对清单中的用例断言 "仍然不一致"，差异消失时测试失败，提醒移出清单。
 */
const NO_COST =
  'cel-js 没有成本估算（第 5.15.3 节）：后端在保存时估算成本超过 10000 并在编译期拒绝，前端照常求值；' +
  '成本检查只在服务端保存时执行，以后端为准。对用户的影响：编辑器中前端预览可以求值，保存 DSL 时才报错'

export const KNOWN_DIVERGENCES: Readonly<Record<string, string>> = {
  'field.tags_unique_cost_exceeded': NO_COST,
  'cost.nested_macro_unbounded': NO_COST,
  'cost.nested_macro_multifile_unbounded': NO_COST,
  'cost.multiref_nested_50_exceeds': NO_COST,
  'cost.field_rule_unbounded': NO_COST,
  'cost.optional_old_unbounded': NO_COST,
  'cost.nested_string_compare_unbounded_elements': NO_COST,
}
