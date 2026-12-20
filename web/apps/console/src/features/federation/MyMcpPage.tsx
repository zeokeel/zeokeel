import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, PageHeader, px, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Drawer, Form, Grid, Input, Radio, Skeleton, Space, Typography } from 'antd'
import { useState } from 'react'
import { Link, useLocation } from 'react-router'
import { PageGuide } from '../../shared/PageGuide.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AddMcpWizard } from './AddMcpWizard.tsx'
import { McpConnectionCard } from './McpConnectionCard.tsx'
import { McpToolList } from './McpToolList.tsx'
import { cardHighlighted } from './mcpAuth.ts'
import {
  addArgs,
  draftErrors,
  draftFromServer,
  emptyDraft,
  type McpDraft,
  type McpPreset,
  MY_MCP_KEY,
  type PersonalMcpList,
  type PersonalMcpServer,
  type PersonalMcpTestResult,
  pendingPresets,
  testArgs,
  updateArgs,
} from './myMcp.ts'
import { StdioEditDrawer } from './StdioEditDrawer.tsx'

export { McpToolList } from './McpToolList.tsx'

/** 添加 / 编辑抽屉：先测试连接看到工具，再保存。 */
function EditDrawer({
  open,
  editing,
  allowed,
  onClose,
  onSaved,
}: {
  open: boolean
  editing: PersonalMcpServer | null
  allowed: boolean
  onClose: () => void
  onSaved: (s: PersonalMcpServer) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const screens = Grid.useBreakpoint()
  const { busy, run } = useAction()
  const [d, setD] = useState<McpDraft>(() => (editing ? draftFromServer(editing) : emptyDraft()))
  const [touched, setTouched] = useState(false)
  const [test, setTest] = useState<PersonalMcpTestResult | null>(null)
  const [testing, setTesting] = useState(false)
  const errs = draftErrors(d)
  // 登录授权的连接：地址不能改、不用令牌（ADR-380）
  const signedIn = editing?.authKind === 'oauth'
  const show = (k: 'title' | 'url' | 'headers') => (touched && errs[k] ? t(errs[k] as string) : undefined)
  const set = (patch: Partial<McpDraft>) => {
    setD((x) => ({ ...x, ...patch }))
    setTest(null)
  }
  const doTest = async () => {
    setTouched(true)
    if (errs.url || errs.headers) return
    setTesting(true)
    try {
      const r = await client.call<PersonalMcpTestResult>(
        'platform.federation.mine.test',
        testArgs(d, editing ?? undefined),
      )
      setTest(r)
    } catch (e) {
      setTest({ ok: false, toolCount: 0, tools: [], error: errorText(t, e) })
    } finally {
      setTesting(false)
    }
  }
  const save = () => {
    setTouched(true)
    if (Object.keys(errs).length > 0) return
    void run(async () => {
      const s = editing
        ? await client.call<PersonalMcpServer>('platform.federation.mine.update', updateArgs(d, editing), idem())
        : await client.call<PersonalMcpServer>('platform.federation.mine.add', addArgs(d), idem())
      onSaved(s)
    })
  }
  const rows = d.headers.length > 0 ? d.headers : [{ name: '', value: '' }]
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={editing ? t('myMcp.editTitle', { title: editing.title }) : t('myMcp.addTitle')}
      size={screens.md ? 520 : '100%'}
      data-zk="my-mcp-drawer"
      destroyOnHidden
      footer={
        <Space style={{ justifyContent: 'flex-end', width: '100%', flexWrap: 'wrap' }}>
          <Button onClick={onClose}>{t('myMcp.cancel')}</Button>
          <Button data-action="my-mcp-test" loading={testing} disabled={!allowed} onClick={() => void doTest()}>
            {t('myMcp.test')}
          </Button>
          <Button
            type="primary"
            data-action="my-mcp-save"
            loading={busy}
            disabled={!allowed && !editing}
            onClick={save}
          >
            {t('myMcp.save')}
          </Button>
        </Space>
      }
    >
      <Form layout="vertical" requiredMark="optional" onFinish={save}>
        <Form.Item
          label={t('myMcp.field.title')}
          required
          validateStatus={show('title') ? 'error' : ''}
          help={show('title')}
        >
          <Input
            data-field="title"
            value={d.title}
            maxLength={100}
            placeholder={t('myMcp.field.titlePh')}
            onChange={(e) => set({ title: e.target.value })}
          />
        </Form.Item>
        <Form.Item
          label={t('myMcp.field.url')}
          required
          validateStatus={show('url') ? 'error' : ''}
          help={show('url')}
          extra={signedIn ? t('myMcp.field.urlLocked') : t('myMcp.field.urlHelp')}
        >
          <Input
            data-field="url"
            value={d.url}
            disabled={signedIn}
            placeholder="http://10.0.0.8:8080/mcp"
            onChange={(e) => set({ url: e.target.value })}
          />
        </Form.Item>
        <Form.Item label={t('myMcp.field.transport')} extra={t('myMcp.field.transportHelp')}>
          <Radio.Group
            data-field="transport"
            value={d.transport}
            onChange={(e) => set({ transport: e.target.value })}
            options={[
              { value: 'streamable', label: t('myMcp.transport.streamable') },
              { value: 'sse', label: t('myMcp.transport.sse') },
            ]}
          />
        </Form.Item>
        <Form.Item
          hidden={signedIn}
          label={t('myMcp.field.token')}
          extra={editing?.authSet && !d.clearToken ? t('myMcp.field.tokenKeep') : t('myMcp.field.tokenHelp')}
        >
          <Space.Compact style={{ width: '100%' }}>
            <Input.Password
              data-field="token"
              autoComplete="new-password"
              value={d.token}
              placeholder={editing?.authSet && !d.clearToken ? t('myMcp.tokenSet') : ''}
              onChange={(e) => set({ token: e.target.value, clearToken: false })}
            />
            {editing?.authSet && !d.clearToken && (
              <Button data-action="my-mcp-clear-token" onClick={() => set({ clearToken: true, token: '' })}>
                {t('myMcp.clearToken')}
              </Button>
            )}
          </Space.Compact>
          {d.clearToken && (
            <Typography.Text type="warning" style={{ fontSize: tokens.font.size.xs }}>
              {t('myMcp.tokenWillClear')}
            </Typography.Text>
          )}
        </Form.Item>
        <Form.Item
          label={t('myMcp.field.headers')}
          validateStatus={show('headers') ? 'error' : ''}
          help={show('headers')}
          extra={t('myMcp.field.headersHelp')}
        >
          {!d.headersTouched ? (
            <Space wrap>
              <Typography.Text type="secondary">
                {editing && editing.headerNames.length > 0
                  ? t('myMcp.headersSet', { names: editing.headerNames.join('、') })
                  : t('myMcp.headersNone')}
              </Typography.Text>
              <Button
                size="small"
                data-action="my-mcp-reset-headers"
                onClick={() => set({ headersTouched: true, headers: [] })}
              >
                {editing && editing.headerNames.length > 0 ? t('myMcp.headersReset') : t('myMcp.headersAdd')}
              </Button>
            </Space>
          ) : (
            <div style={{ display: 'grid', gap: tokens.space[2] }}>
              {rows.map((r, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 键值行无稳定 ID
                <Space.Compact key={i} style={{ width: '100%' }}>
                  <Input
                    data-field={`header-name-${i}`}
                    style={{ width: '40%' }}
                    placeholder={t('myMcp.headerName')}
                    value={r.name}
                    onChange={(e) => {
                      const next = rows.slice()
                      next[i] = { ...r, name: e.target.value }
                      set({ headers: next })
                    }}
                  />
                  <Input.Password
                    data-field={`header-value-${i}`}
                    autoComplete="new-password"
                    placeholder={t('myMcp.headerValue')}
                    value={r.value}
                    onChange={(e) => {
                      const next = rows.slice()
                      next[i] = { ...r, value: e.target.value }
                      set({ headers: next })
                    }}
                  />
                  <Button
                    aria-label={t('myMcp.headerRemove')}
                    icon={<DeleteOutlined />}
                    onClick={() => set({ headers: rows.filter((_, j) => j !== i) })}
                  />
                </Space.Compact>
              ))}
              <Button
                size="small"
                icon={<PlusOutlined />}
                style={{ justifySelf: 'start' }}
                onClick={() => set({ headers: [...rows, { name: '', value: '' }] })}
              >
                {t('myMcp.headerAdd')}
              </Button>
            </div>
          )}
        </Form.Item>
      </Form>
      {test && (
        <div data-zk="my-mcp-test-result" data-ok={test.ok ? 'true' : 'false'}>
          {test.ok ? (
            <Alert
              type="success"
              showIcon
              title={t('myMcp.testOk', { count: test.toolCount })}
              description={<McpToolList tools={test.tools} />}
            />
          ) : (
            <Alert type="error" showIcon title={t('myMcp.testFail')} description={test.error} />
          )}
        </div>
      )}
      {!test && !editing && (
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t('myMcp.testHint')}
        </Typography.Text>
      )}
    </Drawer>
  )
}

/**
 * 我的 MCP 连接（第 10.14.10 节，ADR-342）。embedded：嵌在"连接器"页的"自定义连接"组里（第 23.5.7.2 节，ADR-386），
 * 不显示页头与说明，只保留添加按钮。
 */
export function MyMcpPage({ embedded = false }: { embedded?: boolean } = {}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [drawer, setDrawer] = useState<{ editing: PersonalMcpServer | null; preset?: McpPreset } | null>(null)
  // 直达并高亮：助理提示 "授权已过期"（?reauthorize=<id>，ADR-380）、会话菜单 "去查看"（?mcp=<id>，r7 遗留 3）
  const search = useLocation().search
  const q = useQuery({
    queryKey: MY_MCP_KEY,
    queryFn: () => client.call<PersonalMcpList>('platform.federation.mine.list', {}),
    // 有连接在安装时定时刷新（安装在后台进行，ADR-413）
    refetchInterval: (qq) =>
      qq.state.data?.servers.some((x) => x.stdio?.installState === 'installing') ? 3000 : false,
  })
  const allowed = q.data?.allowed ?? true
  const servers = q.data?.servers ?? []
  const full = servers.length >= (q.data?.max ?? 20)
  const presets = q.data && allowed ? pendingPresets(q.data) : []
  const refresh = () => qc.invalidateQueries({ queryKey: MY_MCP_KEY })
  const act = (fn: () => Promise<unknown>, ok: string) =>
    void run(async () => {
      await fn()
      void message.success(ok)
      await refresh()
    })
  const addButton = (
    <Button
      type="primary"
      icon={<PlusOutlined />}
      data-action="my-mcp-add"
      disabled={!allowed || full}
      title={full ? t('myMcp.full', { max: q.data?.max ?? 20 }) : undefined}
      onClick={() => setDrawer({ editing: null })}
    >
      {t('myMcp.add')}
    </Button>
  )
  return (
    <div data-zk="my-mcp" style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      {embedded ? (
        servers.length > 0 && <div style={{ display: 'flex', justifyContent: 'flex-end' }}>{addButton}</div>
      ) : (
        <>
          <PageHeader title={t('myMcp.title')} actions={servers.length > 0 ? addButton : undefined} />
          <PageGuide
            text={{
              whatLabel: t('connections.guide.whatLabel'),
              what: t('myMcp.guide.what'),
              todoLabel: t('connections.guide.todoLabel'),
              todo: t('myMcp.guide.todo'),
            }}
          />
        </>
      )}
      {!allowed && (
        <Alert
          data-zk="my-mcp-admin-off"
          type="warning"
          showIcon
          title={t('myMcp.adminOff')}
          description={t('myMcp.adminOffDesc')}
        />
      )}
      {q.isLoading ? (
        <Card>
          <Skeleton active />
        </Card>
      ) : q.error && q.data === undefined ? (
        <Card>
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        </Card>
      ) : servers.length === 0 ? (
        <Card>
          <EmptyState
            illustration="apps"
            title={t(embedded ? 'myMcp.customEmpty' : 'myMcp.empty')}
            description={t('myMcp.emptyDesc')}
            action={allowed ? addButton : undefined}
          />
        </Card>
      ) : (
        <div style={{ display: 'grid', gap: tokens.space[3] }}>
          {servers.map((s) => (
            <McpConnectionCard
              key={s.id}
              s={s}
              allowed={allowed}
              busy={busy}
              highlight={cardHighlighted(s, search)}
              onReauthorized={() => void refresh()}
              onToggle={(on) =>
                act(
                  () => client.call('platform.federation.mine.update', { id: s.id, enabled: on }, idem()),
                  on ? t('myMcp.enabledOk') : t('myMcp.disabledOk'),
                )
              }
              onEdit={() => setDrawer({ editing: s })}
              onRefresh={() =>
                act(() => client.call('platform.federation.mine.refresh', { id: s.id }, idem()), t('myMcp.refreshed'))
              }
              onDelete={() =>
                act(() => client.call('platform.federation.mine.delete', { id: s.id }, idem()), t('myMcp.deleted'))
              }
              onReinstall={() =>
                act(
                  () => client.call('platform.federation.mine.stdio.reinstall', { id: s.id }, idem()),
                  t('myMcp.stdio.reinstalling'),
                )
              }
              onRestart={() =>
                act(
                  () => client.call('platform.federation.mine.stdio.restart', { id: s.id }, idem()),
                  t('myMcp.stdio.restarted'),
                )
              }
            />
          ))}
        </div>
      )}
      {presets.length > 0 && (
        <section
          data-zk="my-mcp-presets"
          aria-labelledby="my-mcp-presets-title"
          style={{ display: 'grid', gap: tokens.space[2] }}
        >
          <div>
            <Typography.Text strong id="my-mcp-presets-title">
              {t('myMcp.presets.title')}
            </Typography.Text>
            <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
              {t('myMcp.presets.hint')}
            </div>
          </div>
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: `repeat(auto-fill, minmax(min(100%, ${px(240)}), 1fr))`,
              gap: tokens.space[3],
            }}
          >
            {presets.map((p) => (
              <Card key={p.key} size="small" data-zk="my-mcp-preset" data-key={p.key}>
                <div style={{ display: 'flex', gap: tokens.space[3], alignItems: 'flex-start' }}>
                  <div style={{ flex: 1, minWidth: 0 }}>
                    <Typography.Text strong>{p.title}</Typography.Text>
                    <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                      {p.description}
                    </div>
                  </div>
                  <Button
                    size="small"
                    data-action="my-mcp-preset-connect"
                    data-key={p.key}
                    disabled={full}
                    onClick={() => setDrawer({ editing: null, preset: p })}
                  >
                    {t('myMcp.presets.connect')}
                  </Button>
                </div>
              </Card>
            ))}
          </div>
        </section>
      )}
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('myMcp.otherTools')} <Link to="/me/mcp">{t('mcpConnect.nav')}</Link>
      </Typography.Text>
      {drawer && !drawer.editing && (
        <AddMcpWizard
          open
          allowed={allowed}
          preset={drawer.preset}
          onClose={() => {
            setDrawer(null)
            void refresh()
          }}
          onAdded={(s) => {
            setDrawer(null)
            if (s?.stdio?.installState === 'installing') void message.info(t('myMcp.stdio.installing'))
            else if (s?.lastError) void message.warning(t('myMcp.savedWithError'))
            else void message.success(t('myMcp.wizard.saved', { count: s?.toolCount ?? 0 }))
            void refresh()
          }}
        />
      )}
      {drawer?.editing && drawer.editing.transport === 'stdio' && (
        <StdioEditDrawer
          editing={drawer.editing}
          onClose={() => setDrawer(null)}
          onSaved={(s) => {
            setDrawer(null)
            void message.success(
              s.stdio?.installState === 'installing' ? t('myMcp.stdio.savedReinstall') : t('myMcp.stdio.saved'),
            )
            void refresh()
          }}
        />
      )}
      {drawer?.editing && drawer.editing.transport !== 'stdio' && (
        <EditDrawer
          open
          editing={drawer.editing}
          allowed={allowed}
          onClose={() => setDrawer(null)}
          onSaved={(s) => {
            setDrawer(null)
            if (s.lastError) void message.warning(t('myMcp.savedWithError'))
            else void message.success(t('myMcp.saved', { count: s.toolCount }))
            void refresh()
          }}
        />
      )}
    </div>
  )
}
