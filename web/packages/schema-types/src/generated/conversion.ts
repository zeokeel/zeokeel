/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface ConversionResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Conversion";
  metadata: Metadata;
  spec: ConversionSpec;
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
export interface ConversionSpec {
  /**
   * 源对象
   */
  from: string;
  /**
   * 目标对象
   */
  to: string;
  /**
   * CEL：源单据可转换的条件（self 为源单据）
   */
  when?: string;
  /**
   * 目标表头字段 → CEL（self 为源单据）
   */
  map?: {
    [k: string]: string | undefined;
  };
  lines?: ConversionLines;
  /**
   * 目标对象的流转名：执行时冲回已转数量（目标删除总是冲回）
   */
  reverseOn?: string[];
  /**
   * 站点上的按钮设置（ADR-050）
   */
  ui?: ActionUI;
}
export interface ConversionLines {
  /**
   * 源对象的组成关系名
   */
  from: string;
  /**
   * 目标对象的组成关系名
   */
  to: string;
  /**
   * CEL：为假的源明细不转换（变量 line、self）
   */
  where?: string;
  /**
   * 部分转换：数量字段
   */
  quantity?: ConversionQuantity;
  /**
   * 目标明细字段 → CEL（line 为源明细，self 为源单据）
   */
  map?: {
    [k: string]: string | undefined;
  };
}
export interface ConversionQuantity {
  /**
   * 源明细的数量字段
   */
  source: string;
  /**
   * 源明细的已转数量字段（回写）
   */
  converted: string;
  /**
   * 目标明细的数量字段
   */
  target: string;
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
