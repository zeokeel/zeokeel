-- M3 组织与审批（规格第 4.5.2 节；ADR-070 岗位与职级、ADR-075 审批委托、ADR-076 离职交接）。
-- 由执行器在 SET LOCAL ROLE zeokeel_platform_owner 之后执行；本文件发布后只增不改（第 15.4 节）。

-- 用户：职级（主岗位 level 的冗余，由 platform.user.setPositions / position.update 在同一事务内维护）与离职时间。
ALTER TABLE platform.users
  ADD COLUMN level   int NOT NULL DEFAULT 0,
  ADD COLUMN left_at timestamptz;                       -- 禁用（离职）时间；重新启用时清空

-- 部门：分管领导（部门负责人之上的分管副总等）。
ALTER TABLE platform.department ADD COLUMN supervisor_id uuid REFERENCES platform.users(id);

-- 岗位：编码唯一；level 为职级（数值越大越高）。
CREATE TABLE platform.position (
  id         uuid PRIMARY KEY,
  code       text NOT NULL UNIQUE,
  name       text NOT NULL,
  level      int NOT NULL DEFAULT 0,
  status     text NOT NULL DEFAULT 'active',            -- active | archived
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.position TO zeokeel_platform_rw;

-- 用户岗位：可多岗；department_id 为任职部门（可空）；每人最多一个主岗位。
CREATE TABLE platform.user_position (
  user_id       uuid NOT NULL REFERENCES platform.users(id),
  position_id   uuid NOT NULL REFERENCES platform.position(id),
  department_id uuid REFERENCES platform.department(id),
  is_primary    boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX ux_user_position ON platform.user_position
  (user_id, position_id, coalesce(department_id, '00000000-0000-0000-0000-000000000000'::uuid));
CREATE UNIQUE INDEX ux_user_position_primary ON platform.user_position (user_id) WHERE is_primary;
CREATE INDEX ix_user_position_position ON platform.user_position (position_id);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.user_position TO zeokeel_platform_rw;

-- 审批委托：期间内 user 的新待办交给 delegate；apps 为空表示全部应用。
CREATE TABLE platform.approval_delegate (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES platform.users(id),
  delegate_id uuid NOT NULL REFERENCES platform.users(id),
  starts_at   timestamptz NOT NULL,
  ends_at     timestamptz NOT NULL,
  apps        text[],
  reason      text,
  created_by  uuid NOT NULL,
  created_at  timestamptz NOT NULL,
  CHECK (ends_at > starts_at),
  CHECK (user_id <> delegate_id)
);
CREATE INDEX ix_approval_delegate_user ON platform.approval_delegate (user_id, ends_at);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.approval_delegate TO zeokeel_platform_rw;

-- 离职交接：一次交接一行；进度与结果写 report，后台任务 job_id。
CREATE TABLE platform.handover (
  id          uuid PRIMARY KEY,
  from_user   uuid NOT NULL REFERENCES platform.users(id),
  to_user     uuid NOT NULL REFERENCES platform.users(id),
  scope       jsonb NOT NULL,                            -- {owner, tasks, shares, roleBindings, apps}
  status      text NOT NULL,                             -- pending | running | done | failed
  job_id      uuid,
  report      jsonb,
  created_by  uuid NOT NULL,
  created_at  timestamptz NOT NULL,
  finished_at timestamptz
);
CREATE INDEX ix_handover_from ON platform.handover (from_user, created_at DESC);
GRANT SELECT, INSERT, UPDATE, DELETE ON platform.handover TO zeokeel_platform_rw;
