/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface InboundResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Inbound";
  metadata: Metadata;
  spec: InboundSpec;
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
export interface InboundSpec {
  /**
   * 是否启用，默认 true
   */
  enabled?: boolean;
  auth: InboundAuthSpec;
  /**
   * 允许的来源地址（CIDR 或单个 IP）；省略时不限
   *
   * @maxItems 50
   */
  ipAllowlist?: string[];
  /**
   * 请求体格式：json（默认）、form、text、email（原始邮件，ADR-082）
   */
  accept?: "json" | "form" | "text" | "email";
  /**
   * 请求体上限（字节），默认 262144
   */
  maxBodyBytes?: number;
  /**
   * 每分钟最多接受的请求数，默认 60
   */
  rateLimit?: number;
  /**
   * CEL（变量 request）：为假时忽略该请求，返回 202
   */
  when?: string;
  /**
   * CEL（变量 request）→ 字符串：相同值的请求只处理一次
   */
  dedupe?: string;
  /**
   * 执行身份：system（默认）或服务账号的用户名
   */
  runAs?: string;
  /**
   * 同步调用本应用的一个能力
   */
  call?: InboundCall;
  /**
   * 写入事件 inbound.received，由流程订阅处理
   */
  emit?: InboundEmit;
  /**
   * call 模式的响应体
   */
  response?: InboundResponse;
}
export interface InboundAuthSpec {
  /**
   * hmac：请求签名；token：共享令牌
   */
  type: "hmac" | "token";
  /**
   * 应用密钥名（用途 inbound）
   */
  secretRef: string;
  /**
   * 签名头（hmac 必填）或令牌头（token，默认 X-Token）
   */
  header?: string;
  /**
   * token：令牌所在的查询参数（与 header 二选一）
   */
  query?: string;
  /**
   * hmac 算法，默认 sha256
   */
  algorithm?: "sha1" | "sha256" | "sha512";
  /**
   * 签名编码，默认 hex
   */
  encoding?: "hex" | "base64";
  /**
   * 签名或令牌前的固定前缀，如 sha256= 或 Bearer
   */
  prefix?: string;
  /**
   * 签名内容：body（默认）或 <时间戳>.<body>
   */
  payload?: "body" | "timestamp_body";
  /**
   * timestamp_body 的时间戳头（Unix 秒）
   */
  timestampHeader?: string;
}
export interface InboundCall {
  /**
   * 本应用的能力 ID，如 itsm.ticket.create
   */
  capability: string;
  /**
   * CEL（变量 request）→ 对象：能力参数
   */
  args?: string;
}
export interface InboundEmit {
  [k: string]: never | undefined;
}
export interface InboundResponse {
  /**
   * CEL（变量 request、result）：响应体；省略时为 {ok: true}
   */
  body?: string;
}
