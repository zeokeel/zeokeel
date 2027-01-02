/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface FormResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Form";
  metadata: Metadata;
  spec: FormSpec;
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
export interface FormSpec {
  object: string;
  purpose?: ("create" | "edit" | "view")[];
  uischema: UIElement;
}
export interface UIElement {
  type: "VerticalLayout" | "HorizontalLayout" | "Group" | "Categorization" | "Category" | "Control" | "Label";
  label?: unknown;
  text?: string;
  scope?: string;
  elements?: UIElement[];
  rule?: UIRule;
  options?: {
    [k: string]: unknown | undefined;
  };
}
export interface UIRule {
  effect: "SHOW" | "HIDE" | "ENABLE" | "DISABLE" | "READONLY" | "WRITABLE";
  condition: UICondition;
}
export interface UICondition {
  type?: "AND" | "OR" | "LEAF" | "x-zeokeel-cel";
  scope?: string;
  schema?: unknown;
  failWhenUndefined?: boolean;
  conditions?: UICondition[];
  /**
   * type: x-zeokeel-cel 时的 CEL 表达式
   */
  expression?: string;
}
