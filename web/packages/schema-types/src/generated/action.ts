/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface ActionResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Action";
  metadata: Metadata;
  spec: ActionSpec;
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
export interface ActionSpec {
  /**
   * 省略表示应用级动作
   */
  object?: string;
  kind: "query" | "mutation";
  input?: Schema;
  output?: Schema;
  risk?: "low" | "medium" | "high" | "critical";
  confirm?: "none" | "human" | "approval";
  /**
   * 默认 true
   */
  destructive?: boolean;
  /**
   * 仅应用级动作
   */
  mcp?: ActionMCP;
  run: ActionRun;
  /**
   * 站点上的按钮设置（ADR-050）
   */
  ui?: ActionUI;
}
export interface Schema {
  $schema?: string;
  type?: "string" | "number" | "integer" | "boolean" | "array" | "object";
  title?: string;
  description?: string;
  format?: "date" | "date-time" | "time" | "uuid" | "email" | "uri";
  enum?: unknown[];
  oneOf?: EnumOption[];
  minLength?: number;
  maxLength?: number;
  pattern?: string;
  minimum?: number;
  maximum?: number;
  exclusiveMinimum?: number;
  exclusiveMaximum?: number;
  multipleOf?: number;
  minItems?: number;
  maxItems?: number;
  uniqueItems?: boolean;
  items?: Schema;
  default?: unknown;
  readOnly?: boolean;
  examples?: unknown[];
  required?: string[];
  properties?: Properties;
  /**
   * 字段的稳定 ID（fld_ 前缀）
   */
  "x-zeokeel-id"?: string;
  /**
   * 逻辑类型，见第 5.5.4 节
   */
  "x-zeokeel-type"?: string;
  "x-zeokeel-precision"?: number;
  "x-zeokeel-scale"?: number;
  "x-zeokeel-ref"?: RefSpec;
  "x-zeokeel-file"?: FileSpec;
  /**
   * 带值：从关联记录拷贝字段值（ADR-064）
   */
  "x-zeokeel-lookup"?: Lookup;
  /**
   * 同行计算公式（CEL）
   */
  "x-zeokeel-formula"?: string;
  "x-zeokeel-rollup"?: Rollup;
  "x-zeokeel-autonumber"?: Autonumber;
  "x-zeokeel-sensitive"?: boolean;
  /**
   * P2：字段值加密存储，等值过滤经盲索引（第 5.5.10 节）
   */
  "x-zeokeel-encrypted"?: boolean;
  "x-zeokeel-db"?: DBSpec;
  "x-zeokeel-validations"?: ValidationRule[];
  "x-zeokeel-ui"?: UIHint;
  /**
   * 多语言显示名：BCP 47 语言标记 → 显示名，缺省回落 title
   */
  "x-zeokeel-titles"?: Titles;
}
export interface EnumOption {
  const: unknown;
  title?: string;
  description?: string;
}
export interface Properties {
  [k: string]: Schema | undefined;
}
export interface RefSpec {
  object: string;
  /**
   * 跨应用时的目标应用 key（P1）
   */
  app?: string;
  /**
   * 默认 restrict
   */
  onDelete?: "restrict" | "setNull" | "cascade";
  /**
   * 级联选择：<目标对象字段>: <本对象字段>
   */
  match?: {
    [k: string]: string | undefined;
  };
}
export interface FileSpec {
  /**
   * MIME 列表
   */
  accept?: string[];
  /**
   * 如 20MiB
   */
  maxSize?: string;
  /**
   * multifile 的最大数量，默认 20
   */
  maxCount?: number;
}
export interface Lookup {
  /**
   * 本对象的 ref 字段名，或 parent
   */
  ref: string;
  /**
   * 目标记录的字段名
   */
  field: string;
  /**
   * 默认 true；false 时为只读快照
   */
  editable?: boolean;
}
export interface Rollup {
  relation: string;
  aggregate: "count" | "sum" | "min" | "max" | "avg";
  field?: string;
  /**
   * CEL 可翻译子集，变量 child
   */
  filter?: string;
  mode?: "sync" | "async";
}
export interface Autonumber {
  /**
   * 如 OPP-{yyyy}-{seq:6}
   */
  format: string;
  reset?: "never" | "yearly" | "monthly";
}
export interface DBSpec {
  notNull?: boolean;
  /**
   * 禁止使用：物理列名一律等于字段名
   */
  column?: string;
}
export interface ValidationRule {
  rule: string;
  message: string;
  messageExpression?: string;
  reason?: "FieldValueInvalid" | "FieldValueRequired" | "FieldValueForbidden" | "FieldValueDuplicate";
  fieldPath?: string;
  optionalOldSelf?: boolean;
  when?: "create" | "update" | "always";
}
export interface UIHint {
  widget?: string;
  placeholder?: string;
  help?: string;
  /**
   * widget: location 的参数
   */
  location?: UILocation;
  /**
   * widget: camera 的照片水印：time、user、location
   */
  watermark?: string[];
  /**
   * money 字段的币种：ISO 4217 三位大写代码，缺省 CNY
   */
  currency?: string;
}
export interface UILocation {
  /**
   * 可接受的最大定位误差（米），超出时提示重新定位
   */
  maxAccuracy?: number;
}
export interface ActionMCP {
  tier?: "core" | "extended" | "hidden";
}
export interface ActionRun {
  workflow?: string;
  script?: string;
}
export interface ActionUI {
  /**
   * 执行前的确认文案
   */
  confirmText?: string;
  /**
   * 仅对象级动作：列表中可对选中的多条记录执行
   */
  bulk?: boolean;
}
