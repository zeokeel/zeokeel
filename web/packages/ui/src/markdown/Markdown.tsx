import { useTranslation } from '@zeokeel/i18n'
import { type CSSProperties, type ReactNode, useMemo } from 'react'
import { ZkLink } from '../components/nav.tsx'
import { cssVar } from '../theme/cssVars.ts'
import { hairline, px } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'
import { CodeHead, CopyButton, codeBoxStyle, preStyle } from './codeParts.tsx'
import { MathBlock, MathInline, MermaidBlock, TokenText } from './MarkdownRich.tsx'
import { type Block, type Inline, type LinkKind, parseMarkdown } from './parse.ts'

export interface MarkdownProps {
  /** Markdown 原文（助理回答、定时任务结果）。 */
  text: string
  /** 接在最后一段文字末尾的内容（流式输出的光标）。 */
  tail?: ReactNode
  /** 根元素的 data-zk，默认 `markdown`。 */
  zk?: string
}

const f = tokens.font
const s = tokens.space

/** 块与块之间的间距（对话气泡内比文档页紧凑）。 */
const GAP = px(s[2])
/** 标题视觉上压低一级（气泡里 h1 不应比页面标题还大），但层级要拉得开（ADR-334）：按 em 相对气泡字号。 */
const HEADING_SIZE = ['1.375em', '1.25em', '1.125em', '1em', '1em', '1em']

const codeFont: CSSProperties = { fontFamily: f.familyMono, fontSize: '0.875em' }

function ExtLink({ kind, href, children }: { kind: LinkKind; href: string; children: ReactNode }) {
  const style: CSSProperties = { color: cssVar('color.primary'), overflowWrap: 'anywhere' }
  if (kind === 'internal')
    return (
      <ZkLink to={href} style={style}>
        {children}
      </ZkLink>
    )
  if (kind === 'mailto')
    return (
      <a href={href} style={style}>
        {children}
      </a>
    )
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" style={style}>
      {children}
    </a>
  )
}

function ImageLink({ node }: { node: Extract<Inline, { t: 'image' }> }) {
  const { t } = useTranslation()
  const label = t('zk.markdown.image', { alt: node.alt || node.href || '' })
  if (!node.kind || !node.href) return <span>{label}</span>
  return (
    <ExtLink kind={node.kind} href={node.href}>
      {label}
    </ExtLink>
  )
}

function inlines(nodes: Inline[]): ReactNode[] {
  return nodes.map((n, i) => {
    switch (n.t) {
      case 'text':
        return n.v
      case 'code':
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 行内片段由同一段文字解析，顺序固定
          <code key={i} style={inlineCode}>
            {n.v}
          </code>
        )
      case 'strong':
        // biome-ignore lint/suspicious/noArrayIndexKey: 同上
        return <strong key={i}>{inlines(n.c)}</strong>
      case 'em':
        // biome-ignore lint/suspicious/noArrayIndexKey: 同上
        return <em key={i}>{inlines(n.c)}</em>
      case 'del':
        // biome-ignore lint/suspicious/noArrayIndexKey: 同上
        return <del key={i}>{inlines(n.c)}</del>
      case 'link':
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <ExtLink key={i} kind={n.kind} href={n.href}>
            {inlines(n.c)}
          </ExtLink>
        )
      case 'image':
        // biome-ignore lint/suspicious/noArrayIndexKey: 同上
        return <ImageLink key={i} node={n} />
      case 'math':
        // biome-ignore lint/suspicious/noArrayIndexKey: 同上
        return <MathInline key={i} tex={n.v} />
      default:
        return null
    }
  })
}

const inlineCode: CSSProperties = {
  ...codeFont,
  padding: `0 ${px(s[1])}`,
  borderRadius: tokens.radius.tag,
  background: cssVar('color.fillHover'),
  border: hairline(cssVar('color.split')),
  overflowWrap: 'anywhere',
}

/** 围栏代码块：语言名、复制、轻量语法着色（ADR-334）、等宽、横向滚动。 */
function CodeBlock({ lang, text, style }: { lang: string; text: string; style: CSSProperties }) {
  const { t } = useTranslation()
  return (
    <div data-zk="md-code" style={{ ...style, ...codeBoxStyle }}>
      <CodeHead label={lang || t('zk.markdown.code')}>
        <CopyButton
          text={text}
          label={t('zk.markdown.copyCode')}
          copiedLabel={t('zk.markdown.copied')}
          action="md-code-copy"
        />
      </CodeHead>
      <pre style={preStyle}>
        <code style={codeFont}>
          <TokenText lang={lang} text={text} />
        </code>
      </pre>
    </div>
  )
}

function TableBlock({ b, style }: { b: Extract<Block, { type: 'table' }>; style: CSSProperties }) {
  const cell = (k: number): CSSProperties => ({
    borderBottom: hairline(cssVar('color.split')),
    padding: `${px(s[1])} ${px(s[3])} ${px(s[1])} 0`,
    textAlign: b.align[k] ?? 'left',
    verticalAlign: 'top',
  })
  return (
    <div data-zk="answer-table" style={{ ...style, overflowX: 'auto', maxWidth: '100%' }}>
      <table style={{ borderCollapse: 'collapse', fontSize: '0.925em', lineHeight: 1.6, width: '100%' }}>
        <thead>
          <tr>
            {b.header.map((c, k) => (
              <th
                // biome-ignore lint/suspicious/noArrayIndexKey: 列顺序固定
                key={k}
                style={{
                  ...cell(k),
                  borderBottom: hairline(cssVar('color.border')),
                  fontWeight: f.weight.semibold,
                  whiteSpace: 'nowrap',
                }}
              >
                {inlines(c)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {b.rows.map((r, n) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 行顺序固定
            <tr key={n} data-zk="md-table-row">
              {r.map((c, k) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 列顺序固定
                <td key={k} style={cell(k)}>
                  {inlines(c)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function TaskBox({ done }: { done: boolean }) {
  const { t } = useTranslation()
  return (
    <input
      type="checkbox"
      disabled
      checked={done}
      readOnly
      aria-label={t(done ? 'zk.markdown.taskDone' : 'zk.markdown.taskTodo')}
      style={{ margin: `0 ${px(s[2])} 0 0`, verticalAlign: 'middle' }}
    />
  )
}

/** 渲染块列表；tail 只放进最后一个块。 */
function blocks(list: Block[], tail: ReactNode, tight = false): ReactNode[] {
  return list.map((b, i) => {
    const last = i === list.length - 1
    const t = last ? tail : null
    const style: CSSProperties = { margin: `${i === 0 ? 0 : tight ? px(s[1]) : GAP} 0 0` }
    switch (b.type) {
      case 'heading': {
        const H = `h${Math.min(b.level + 1, 6)}` as 'h2'
        return (
          <H
            // biome-ignore lint/suspicious/noArrayIndexKey: 块由同一段文字解析，顺序固定
            key={i}
            style={{
              ...style,
              ...(i > 0 ? { marginTop: px(s[4]) } : {}),
              fontSize: HEADING_SIZE[b.level - 1],
              fontWeight: f.weight.semibold,
              lineHeight: 1.5,
              color: cssVar('color.text'),
            }}
          >
            {inlines(b.c)}
            {t}
          </H>
        )
      }
      case 'paragraph':
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <p key={i} style={{ ...style, whiteSpace: 'pre-wrap' }}>
            {inlines(b.c)}
            {t}
          </p>
        )
      case 'code':
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <div key={i} style={style}>
            {/* Mermaid 只在代码块闭合后渲染（流式中按代码块显示，不闪烁、不报错） */}
            {b.closed && b.lang.trim().toLowerCase() === 'mermaid' ? (
              <MermaidBlock code={b.text} />
            ) : (
              <CodeBlock lang={b.lang} text={b.text} style={{}} />
            )}
            {t}
          </div>
        )
      case 'math':
        return b.closed ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <div key={i} style={style}>
            <MathBlock tex={b.tex} />
            {t}
          </div>
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <p key={i} style={{ ...style, whiteSpace: 'pre-wrap' }}>
            {`$$\n${b.tex}`}
            {t}
          </p>
        )
      case 'list': {
        const task = b.items.some((it) => it.task !== undefined)
        const items = b.items.map((it, n) => (
          <li
            // biome-ignore lint/suspicious/noArrayIndexKey: 列表项顺序固定
            key={n}
            style={{
              margin: n === 0 ? 0 : `${px(s[1])} 0 0`,
              ...(it.task !== undefined ? { listStyle: 'none' } : {}),
            }}
          >
            {it.task !== undefined && <TaskBox done={it.task} />}
            {it.task !== undefined && it.blocks[0]?.type === 'paragraph' ? (
              <>
                <span style={{ whiteSpace: 'pre-wrap' }}>{inlines(it.blocks[0].c)}</span>
                {blocks(it.blocks.slice(1), last && n === b.items.length - 1 ? t : null, true)}
              </>
            ) : (
              blocks(it.blocks, last && n === b.items.length - 1 ? t : null, true)
            )}
          </li>
        ))
        const listStyle: CSSProperties = { ...style, paddingInlineStart: task ? '0.5em' : b.ordered ? '2em' : '1.5em' }
        return b.ordered ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <ol key={i} start={b.start} style={listStyle}>
            {items}
          </ol>
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <ul key={i} style={listStyle}>
            {items}
          </ul>
        )
      }
      case 'quote':
        return (
          <blockquote
            // biome-ignore lint/suspicious/noArrayIndexKey: 同上
            key={i}
            style={{
              ...style,
              padding: `0 0 0 ${px(s[3])}`,
              borderInlineStart: `${px(3)} solid ${cssVar('color.border')}`,
              color: cssVar('color.textSecondary'),
            }}
          >
            {blocks(b.blocks, t)}
          </blockquote>
        )
      case 'hr':
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <div key={i} style={style}>
            <hr style={{ border: 0, borderTop: hairline(cssVar('color.split')), margin: `${px(s[1])} 0` }} />
            {t}
          </div>
        )
      case 'table':
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <div key={i} style={style}>
            <TableBlock b={b} style={{}} />
            {t}
          </div>
        )
      default:
        return null
    }
  })
}

/**
 * 受限 Markdown 渲染（助理回答、定时任务结果；规格第 14.10、21.3.4 节，ADR-267）。
 * 无依赖、不使用 dangerouslySetInnerHTML：原始 HTML 按文字显示，链接只接受 http(s) / mailto / 站内路径，图片显示为链接。
 * 站内链接经 ZkNavigationProvider 单页导航；样式全部取设计 token，浅色暗色一致。
 */
export function Markdown({ text, tail, zk = 'markdown' }: MarkdownProps) {
  const parsed = useMemo(() => parseMarkdown(text), [text])
  return (
    <div data-zk={zk} style={{ whiteSpace: 'normal', overflowWrap: 'anywhere', minWidth: 0 }}>
      {blocks(parsed, tail ?? null)}
      {parsed.length === 0 && tail}
    </div>
  )
}
