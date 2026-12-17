-- 0042：个人技能（第六轮 r6skill，ADR-335～338，第 20.4.4 节、第 21.3.9 节）。
-- scope_level 增加 personal（owner_user_id 必填）；附件、生成来源、分享申请；员工对技能的本人开关与最近一次成功使用时间。
ALTER TABLE platform.skill DROP CONSTRAINT skill_scope_level_check;
ALTER TABLE platform.skill ADD CONSTRAINT skill_scope_level_check
  CHECK (scope_level IN ('builtin','org','department','personal'));
ALTER TABLE platform.skill ADD COLUMN owner_user_id uuid REFERENCES platform.users(id);
ALTER TABLE platform.skill ADD CONSTRAINT ck_skill_personal CHECK ((scope_level = 'personal') = (owner_user_id IS NOT NULL));
ALTER TABLE platform.skill ADD COLUMN files jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE platform.skill ADD COLUMN source jsonb;
ALTER TABLE platform.skill ADD COLUMN share_requested_at timestamptz;
-- 经验笔记 [{text, verified: "YYYY-MM"}]（≤12 条）与试用中状态（参考 SOP.md 的 Field Notes / 状态思路）
ALTER TABLE platform.skill ADD COLUMN notes jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE platform.skill ADD COLUMN trial boolean NOT NULL DEFAULT false;
CREATE INDEX ix_skill_owner_user ON platform.skill (owner_user_id, updated_at DESC) WHERE owner_user_id IS NOT NULL AND deleted_at IS NULL;

CREATE TABLE platform.skill_user_pref (
  user_id    uuid NOT NULL REFERENCES platform.users(id) ON DELETE CASCADE,
  skill_name text NOT NULL,
  disabled   boolean NOT NULL DEFAULT false,
  last_success_at timestamptz,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (user_id, skill_name)
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.skill_user_pref TO zeokeel_platform_rw;
