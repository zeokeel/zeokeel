// 知识库页面正文：受限 Markdown；[[路径]] 链接换成站内链接（Markdown 组件对站内链接走前端路由）。
import { kbWikiLinks } from '@zeokeel/api-client'
import { Markdown } from '@zeokeel/ui'

export function KbMarkdown({ text, kbId }: { text: string; kbId: string }) {
  return (
    <div data-zk="kb-markdown">
      <Markdown text={kbWikiLinks(text, kbId)} />
    </div>
  )
}
