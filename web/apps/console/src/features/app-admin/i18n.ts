// 首屏文案（导航标签与入口页面用到的文案，ADR-215）；页面文案在 i18n.lazy.ts，随按需页面加载。
export const messages = {
  'zh-CN': {
    appAdminEntry: {
      section: {
        build: '定义与版本',
        data: '数据与运行',
        access: '访问与集成',
      },
      desc: {
        dsl: '直接编辑应用定义（YAML），适合批量修改与排查问题',
        migrations: '已发布的版本、每次的结构变更与回滚',
        drift: '检查数据库中的表结构与应用定义是否一致',
        roles: '角色成员与每类数据的查看、修改权限',
        trash: '恢复删除的字段与对象，到期前都可以找回',
        runs: '自动化流程每次运行的结果与失败原因',
        settings: '应用名称、外观、AI 接入与客户端策略',
        secrets: '连接外部系统时使用的密码、令牌等，加密保存',
        inbound: '外部系统推送数据的接收地址与调用日志',
        bi: '给 BI 工具的只读数据库账号',
      },
    },
    appRoles: {
      title: '角色与成员',
    },
    appSettings: {
      title: '应用设置',
    },
    bi: {
      title: 'BI 凭据',
    },
    drift: {
      title: '结构漂移',
    },
    secrets: {
      title: '密钥',
    },
    trash: {
      title: '回收站',
    },
  },
  'en-US': {
    appAdminEntry: {
      section: {
        build: 'Definition and versions',
        data: 'Data and runs',
        access: 'Access and integrations',
      },
      desc: {
        dsl: 'Edit the app definition (YAML) directly, for bulk changes and troubleshooting',
        migrations: 'Published versions, schema changes and rollback',
        drift: 'Check that the database tables match the app definition',
        roles: 'Role members and what each role can see and change',
        trash: 'Restore deleted fields and objects before they expire',
        runs: 'Results and failure reasons of each automation run',
        settings: 'App name, appearance, AI access and client policies',
        secrets: 'Passwords and tokens for external systems, stored encrypted',
        inbound: 'Endpoints that receive data from external systems, with call logs',
        bi: 'Read-only database account for BI tools',
      },
    },
    appRoles: {
      title: 'Roles and members',
    },
    appSettings: {
      title: 'App settings',
    },
    bi: {
      title: 'BI credentials',
    },
    drift: {
      title: 'Schema drift',
    },
    secrets: {
      title: 'Secrets',
    },
    trash: {
      title: 'Trash',
    },
  },
}
