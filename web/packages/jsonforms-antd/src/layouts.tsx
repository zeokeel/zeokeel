// 布局渲染器：VerticalLayout、HorizontalLayout、Group、Categorization（antd Tabs）、Label（第 12.3.3 节）。

import {
  type Categorization,
  type Category,
  isVisible,
  type JsonFormsRendererRegistryEntry,
  type LabelElement,
  type Layout,
  type LayoutProps,
  type OwnPropsOfRenderer,
  rankWith,
  uiTypeIs,
} from '@jsonforms/core'
import { JsonFormsDispatch, useJsonForms, withJsonFormsLayoutProps } from '@jsonforms/react'
import { cssVar, tokens } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { Badge, Col, Flex, Row, Tabs, Typography } from 'antd'
import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { REVEAL_FIELD_EVENT } from './reveal.ts'

function Children({ p }: { p: LayoutProps }) {
  const layout = p.uischema as Layout
  return (
    <>
      {layout.elements.map((el, i) => (
        <JsonFormsDispatch
          // biome-ignore lint/suspicious/noArrayIndexKey: UI Schema 元素没有稳定 ID，顺序固定
          key={i}
          uischema={el}
          schema={p.schema}
          path={p.path}
          enabled={p.enabled}
          renderers={p.renderers}
          cells={p.cells}
        />
      ))}
    </>
  )
}

function Vertical(p: LayoutProps) {
  if (!p.visible) return null
  return (
    <Flex vertical data-layout="vertical">
      <Children p={p} />
    </Flex>
  )
}

function Horizontal(p: LayoutProps) {
  if (!p.visible) return null
  const layout = p.uischema as Layout
  const span = Math.max(1, Math.floor(24 / Math.max(1, layout.elements.length)))
  return (
    <Row gutter={16} data-layout="horizontal">
      {layout.elements.map((el, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: UI Schema 元素没有稳定 ID，顺序固定
        <Col key={i} xs={24} md={span}>
          <JsonFormsDispatch
            uischema={el}
            schema={p.schema}
            path={p.path}
            enabled={p.enabled}
            renderers={p.renderers}
            cells={p.cells}
          />
        </Col>
      ))}
    </Row>
  )
}

function Group(p: LayoutProps) {
  if (!p.visible) return null
  return (
    // 带标题的分节（标题 + 分隔线），不是卡片：表单外层已是卡片，避免卡里套卡（ADR-140）
    <section data-layout="group" style={{ marginBottom: tokens.space[6] }}>
      {p.label && (
        <h3
          style={{
            margin: `0 0 ${tokens.space[4]}px`,
            paddingBottom: tokens.space[2],
            borderBottom: `1px solid ${cssVar('color.split')}`,
            fontSize: tokens.font.size.md,
            fontWeight: tokens.font.weight.semibold,
            color: cssVar('color.text'),
          }}
        >
          {p.label}
        </h3>
      )}
      <Children p={p} />
    </section>
  )
}

/** 元素（及其子元素）中 Control 指向的顶层字段名。 */
function controlFields(el: unknown, out = new Set<string>()): Set<string> {
  if (!el || typeof el !== 'object') return out
  const o = el as { type?: unknown; scope?: unknown; elements?: unknown }
  if (o.type === 'Control' && typeof o.scope === 'string') {
    const m = /^#\/properties\/([^/]+)/.exec(o.scope)
    if (m?.[1]) out.add(m[1])
  }
  if (Array.isArray(o.elements)) for (const c of o.elements) controlFields(c, out)
  return out
}

/** 错误对应的顶层字段名（required 错误归到缺失字段）。 */
function topField(e: ErrorObject): string | undefined {
  const seg = e.instancePath.split('/').filter(Boolean)[0]
  if (seg) return seg
  const missing = e.keyword === 'required' ? (e.params as { missingProperty?: unknown }).missingProperty : undefined
  return typeof missing === 'string' ? missing : undefined
}

/**
 * 页签：显示校验错误时页签标题带错误字段数；所有页签预先渲染（隐藏），错误汇总与提交时可以找到并聚焦任意页签里的字段——
 * 字段上派发 REVEAL_FIELD_EVENT 时切换到它所在的页签。
 */
function CategorizationTabs(p: LayoutProps) {
  const ctx = useJsonForms()
  const id = useId()
  const [active, setActive] = useState('0')
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const on = (e: Event) => {
      const pane = (e.target as Element | null)?.closest?.(`[data-category^="${id}:"]`)
      const key = pane?.getAttribute('data-category')?.slice(id.length + 1)
      if (key !== undefined) setActive(key)
    }
    el.addEventListener(REVEAL_FIELD_EVENT, on)
    return () => el.removeEventListener(REVEAL_FIELD_EVENT, on)
  }, [id])
  if (!p.visible) return null
  const cat = p.uischema as Categorization
  const data = ctx.core?.data
  const ajv = ctx.core?.ajv
  const categories = cat.elements.filter(
    (c): c is Category => c.type === 'Category' && (!ajv || isVisible(c, data, p.path, ajv, ctx.config)),
  )
  const show = ctx.core?.validationMode === 'ValidateAndShow'
  const errorFields = new Set(
    show
      ? [...(ctx.core?.errors ?? []), ...(ctx.core?.additionalErrors ?? [])]
          .map((e) => topField(e as ErrorObject))
          .filter((x): x is string => x !== undefined)
      : [],
  )
  const items = categories.map((c, i) => {
    const n = [...controlFields(c)].filter((f) => errorFields.has(f)).length
    return {
      key: String(i),
      forceRender: true,
      label: (
        <span>
          {c.label}
          {n > 0 && (
            <Badge count={n} size="small" data-role="tab-errors" style={{ marginInlineStart: 6 }} title={String(n)} />
          )}
        </span>
      ),
      children: (
        <div data-category={`${id}:${i}`}>
          <Children p={{ ...p, uischema: c, visible: true } as LayoutProps} />
        </div>
      ) as ReactNode,
    }
  })
  const current = Number(active) < items.length ? active : '0'
  return (
    <div ref={ref}>
      <Tabs items={items} activeKey={current} onChange={setActive} data-layout="categorization" />
    </div>
  )
}

function Label({ uischema, visible }: OwnPropsOfRenderer & { visible?: boolean }) {
  if (visible === false) return null
  const el = uischema as LabelElement
  return (
    <Typography.Paragraph type="secondary" data-layout="label">
      {el.text}
    </Typography.Paragraph>
  )
}

function LabelWithRules(p: LayoutProps) {
  return <Label uischema={p.uischema} visible={p.visible} />
}

export const layoutRenderers: JsonFormsRendererRegistryEntry[] = [
  { tester: rankWith(2, uiTypeIs('VerticalLayout')), renderer: withJsonFormsLayoutProps(Vertical) },
  { tester: rankWith(2, uiTypeIs('HorizontalLayout')), renderer: withJsonFormsLayoutProps(Horizontal) },
  { tester: rankWith(2, uiTypeIs('Group')), renderer: withJsonFormsLayoutProps(Group) },
  { tester: rankWith(2, uiTypeIs('Categorization')), renderer: withJsonFormsLayoutProps(CategorizationTabs) },
  { tester: rankWith(2, uiTypeIs('Label')), renderer: withJsonFormsLayoutProps(LabelWithRules) },
]
