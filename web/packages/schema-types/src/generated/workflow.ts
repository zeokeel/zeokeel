/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface WorkflowResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Workflow";
  metadata: Metadata;
  spec: WorkflowSpec;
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
export interface WorkflowSpec {
  document: WorkflowDocument;
  evaluate?: WorkflowEval;
  schedule?: {
    [k: string]: unknown | undefined;
  };
  input?: {
    [k: string]: unknown | undefined;
  };
  output?: {
    [k: string]: unknown | undefined;
  };
  use?: {
    [k: string]: unknown | undefined;
  };
  timeout?: unknown;
  do: {
    [k: string]: unknown | undefined;
  }[];
}
export interface WorkflowDocument {
  dsl: "1.0.0" | "1.0.1" | "1.1.0";
  /**
   * 必须等于应用 key
   */
  namespace: string;
  /**
   * 必须等于 metadata.name 中的 _ 替换为 - 后的结果
   */
  name: string;
  /**
   * 语义化版本号
   */
  version: string;
  title?: string;
  summary?: string;
  tags?: {
    [k: string]: unknown | undefined;
  };
  metadata?: {
    [k: string]: unknown | undefined;
  };
}
export interface WorkflowEval {
  /**
   * 必须写明 cel
   */
  language: "cel";
  mode?: "strict";
}
