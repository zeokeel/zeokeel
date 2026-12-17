import { useTranslation } from '@zeokeel/i18n'
import { useManifest } from '@zeokeel/renderer'
import { Button, Popup, TextArea } from 'antd-mobile'
import { useState } from 'react'
import { useLocation, useNavigate } from 'react-router'
import { ChatIcon } from '../layout/icons.tsx'
import { aboutText, askHref, siteAskContext } from './ask.ts'
import { useHasAssistant } from './hasAssistant.ts'

/** 表单页（新建、编辑）底部有提交栏，不放浮动按钮。 */
const FORM_PATH = /\/(new|edit)$/

/**
 * 移动端应用站点的 "问助理"（第 21.3.7 节、ADR-263）：右下角浮动按钮 → 底部弹层（"关于：应用 · 对象 · 当前记录"
 * + 输入框）→ 发送后进入新对话，第一条消息带页面上下文。个人助理不可用时不出现。
 */
export function SiteAsk({ app }: { app: string }) {
  const has = useHasAssistant()
  const { pathname } = useLocation()
  if (!has || FORM_PATH.test(pathname)) return null
  return <SiteAskInner app={app} pathname={pathname} />
}

function SiteAskInner({ app, pathname }: { app: string; pathname: string }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const m = useManifest(app)
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const ctx = siteAskContext(pathname)
  const obj = ctx?.object ? m.data?.objects[ctx.object] : undefined
  const view = ctx?.view ? m.data?.views?.[ctx.view] : undefined
  const about = ctx
    ? aboutText(ctx, { app: m.data?.app?.branding.title, object: obj?.title, view: view?.title }, t('mobileAsk.record'))
    : undefined
  const send = () => {
    const q = text.trim()
    if (!q) return
    setOpen(false)
    navigate(askHref(q, ctx))
  }
  return (
    <>
      <button type="button" className="m-ask-fab" data-action="m-site-ask" onClick={() => setOpen(true)}>
        <ChatIcon />
        {t('mobileAsk.fab')}
      </button>
      <Popup visible={open} onMaskClick={() => setOpen(false)} onClose={() => setOpen(false)} destroyOnClose>
        <div data-zk="m-site-ask" className="m-ask-sheet">
          <div className="m-popup-title">{t('mobileAsk.title')}</div>
          {about && (
            <div className="m-ask-about" data-zk="m-site-ask-about">
              {t('mobileAsk.about', { context: about })}
            </div>
          )}
          <TextArea
            data-zk="m-site-ask-input"
            value={text}
            placeholder={t('mobileAsk.placeholder')}
            autoSize={{ minRows: 2, maxRows: 5 }}
            onChange={setText}
          />
          <Button block color="primary" data-action="m-site-ask-send" disabled={text.trim() === ''} onClick={send}>
            {t('mobileAsk.send')}
          </Button>
        </div>
      </Popup>
    </>
  )
}
