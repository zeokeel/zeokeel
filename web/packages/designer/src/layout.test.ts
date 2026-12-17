import { describe, expect, it } from 'vitest'
import { layoutKey, readLayout, withLayout, workflowGraph, writeLayout } from './layout.ts'
import { editResource, listResources } from './source.ts'

const OBJ = `apiVersion: corp.example.org/v1
kind: Object
metadata:
  name: deal   # 商机
  title: 商机
spec: {}
`
const value = (src: string) => listResources(src)[0]?.value as never

describe('节点位置持久化（注解 <api-group>/layout，第 5.3.1 节）', () => {
  it('layoutKey 取资源 apiVersion 的组名', () => {
    expect(layoutKey(value(OBJ))).toBe('corp.example.org/layout')
    expect(layoutKey({} as never)).toBe('paas.example.com/layout')
  })

  it('writeLayout 写入取整的坐标（JSON 字符串），保留注释；readLayout 读回', () => {
    const out = editResource(OBJ, 0, (d) => writeLayout(d, 'stateMachine', { lead: { x: 10.4, y: -3.6 } }))
    expect(out).toContain('# 商机')
    const ann = (value(out) as { metadata: { annotations: Record<string, string> } }).metadata.annotations
    expect(JSON.parse(ann['corp.example.org/layout'] as string)).toEqual({ stateMachine: { lead: [10, -4] } })
    expect(readLayout(value(out), 'stateMachine')).toEqual({ lead: { x: 10, y: -4 } })
    expect(readLayout(value(out), 'relations')).toEqual({})
  })

  it('writeLayout 合并同一图中的已有坐标、保留其他图；keep 给出时丢弃已不存在的节点', () => {
    let out = editResource(OBJ, 0, (d) => writeLayout(d, 'stateMachine', { a: { x: 1, y: 1 }, b: { x: 2, y: 2 } }))
    out = editResource(out, 0, (d) => writeLayout(d, 'relations', { self: { x: 5, y: 5 } }))
    out = editResource(out, 0, (d) => writeLayout(d, 'stateMachine', { c: { x: 3, y: 3 } }, ['a', 'c']))
    expect(readLayout(value(out), 'stateMachine')).toEqual({ a: { x: 1, y: 1 }, c: { x: 3, y: 3 } })
    expect(readLayout(value(out), 'relations')).toEqual({ self: { x: 5, y: 5 } })
  })

  it('注解内容损坏时忽略', () => {
    const bad = { apiVersion: 'paas.example.com/v1', metadata: { annotations: { 'paas.example.com/layout': '{x' } } }
    expect(readLayout(bad as never, 'workflow')).toEqual({})
    const bad2 = { metadata: { annotations: { 'paas.example.com/layout': '{"workflow":{"a":[1]}}' } } }
    expect(readLayout(bad2 as never, 'workflow')).toEqual({})
  })

  it('withLayout：保存的坐标覆盖自动布局，只取图中存在的节点', () => {
    expect(withLayout({ a: { x: 0, y: 0 }, b: { x: 1, y: 1 } }, { b: { x: 9, y: 9 }, z: { x: 7, y: 7 } })).toEqual({
      a: { x: 0, y: 0 },
      b: { x: 9, y: 9 },
    })
  })
})

describe('workflowGraph', () => {
  it('顶层任务列表为 workflow，嵌套层带路径', () => {
    expect(workflowGraph(['spec', 'do'])).toBe('workflow')
    expect(workflowGraph(['spec', 'do', 0, 'loop', 'do'])).toBe('workflow:do.0.loop.do')
  })
})
