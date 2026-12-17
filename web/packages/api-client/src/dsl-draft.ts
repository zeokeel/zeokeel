// DSL 草稿能力（<app>.dsl.schema / draft.get / draft.save / draft.validate / publish）的输入输出。
// 结构取自后端 internal/schema（specs.go、draft.go）与 internal/schema/dsl.Diagnostic，供可视化建模使用。

import type { DraftPlanOutput } from './platform.ts'

/** 一条校验诊断（第 5.16 节）。 */
export interface DslDiagnostic {
  severity: 'error' | 'warning'
  /** 第 5.16 节的步骤号 1–8。 */
  step: number
  code: string
  /** 文档序号（0 起）；-1 表示与具体文档无关。 */
  doc: number
  kind?: string
  name?: string
  /** JSON Pointer（RFC 6901），相对资源根。 */
  path: string
  /** 在提交文本（draft.save）或草稿拼接文本（draft.validate）中的行号，1 起。 */
  line?: number
  column?: number
  message: string
}

/** <app>.dsl.schema 的输出：各 kind 的 JSON Schema。 */
export interface DslSchemaOutput {
  schemas: Record<string, Record<string, unknown>>
}

/** <app>.dsl.get / <app>.dsl.draft.get 的输出（后端 schema.Version）。 */
export interface DslVersion {
  id: string
  versionNo: number | null
  status: string
  contentHash: string
  /** 规范化 JSON：{resources: [...]}。 */
  content?: { resources: unknown[] }
  /** 各资源的原始 YAML 文本，键为资源稳定 ID。 */
  sources?: Record<string, string>
  /** 按 (kind, name) 顺序拼接的多文档 YAML。 */
  source?: string
  updatedAt?: string
}

/** <app>.dsl.versions 的项（已发布版本，不含内容）。 */
export interface DslVersionItem {
  id: string
  versionNo: number
  status: string
  contentHash: string
  migrationId?: string
  publishedBy?: string
  publishedAt?: string
  updatedAt?: string
  /** 业务语言的变更摘要（ADR-043；旧后端没有）。 */
  summary?: string
}

/** <app>.dsl.versions 的输出（版本号降序）。 */
export interface DslVersionsOutput {
  items: DslVersionItem[]
}

/** <app>.dsl.draft.save 的输入：完整的多文档 YAML。 */
export interface DraftSaveInput {
  source: string
}

/** 平台为缺少稳定 ID 的元素分配的 ID（后端 dsl.AssignedID，字段名为 Go 默认的大写形式）。 */
export interface AssignedId {
  Doc: number
  Kind: string
  Name: string
  Path: string
  ID: string
}

/** <app>.dsl.draft.save 的输出（后端 schema.SaveResult）。 */
export interface DraftSaveOutput {
  id: string
  contentHash: string
  updatedAt?: string
  valid: boolean
  diagnostics: DslDiagnostic[] | null
  assignedIds: AssignedId[]
}

/** <app>.dsl.draft.validate 的输出。 */
export interface DraftValidateOutput {
  valid: boolean
  diagnostics: DslDiagnostic[] | null
}

/** <app>.dsl.publish 的输入：contentHash 取 draft.plan 返回的 contentHash，指定时草稿内容必须未变。 */
export interface DslPublishArgs {
  contentHash?: string
}

/** <app>.dsl.rollback 的输入（ADR-097）：toVersion 为 dsl.versions 中的版本号；replaceDraft 覆盖未发布的草稿。 */
export interface DslRollbackArgs {
  toVersion: number
  replaceDraft?: boolean
}

/**
 * <app>.dsl.rollback 与 platform.app.import（targetApp 升级导入）的输出（后端 schema.ReleaseResult）：
 * 保存的草稿、迁移计划（草稿有错误时省略）与回收站保留天数。
 */
export interface DslReleaseOutput {
  draft: Pick<DraftSaveOutput, 'contentHash' | 'valid' | 'diagnostics'> & Partial<DraftSaveOutput>
  plan?: DraftPlanOutput
  trashDays: number
  /** 只在预览（dryRun，ADR-104）中出现：已有内容不同的未发布修改，确认后会被覆盖。 */
  replacesDraft?: boolean
}
