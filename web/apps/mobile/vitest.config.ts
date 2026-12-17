import { defineConfig } from 'vitest/config'

export default defineConfig({
  resolve: {
    // 测试运行在 node 条件下会解析到 antd-mobile 的 cjs 入口（直接 require 样式文件）；改用 ES 入口交给 vite 处理
    alias: [{ find: /^antd-mobile$/, replacement: 'antd-mobile/es/index.js' }],
  },
  test: {
    server: { deps: { inline: [/antd-mobile/] } },
  },
})
