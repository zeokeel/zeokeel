import { useTranslation } from '@zeokeel/i18n'
import { type CSSProperties, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { cssVar } from '../theme/cssVars.ts'
import { px } from '../theme/helpers.ts'
import { useColorScheme } from '../theme/ThemeProvider.tsx'
import { tokens } from '../theme/tokens.ts'
import { CodeHead, CopyButton, codeBoxStyle, preStyle } from './codeParts.tsx'
import { highlightCode, type TokenKind } from './highlight.ts'
import { cachedMath, cachedMermaid, type MermaidResult, renderMath, renderMermaid } from './rich.ts'

// 富渲染组件（ADR-334）：代码着色、数学公式（KaTeX → MathML）、Mermaid 图。公式与图均为懒加载。

const TOKEN_STYLE: Record<TokenKind, CSSProperties> = {
  kw: { color: cssVar('color.primary'), fontWeight: tokens.font.weight.semibold },
  str: { color: cssVar('color.success') },
  com: { color: cssVar('color.textTertiary'), fontStyle: 'italic' },
  num: { color: cssVar('color.warning') },
  lit: { color: cssVar('color.warning') },
  attr: { color: cssVar('color.error') },
}

/** 代码文字：支持的语言按类别着色，其余原样显示。 */
export function TokenText({ lang, text }: { lang: string; text: string }) {
  const toks = highlightCode(lang, text)
  if (!toks) return <>{text}</>
  return (
    <>
      {toks.map((tk, i) =>
        tk.k ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: 片段由同一段代码切分，顺序固定
          <span key={i} data-tok={tk.k} style={TOKEN_STYLE[tk.k]}>
            {tk.v}
          </span>
        ) : (
          tk.v
        ),
      )}
    </>
  )
}

const mono: CSSProperties = { fontFamily: tokens.font.familyMono, fontSize: '0.875em' }

/** 公式：加载完成前与出错时显示 TeX 原文（等宽）；完成后写入 KaTeX 生成的 MathML。 */
function useMath(tex: string, display: boolean): string | undefined {
  const [html, setHtml] = useState<string | undefined>(() => cachedMath(tex, display))
  useEffect(() => {
    let alive = true
    const hit = cachedMath(tex, display)
    if (hit !== undefined) {
      setHtml(hit)
      return
    }
    renderMath(tex, display).then(
      (h) => alive && setHtml(h),
      () => {},
    )
    return () => {
      alive = false
    }
  }, [tex, display])
  return html
}

function MathHost({ html, display }: { html: string; display: boolean }) {
  const ref = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    // 唯一写入 HTML 字符串的位置：内容只可能是 KaTeX（trust: false）对 TeX 转义后生成的 MathML
    if (ref.current) ref.current.innerHTML = html
  }, [html])
  return <span ref={ref} style={display ? { display: 'block' } : undefined} />
}

export function MathInline({ tex }: { tex: string }) {
  const html = useMath(tex, false)
  return (
    <span data-zk="md-math" title={tex}>
      {html !== undefined ? <MathHost html={html} display={false} /> : <code style={mono}>{tex}</code>}
    </span>
  )
}

export function MathBlock({ tex }: { tex: string }) {
  const html = useMath(tex, true)
  return (
    <div
      data-zk="md-math-block"
      style={{ overflowX: 'auto', padding: `${px(tokens.space[1])} 0`, textAlign: 'center' }}
    >
      {html !== undefined ? (
        <MathHost html={html} display />
      ) : (
        <pre style={{ ...mono, margin: 0, whiteSpace: 'pre-wrap', textAlign: 'start' }}>{tex}</pre>
      )}
    </div>
  )
}

/** Mermaid 图：闭合后渲染；头部 "图 / 源码" 切换与复制源码；语法错误时显示源码并说明。 */
export function MermaidBlock({ code }: { code: string }) {
  const { t } = useTranslation()
  const dark = useColorScheme() === 'dark'
  const [state, setState] = useState<MermaidResult | Error | undefined>(() => cachedMermaid(code, dark))
  const [source, setSource] = useState(false)
  useEffect(() => {
    let alive = true
    const hit = cachedMermaid(code, dark)
    if (hit) {
      setState(hit)
      return
    }
    setState(undefined)
    renderMermaid(code, dark).then(
      (r) => alive && setState(r),
      (e: unknown) => alive && setState(e instanceof Error ? e : new Error(String(e))),
    )
    return () => {
      alive = false
    }
  }, [code, dark])
  const failed = state instanceof Error
  const ready = state && !failed ? state : undefined
  const showSource = source || !ready
  return (
    <div data-zk="md-mermaid" data-state={failed ? 'error' : ready ? 'ready' : 'loading'} style={codeBoxStyle}>
      <CodeHead label={t('zk.markdown.diagram')}>
        {ready && (
          <button
            type="button"
            data-action="md-mermaid-toggle"
            onClick={() => setSource((v) => !v)}
            style={{
              border: 0,
              background: 'transparent',
              color: cssVar('color.textSecondary'),
              cursor: 'pointer',
              font: 'inherit',
              padding: `0 ${px(tokens.space[1])}`,
            }}
          >
            {source ? t('zk.markdown.showDiagram') : t('zk.markdown.showSource')}
          </button>
        )}
        <CopyButton
          text={code}
          label={t('zk.markdown.copySource')}
          copiedLabel={t('zk.markdown.copied')}
          action="md-mermaid-copy"
        />
      </CodeHead>
      {!showSource && ready ? (
        <div style={{ padding: px(tokens.space[3]), overflowX: 'auto', background: cssVar('color.bgContainer') }}>
          <img
            data-zk="md-mermaid-img"
            src={ready.src}
            alt={t('zk.markdown.diagram')}
            style={{
              display: 'block',
              margin: '0 auto',
              maxWidth: '100%',
              ...(ready.width ? { width: ready.width } : {}),
            }}
          />
        </div>
      ) : (
        <>
          {failed && (
            <div
              data-zk="md-mermaid-error"
              style={{
                padding: `${px(tokens.space[1])} ${px(tokens.space[3])} 0`,
                fontSize: tokens.font.size.xs,
                color: cssVar('color.textTertiary'),
              }}
            >
              {t('zk.markdown.diagramFailed')}
            </div>
          )}
          {!failed && !ready && (
            <div
              style={{
                padding: `${px(tokens.space[1])} ${px(tokens.space[3])} 0`,
                fontSize: tokens.font.size.xs,
                color: cssVar('color.textTertiary'),
              }}
            >
              {t('zk.markdown.diagramLoading')}
            </div>
          )}
          <pre style={preStyle}>
            <code style={mono}>{code}</code>
          </pre>
        </>
      )}
    </div>
  )
}
