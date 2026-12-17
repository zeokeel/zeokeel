// 可视化建模页文案（modeling.*）；设计器组件的文案（designer.*）来自 @zeokeel/designer。
// 从子路径引入：包入口导出整个设计器（xyflow 等）。设计器文案只在建模页面使用，随按需页面加载（ADR-215），不进首屏入口（第 12.2 节）
import { designerMessages } from '@zeokeel/designer/messages'

const zhCN = {
  modeling: {
    focus: { model: '数据模型', flows: '流程与审批', pages: '页面与导航' },
    save: '保存草稿',
    saved: '草稿已保存',
    savedInvalid: '草稿已保存，但有 {{count}} 个问题',
    validate: '校验',
    valid: '校验通过',
    invalid: '有 {{count}} 个问题',
    unsaved: '有未保存的修改',
    fromPublished: '还没有草稿，正在基于当前发布版本编辑',
    leaveConfirm: '有未保存的修改，确定离开？',
  },
}

const enUS: typeof zhCN = {
  modeling: {
    focus: { model: 'Data model', flows: 'Flows & approvals', pages: 'Pages & navigation' },
    save: 'Save draft',
    saved: 'Draft saved',
    savedInvalid: 'Draft saved with {{count}} issues',
    validate: 'Validate',
    valid: 'Validation passed',
    invalid: '{{count}} issues',
    unsaved: 'Unsaved changes',
    fromPublished: 'No draft yet; editing a copy of the published version',
    leaveConfirm: 'Discard unsaved changes?',
  },
}

export const messages = {
  'zh-CN': { ...zhCN, ...designerMessages['zh-CN'] },
  'en-US': { ...enUS, ...designerMessages['en-US'] },
}
