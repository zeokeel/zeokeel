/* 本文件由 scripts/generate.ts 从 dsl/schemas 生成，请勿手工修改；schema 变更后运行 pnpm generate。 */

export type LevelExpr = number | string;
export type OnReject =
  | "back_to_initiator"
  | "back_to_previous"
  | "terminate"
  | {
      /**
       * any_previous | initiator | previous | <步骤名>
       */
      to: string;
      resubmit?: "from_start" | "to_returner";
    };

export interface ApprovalResource {
  /**
   * <api-group>/v1alpha1 或 <api-group>/v1
   */
  apiVersion: "zeokeel.com/v1alpha1" | "zeokeel.com/v1";
  kind: "Approval";
  metadata: Metadata;
  spec: ApprovalSpec;
}
export interface Metadata {
  /**
   * api_name；同一应用、同一 kind 内唯一
   */
  name: string;
  /**
   * 稳定 ID；新建时可省略，保存草稿时由平台生成，此后不可修改
   */
  id?: string;
  /**
   * 默认语言的显示名
   */
  title: string;
  /**
   * 其他语言的显示名
   */
  titles?: Titles;
  /**
   * 说明；用于 MCP 工具描述
   */
  description?: string;
  labels?: {
    [k: string]: string | undefined;
  };
  /**
   * <api-group>/ 前缀保留给平台
   */
  annotations?: {
    [k: string]: string | undefined;
  };
}
export interface Titles {
  [k: string]: string | undefined;
}
export interface ApprovalSpec {
  /**
   * 能力审批（capability_ 前缀）时可省略
   */
  object?: string;
  steps: [ApprovalStep, ...ApprovalStep[]];
  /**
   * 字符串（back_to_initiator | back_to_previous | terminate）或对象 {to, resubmit}（ADR-074）
   */
  onReject?: OnReject;
  allowWithdraw?: boolean;
  /**
   * P1
   */
  timeout?: ApprovalTimeout;
  lockRecord?: boolean;
  /**
   * 同一人已在相邻（adjacent）或任意之前（all）步骤同意时自动跳过；默认 none（ADR-072）
   */
  dedupe?: "none" | "adjacent" | "all";
  /**
   * 发起人出现在审批人中：exclude（默认，去掉，为空则挂起）| skip（只剩发起人时跳过该步）| keep（发起人也审批）
   */
  selfApprove?: "exclude" | "skip" | "keep";
  /**
   * 默认 true：审批人委托期内待办交给受托人（ADR-075）
   */
  allowDelegate?: boolean;
}
export interface ApprovalStep {
  name: string;
  title: string;
  when?: string;
  /**
   * 与 parallel 二选一
   */
  assignees?: [Assignee, ...Assignee[]];
  mode?: "single" | "all" | "any";
  /**
   * 步骤内并行的分支（最多 10 个），与 assignees 二选一
   */
  parallel?: [ApprovalBranch, ApprovalBranch, ...ApprovalBranch[]];
  /**
   * 并行分支全部完成（all，默认）或任一完成（any）后进入下一步
   */
  join?: "all" | "any";
  /**
   * 抄送人（最多 20 项）
   */
  cc?: Assignee[];
  /**
   * 抄送时机：进入步骤（默认）、审批通过、审批结束
   */
  ccOn?: "enter" | "approved" | "finished";
  /**
   * 本步审批人同意时可填写的字段（最多 20 个）
   */
  editableFields?: string[];
  /**
   * editableFields 中必填的字段
   */
  approverRequired?: string[];
}
export interface Assignee {
  /**
   * 指定人的用户 ID
   */
  user?: string;
  /**
   * 应用角色名
   */
  role?: string;
  /**
   * CEL，结果为用户 ID
   */
  managerOf?: string;
  /**
   * CEL，结果为用户 ID
   */
  departmentLeaderOf?: string;
  /**
   * 记录中 user / multiuser 字段名
   */
  field?: string;
  /**
   * CEL，结果为用户 ID 列表
   */
  expr?: string;
  /**
   * 逐级上级，展开为串行子步骤
   */
  managerChain?: ManagerChain;
  /**
   * 逐级部门负责人，展开为串行子步骤
   */
  leaderChain?: LeaderChain;
  /**
   * 部门的负责人
   */
  departmentLeader?: DepartmentRef;
  /**
   * 担任岗位的人
   */
  position?: PositionRef;
  /**
   * 按部门授予的角色中覆盖该部门的成员
   */
  roleInDepartment?: RoleInDepartment;
}
export interface ManagerChain {
  /**
   * CEL，结果为用户 ID；默认发起人
   */
  of?: string;
  /**
   * 从第几级上级开始，默认 1（直属上级）
   */
  from?: number;
  /**
   * 审到职级达到该值的人为止（含）
   */
  untilLevel?: LevelExpr;
  /**
   * 最多级数，默认 10
   */
  maxLevels?: number;
}
export interface LeaderChain {
  /**
   * CEL，结果为部门 ID；默认发起人主部门
   */
  department?: string;
  untilLevel?: LevelExpr;
  maxLevels?: number;
  /**
   * 最后加上该部门的分管领导
   */
  includeSupervisor?: boolean;
}
export interface DepartmentRef {
  /**
   * CEL，结果为部门 ID；默认发起人主部门
   */
  department?: string;
}
export interface PositionRef {
  code: string;
  /**
   * CEL，结果为部门 ID；省略为全部门
   */
  department?: string;
  includeChildren?: boolean;
}
export interface RoleInDepartment {
  role: string;
  /**
   * CEL，结果为部门 ID；默认发起人主部门
   */
  department?: string;
}
export interface ApprovalBranch {
  name: string;
  title?: string;
  when?: string;
  assignees: [Assignee, ...Assignee[]];
  mode?: "single" | "all" | "any";
}
export interface ApprovalTimeout {
  /**
   * 时长，如 48h、3d
   */
  after: string;
  action: "remind" | "auto_approve" | "auto_reject" | "escalate";
}
