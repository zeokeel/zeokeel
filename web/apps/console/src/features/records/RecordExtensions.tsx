import { useTranslation } from '@zeokeel/i18n'
import {
  type DetailContext,
  type DetailExtensionProps,
  type DetailSection,
  detailSections,
  fieldsOf,
  useManifest,
  useMe,
  usePermissionSet,
} from '@zeokeel/renderer'
import { Button, Card } from 'antd'
import { useState } from 'react'
import { appAccessOf } from '../../shared/workbenchLogic.ts'
import { CommentsPanel } from './Comments.tsx'
import { FilesSection } from './FilesSection.tsx'
import { HistorySection } from './HistorySection.tsx'
import { ShareDialog } from './ShareDialog.tsx'

const has = (ctx: DetailContext, verb: string) => ctx.caps?.has(`${ctx.app}.${verb}`) ?? false

function Comments({ ctx }: { ctx: DetailContext }) {
  const me = useMe()
  // 删除他人评论：负责人或业务管理员（platform.me.permissions.apps[].manage，第 8.3.1 节）；不再用 "能否列角色" 推断
  const manage = appAccessOf({ key: ctx.app }, usePermissionSet()).manage
  return (
    <CommentsPanel
      app={ctx.app}
      object={ctx.object}
      id={ctx.id}
      {...(me.data?.id ? { meId: me.data.id } : {})}
      isAdmin={manage}
    />
  )
}

function ShareButton({ ctx }: { ctx: DetailContext }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button data-action="share" onClick={() => setOpen(true)}>
        {t('share.button')}
      </Button>
      {open && <ShareDialog app={ctx.app} object={ctx.object} id={ctx.id} onClose={() => setOpen(false)} />}
    </>
  )
}

/** 视图未声明 comments 区块时，在详情末尾追加评论区。 */
function CommentsFooter({ ctx }: { ctx: DetailContext }) {
  const { t } = useTranslation()
  const m = useManifest(ctx.app)
  if (!has(ctx, 'comment.list') || !m.data) return null
  if (detailSections(m.data, ctx.object).some((s) => s.type === 'comments')) return null
  return (
    <Card size="small" title={t('comments.title')} data-section="comments">
      <Comments ctx={ctx} />
    </Card>
  )
}

/** 记录详情页的 console 扩展（第 12.3.2 节）：附件下载与预览、变更历史、评论与 @ 提及、共享。 */
export const recordExtensions: DetailExtensionProps = {
  renderSection: (s: DetailSection, ctx) => {
    switch (s.type) {
      case 'files': {
        const fields = fieldsOf(ctx.schema).filter((f) => f.type === 'file' || f.type === 'multifile')
        return fields.length ? <FilesSection app={ctx.app} fields={fields} record={ctx.record} /> : null
      }
      case 'history':
        return has(ctx, `${ctx.object}.history`) ? (
          <HistorySection app={ctx.app} object={ctx.object} id={ctx.id} schema={ctx.schema} />
        ) : null
      case 'comments':
        return has(ctx, 'comment.list') ? <Comments ctx={ctx} /> : null
      default:
        return undefined
    }
  },
  actions: (ctx) => (has(ctx, `${ctx.object}.shares`) ? <ShareButton ctx={ctx} /> : null),
  footer: (ctx) => <CommentsFooter ctx={ctx} />,
}
