// "运行环境" 页 "软件源" 文案（第 20.9.1 节，ADR-418）。由 i18n.lazy.ts 合并。

export const runtimeMirrorsZhCN = {
  runtimeMirrors: {
    title: '软件源',
    intro:
      '助理在员工的隔离环境里安装 Node.js 或 Python 工具（包括按需启动的自定义连接）时，从这里设置的地址下载。默认使用国内镜像，速度更快；企业有自己的私有源时可以改成内部地址。',
    npm: 'Node.js 软件源',
    npmDesc: '用于 npm、npx、pnpm、yarn。',
    pypi: 'Python 软件源',
    pypiDesc: '用于 pip、uv、uvx，填写 simple 索引地址。',
    current: '当前使用：',
    default: '默认国内源',
    custom: '已自定义',
    defaultIs: '默认：{{url}}',
    invalid: '请填写 http:// 或 https:// 开头的完整地址，不要包含空格或引号',
    effect: '保存后，员工的下一条命令起生效；正在运行的命令不受影响。',
    save: '保存',
    reset: '恢复默认',
    saved: '已保存',
  },
}

export const runtimeMirrorsEnUS = {
  runtimeMirrors: {
    title: 'Package sources',
    intro:
      'When the assistant installs Node.js or Python tools in an employee’s isolated environment (including custom connections started on demand), it downloads them from these addresses. Mirrors in mainland China are used by default for speed; point them to your internal registry if your company has one.',
    npm: 'Node.js package source',
    npmDesc: 'Used by npm, npx, pnpm and yarn.',
    pypi: 'Python package source',
    pypiDesc: 'Used by pip, uv and uvx. Enter the simple index URL.',
    current: 'In use: ',
    default: 'Default mirror',
    custom: 'Customized',
    defaultIs: 'Default: {{url}}',
    invalid: 'Enter a full address starting with http:// or https://, without spaces or quotes',
    effect: 'Takes effect from the employee’s next command; running commands are not affected.',
    save: 'Save',
    reset: 'Restore defaults',
    saved: 'Saved',
  },
}
