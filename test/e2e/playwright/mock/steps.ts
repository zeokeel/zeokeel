// 步骤时间线与计划清单（第 21.3.4.3、21.3.4.4 节，ADR-327～330）的模拟：
// - 消息含 "巡检内存"：列计划 → 运行命令（带 12 行输出）→ 查看 3 个应用的页面结构 → 计划全部完成 → 回答；
// - 消息含 "持续巡检"：列计划后命令仍在执行（任务保持运行中，不结束），用于检查 "任务没结束不显示已完成"；
// - 消息含 "命令出错"：命令退出码 127（步骤失败、红字退出码），助理说明原因后结束。
// - 消息含 "并行调研"：列计划 → 派出 2 个子任务（一个已完成、一个进行中），任务保持运行中（ADR-501 固定栏与子任务列表）。
// 巡检命令带 bash 的 description（ADR-367），步骤标题用它；出错的命令不带，标题按主程序概括。
type Push<T> = (t: T, type: string, payload?: Record<string, unknown>) => void
type Finish<T> = (t: T, text: string) => void

const MEM_OUTPUT = [
  '               total        used        free      shared  buff/cache   available',
  'Mem:           15890        6120        2210         310        7560        9180',
  'Swap:           2047           0        2047',
  ...Array.from({ length: 9 }, (_, i) => `进程 ${i + 1}：占用 ${(9 - i) * 120} MB`),
].join('\n')

const plan = (statuses: Array<'pending' | 'in_progress' | 'done'>) => ({
  items: [
    { title: '查看内存与交换分区用量', status: statuses[0] },
    { title: '检查各应用的页面结构是否可读', status: statuses[1] },
    { title: '整理巡检结论', status: statuses[2] },
  ],
})

export function stepsScript<T extends { id: string; goal: string }>(t: T, push: Push<T>, finish: Finish<T>): boolean {
  const g = t.goal
  if (g.includes('并行调研')) {
    push(t, 'tool_started', { turnSeq: 1, callId: 'p1', capabilityId: 'update_plan', title: '更新计划' })
    push(t, 'tool_result', {
      callId: 'p1',
      capabilityId: 'update_plan',
      ok: true,
      plan: {
        items: [
          { title: '拆分调研方向', status: 'done' },
          { title: '并行派出子任务收集信息', status: 'in_progress' },
          { title: '汇总成简报', status: 'pending' },
        ],
      },
    })
    push(t, 'tool_started', { turnSeq: 1, callId: 'sp1', capabilityId: 'spawn_subtasks', title: '派出子任务' })
    push(t, 'tool_result', { callId: 'sp1', capabilityId: 'spawn_subtasks', ok: true, subtasks: 2 })
    ;(t as T & { subtasks?: unknown }).subtasks = [
      { id: `${t.id}-s1`, title: '调研今日外部资讯', state: 'done', summary: '今日科技要闻 3 条：芯片出口、云厂商降价、开源大模型发布' },
      { id: `${t.id}-s2`, title: '盘点平台可用业务应用', state: 'running' },
    ]
    return true // 子任务未全部结束：主任务保持运行中
  }
  if (!g.includes('巡检内存') && !g.includes('持续巡检') && !g.includes('命令出错')) return false
  const planCall = (id: string, statuses: Array<'pending' | 'in_progress' | 'done'>) => {
    push(t, 'tool_started', { turnSeq: 1, callId: id, capabilityId: 'update_plan', title: '更新计划' })
    push(t, 'tool_result', { callId: id, capabilityId: 'update_plan', ok: true, plan: plan(statuses) })
  }
  if (g.includes('命令出错')) {
    push(t, 'tool_started', {
      turnSeq: 1,
      callId: 'e1',
      capabilityId: 'bash',
      title: '执行命令',
      sideEffect: true,
      command: 'memstat --all',
    })
    push(t, 'tool_result', {
      callId: 'e1',
      capabilityId: 'bash',
      ok: false,
      exitCode: 127,
      output: { stderr: 'bash: memstat: command not found', exitCode: 127, durationMs: 40 },
    })
    finish(t, '助理电脑里没有 memstat 这个命令，可以改用 free -m 查看内存。')
    return true
  }
  planCall('p1', ['in_progress', 'pending', 'pending'])
  push(t, 'tool_started', {
    turnSeq: 1,
    callId: 's1',
    capabilityId: 'bash',
    title: '执行命令',
    sideEffect: true,
    command: 'free -m && ps aux --sort=-%mem | head',
    description: '查看内存用量与占用最多的进程',
  })
  if (g.includes('持续巡检')) return true // 命令仍在执行：任务保持运行中
  push(t, 'tool_result', {
    callId: 's1',
    capabilityId: 'bash',
    ok: true,
    exitCode: 0,
    output: { stdout: MEM_OUTPUT, exitCode: 0, durationMs: 1300 },
  })
  planCall('p2', ['done', 'in_progress', 'pending'])
  for (const app of ['crm', 'hr', 'it']) {
    push(t, 'tool_started', { turnSeq: 2, callId: `u-${app}`, capabilityId: `${app}.ui.manifest`, title: '界面元数据' })
    push(t, 'tool_result', { callId: `u-${app}`, capabilityId: `${app}.ui.manifest`, ok: true })
  }
  planCall('p3', ['done', 'done', 'done'])
  finish(t, '内存总量约 15.5 GB，可用约 9 GB，交换分区未使用；3 个应用的页面结构都能正常读取。')
  return true
}
