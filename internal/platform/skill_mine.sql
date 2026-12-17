-- 我的技能（platform.skill.mine.*、个人技能概况与提升，ADR-335～338）。
-- 含 /*USABLE*/ 的语句由 Go 替换为「对本人可用」条件（skillGrantMatchSQL 动态生成），参数 $1 = 本人。

-- name: skill_mine_list
-- 本人的个人技能（含停用）+ 已分发给本人的启用团队技能；个人技能在前、最近更新在前。
SELECT s.id, s.name, s.version, s.scope_level, s.owner_dept_id, s.spec #>> '{}', s.enabled, s.trial,
       jsonb_array_length(s.files), jsonb_array_length(s.notes), s.share_requested_at IS NOT NULL,
       s.created_at, s.updated_at, coalesce(up.disabled, false), up.last_success_at
  FROM platform.skill s
  LEFT JOIN platform.skill_user_pref up ON up.user_id = $1 AND up.skill_name = s.name
 WHERE s.deleted_at IS NULL AND (
       (s.scope_level = 'personal' AND s.owner_user_id = $1)
    OR (s.scope_level <> 'personal' AND s.enabled AND /*GRANTED*/))
 ORDER BY (s.scope_level = 'personal') DESC, s.updated_at DESC, s.id
 LIMIT 300;

-- name: skill_mine_get
-- 单个技能（个人技能须为本人；团队技能须已启用并分发给本人）。$2 = 技能 id。
SELECT s.id, s.name, s.version, s.scope_level, s.owner_dept_id, s.spec #>> '{}', s.enabled, s.trial,
       jsonb_array_length(s.files), jsonb_array_length(s.notes), s.share_requested_at IS NOT NULL,
       s.created_at, s.updated_at, coalesce(up.disabled, false), up.last_success_at,
       s.files, s.notes, s.source
  FROM platform.skill s
  LEFT JOIN platform.skill_user_pref up ON up.user_id = $1 AND up.skill_name = s.name
 WHERE s.id = $2 AND s.deleted_at IS NULL AND (
       (s.scope_level = 'personal' AND s.owner_user_id = $1)
    OR (s.scope_level <> 'personal' AND s.enabled AND /*GRANTED*/));

-- name: skill_mine_lock_personal
-- 锁定本人的一个个人技能（未删除）。
SELECT name, version, enabled, trial, notes
  FROM platform.skill
 WHERE id = $2 AND owner_user_id = $1 AND scope_level = 'personal' AND deleted_at IS NULL
   FOR UPDATE;

-- name: skill_mine_count
SELECT count(*) FROM platform.skill WHERE owner_user_id = $1 AND scope_level = 'personal' AND deleted_at IS NULL;

-- name: skill_mine_insert
INSERT INTO platform.skill (id, name, version, scope_level, owner_dept_id, owner_user_id, spec, enabled, trial,
                            files, notes, source, created_by, created_at, updated_at)
VALUES ($1, $2, 1, 'personal', NULL, $3, to_jsonb($4::text), $5, $6, $7::jsonb, $8::jsonb, $9::jsonb, $3, $10, $10);

-- name: skill_mine_update
-- 原地更新（version + 1）；source 为空时保留原值。
UPDATE platform.skill
   SET spec = to_jsonb($2::text), version = version + 1, enabled = $3, trial = $4,
       files = $5::jsonb, notes = $6::jsonb, source = coalesce($7::jsonb, source), updated_at = $8
 WHERE id = $1;

-- name: skill_mine_set_status
UPDATE platform.skill SET enabled = $2, trial = $3, updated_at = $4 WHERE id = $1;

-- name: skill_mine_delete
UPDATE platform.skill SET enabled = false, deleted_at = $2, updated_at = $2 WHERE id = $1;

-- name: skill_mine_share
UPDATE platform.skill SET share_requested_at = CASE WHEN $2 THEN coalesce(share_requested_at, $3) ELSE NULL END WHERE id = $1;

-- name: skill_mine_notes_set
UPDATE platform.skill SET notes = $2::jsonb, updated_at = $3 WHERE id = $1;

-- name: skill_pref_set_disabled
-- 员工对团队技能的本人开关（按名称，换版本仍有效）。
INSERT INTO platform.skill_user_pref (user_id, skill_name, disabled, updated_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, skill_name) DO UPDATE SET disabled = EXCLUDED.disabled, updated_at = EXCLUDED.updated_at;

-- name: skill_pref_record_success
-- 任务成功结束时记录每个已加载技能的最近一次成功使用。$2 = 技能名数组。
INSERT INTO platform.skill_user_pref (user_id, skill_name, disabled, last_success_at, updated_at)
SELECT $1, n, false, $3, $3 FROM unnest($2::text[]) AS n
ON CONFLICT (user_id, skill_name) DO UPDATE SET last_success_at = GREATEST(coalesce(platform.skill_user_pref.last_success_at, EXCLUDED.last_success_at), EXCLUDED.last_success_at);

-- name: skill_personal_overview
-- 管理员：个人技能总数与人数（未删除）。
SELECT count(*), count(DISTINCT owner_user_id)
  FROM platform.skill WHERE scope_level = 'personal' AND deleted_at IS NULL;

-- name: skill_personal_share_requests
SELECT s.id, s.name, s.spec #>> '{}', s.owner_user_id, coalesce(nullif(u.display_name, ''), u.username), s.share_requested_at
  FROM platform.skill s JOIN platform.users u ON u.id = s.owner_user_id
 WHERE s.scope_level = 'personal' AND s.deleted_at IS NULL AND s.share_requested_at IS NOT NULL
 ORDER BY s.share_requested_at DESC, s.id
 LIMIT 200;

-- name: skill_personal_lock_shared
-- 锁定一个已申请分享的个人技能（提升用）。
SELECT s.spec #>> '{}', s.files, s.notes, s.trial
  FROM platform.skill s
 WHERE s.id = $1 AND s.scope_level = 'personal' AND s.deleted_at IS NULL AND s.share_requested_at IS NOT NULL
   FOR UPDATE;

-- name: skill_promote_insert
-- 复制为组织级技能（停用、无分发）。
INSERT INTO platform.skill (id, name, version, scope_level, owner_dept_id, owner_user_id, spec, enabled, trial,
                            files, notes, source, created_by, created_at, updated_at)
VALUES ($1, $2, $3, 'org', NULL, NULL, to_jsonb($4::text), false, false, $5::jsonb, $6::jsonb,
        jsonb_build_object('promotedFrom', $7::uuid), $8, $9, $9);

-- name: skill_draft_conversation
-- 生成草稿：本人的 personal 会话标题。
SELECT title FROM platform.assistant_conversation WHERE id = $1 AND user_id = $2 AND kind = 'personal';

-- name: skill_draft_messages
-- 会话最近 60 条员工 / 助理消息（按 seq 升序）。
SELECT role, content FROM (
       SELECT seq, role, content FROM platform.assistant_message
        WHERE conversation_id = $1 AND role IN ('user', 'assistant')
        ORDER BY seq DESC LIMIT 60) m
 ORDER BY seq;

-- name: skill_draft_conversation_tasks
SELECT id FROM platform.agent_task WHERE conversation_id = $1 AND user_id = $2 ORDER BY created_at DESC, id DESC LIMIT 20;

-- name: skill_draft_task
-- 本人的任务：目标、所属会话、结果摘要。
SELECT goal, conversation_id, coalesce(result->>'summary', '') FROM platform.agent_task WHERE id = $1 AND user_id = $2;

-- name: skill_draft_turns
-- 这些任务的模型回复（取其中的工具调用），按任务、回合排序。
SELECT response FROM platform.agent_turn_record
 WHERE task_id = ANY($1::uuid[]) AND response IS NOT NULL
 ORDER BY task_id, seq
 LIMIT 400;
