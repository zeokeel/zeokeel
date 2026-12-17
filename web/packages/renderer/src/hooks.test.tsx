import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { PickerSource } from '@zeokeel/ui'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { useLabeledRowsFrom } from './index.ts'
import type { ObjectSchema } from './schema.ts'

const schema: ObjectSchema = {
  type: 'object',
  properties: { owner: { type: 'string', format: 'uuid', 'x-zeokeel-type': 'user' } },
} as ObjectSchema

const source: PickerSource = {
  search: async () => [],
  resolve: async (_k, ids) => ids.map((id) => ({ value: id, label: `名-${id}` })),
  upload: async () => ({ id: 'f', name: 'f' }),
}

function Probe({ src }: { src: PickerSource | undefined }) {
  const rows = useLabeledRowsFrom(src, [{ id: 'r1', owner: 'u1' }], schema)
  return <span>{JSON.stringify(rows[0]?.owner)}</span>
}

describe('useLabeledRowsFrom（不依赖 PickerSourceProvider，移动端用）', () => {
  it('已解析的人员显示名换成 {id,title}；source 未就绪时原样返回', () => {
    const qc = new QueryClient()
    qc.setQueryData(['entity-names', ['u1'], []], new Map([['u1', '张三']]))
    const html = renderToString(
      <QueryClientProvider client={qc}>
        <Probe src={source} />
        <Probe src={undefined} />
      </QueryClientProvider>,
    )
    expect(html).toContain('张三')
    expect(html).toContain('&quot;u1&quot;')
  })
})
