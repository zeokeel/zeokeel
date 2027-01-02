/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface PostingResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Posting";
  metadata: Metadata;
  spec: PostingSpec;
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
export interface PostingSpec {
  /**
   * 源对象
   */
  object: string;
  /**
   * 源对象的流转名：执行这些流转时过账
   */
  on: [string, ...string[]];
  /**
   * 源对象的流转名：执行这些流转时冲销已过账的增量
   */
  reverseOn?: string[];
  /**
   * 组成关系名：按每一行明细过账（变量 line）；省略时按源记录本身过账
   */
  for?: string;
  /**
   * CEL：为假的行不过账
   */
  where?: string;
  /**
   * 目标对象（余额类对象）
   */
  target: string;
  /**
   * 目标定位：目标字段 → CEL，字段集合须等于目标的某个 unique 索引
   */
  key: {
    [k: string]: string | undefined;
  };
  /**
   * 找不到目标时新建；否则报错
   */
  create?: boolean;
  /**
   * 目标数值字段 → CEL 增量
   */
  increment?: {
    [k: string]: string | undefined;
  };
  /**
   * 目标字段 → CEL 赋值
   */
  set?: {
    [k: string]: string | undefined;
  };
}
