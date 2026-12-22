-- 个人助理会话（platform.assistant.conversation.*，workbench 契约）。

-- name: assistant_conversation_list
-- 本人的 personal 会话，最近更新的在前；lastTask = 会话中最新创建的任务（可无），带任务的更新时间（fix8 X3）。
SELECT c.id, c.title, c.created_at, c.updated_at, t.id, t.state, t.goal, c.title_source, t.updated_at
  FROM platform.assistant_conversation c
  LEFT JOIN LATERAL (
       SELECT id, state, goal, updated_at FROM platform.agent_task
        WHERE conversation_id = c.id AND parent_task_id IS NULL -- 子任务不是会话的一轮（ADR-501）
        ORDER BY created_at DESC, id DESC
        LIMIT 1) t ON true
 WHERE c.user_id = $1 AND c.kind = 'personal'
   -- $3：按标题搜索（ADR-424），空串为不搜索；调用方已转义 \ % _，按字面匹配、不区分大小写
   AND ($3 = '' OR c.title ILIKE '%' || $3 || '%')
 ORDER BY c.updated_at DESC, c.id DESC
 LIMIT $2;

-- name: assistant_conversation_get
SELECT user_id, kind, title, created_at, updated_at, command_rule
  FROM platform.assistant_conversation
 WHERE id = $1;

-- name: assistant_conversation_messages
-- 最近 $2 条 user/assistant 消息，按 seq 升序返回。
SELECT seq, role, content, result->>'taskId', created_at FROM (
       SELECT seq, role, content, result, created_at
         FROM platform.assistant_message
        WHERE conversation_id = $1 AND role IN ('user', 'assistant') AND superseded_at IS NULL
        ORDER BY seq DESC
        LIMIT $2) m
 ORDER BY seq;

-- name: assistant_conversation_tasks
-- 会话中最近 $2 个任务，按创建时间升序返回。
SELECT id, goal, state, origin, created_at, updated_at, error, waiting_for FROM (
       SELECT id, goal, state, origin, created_at, updated_at, error, waiting_for
         FROM platform.agent_task
        WHERE conversation_id = $1
          AND parent_task_id IS NULL -- 子任务不是会话的一轮，在主任务的“派出子任务”步骤下单独展示（ADR-501）
          -- 编辑重发 / 重新生成替换掉的轮次不返回（ADR-332）
          AND NOT EXISTS (SELECT 1 FROM platform.assistant_message m
                           WHERE m.conversation_id = $1 AND m.role = 'user' AND m.superseded_at IS NOT NULL
                             AND m.result->>'taskId' = platform.agent_task.id::text)
        ORDER BY created_at DESC, id DESC
        LIMIT $2) t
 ORDER BY created_at, id;

-- name: assistant_conversation_lock
SELECT user_id, kind
  FROM platform.assistant_conversation
 WHERE id = $1
   FOR UPDATE;

-- name: assistant_conversation_rename
-- 改名不改 updated_at（不打乱会话列表顺序）；员工改过名后不再自动生成标题（ADR-333）。
UPDATE platform.assistant_conversation SET title = $2, title_source = 'user' WHERE id = $1;

-- name: assistant_conversation_command_rule_get
-- 会话级命令规则（ADR-242）：NULL = 无规则。
SELECT command_rule FROM platform.assistant_conversation WHERE id = $1;

-- name: assistant_conversation_command_rule_set
-- 员工在命令审批卡选择「本次对话内都允许」：写入规则（只写 personal 会话；不改 updated_at）。
UPDATE platform.assistant_conversation
   SET command_rule = jsonb_build_object('allowCommands', true, 'grantedAt', $2::timestamptz, 'grantedBy', $3::uuid)
 WHERE id = $1 AND kind = 'personal';

-- name: assistant_conversation_command_rule_clear
UPDATE platform.assistant_conversation SET command_rule = NULL WHERE id = $1;
