import { cssVar } from './cssVars.ts'
import { layoutCss } from './layoutCss.ts'
import type { Tokens } from './tokens.ts'

/**
 * 组件需要的伪类样式（悬停、焦点、按下），inline style 无法表达的部分。
 * 类名一律以 zk- 开头；由 ZkThemeProvider 与全局样式一起注入。
 */
export function componentCss(t: Tokens): string {
  const v = cssVar
  const ease = `${t.motion.fast}ms ${t.motion.easing}`
  return `
.zk-card{display:block;position:relative;background:${v('color.bgContainer')};border:1px solid ${v('color.border')};border-radius:${t.radius.card}px;padding:${t.layout.cardPadding}px;color:inherit;text-decoration:none;transition:border-color ${ease},box-shadow ${ease},transform ${ease};}
.zk-card-interactive:hover{border-color:color-mix(in srgb, ${v('color.primary')} 35%, ${v('color.border')});}
.zk-card-link:active{transform:translateY(1px);}
.zk-card-link:focus-visible{outline:2px solid ${v('color.focusRing')};outline-offset:2px;}
/* 默认实底同样使用 16px 面板圆角（antd 默认取 borderRadiusLG=卡片 12px）；重复类名盖过 antd CSS-in-JS 注入顺序 */
.ant-dropdown .ant-dropdown-menu.ant-dropdown-menu,.ant-select-dropdown.ant-select-dropdown,.ant-popover .ant-popover-container.ant-popover-container,.ant-picker-dropdown .ant-picker-panel-container.ant-picker-panel-container{border-radius:var(--zk-radius-panel);}
/* 实底默认也不让 antd 的进场缩放改外层浮层位置（ADR-499 的玻璃修正同样适用于实底）；缩放只在内层面板做 */
.ant-dropdown:is([class*="-enter"],[class*="-appear"]),.ant-select-dropdown:is([class*="-enter"],[class*="-appear"]),.ant-picker-dropdown:is([class*="-enter"],[class*="-appear"]),.ant-popover:is([class*="-enter"],[class*="-appear"]),.ant-cascader-dropdown:is([class*="-enter"],[class*="-appear"]),.ant-tree-select-dropdown:is([class*="-enter"],[class*="-appear"]),.ant-mentions-dropdown:is([class*="-enter"],[class*="-appear"]),.ant-modal:is([class*="-enter"],[class*="-appear"]){transform:none!important;}
.zk-section{background:${v('color.bgContainer')};border:1px solid ${v('color.border')};border-radius:${t.radius.card}px;}
.zk-section-head{display:flex;align-items:center;justify-content:space-between;gap:${t.space[3]}px;padding:${t.space[4]}px ${t.layout.cardPadding}px;border-bottom:1px solid ${v('color.split')};}
.zk-section-title{margin:0;font-size:${t.font.size.md}px;line-height:${t.font.lineHeight.md}px;font-weight:${t.font.weight.semibold};color:${v('color.text')};}
.zk-section-body{padding:${t.space[4]}px ${t.layout.cardPadding}px;}
.zk-subtitle{margin:0 0 ${t.space[2]}px;font-size:${t.font.size.md}px;line-height:${t.font.lineHeight.md}px;font-weight:${t.font.weight.semibold};color:${v('color.text')};}
.zk-subtitle[data-inline="true"]{margin:0;}
.zk-row-link{display:flex;align-items:center;gap:${t.space[3]}px;padding:${t.space[3]}px ${t.layout.cardPadding}px;color:${v('color.text')};text-decoration:none;border-top:1px solid ${v('color.split')};transition:background ${ease};}
.zk-row-link:first-child{border-top:none;}
.zk-row-link:hover{background:${v('color.bgSider')};}
.zk-chip{display:inline-flex;align-items:center;gap:${t.space[1] + 2}px;height:${t.control.heightSM}px;min-height:${t.control.heightSM}px;padding:0 ${t.space[3]}px;border-radius:${t.radius.control}px;border:1px solid ${v('color.border')};background:${v('color.bgContainer')};color:${v('color.textSecondary')};font:inherit;font-size:${t.font.size.base}px;cursor:pointer;text-decoration:none;white-space:nowrap;transition:border-color ${ease},color ${ease},background ${ease};}
.zk-chip:hover{border-color:${v('color.primary')};color:${v('color.primary')};}
.zk-chip[aria-pressed="true"],.zk-chip[aria-checked="true"]{border-color:${v('color.primary')};background:color-mix(in srgb, ${v('color.primary')} 12%, ${v('color.bgContainer')});color:${v('color.primary')};font-weight:${t.font.weight.medium};box-shadow:inset 0 0 0 1px ${v('color.primary')};}
.zk-chip-check{font-size:.85em;}
.zk-text-link{display:inline-flex;align-items:center;gap:${t.space[1]}px;min-height:${t.control.heightSM}px;padding:0;border:0;background:none;color:${v('color.textSecondary')};font:inherit;font-size:${t.font.size.base}px;text-decoration:none;cursor:pointer;transition:color ${ease};}
.zk-tap{display:inline-flex;align-items:center;gap:${t.space[1]}px;min-height:${t.control.heightSM}px;}
.zk-text-link:hover{color:${v('color.primary')};text-decoration:underline;text-underline-offset:3px;}
.zk-quiet-link{color:${v('color.text')};text-decoration:none;}
.zk-quiet-link:hover{color:${v('color.text')};text-decoration:underline;text-underline-offset:3px;}
.zk-quiet-link:focus-visible{outline:2px solid ${v('color.focusRing')};outline-offset:2px;border-radius:2px;}
.zk-text-link:focus-visible{outline:2px solid ${v('color.focusRing')};outline-offset:2px;border-radius:2px;}
.zk-chip:focus-visible{outline:2px solid ${v('color.focusRing')};outline-offset:2px;}
.zk-chip:disabled{cursor:not-allowed;opacity:.6;}
.zk-env-expand{display:flex;justify-content:flex-end;width:100%;padding:${t.space[1]}px ${t.layout.pagePadding}px;border:0;background:transparent;cursor:pointer;}
.zk-change-row{display:flex;align-items:center;gap:${t.space[3]}px;padding:${t.space[2] + 2}px ${t.space[4]}px;border-top:1px solid ${v('color.split')};transition:background ${ease};}
.zk-change-row:hover{background:${v('color.bgSider')};}
.zk-change-row[data-checked="false"] .zk-change-title{color:${v('color.textSecondary')};}
.zk-page{padding:${t.layout.pagePadding}px;}
.zk-page:focus{outline:none;}
.zk-page{transition:margin ${ease};}
[data-zk-assistant="docked"] .zk-page{margin-inline-end:${t.layout.assistantPanelWidth}px;}
.zk-skip-link{position:fixed;left:${t.space[3]}px;top:${t.space[3]}px;z-index:1100;display:inline-flex;align-items:center;min-height:${t.control.height}px;padding:0 ${t.space[4]}px;border-radius:${t.radius.control}px;background:${v('color.bgContainer')};color:${v('color.primary')};font-weight:${t.font.weight.medium};box-shadow:${t.shadow.md};text-decoration:none;transform:translateY(-200%);}
.zk-skip-link:focus,.zk-skip-link:focus-visible{transform:none;outline:2px solid ${v('color.focusRing')};outline-offset:2px;}
[data-zk-focus-anchor]:focus{outline:none;}
.zk-container{max-width:${t.layout.contentMaxWidth}px;margin:0 auto;}
.zk-container-wide{max-width:${t.layout.workbenchMaxWidth}px;margin:0 auto;}
.zk-grid{display:grid;gap:${t.layout.cardGap}px;grid-template-columns:repeat(auto-fill,minmax(280px,1fr));}
.zk-grid-templates{grid-template-columns:repeat(auto-fill,minmax(260px,1fr));}
.zk-ellipsis{overflow:hidden;text-overflow:ellipsis;white-space:nowrap;}
.zk-wb-head{display:flex;flex-wrap:wrap;align-items:flex-end;justify-content:space-between;gap:${t.space[3]}px;margin-bottom:${t.space[3]}px;}
.zk-wb-title{margin:0;font-size:${t.font.size.md}px;line-height:${t.font.lineHeight.md}px;font-weight:${t.font.weight.semibold};color:${v('color.text')};}
.zk-wb-more{display:inline-flex;align-items:center;gap:${t.space[1]}px;min-height:${t.control.heightSM}px;font-size:${t.font.size.base}px;color:${v('color.textSecondary')};text-decoration:none;}
.zk-wb-more:hover{color:${v('color.primary')};}
.zk-wb-columns{display:grid;gap:${t.space[8]}px ${t.space[6]}px;grid-template-columns:minmax(0,1fr) 360px;align-items:start;}
.zk-wb-columns>*{min-width:0;grid-template-columns:minmax(0,1fr);}
@media (max-width:${t.breakpoint.wide - 1}px){.zk-wb-columns{grid-template-columns:minmax(0,1fr);}}
.zk-kbd{display:inline-flex;align-items:center;justify-content:center;min-width:18px;height:18px;padding:0 4px;border:1px solid ${v('color.border')};border-bottom-width:2px;border-radius:${t.radius.tag}px;background:${v('color.bgContainer')};color:${v('color.textTertiary')};font:500 ${t.font.size.xs - 1}px/1 ${t.font.familyMono};}
.zk-user-button{display:inline-flex;align-items:center;gap:${t.space[2]}px;height:${t.control.height}px;padding:0 ${t.space[2]}px 0 ${t.space[1]}px;border:0;border-radius:${t.radius.control}px;background:transparent;color:${v('color.text')};font:inherit;cursor:pointer;transition:background ${ease};}
.zk-user-button:hover,.zk-user-button[aria-expanded="true"]{background:${v('color.fillHover')};}
.zk-user-button:focus-visible{outline:2px solid ${v('color.focusRing')};outline-offset:2px;}
.zk-user-name{max-width:140px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;}
.zk-nav-back{display:flex;align-items:center;gap:${t.space[2]}px;height:${t.control.heightSM}px;min-height:${t.control.heightSM}px;padding:0 ${t.space[3]}px;margin:0 ${t.space[2]}px;border-radius:${t.radius.control}px;color:${v('color.textSecondary')};text-decoration:none;font-size:${t.font.size.base}px;transition:background ${ease},color ${ease};}
.zk-nav-back:hover{background:${v('color.fillHover')};color:${v('color.text')};}
.zk-sider .ant-menu-item-group-title{padding:${t.space[4]}px ${t.space[5]}px ${t.space[1]}px;font-size:${t.font.size.xs}px;font-weight:${t.font.weight.medium};letter-spacing:.02em;}
.zk-sider .ant-menu-inline,.zk-sider .ant-menu-vertical{border-inline-end:0 !important;}
.zk-sider .ant-menu-item-selected{font-weight:${t.font.weight.medium};}
@media (max-width:${t.breakpoint.narrow - 1}px){.zk-card{padding:${t.space[4]}px;}.zk-page{padding:${t.layout.pagePaddingNarrow}px;}.zk-user-name{display:none;}.zk-hide-narrow{display:none !important;}}
/* 品牌标志链接的键盘焦点环（第八轮审计：Logo 链接在 Chrome 下聚焦看不见） */
.zk-brand:focus-visible{outline:2px solid ${v('color.focusRing')};outline-offset:2px;border-radius:${t.radius.control}px;}
/* 图标按钮 / 小文字按钮的点击目标至少 32×32（control.heightSM；第八轮审计：顶栏、复制等 24–28px） */
.ant-btn.ant-btn-icon-only{min-width:${t.control.heightSM}px;min-height:${t.control.heightSM}px;}
.ant-btn.ant-btn-sm:not(.ant-btn-icon-only){min-width:${t.control.heightSM}px;}
.ant-typography-copy{display:inline-flex;align-items:center;justify-content:center;min-width:${t.control.heightSM}px;min-height:${t.control.heightSM}px;}
${coarsePointerCss()}
${layoutCss(t)}
`
}

/** 触屏（粗指针）上的点击目标至少 44×44（WCAG 2.5.5 / Apple HIG）；桌面鼠标仍为 32。 */
function coarsePointerCss(): string {
  const touch = 44
  // 选择器要盖过上面的 .ant-btn.ant-btn-icon-only（32px）：同为 .ant-btn.ant-btn-icon-only，后出现者胜
  return `@media (pointer:coarse){.zk-chip,.zk-text-link,.zk-wb-more,.zk-nav-back,.zk-user-button,.zk-tap{min-height:${touch}px;}.ant-btn.ant-btn-icon-only,.zk-icon-button{min-width:${touch}px;min-height:${touch}px;}}`
}
