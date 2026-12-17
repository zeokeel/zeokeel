// "AI 模型" 页 "单个任务的上限（高级）" 卡片文案（第 20.3.7 节，ADR-307～310）。由 i18n.lazy.ts 合并。

export const taskLimitsZhCN = {
  taskLimits: {
    title: '单个任务的上限（高级）',
    intro:
      '助理做一件事不限步数，花费只按余额与预算控制。下面这些是防止 "跑偏" 的保护：到达时助理会先整理一段阶段性结论，员工点 "继续" 就能接着做。一般不需要修改。',
    maxCost: '单个任务最高花费',
    maxCostHint: '0 表示不限，只按员工 / 部门 / 组织的预算控制。',
    maxMinutes: '单个任务最长连续运行（分钟）',
    maxMinutesHint: '等员工回答或确认的时间不算在内。默认 120 分钟。',
    loopRepeat: '同一个操作重复多少次视为没有进展',
    loopRepeatHint: '助理用完全相同的方式反复做同一件事时暂停。默认 20 次。',
    errorRepeat: '同一个问题连续出现多少次后暂停',
    errorRepeatHint: '例如一直没有权限、一直找不到文件。默认 5 次。',
    contextWindow: '模型能记住的对话长度（token）',
    contextWindowHint:
      '按所用模型填写（常见 64000 或 128000）。对话接近这个长度时，助理会自动省略较早的查询结果并整理摘要，长任务不会因此中断。',
    save: '保存',
    saved: '已保存',
    invalid: '请填写范围内的数值',
    loadFailed: '读取任务上限设置失败',
  },
}

export const taskLimitsEnUS = {
  taskLimits: {
    title: 'Per-task limits (advanced)',
    intro:
      'The assistant has no step limit; spending is controlled only by balances and budgets. These settings keep a task from going off track: when one is reached, the assistant first writes a progress summary and the employee can choose Continue. Usually no change is needed.',
    maxCost: 'Maximum spend per task',
    maxCostHint: '0 means unlimited; only employee / department / organization budgets apply.',
    maxMinutes: 'Longest continuous run per task (minutes)',
    maxMinutesHint: 'Time spent waiting for the employee is not counted. Default 120 minutes.',
    loopRepeat: 'Repeats of the same action treated as no progress',
    loopRepeatHint: 'Pauses when the assistant repeats exactly the same action. Default 20.',
    errorRepeat: 'Consecutive occurrences of the same problem before pausing',
    errorRepeatHint: 'For example no permission, or a file that cannot be found. Default 5.',
    contextWindow: 'Conversation length the model can remember (tokens)',
    contextWindowHint:
      'Set it for your model (commonly 64000 or 128000). Near this length the assistant omits older results and writes a summary, so long tasks are not interrupted.',
    save: 'Save',
    saved: 'Saved',
    invalid: 'Enter a value within range',
    loadFailed: 'Failed to load per-task limits',
  },
}
