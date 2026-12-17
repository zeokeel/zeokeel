// 输入框附件与读图（第 21.14.7 节，ADR-431、432）的文案。由 i18n.lazy.ts 合并。

export const attachmentZhCN = {
  assistantAttachments: {
    uploading: '上传中…',
    failed: '上传失败',
    remove: '移除 {{name}}',
    open: '打开 {{name}}',
    noVision: '当前模型不能直接看图，助理只能读取文件信息',
    tooManyImages: '最多 5 张图片会直接给助理看，其余按文件处理',
    full: '一条消息最多带 {{max}} 个附件',
    tooLarge: '{{name}} 超过 2 MB，请压缩或拆分后再上传',
    tooLargeAfterCompress: '{{name}} 图片太大，压缩后仍超过 2 MB',
    compressed: '{{name}} 已自动压缩后上传',
    dropHint: '松开即可添加附件',
    uploadingWait: '附件还在上传，请稍候再发送',
  },
}

export const attachmentEnUS: typeof attachmentZhCN = {
  assistantAttachments: {
    uploading: 'Uploading…',
    failed: 'Upload failed',
    remove: 'Remove {{name}}',
    open: 'Open {{name}}',
    noVision: "The current model can't see images. The assistant can only read file details.",
    tooManyImages: 'Up to 5 images are shown to the assistant directly; the rest are treated as files.',
    full: 'A message can include up to {{max}} attachments',
    tooLarge: '{{name}} is larger than 2 MB. Compress or split it and try again.',
    tooLargeAfterCompress: '{{name}} is still larger than 2 MB after compression.',
    compressed: '{{name}} was compressed before uploading',
    dropHint: 'Drop to attach',
    uploadingWait: 'Attachments are still uploading. Please wait before sending.',
  },
}
