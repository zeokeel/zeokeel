import type { Tokens } from './tokens.ts'

/** 工作室页头低于此宽度时，次要入口（继续向导、测试版、正式版）收进溢出菜单。 */
const STUDIO_HEADER_FULL = 900
/** 再窄时同步状态也隐藏（仍可在测试版页查看）。 */
const STUDIO_HEADER_MIN = 600
/** 手机宽度：状态标签与 AI 助手入口也隐藏，"发布到正式版" 收进溢出菜单（StudioLayout 按视口宽度处理），应用名可截断。 */
const STUDIO_HEADER_PHONE = 480

/**
 * 布局与窄屏样式（ADR-139）：工作室页头不换行（容器查询）、窄屏表格横向滚动、首页描述框窄屏纵向堆叠。
 * 由 componentCss 一并注入。
 */
export function layoutCss(t: Tokens): string {
  const narrow = t.breakpoint.narrow - 1
  return `
[data-zk="studio-header"]{container:zk-studio-header/inline-size;}
.zk-studio-secondary{display:inline-flex;align-items:center;gap:${t.space[3]}px;flex:none;}
.zk-studio-overflow{display:none !important;}
@container zk-studio-header (max-width:${STUDIO_HEADER_FULL - 1}px){.zk-studio-secondary{display:none;}.zk-studio-overflow{display:inline-flex !important;}}
@container zk-studio-header (max-width:${STUDIO_HEADER_MIN - 1}px){.zk-studio-tertiary{display:none;}}
@container zk-studio-header (max-width:${STUDIO_HEADER_PHONE - 1}px){.zk-studio-tag{display:none;}.zk-studio-assistant{display:none;}}
.zk-wizard-head{display:flex;align-items:center;gap:${t.space[6]}px;margin-bottom:${t.space[8]}px;}
.zk-wizard-steps{flex:1;min-width:0;}
.zk-wizard-tools{display:flex;gap:${t.space[2]}px;flex:none;}
.zk-wizard-panel{padding:${t.space[10]}px;}
.zk-wizard-foot{display:flex;align-items:center;gap:${t.space[2]}px;flex-wrap:wrap;margin-top:${t.space[8]}px;padding-top:${t.space[6]}px;}
@media (max-width:${t.breakpoint.wizard - 1}px){.zk-wizard-head{flex-direction:column;align-items:stretch;gap:${t.space[4]}px;margin-bottom:${t.space[6]}px;}.zk-wizard-tools{order:-1;justify-content:flex-end;flex-wrap:wrap;}.zk-wizard-panel{padding:${t.space[6]}px;}}
@media (max-width:${narrow}px){.zk-wizard-panel{padding:${t.space[4]}px;}}
@media (max-width:${narrow}px){.ant-table-wrapper .ant-table-thead>tr>th,.ant-table-wrapper .ant-table-tbody>tr>td{white-space:nowrap;}.ant-table-wrapper .ant-table-content,.ant-table-wrapper .ant-table-body{overflow-x:auto;}.zk-composer-foot{flex-direction:column;flex-wrap:nowrap !important;align-items:stretch !important;}.zk-composer-start{align-items:stretch !important;}.zk-composer-start .ant-btn{width:100%;}.zk-composer .zk-chip{max-width:100% !important;}[data-zk="table-toolbar"] .ant-btn:has(> .zk-hide-narrow){padding-inline:0;width:${t.control.height}px;}}
`
}
