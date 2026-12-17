import type { RouteObject } from 'react-router'
import { lazyPage } from '../lazy.tsx'
import type { NavItem } from '../types.ts'

// 不在此重新导出 AssistantLauncher：routes.tsx 被路由表静态收集，重新导出会把 assistant-ui 打进首屏入口。
// 个人助理 AI 工作台（/assistant，第 21.3 节）的外壳与页面全部按需加载；构建助手的对话面板/悬浮入口保持不变。
export const routes: RouteObject[] = [
  {
    // AI 对话与个人助理页面（第 21.3.3 节）：挂在统一外壳内（ADR-424，外壳见 ./AiShell.tsx，由根路由按需加载）
    id: 'assistant-shell',
    path: '/assistant',
    children: [
      {
        id: 'assistant',
        index: true,
        ...lazyPage(
          () => import('./PersonalAssistantPage.tsx'),
          (m) => m.PersonalAssistantPage,
        ),
      },
      {
        // 对话深链（ADR-204）：刷新以服务端会话为准
        id: 'assistant-conversation',
        path: 'c/:conversationId',
        ...lazyPage(
          () => import('./PersonalAssistantPage.tsx'),
          (m) => m.PersonalAssistantPage,
        ),
      },
      {
        id: 'assistant-tasks',
        path: 'tasks',
        ...lazyPage(
          () => import('./PersonalAssistantTasksPage.tsx'),
          (m) => m.PersonalAssistantTasksPage,
        ),
      },
      {
        id: 'assistant-task',
        path: 'tasks/:taskId',
        ...lazyPage(
          () => import('./PersonalAssistantTaskPage.tsx'),
          (m) => m.PersonalAssistantTaskPage,
        ),
      },
      {
        // 定时任务（第 21.13.4 节，ADR-252）
        id: 'assistant-routines',
        path: 'routines',
        ...lazyPage(
          () => import('./RoutinesPage.tsx'),
          (m) => m.RoutinesPage,
        ),
      },
      {
        // 知识库（第 22 章，ADR-355～358）：员工只读浏览；知识库管理员在同一页面导入、编辑、授权
        id: 'assistant-knowledge',
        path: 'knowledge',
        ...lazyPage(
          () => import('./kb/KnowledgeBaseListPage.tsx'),
          (m) => m.KnowledgeBaseListPage,
        ),
      },
      {
        id: 'assistant-knowledge-base',
        path: 'knowledge/:kbId',
        ...lazyPage(
          () => import('./kb/KnowledgeBasePage.tsx'),
          (m) => m.KnowledgeBasePage,
        ),
      },
      {
        // 我的技能（第 21.3.9 节，ADR-335～338）：与 /me/skills 同一页面
        id: 'assistant-skills',
        path: 'skills',
        handle: { requires: { ability: 'me.skills' } },
        ...lazyPage(
          () => import('./skills/MySkillsPage.tsx'),
          (m) => m.MySkillsPage,
        ),
      },
      {
        // 助理记得什么（第 21.14.3 节，ADR-257～259）
        id: 'assistant-memory',
        path: 'memory',
        ...lazyPage(
          () => import('./AssistantMemoryPage.tsx'),
          (m) => m.AssistantMemoryPage,
        ),
      },
      {
        id: 'assistant-files',
        path: 'files',
        ...lazyPage(
          () => import('./PersonalAssistantFilesPage.tsx'),
          (m) => m.PersonalAssistantFilesPage,
        ),
      },
    ],
  },
]

/** 主导航「助理」：个人助理可用（capability platform.assistant.personal.chat）时出现（第 12.11.1、20.6.2 节）。 */
export const nav: NavItem[] = [
  {
    key: 'assistant',
    group: 'main',
    label: 'personalAssistant.nav',
    path: '/assistant',
    order: 15,
    requires: { capability: 'platform.assistant.personal.chat' },
  },
]
