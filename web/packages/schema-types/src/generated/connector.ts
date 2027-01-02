/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface ConnectorResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Connector";
  metadata: Metadata;
  spec: ConnectorSpec;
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
export interface ConnectorSpec {
  baseUrl: string;
  auth: ConnectorAuth;
  allowedPaths: [string, ...string[]];
  /**
   * 实际超时 = min(timeoutMs, 30000)，省略时 10000
   */
  timeoutMs?: number;
}
export interface ConnectorAuth {
  type: "none" | "basic" | "bearer" | "oauth2_client_credentials";
  secretRef?: string;
}
