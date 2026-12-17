import type { JsonFormsRendererRegistryEntry } from '@jsonforms/core'
import { controlRenderers } from './controls.tsx'
import { layoutRenderers } from './layouts.tsx'
import { subtableRenderers } from './SubtableControl.tsx'

/** antd 6 渲染器集合（packages/jsonforms-antd，第 12.3.3 节）。 */
export const antdRenderers: JsonFormsRendererRegistryEntry[] = [
  ...layoutRenderers,
  ...controlRenderers,
  ...subtableRenderers,
]
