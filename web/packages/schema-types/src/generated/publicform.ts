/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface PublicFormResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "PublicForm";
  metadata: Metadata;
  spec: PublicFormSpec;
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
export interface PublicFormSpec {
  /**
   * 提交后创建记录的对象
   */
  object: string;
  /**
   * 外部人员可填写的字段
   *
   * @maxItems 50
   */
  fields: [string, ...string[]];
  /**
   * 布局：同一对象、purpose 含 create 的 Form
   */
  form?: string;
  /**
   * 字段 → CEL 默认值（变量 request）
   */
  defaults?: {
    [k: string]: string | undefined;
  };
  identity?: PublicFormIdentity;
  /**
   * 创建记录的身份：system（默认）或服务账号的用户名
   */
  runAs?: string;
  antiSpam?: PublicFormAntiSpam;
  /**
   * 是否接受提交，默认 true
   */
  enabled?: boolean;
  /**
   * 截止日期（含当天，应用时区）
   */
  until?: string;
  /**
   * 表单上方的说明
   */
  intro?: string;
  /**
   * 提交成功的提示，可用 {字段名} 引用新记录的值
   */
  success?: string;
  /**
   * 提交按钮文字，默认 提交
   */
  submitLabel?: string;
  /**
   * 提交后可凭链接查看进度
   */
  status?: PublicFormStatusSpec;
}
export interface PublicFormIdentity {
  /**
   * none：匿名；email：需要邮箱验证码
   */
  mode: "none" | "email";
  /**
   * mode = email 时保存邮箱的字段（email 类型，须在 fields 中）
   */
  emailField?: string;
}
export interface PublicFormAntiSpam {
  /**
   * 浏览器工作量证明难度（位），默认 16，0 关闭
   */
  proofOfWork?: number;
  /**
   * 蜜罐字段，默认 true
   */
  honeypot?: boolean;
  /**
   * 最短填写时间（秒），默认 3
   */
  minSeconds?: number;
  /**
   * 每个 IP 每小时最多提交次数，默认 10
   */
  perIpPerHour?: number;
  /**
   * 每天最多提交总数，默认 500
   */
  perDay?: number;
}
export interface PublicFormStatusSpec {
  /**
   * 进度页显示的字段
   */
  fields:
    | [string]
    | [string, string]
    | [string, string, string]
    | [string, string, string, string]
    | [string, string, string, string, string]
    | [string, string, string, string, string, string]
    | [string, string, string, string, string, string, string]
    | [string, string, string, string, string, string, string, string]
    | [string, string, string, string, string, string, string, string, string]
    | [string, string, string, string, string, string, string, string, string, string]
    | [string, string, string, string, string, string, string, string, string, string, string]
    | [string, string, string, string, string, string, string, string, string, string, string, string]
    | [string, string, string, string, string, string, string, string, string, string, string, string, string]
    | [string, string, string, string, string, string, string, string, string, string, string, string, string, string]
    | [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string
      ]
    | [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string
      ]
    | [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string
      ]
    | [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string
      ]
    | [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string
      ]
    | [
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string,
        string
      ];
  /**
   * 进度链接有效天数，默认 180
   */
  days?: number;
}
