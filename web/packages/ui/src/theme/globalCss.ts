import { cssVar } from './cssVars.ts'
import type { Tokens } from './tokens.ts'

/**
 * 全局基础样式：页面背景（html 与 body，随明暗切换）与字体、搜索命中高亮、文字选中色、键盘焦点环、滚动条、数字列等宽数字、减少动效。
 * 只依赖 CSS 变量（主色随 branding 变化），由 ZkThemeProvider 注入一次。
 */
export function globalCss(t: Tokens): string {
  const v = cssVar
  return `
html,body{margin:0;padding:0;}
html{background:${v('color.bgLayout')};}
body{background:${v('color.bgLayout')};color:${v('color.text')};font-family:${t.font.family};font-size:${t.font.size.base}px;line-height:${t.font.lineHeight.base}px;-webkit-font-smoothing:antialiased;-moz-osx-font-smoothing:grayscale;text-rendering:optimizeLegibility;}
::selection{background:color-mix(in srgb, ${v('color.primary')} 18%, transparent);color:inherit;}
:focus-visible{outline:2px solid ${v('color.focusRing')};outline-offset:2px;border-radius:${t.radius.tag}px;}
*{scrollbar-width:thin;scrollbar-color:${v('color.border')} transparent;}
::-webkit-scrollbar{width:10px;height:10px;}
::-webkit-scrollbar-thumb{background:${v('color.border')};border-radius:${t.radius.card}px;border:2px solid transparent;background-clip:content-box;}
::-webkit-scrollbar-thumb:hover{background-color:${v('color.textDisabled')};}
code,kbd,pre,samp{font-family:${t.font.familyMono};}
a{text-underline-offset:3px;}
mark{background:color-mix(in srgb, ${v('color.primary')} 18%, transparent);color:inherit;border-radius:2px;padding:0 1px;}
.ant-table-wrapper .ant-table-thead>tr>th.ant-table-cell{white-space:nowrap;font-size:${t.font.size.compact}px;line-height:${t.font.lineHeight.compact}px;font-weight:${t.font.weight.medium};}
.zk-col-actions{box-shadow:-6px 0 6px -6px ${v('color.split')}, inset 1px 0 0 ${v('color.split')};}
.zk-num{font-variant-numeric:tabular-nums;text-align:right;}
.zk-tabular{font-variant-numeric:tabular-nums;}
[data-zk="md-table-row"]:hover{background:${v('color.fillHover')};}
.zk-msg-btn:hover:not(:disabled){background:${v('color.fillHover')};color:${v('color.text')};}
.zk-msg-hover{opacity:0;transition:opacity .15s;}
.zk-msg-host:hover .zk-msg-hover,.zk-msg-hover:focus-within{opacity:1;}
@media (hover:none){.zk-msg-hover{opacity:1;}}
@media (prefers-reduced-motion: reduce){*,*::before,*::after{animation-duration:0.01ms !important;animation-iteration-count:1 !important;transition-duration:0.01ms !important;scroll-behavior:auto !important;}}
`
}
