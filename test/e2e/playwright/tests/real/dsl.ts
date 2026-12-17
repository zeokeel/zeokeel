// real 用例共用的"在 DSL 编辑器中编辑草稿"（文本变换在 support/dsl-transforms.ts）。
import type { DslEditorPage } from '../../pages/index.ts'
import { currentSource, expect, perDoc, type Session } from '../../support/real.ts'

/**
 * 在 DSL 编辑器中编辑整份草稿：取当前源文本（草稿或发布版本），对每个资源文档应用 change，替换编辑器内容。
 * 之后由编辑器的"发布"保存草稿并生成计划（第 12.5 节）。
 */
export async function editSourceInUi(
  dsl: DslEditorPage,
  admin: Session,
  change: (doc: string) => string,
): Promise<void> {
  const src = await currentSource(admin)
  const next = perDoc(change)(src)
  expect(next, '变换没有改变 DSL').not.toBe(src)
  await dsl.replaceSource(next)
}
