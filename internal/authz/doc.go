// Package authz（第 3 层）：功能权限判定、行级谓词编译、字段权限、共享、平台角色（规格第 8 章）。
//
//   - Compile 把应用的 Role（含内置 rol_admin）编译为快照产物 *Policy；输入 AppInput 由 cmd/zeokeel
//     从 DSL 适配（schema.PolicyCompiler）。
//   - Policy.ReadPredicate / ReadPlan / ActionCheck / EditSharePredicate 生成查询编译器与写入管道使用的
//     SQL 片段（绑定参数）；Policy.TablePolicy 用同一套代码生成 RLS 策略（会话变量，第 8.10 节）。
//   - Policy.Allowed / AppActionAllowed / CapabilityAllowed / DecideWrite / DecideCreate 是运行时判定。
//   - Subjects 读取 role_binding 计算有效角色与部门（缓存 60 秒），Decider 实现 registry 第 ⑤ 步。
//   - Roles 提供 <app>.role.list / members / bind / unbind 能力（contract.CapabilitySpec）。
//   - Org 实现 expr.Org（isSubordinateOf / inDepartment 的内存求值），由 cmd/zeokeel 注入。
package authz
