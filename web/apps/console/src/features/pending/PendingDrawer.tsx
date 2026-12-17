import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, tokens } from '@zeokeel/ui'
import { Button, Drawer, Skeleton } from 'antd'
import { useNavigate } from 'react-router'
import { useDismissTodo, useTodoApps } from '../../shared/todoQueries.ts'
import { TodoListNamed } from '../workbench/TodoList.tsx'
import { PendingGroups } from './PendingGroups.tsx'
import { usePending } from './queries.ts'

/**
 * AI 工作台顶栏 "N 件待我处理" 打开的抽屉（ADR-246）：助理在等你 / 待你确认 / 待办与审批分组，
 * 每条一个主按钮直达处理处；底部 "查看全部" 到 /todo。
 */
export function PendingDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation()
  const q = usePending()
  const apps = useTodoApps()
  const navigate = useNavigate()
  const { dismiss, dismissing } = useDismissTodo()
  const data = q.data
  const todos = data?.todos
  const empty = data !== undefined && data.total === 0
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={t('myPending.title')}
      size={420}
      data-zk="pending-drawer"
      styles={{ body: { padding: 0 } }}
      footer={
        <Button
          block
          data-action="pending-view-all"
          onClick={() => {
            onClose()
            void navigate('/todo')
          }}
        >
          {t('myPending.viewAll')}
        </Button>
      }
    >
      {q.isPending ? (
        <div style={{ padding: tokens.space[4] }}>
          <Skeleton active paragraph={{ rows: 4 }} title={false} />
        </div>
      ) : empty ? (
        <EmptyState
          size="compact"
          illustration="inbox"
          title={t('myPending.empty')}
          description={t('myPending.emptyHint')}
        />
      ) : (
        <>
          <PendingGroups data={data} onNavigate={onClose} />
          {todos && todos.count > 0 && (
            <section aria-label={t('myPending.todos')}>
              <h3
                style={{
                  margin: 0,
                  padding: `${tokens.space[3]}px ${tokens.space[4]}px ${tokens.space[1]}px`,
                  fontSize: tokens.font.size.base,
                }}
              >
                {t('myPending.todos')} <span className="zk-tabular">{todos.count}</span>
              </h3>
              {/* biome-ignore lint/a11y/noStaticElementInteractions lint/a11y/useKeyWithClickEvents: 打开待办（行内链接）后关闭抽屉，键盘由链接本身处理 */}
              <div
                onClick={(e) => {
                  if ((e.target as HTMLElement).closest('a')) onClose()
                }}
              >
                <TodoListNamed
                  items={todos.items}
                  apps={apps}
                  dismissing={dismissing}
                  onDismiss={(id) => dismiss(id, t('todo.dismissed'))}
                />
              </div>
            </section>
          )}
        </>
      )}
    </Drawer>
  )
}
