import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient, type TestEnvInfo } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { builderKeys } from './api.ts'
import { InviteMembers } from './Members.tsx'

const info = (status: TestEnvInfo['status']): TestEnvInfo => ({
  status,
  inSync: true,
  members: 0,
  usage: { mutations7d: 0 },
  records: {},
  interceptedEffects: 0,
})

function render(qc: QueryClient) {
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient({ transport: async () => new Response('{}') })}>
        <InviteMembers app="crm" env="test" />
      </RendererProvider>
    </QueryClientProvider>,
  )
}

describe('InviteMembers（测试版成员，第 6.20.6 节）', () => {
  it('测试版未创建：不调用 crm.role.list（测试版能力分区不存在），提示先创建测试版', async () => {
    const qc = new QueryClient()
    qc.setQueryData(builderKeys.testenv('crm'), info('none'))
    const html = await render(qc)
    expect(html).toContain('测试版创建后即可邀请同事试用')
    expect(html).not.toContain('ant-skeleton')
    expect(html).not.toContain('data-action="invite"')
  })
  it('测试版已就绪：显示邀请表单', async () => {
    const qc = new QueryClient()
    qc.setQueryData(builderKeys.testenv('crm'), info('ready'))
    qc.setQueryData(['builder.members', 'crm', 'test', true], { roles: [], members: [] })
    const html = await render(qc)
    expect(html).toContain('data-action="invite"')
  })
})
