// 助理文件工具（第 21.8.7 节，ADR-311～314）的对话剧本：消息含 "固定资产源码.yaml" 时
// read_file 两段读完 → search_files → edit_file（带差异）→ 回答；工具结果带 file 业务化摘要。

/** 对话剧本；返回 true 表示已处理。 */
export function fileScript<T extends { goal: string }>(
  t: T,
  push: (t: T, type: string, payload?: Record<string, unknown>) => void,
  finish: (t: T, text: string) => void,
): boolean {
  if (!t.goal.includes('固定资产源码.yaml')) return false
  const read = (callId: string, start: number, end: number) => {
    push(t, 'tool_started', {
      turnSeq: 1,
      callId,
      capabilityId: 'read_file',
      title: '读取 固定资产源码.yaml',
      sideEffect: false,
    })
    push(t, 'tool_result', {
      callId,
      capabilityId: 'read_file',
      ok: true,
      file: {
        op: 'read',
        path: 'uploads/固定资产源码.yaml',
        name: '固定资产源码.yaml',
        kind: 'text',
        startLine: start,
        endLine: end,
        totalLines: 2368,
      },
    })
  }
  read('f1', 1, 2000)
  read('f2', 2001, 2368)
  push(t, 'tool_started', {
    turnSeq: 2,
    callId: 'f3',
    capabilityId: 'search_files',
    title: "在工作区搜索 'depreciation'",
    sideEffect: false,
  })
  push(t, 'tool_result', {
    callId: 'f3',
    capabilityId: 'search_files',
    ok: true,
    file: {
      op: 'search',
      query: 'depreciation',
      count: 12,
      files: [
        { path: 'uploads/固定资产源码.yaml', count: 10, line: 214 },
        { path: 'reports/折旧说明.md', count: 2, line: 3 },
      ],
    },
  })
  push(t, 'tool_started', {
    turnSeq: 3,
    callId: 'f4',
    capabilityId: 'edit_file',
    title: '修改 分析报告.md',
    sideEffect: false,
  })
  push(t, 'tool_result', {
    callId: 'f4',
    capabilityId: 'edit_file',
    ok: true,
    file: {
      op: 'edit',
      path: 'reports/分析报告.md',
      name: '分析报告.md',
      added: 3,
      removed: 1,
      diff: [
        '--- a/reports/分析报告.md',
        '+++ b/reports/分析报告.md',
        '@@ 第 4 行起 @@',
        ' ## 折旧',
        '-待补充',
        '+- 采用年限平均法，残值率 5%',
        '+- 电子设备 3 年、办公家具 5 年',
        '+- 每月 1 日自动计提',
        ' ## 审批',
      ].join('\n'),
    },
  })
  finish(
    t,
    '这个 YAML 定义了 **固定资产** 应用：资产卡片、领用、调拨、报废 4 个对象，共 126 个字段；折旧规则已整理进「分析报告.md」。',
  )
  return true
}
