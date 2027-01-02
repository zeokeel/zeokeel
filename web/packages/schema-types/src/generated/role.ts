/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface RoleResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Role";
  metadata: Metadata;
  spec: RoleSpec;
}
export interface Metadata {
  /**
   * api_name；同一应用、同一 kind 内唯一
   */
  name: string;
  /**
   * 稳定 ID；新建时可省略，保存草稿时由平台生成，此后不可修改
   */
  id?: string;
  /**
   * 默认语言的显示名
   */
  title: string;
  /**
   * 其他语言的显示名
   */
  titles?: Titles;
  /**
   * 说明；用于 MCP 工具描述
   */
  description?: string;
  labels?: {
    [k: string]: string | undefined;
  };
  /**
   * <api-group>/ 前缀保留给平台
   */
  annotations?: {
    [k: string]: string | undefined;
  };
}
export interface Titles {
  [k: string]: string | undefined;
}
export interface RoleSpec {
  permissions?: Permission[];
  /**
   * 可执行的应用级 Action 名，或 "*"
   */
  appActions?: string[];
  /**
   * 默认成员（导入应用时使用）
   */
  members?: RoleMembers;
  /**
   * 按部门授予：绑定成员时须选择部门，数据范围按绑定的部门计算
   */
  scopedByDepartment?: boolean;
  /**
   * 新成员通常给这个角色（界面默认选中，不自动授予）；至多一个角色
   */
  default?: boolean;
}
export interface Permission {
  /**
   * 对象名列表，或 "*"
   */
  objects: [string, ...string[]];
  /**
   * read create update delete restore assign export history share、流转名、对象级动作名，或 "*"
   */
  actions: [string, ...string[]];
  /**
   * 数据范围，多项之间为或；省略表示 [{scope: all}]
   */
  rows?: RowScope[];
  fields?: FieldAccess;
  /**
   * 动作级 CEL 条件（内存中求值）
   */
  when?: string;
}
export interface RowScope {
  scope?: "all" | "owner" | "subordinates" | "department" | "created_by_me" | "field" | "departmentField" | "company";
  /**
   * scope: field 时的 user / multiuser 字段名；scope: departmentField 时的 department 字段名
   */
  field?: string;
  /**
   * CEL 可翻译子集（第 8.6 节）
   */
  filter?: string;
  /**
   * scope: departmentField 时是否含下级部门
   */
  includeChildren?: boolean;
  /**
   * scope: company 时是否含下属公司，默认 true
   */
  includeSubsidiaries?: boolean;
}
export interface FieldAccess {
  deny?: string[];
  readOnly?: string[];
}
export interface RoleMembers {
  departments?: string[];
  groups?: string[];
}
