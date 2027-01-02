/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export interface PrintTemplateResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "PrintTemplate";
  metadata: Metadata;
  spec: PrintTemplateSpec;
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
export interface PrintTemplateSpec {
  /**
   * 打印的对象
   */
  object: string;
  /**
   * 默认 record
   */
  mode?: "record" | "list";
  paper?: PrintPaper;
  /**
   * 展开的关联字段（ref），模板中写 .record.<字段>.<目标字段>
   */
  expand?:
    | []
    | [string]
    | [string, string]
    | [string, string, string]
    | [string, string, string, string]
    | [string, string, string, string, string];
  /**
   * 读取的组成关系（明细），模板中写 .lines.<关系名>
   */
  lines?:
    | []
    | [string]
    | [string, string]
    | [string, string, string]
    | [string, string, string, string]
    | [string, string, string, string, string];
  /**
   * 样式；不能 @import，url() 只能是 data: 地址
   */
  css?: string;
  /**
   * Go html/template 模板
   */
  body: string;
  watermark?: string;
  /**
   * 只对这些角色显示入口；不放宽读权限
   */
  roles?: string[];
}
export interface PrintPaper {
  /**
   * A4、A5、A3、Letter 或 <宽>x<高>mm，默认 A4
   */
  size?: string;
  orientation?: "portrait" | "landscape";
  /**
   * CSS margin 写法，单位 mm，如 12mm 10mm
   */
  margin?: string;
}
