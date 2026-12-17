import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { Button, Drawer, Grid, Space } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import type { PersonalMcpServer } from './myMcp.ts'
import { type StdioDraft, stdioDraftFromServer, stdioErrors, stdioUpdateArgs } from './myMcpStdio.ts'
import { StdioMcpForm } from './StdioMcpForm.tsx'

/** 修改在电脑环境里运行的连接（ADR-413）：命令或离线安装包变了会重新安装；只改环境变量时下次使用重新启动。 */
export function StdioEditDrawer({
  editing,
  onClose,
  onSaved,
}: {
  editing: PersonalMcpServer
  onClose: () => void
  onSaved: (s: PersonalMcpServer) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const screens = Grid.useBreakpoint()
  const { busy, run } = useAction()
  const [d, setD] = useState<StdioDraft>(() => stdioDraftFromServer(editing))
  const [touched, setTouched] = useState(false)
  const save = () => {
    setTouched(true)
    if (Object.keys(stdioErrors(d)).length > 0) return
    void run(async () => {
      const s = await client.call<PersonalMcpServer>(
        'platform.federation.mine.stdio.update',
        stdioUpdateArgs(d, editing),
        idem(),
      )
      onSaved(s)
    })
  }
  return (
    <Drawer
      open
      onClose={onClose}
      title={t('myMcp.stdio.editTitle', { title: editing.title })}
      size={screens.md ? 520 : '100%'}
      data-zk="my-mcp-stdio-edit"
      destroyOnHidden
      footer={
        <Space style={{ justifyContent: 'flex-end', width: '100%' }}>
          <Button onClick={onClose}>{t('myMcp.cancel')}</Button>
          <Button type="primary" data-action="my-mcp-save" loading={busy} onClick={save}>
            {t('myMcp.save')}
          </Button>
        </Space>
      }
    >
      <StdioMcpForm
        d={d}
        set={(p) => setD((x) => ({ ...x, ...p }))}
        touched={touched}
        editing={editing}
        disabled={busy}
      />
    </Drawer>
  )
}
