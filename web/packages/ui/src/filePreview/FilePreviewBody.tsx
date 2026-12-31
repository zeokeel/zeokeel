import { columnLabel, type FilePreview } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import type { CSSProperties, ReactNode } from 'react'
import { formatFileSize } from '../formatFileSize.ts'
import { Markdown } from '../markdown/Markdown.tsx'
import { cssVar } from '../theme/cssVars.ts'
import { hairline } from '../theme/helpers.ts'
import { tokens } from '../theme/tokens.ts'

// 格式实现迁至 ../formatFileSize.ts（预览 / 紧凑 / 固定一位小数三种风格）；这里重导出保持既有导入路径兼容。
export { formatFileSize }

/**
 * 文件预览内容（第 21.11.6 节，ADR-347）：按 preview.kind 渲染 Word 页面、分页表格、逐页大纲、Markdown、带行号文本、PDF、图片。
 * 桌面侧栏与手机全屏页共用；外壳（标题、下载、版本等操作）由宿主提供。
 */

const f = tokens.font
const sp = tokens.space

/** 预览区样式：文档排版、表格、代码行号与打印（只打印预览内容）；颜色走 CSS 变量，深色模式自动适配。 */
export const FILE_PREVIEW_CSS = `
.zk-fp-doc{max-width:760px;margin:0 auto;padding:${sp[6]}px ${sp[6]}px;background:${cssVar('color.bgContainer')};color:${cssVar('color.text')};line-height:1.75;font-size:${f.size.md}px;overflow-wrap:anywhere;}
.zk-fp-doc h1,.zk-fp-doc h2,.zk-fp-doc h3,.zk-fp-doc h4,.zk-fp-doc h5,.zk-fp-doc h6{margin:1.2em 0 .5em;line-height:1.4;font-weight:${f.weight.semibold};}
.zk-fp-doc h1{font-size:1.6em}.zk-fp-doc h2{font-size:1.35em}.zk-fp-doc h3{font-size:1.15em}
.zk-fp-doc p{margin:0 0 .75em}
.zk-fp-doc ul,.zk-fp-doc ol{margin:0 0 .75em;padding-inline-start:1.6em}
.zk-fp-doc table{border-collapse:collapse;margin:0 0 1em;width:100%;font-size:.95em}
.zk-fp-doc td,.zk-fp-doc th{border:${hairline(cssVar('color.border'))};padding:${sp[1]}px ${sp[2]}px;vertical-align:top}
.zk-fp-doc img{max-width:100%;height:auto;display:block;margin:${sp[2]}px 0}
.zk-fp-doc pre,.zk-fp-doc code{font-family:${f.familyMono};font-size:.9em}
.zk-fp-doc pre{white-space:pre;overflow-wrap:normal;overflow-x:auto;tab-size:4;margin:0 0 1em;padding:${sp[3]}px ${sp[4]}px;line-height:1.55;background:${cssVar('color.bgLayout')};border:${hairline(cssVar('color.border'))};border-radius:6px}
.zk-fp-grid{border-collapse:separate;border-spacing:0;font-size:${f.size.base - 1}px;font-variant-numeric:tabular-nums}
.zk-fp-grid th,.zk-fp-grid td{border-right:${hairline(cssVar('color.split'))};border-bottom:${hairline(cssVar('color.split'))};padding:${sp[1]}px ${sp[2]}px;white-space:pre-wrap;max-width:24em;vertical-align:top;text-align:left}
.zk-fp-grid thead th{position:sticky;top:0;background:${cssVar('color.bgSider')};color:${cssVar('color.textTertiary')};font-weight:${f.weight.medium};z-index:1;text-align:center}
.zk-fp-grid tbody th{position:sticky;left:0;background:${cssVar('color.bgSider')};color:${cssVar('color.textTertiary')};font-weight:normal;text-align:right;min-width:40px}
.zk-fp-code{display:grid;grid-template-columns:auto 1fr;font-family:${f.familyMono};font-size:${f.size.base - 1}px;line-height:1.6;min-width:0}
.zk-fp-code pre{margin:0;padding:${sp[2]}px ${sp[3]}px;white-space:pre;font:inherit}
.zk-fp-code .zk-fp-gutter{color:${cssVar('color.textTertiary')};text-align:right;user-select:none;border-right:${hairline(cssVar('color.split'))};background:${cssVar('color.bgSider')}}
.zk-fp-tab{border:${hairline(cssVar('color.border'))};background:${cssVar('color.bgContainer')};color:${cssVar('color.textSecondary')};border-radius:${tokens.radius.control}px;padding:${sp[1] / 2}px ${sp[3]}px;font:inherit;font-size:${f.size.compact}px;cursor:pointer;white-space:nowrap;min-height:${tokens.control.heightSM}px}
.zk-fp-tab[aria-pressed=true]{border-color:${cssVar('color.primary')};color:${cssVar('color.primary')};background:${cssVar('color.primaryBgSubtle')}}
.zk-fp-tab:disabled{opacity:.5;cursor:default}
.zk-fp-tab:focus-visible{outline:${sp[1] / 2}px solid ${cssVar('color.focusRing')};outline-offset:${sp[1] / 2}px}
.zk-fp-diff{font-family:${f.familyMono};font-size:${f.size.base - 1}px;line-height:1.6;white-space:pre-wrap;overflow-wrap:anywhere;margin:0}
.zk-fp-diff [data-line=add]{background:color-mix(in srgb, ${cssVar('color.success')} 14%, transparent)}
.zk-fp-diff [data-line=del]{background:color-mix(in srgb, ${cssVar('color.error')} 14%, transparent)}
.zk-fp-diff [data-line=hunk]{color:${cssVar('color.textTertiary')}}
@media print{
  body.zk-printing *{visibility:hidden!important}
  body.zk-printing .zk-print-area,body.zk-printing .zk-print-area *{visibility:visible!important}
  body.zk-printing .zk-print-area{position:absolute;left:0;top:0;width:100%;overflow:visible!important;height:auto!important;max-height:none!important}
  body.zk-printing .zk-fp-doc{max-width:none;padding:0;background:#fff;color:#000}
  body.zk-printing .zk-fp-code pre{white-space:pre-wrap}
  @page{size:A4;margin:18mm}
}
`

/** 只打印预览内容（打印样式见 FILE_PREVIEW_CSS）。 */
export function printPreview(): void {
  document.body.classList.add('zk-printing')
  const done = () => {
    document.body.classList.remove('zk-printing')
    window.removeEventListener('afterprint', done)
  }
  window.addEventListener('afterprint', done)
  window.print()
  // 某些浏览器 print() 返回时已打印完毕且不触发 afterprint
  setTimeout(done, 1000)
}

const note: CSSProperties = { fontSize: f.size.xs, color: cssVar('color.textTertiary'), margin: `0 0 ${sp[2]}px` }

function Notice({ children, action }: { children: ReactNode; action?: ReactNode }) {
  return (
    <div
      data-zk="file-preview-notice"
      style={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        gap: sp[3],
        padding: `${sp[8]}px ${sp[4]}px`,
        textAlign: 'center',
        color: cssVar('color.textSecondary'),
      }}
    >
      <span style={{ maxWidth: 420 }}>{children}</span>
      {action}
    </div>
  )
}

export interface FilePreviewBodyProps {
  preview: FilePreview
  /** 切换工作表。 */
  onSheet?: (sheet: string) => void
  /** 表格翻页（起始行，从 0 开始）。 */
  onOffset?: (offset: number) => void
  /** 无法预览时的操作（通常是 "下载"）。 */
  fallbackAction?: ReactNode
  /** 表格加载下一页时禁用分页按钮。 */
  busy?: boolean
}

export function FilePreviewBody({ preview, onSheet, onOffset, fallbackAction, busy }: FilePreviewBodyProps) {
  const { t } = useTranslation()
  const p = preview
  const body = (() => {
    switch (p.kind) {
      case 'html':
        return (
          <>
            <p style={{ ...note, textAlign: 'center' }}>{t('filePreview.docNote')}</p>
            {p.html ? (
              // biome-ignore lint/security/noDangerouslySetInnerHtml: 服务端已用白名单消毒（只含排版标签与 data: 图片，ADR-347）
              <article data-zk="file-preview-doc" className="zk-fp-doc" dangerouslySetInnerHTML={{ __html: p.html }} />
            ) : (
              <Notice>{t('filePreview.emptyFile')}</Notice>
            )}
          </>
        )
      case 'table':
        return p.table ? <TableView preview={p} onSheet={onSheet} onOffset={onOffset} busy={busy} /> : null
      case 'slides':
        return <SlidesView preview={p} />
      case 'markdown':
        return (
          <>
            <article data-zk="file-preview-markdown" className="zk-fp-doc">
              {p.text ? <Markdown text={p.text} /> : t('filePreview.emptyFile')}
            </article>
            {p.truncated && <Truncated bytes={p.bytes} />}
          </>
        )
      case 'text':
        return p.text ? (
          <>
            <CodeView text={p.text} />
            {p.truncated && <Truncated bytes={p.bytes} />}
          </>
        ) : (
          <Notice>{t('filePreview.emptyFile')}</Notice>
        )
      case 'pdf':
        return p.url ? (
          <div style={{ display: 'flex', flexDirection: 'column', height: '100%', minHeight: 480 }}>
            <iframe
              data-zk="file-preview-pdf"
              title={p.name}
              src={p.url}
              style={{ flex: 1, width: '100%', minHeight: 480, border: 0, background: cssVar('color.bgLayout') }}
            />
            <p style={{ ...note, marginTop: sp[2] }}>
              {t('filePreview.pdfFallback')}{' '}
              <a href={p.url} target="_blank" rel="noopener noreferrer" style={{ color: cssVar('color.primary') }}>
                {t('filePreview.openInNewTab')}
              </a>
            </p>
          </div>
        ) : null
      case 'image':
        return p.url ? (
          <div style={{ display: 'flex', justifyContent: 'center', padding: sp[4] }}>
            <img
              data-zk="file-preview-image"
              src={p.url}
              alt={t('filePreview.imageAlt', { name: p.name })}
              style={{ maxWidth: '100%', height: 'auto', boxShadow: tokens.shadow.md }}
            />
          </div>
        ) : null
      case 'too_large':
        return (
          <Notice action={fallbackAction}>
            {t('filePreview.tooLarge', { limit: formatFileSize(p.limitBytes ?? 0) })}
          </Notice>
        )
      default:
        return (
          <Notice action={fallbackAction}>
            {p.reason ? t('filePreview.brokenReason', { reason: p.reason }) : t('filePreview.unsupported')}
          </Notice>
        )
    }
  })()
  return (
    <div data-zk="file-preview-body" data-kind={p.kind} style={{ minWidth: 0, height: '100%' }}>
      <style>{FILE_PREVIEW_CSS}</style>
      {body}
    </div>
  )
}

function Truncated({ bytes }: { bytes: number }) {
  const { t } = useTranslation()
  return (
    <p data-zk="file-preview-truncated" style={{ ...note, marginTop: sp[3], textAlign: 'center' }}>
      {t('filePreview.truncated', { size: formatFileSize(Math.min(bytes, 1 << 20)) })}
    </p>
  )
}

function CodeView({ text }: { text: string }) {
  const lines = text.endsWith('\n') ? text.slice(0, -1).split('\n') : text.split('\n')
  const gutter = lines.map((_, i) => i + 1).join('\n')
  return (
    <div data-zk="file-preview-code" className="zk-fp-code" style={{ overflow: 'auto' }}>
      <pre className="zk-fp-gutter" aria-hidden="true">
        {gutter}
      </pre>
      <pre>{lines.join('\n')}</pre>
    </div>
  )
}

function TableView({
  preview,
  onSheet,
  onOffset,
  busy,
}: {
  preview: FilePreview
  onSheet?: ((s: string) => void) | undefined
  onOffset?: ((o: number) => void) | undefined
  busy?: boolean | undefined
}) {
  const { t } = useTranslation()
  const tb = preview.table
  if (!tb) return null
  const width = Math.min(Math.max(0, ...tb.rows.map((r) => r.length)), 60)
  const from = tb.offset + 1
  const to = tb.offset + tb.rows.length
  const page = 200
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: sp[2], height: '100%', minHeight: 0 }}>
      {tb.sheets.length > 1 && (
        <div
          role="toolbar"
          aria-label={t('filePreview.sheets')}
          style={{ display: 'flex', gap: sp[2], overflowX: 'auto' }}
        >
          {tb.sheets.map((s) => (
            <button
              key={s}
              type="button"
              className="zk-fp-tab"
              data-sheet={s}
              aria-pressed={s === tb.sheet}
              disabled={busy}
              onClick={() => s !== tb.sheet && onSheet?.(s)}
            >
              {s}
            </button>
          ))}
        </div>
      )}
      {tb.clipped && <p style={note}>{t('filePreview.colsClipped', { count: tb.columns })}</p>}
      {tb.rows.length === 0 ? (
        <Notice>{t('filePreview.rowsEmpty')}</Notice>
      ) : (
        <div
          data-zk="file-preview-table"
          style={{
            overflow: 'auto',
            flex: 1,
            minHeight: 0,
            border: hairline(cssVar('color.split')),
            borderRadius: 6,
          }}
        >
          <table className="zk-fp-grid">
            <thead>
              <tr>
                <th />
                {Array.from({ length: width }, (_, i) => (
                  // biome-ignore lint/suspicious/noArrayIndexKey: 列字母按位置
                  <th key={i}>{columnLabel(i)}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {tb.rows.map((r, ri) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 行按位置
                <tr key={ri}>
                  <th scope="row">{tb.offset + ri + 1}</th>
                  {Array.from({ length: width }, (_, ci) => (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 单元格按位置
                    <td key={ci}>{r[ci] ?? ''}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {tb.totalRows > 0 && (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: sp[2],
            flexWrap: 'wrap',
          }}
        >
          <span style={{ fontSize: f.size.base - 1, color: cssVar('color.textSecondary') }} data-zk="file-preview-rows">
            {t('filePreview.rows', { from, to, total: tb.totalRows })}
          </span>
          {tb.totalRows > page && (
            <span style={{ display: 'flex', gap: sp[2] }}>
              <button
                type="button"
                className="zk-fp-tab"
                data-action="file-preview-prev"
                disabled={busy || tb.offset === 0}
                onClick={() => onOffset?.(Math.max(0, tb.offset - page))}
              >
                {t('filePreview.prevPage')}
              </button>
              <button
                type="button"
                className="zk-fp-tab"
                data-action="file-preview-next"
                disabled={busy || to >= tb.totalRows}
                onClick={() => onOffset?.(tb.offset + page)}
              >
                {t('filePreview.nextPage')}
              </button>
            </span>
          )}
        </div>
      )}
    </div>
  )
}

function SlidesView({ preview }: { preview: FilePreview }) {
  const { t } = useTranslation()
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: sp[4], maxWidth: 760, margin: '0 auto' }}>
      <p style={{ ...note, textAlign: 'center' }}>{t('filePreview.slidesNote')}</p>
      {(preview.slides ?? []).map((s) => (
        <section
          key={s.index}
          data-zk="file-preview-slide"
          style={{
            border: hairline(cssVar('color.border')),
            borderRadius: tokens.radius.card,
            background: cssVar('color.bgContainer'),
            padding: `${sp[4]}px ${sp[5]}px`,
            breakInside: 'avoid',
          }}
        >
          <div style={{ fontSize: f.size.xs, color: cssVar('color.textTertiary'), marginBottom: sp[1] }}>
            {t('filePreview.slide', { index: s.index })}
          </div>
          {s.title && (
            <h3 style={{ margin: `0 0 ${sp[2]}px`, fontSize: f.size.lg, fontWeight: f.weight.semibold }}>{s.title}</h3>
          )}
          {s.texts.length > 0 ? (
            <ul style={{ margin: 0, paddingInlineStart: '1.4em', lineHeight: 1.7, color: cssVar('color.text') }}>
              {s.texts.map((x, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 段落按位置
                <li key={i}>{x}</li>
              ))}
            </ul>
          ) : (
            !s.title && <span style={{ color: cssVar('color.textTertiary') }}>{t('filePreview.slideEmpty')}</span>
          )}
          {s.images.length > 0 && (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: sp[2], marginTop: sp[3] }}>
              {s.images.map((src, i) => (
                <img
                  // biome-ignore lint/suspicious/noArrayIndexKey: 图片按位置
                  key={i}
                  src={src}
                  alt=""
                  style={{
                    maxWidth: '100%',
                    maxHeight: 240,
                    borderRadius: 4,
                    border: hairline(cssVar('color.split')),
                  }}
                />
              ))}
            </div>
          )}
        </section>
      ))}
    </div>
  )
}

/** 统一差异视图：去掉文件头，新增绿底、删除红底。 */
export function UnifiedDiffView({ diff }: { diff: string }) {
  const lines = diff.split('\n').filter((l) => !l.startsWith('--- ') && !l.startsWith('+++ '))
  return (
    <pre data-zk="file-diff" className="zk-fp-diff">
      <style>{FILE_PREVIEW_CSS}</style>
      {lines.map((l, i) => {
        const kind = l.startsWith('@@') ? 'hunk' : l.startsWith('+') ? 'add' : l.startsWith('-') ? 'del' : 'ctx'
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 差异行按位置
          <div key={i} data-line={kind}>
            {l || ' '}
          </div>
        )
      })}
    </pre>
  )
}
