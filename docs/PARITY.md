# DSH 对照报告

> 由 `go run ./tools/dshinv` 生成，勿手改。对标 DSH v0.2.3-alpha.3。规则见 [CONVENTIONS.md](CONVENTIONS.md)。

共 444 个 DSH 包：不做 27 · 已移植 417

偏差合计 2037 条（324 个包有偏差；其中行内 `Deviations:` 写法 0 条）。

## apps

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `apps/cli` | `@deepseek-ai/dsh` |  | 1082 | 已移植 | 2462 |
| `apps/desktop` | `@deepseek-ai/dsh-desktop` |  | 12840 | 已移植 | 6380 |
| `apps/desktop-host` | `@deepseek-ai/dsh-desktop-host` | 宿主 | 946 | 已移植 | 2162 |
| `apps/desktop-publisher` | `@deepseek-ai/dsh-desktop-publisher` |  | 1772 | 不做 |  |
| `apps/plugin-market-generator` | `@deepseek-ai/dsh-plugin-market-generator` |  | 1453 | 不做 |  |
| `apps/web` | `@deepseek-ai/dsh-web-frontend` |  | 66 | 不做 |  |

## packages/account

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/account/deepseek-account` | `@deepseek-ai/dsh-deepseek-account` | 宿主 | 1575 | 已移植 | 3595 |
| `packages/account/deepseek-auth` | `@deepseek-ai/dsh-deepseek-auth` | 宿主 | 372 | 已移植 | 600 |

## packages/acp

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/acp/acp` | `@deepseek-ai/dsh-acp` | 宿主 | 1786 | 已移植 | 2780 |

## packages/api

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/api/gateway` | `@deepseek-ai/dsh-api-gateway` | 宿主+前端 | 3055 | 已移植 | 4277 |
| `packages/api/job-controller` | `@deepseek-ai/dsh-api-job-controller` | 宿主+前端 | 468 | 已移植 | 506 |
| `packages/api/remote-access` | `@deepseek-ai/dsh-api-remote-access` | 宿主+前端 | 573 | 已移植 | 680 |
| `packages/api/remotes` | `@deepseek-ai/dsh-api-remotes` | 宿主+前端 | 249 | 已移植 | 511 |
| `packages/api/session-controller` | `@deepseek-ai/dsh-api-session-controller` | 宿主+前端 | 4804 | 已移植 | 8523 |
| `packages/api/settings-controller` | `@deepseek-ai/dsh-api-settings-controller` | 宿主 | 461 | 已移植 | 759 |
| `packages/api/terminal-controller` | `@deepseek-ai/dsh-api-terminal-controller` | 宿主+前端 | 1632 | 已移植 | 3439 |
| `packages/api/workspace-controller` | `@deepseek-ai/dsh-api-workspace-controller` | 宿主+前端 | 1176 | 已移植 | 1351 |
| `packages/api/workspace-files` | `@deepseek-ai/dsh-api-workspace-files` | 宿主+前端 | 1132 | 已移植 | 1703 |

## packages/attachment

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/attachment/attachment` | `@deepseek-ai/dsh-attachment` | 宿主 | 717 | 已移植 | 607 |
| `packages/attachment/attachment-local` | `@deepseek-ai/dsh-attachment-local` | 宿主 | 1622 | 已移植 | 5161 |

## packages/boot

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/boot/app-boot` | `@deepseek-ai/dsh-app-boot` | 宿主 | 5647 | 已移植 | 9818 |
| `packages/boot/cmdline` | `@deepseek-ai/dsh-cmdline` | 宿主 | 239 | 已移植 | 243 |
| `packages/boot/config-editor` | `@deepseek-ai/dsh-config-editor` | 宿主 | 291 | 已移植 | 1168 |
| `packages/boot/hmr` | `@deepseek-ai/dsh-hmr` | 宿主 | 1747 | 已移植 | 447 |
| `packages/boot/plugin-manager` | `@deepseek-ai/dsh-plugin-manager` | 宿主 | 4338 | 已移植 | 4734 |
| `packages/boot/plugin-market` | `@deepseek-ai/dsh-plugin-market` | 宿主 | 2061 | 已移植 | 4435 |

## packages/browser-use

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/browser-use/browser-use` | `@deepseek-ai/dsh-browser-use` | 宿主 | 65 | 已移植 | 114 |

## packages/bundle

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/bundle/acp-app` | `@deepseek-ai/dsh-acp-app` | 宿主 | 48 | 已移植 | 145 |
| `packages/bundle/base` | `@deepseek-ai/dsh-base` | 宿主 | 9 | 已移植 | 130 |
| `packages/bundle/headless` | `@deepseek-ai/dsh-headless` | 宿主 | 978 | 已移植 | 1541 |
| `packages/bundle/sdk-app` | `@deepseek-ai/dsh-sdk-app` | 宿主 | 62 | 已移植 | 189 |
| `packages/bundle/sdk-minimal` | `@deepseek-ai/dsh-sdk-minimal` | 宿主 | 9 | 已移植 | 65 |
| `packages/bundle/web-app` | `@deepseek-ai/dsh-web-app` | 宿主 | 428 | 已移植 | 440 |

## packages/client

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/client/config` | `@deepseek-ai/dsh-client-config` | 宿主+前端 | 54 | 已移植 |  |
| `packages/client/connection` | `@deepseek-ai/dsh-client-connection` | 宿主+前端 | 1350 | 已移植 | 2311 |
| `packages/client/file-upload` | `@deepseek-ai/dsh-client-file-upload` | 宿主+前端 | 489 | 已移植 | 684 |
| `packages/client/hmr` | `@deepseek-ai/dsh-client-hmr` | 宿主+前端 | 273 | 已移植 | 347 |
| `packages/client/locale` | `@deepseek-ai/dsh-client-locale` | 宿主+前端 | 499 | 已移植 | 92 |
| `packages/client/modules` | `@deepseek-ai/dsh-client-modules` | 宿主+前端 | 1749 | 已移植 | 3681 |
| `packages/client/product-analytics` | `@deepseek-ai/dsh-client-product-analytics` | 宿主+前端 | 432 | 已移植 | 1332 |
| `packages/client/remote-connection` | `@deepseek-ai/dsh-client-remote-connection` | 宿主+前端 | 2020 | 已移植 | 2637 |
| `packages/client/resources` | `@deepseek-ai/dsh-client-resources` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/script-realm` | `@deepseek-ai/dsh-client-script-realm` | 宿主+前端 | 2 | 已移植 |  |
| `packages/client/script-realm-iframe` | `@deepseek-ai/dsh-client-script-realm-iframe` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/shortcuts` | `@deepseek-ai/dsh-client-shortcuts` | 宿主+前端 | 562 | 已移植 | 1466 |
| `packages/client/store` | `@deepseek-ai/dsh-client-store` | 宿主 | 5 | 不做 |  |
| `packages/client/ui-account-notifications` | `@deepseek-ai/dsh-client-ui-account-notifications` | 宿主+前端 | 28 | 已移植 | 52 |
| `packages/client/ui-action-cards` | `@deepseek-ai/dsh-client-ui-action-cards` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-agent-preset` | `@deepseek-ai/dsh-client-ui-agent-preset` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-agent-team` | `@deepseek-ai/dsh-client-ui-agent-team` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-approval` | `@deepseek-ai/dsh-client-ui-approval` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-attachment` | `@deepseek-ai/dsh-client-ui-attachment` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-brand-official` | `@deepseek-ai/dsh-client-ui-brand-official` | 宿主+前端 | 7 | 已移植 |  |
| `packages/client/ui-chat` | `@deepseek-ai/dsh-client-ui-chat` | 宿主+前端 | 143 | 已移植 | 155 |
| `packages/client/ui-commands` | `@deepseek-ai/dsh-client-ui-commands` | 宿主+前端 | 10 | 已移植 |  |
| `packages/client/ui-connector-account` | `@deepseek-ai/dsh-client-ui-connector-account` | 宿主+前端 | 327 | 已移植 | 510 |
| `packages/client/ui-context-menu` | `@deepseek-ai/dsh-client-ui-context-menu` | 宿主+前端 | 28 | 已移植 | 50 |
| `packages/client/ui-conversation` | `@deepseek-ai/dsh-client-ui-conversation` | 宿主+前端 | 73 | 已移植 | 86 |
| `packages/client/ui-creation-recommendations` | `@deepseek-ai/dsh-client-ui-creation-recommendations` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-deliverables` | `@deepseek-ai/dsh-client-ui-deliverables` | 宿主+前端 | 461 | 已移植 | 1041 |
| `packages/client/ui-directory-picker-browse` | `@deepseek-ai/dsh-client-ui-directory-picker-browse` | 宿主+前端 | 10 | 已移植 |  |
| `packages/client/ui-directory-picker-native` | `@deepseek-ai/dsh-client-ui-directory-picker-native` | 宿主+前端 | 10 | 已移植 |  |
| `packages/client/ui-dockkit` | `@deepseek-ai/dsh-client-ui-dockkit` | 前端 | 0 | 已移植 |  |
| `packages/client/ui-entry-customization` | `@deepseek-ai/dsh-client-ui-entry-customization` | 宿主+前端 | 2 | 已移植 |  |
| `packages/client/ui-file-actions` | `@deepseek-ai/dsh-client-ui-file-actions` | 宿主+前端 | 49 | 已移植 |  |
| `packages/client/ui-file-drag` | `@deepseek-ai/dsh-client-ui-file-drag` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-goal` | `@deepseek-ai/dsh-client-ui-goal` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-input-trigger` | `@deepseek-ai/dsh-client-ui-input-trigger` | 宿主+前端 | 581 | 已移植 |  |
| `packages/client/ui-jobs` | `@deepseek-ai/dsh-client-ui-jobs` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-layout` | `@deepseek-ai/dsh-client-ui-layout` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-message-feedback` | `@deepseek-ai/dsh-client-ui-message-feedback` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-model-selection` | `@deepseek-ai/dsh-client-ui-model-selection` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-open-in-app` | `@deepseek-ai/dsh-client-ui-open-in-app` | 宿主+前端 | 10 | 已移植 |  |
| `packages/client/ui-permission-presets` | `@deepseek-ai/dsh-client-ui-permission-presets` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-plan` | `@deepseek-ai/dsh-client-ui-plan` | 宿主+前端 | 11 | 已移植 |  |
| `packages/client/ui-plugin-manager` | `@deepseek-ai/dsh-client-ui-plugin-manager` | 宿主+前端 | 86 | 已移植 | 260 |
| `packages/client/ui-plugin-market` | `@deepseek-ai/dsh-client-ui-plugin-market` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-plugin-recommendations` | `@deepseek-ai/dsh-client-ui-plugin-recommendations` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-primitives` | `@deepseek-ai/dsh-client-ui-primitives` | 前端 | 0 | 已移植 |  |
| `packages/client/ui-reference` | `@deepseek-ai/dsh-client-ui-reference` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-renderer` | `@deepseek-ai/dsh-client-ui-renderer` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-responsive` | `@deepseek-ai/dsh-client-ui-responsive` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-schedule` | `@deepseek-ai/dsh-client-ui-schedule` | 宿主+前端 | 7 | 已移植 |  |
| `packages/client/ui-secret-mask` | `@deepseek-ai/dsh-client-ui-secret-mask` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-session` | `@deepseek-ai/dsh-client-ui-session` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-session-panel` | `@deepseek-ai/dsh-client-ui-session-panel` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-session-status` | `@deepseek-ai/dsh-client-ui-session-status` | 宿主+前端 | 241 | 已移植 | 636 |
| `packages/client/ui-settings` | `@deepseek-ai/dsh-client-ui-settings` | 宿主+前端 | 44 | 已移植 | 74 |
| `packages/client/ui-settings-account` | `@deepseek-ai/dsh-client-ui-settings-account` | 宿主+前端 | 115 | 已移植 | 141 |
| `packages/client/ui-settings-agent-loop` | `@deepseek-ai/dsh-client-ui-settings-agent-loop` | 宿主+前端 | 10 | 已移植 |  |
| `packages/client/ui-settings-general` | `@deepseek-ai/dsh-client-ui-settings-general` | 宿主+前端 | 98 | 已移植 | 53 |
| `packages/client/ui-settings-models` | `@deepseek-ai/dsh-client-ui-settings-models` | 宿主+前端 | 39 | 已移植 | 64 |
| `packages/client/ui-settings-session-log` | `@deepseek-ai/dsh-client-ui-settings-session-log` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-settings-shell` | `@deepseek-ai/dsh-client-ui-settings-shell` | 宿主+前端 | 10 | 已移植 |  |
| `packages/client/ui-settings-subagent` | `@deepseek-ai/dsh-client-ui-settings-subagent` | 宿主+前端 | 11 | 已移植 |  |
| `packages/client/ui-settings-web-search` | `@deepseek-ai/dsh-client-ui-settings-web-search` | 宿主+前端 | 11 | 已移植 |  |
| `packages/client/ui-shortcuts` | `@deepseek-ai/dsh-client-ui-shortcuts` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-sidebar` | `@deepseek-ai/dsh-client-ui-sidebar` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-sidebar-browser` | `@deepseek-ai/dsh-client-ui-sidebar-browser` | 宿主+前端 | 31 | 已移植 |  |
| `packages/client/ui-sidebar-documentpreview` | `@deepseek-ai/dsh-client-ui-sidebar-documentpreview` | 宿主+前端 | 80 | 已移植 | 92 |
| `packages/client/ui-sidebar-files` | `@deepseek-ai/dsh-client-ui-sidebar-files` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-sidebar-right` | `@deepseek-ai/dsh-client-ui-sidebar-right` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-sidebar-terminal` | `@deepseek-ai/dsh-client-ui-sidebar-terminal` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-skill` | `@deepseek-ai/dsh-client-ui-skill` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-slots` | `@deepseek-ai/dsh-client-ui-slots` | 前端 | 0 | 已移植 |  |
| `packages/client/ui-subagent` | `@deepseek-ai/dsh-client-ui-subagent` | 宿主+前端 | 9 | 已移植 |  |
| `packages/client/ui-theme` | `@deepseek-ai/dsh-client-ui-theme` | 宿主+前端 | 307 | 已移植 | 405 |
| `packages/client/ui-tool` | `@deepseek-ai/dsh-client-ui-tool` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-trajectory` | `@deepseek-ai/dsh-client-ui-trajectory` | 宿主+前端 | 141 | 已移植 | 467 |
| `packages/client/ui-user-questions` | `@deepseek-ai/dsh-client-ui-user-questions` | 宿主+前端 | 11 | 已移植 |  |
| `packages/client/ui-workflow-run` | `@deepseek-ai/dsh-client-ui-workflow-run` | 宿主+前端 | 4 | 已移植 |  |
| `packages/client/ui-workspace` | `@deepseek-ai/dsh-client-ui-workspace` | 宿主+前端 | 27 | 已移植 | 51 |
| `packages/client/web` | `@deepseek-ai/dsh-client-web` | 宿主 | 905 | 不做 | 9 |

## packages/compaction

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/compaction/command-compact` | `@deepseek-ai/dsh-command-compact` | 宿主 | 109 | 已移植 | 156 |
| `packages/compaction/compaction` | `@deepseek-ai/dsh-compaction` | 宿主 | 505 | 已移植 | 563 |
| `packages/compaction/compaction-basic` | `@deepseek-ai/dsh-compaction-basic` | 宿主 | 1806 | 已移植 | 2208 |
| `packages/compaction/compaction-image-offload` | `@deepseek-ai/dsh-compaction-image-offload` | 宿主 | 197 | 已移植 | 313 |
| `packages/compaction/compaction-tool-result-pruner` | `@deepseek-ai/dsh-compaction-tool-result-pruner` | 宿主 | 303 | 已移植 | 400 |

## packages/computer-use

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/computer-use/computer-use` | `@deepseek-ai/dsh-computer-use` | 宿主 | 65 | 已移植 | 114 |

## packages/connector

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/connector/cli-account` | `@deepseek-ai/dsh-cli-account` | 宿主 | 886 | 已移植 | 1507 |
| `packages/connector/dingtalk` | `@deepseek-ai/dsh-dingtalk` | 宿主 | 1006 | 已移植 | 1748 |
| `packages/connector/feishu` | `@deepseek-ai/dsh-feishu` | 宿主 | 981 | 已移植 | 1323 |
| `packages/connector/linear` | `@deepseek-ai/dsh-linear` | 宿主 | 234 | 已移植 | 169 |
| `packages/connector/notion` | `@deepseek-ai/dsh-notion` | 宿主 | 232 | 已移植 | 169 |
| `packages/connector/tencent-docs` | `@deepseek-ai/dsh-tencent-docs` | 宿主 | 235 | 已移植 | 169 |
| `packages/connector/tencent-meeting` | `@deepseek-ai/dsh-tencent-meeting` | 宿主 | 663 | 已移植 | 897 |
| `packages/connector/upstream-skills` | `@deepseek-ai/dsh-upstream-skills` | 宿主 | 514 | 已移植 | 736 |
| `packages/connector/wecom` | `@deepseek-ai/dsh-wecom` | 宿主 | 609 | 已移植 | 823 |

## packages/context

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/context/agent-instructions` | `@deepseek-ai/dsh-agent-instructions` | 宿主 | 2114 | 已移植 | 2746 |
| `packages/context/file-reference` | `@deepseek-ai/dsh-file-reference` | 宿主 | 112 | 已移植 | 145 |
| `packages/context/file-reference-local` | `@deepseek-ai/dsh-file-reference-local` | 宿主 | 523 | 已移植 | 912 |
| `packages/context/harness-dev-context` | `@deepseek-ai/dsh-harness-dev-context` | 宿主 | 173 | 已移植 | 343 |
| `packages/context/session-reference` | `@deepseek-ai/dsh-session-reference` | 宿主 | 1012 | 已移植 | 1540 |
| `packages/context/time-context` | `@deepseek-ai/dsh-time-context` | 宿主 | 359 | 已移植 | 586 |
| `packages/context/tmux-context` | `@deepseek-ai/dsh-tmux-context` | 宿主 | 272 | 已移植 | 338 |

## packages/core

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/core/agent` | `@deepseek-ai/dsh-agent` | 宿主 | 1831 | 已移植 | 2110 |
| `packages/core/agent-default-model` | `@deepseek-ai/dsh-agent-default-model` | 宿主 | 98 | 已移植 | 167 |
| `packages/core/agent-loop` | `@deepseek-ai/dsh-agent-loop` | 宿主 | 2130 | 已移植 | 3482 |
| `packages/core/agent-tool-presentation` | `@deepseek-ai/dsh-agent-tool-presentation` | 宿主 | 54 | 已移植 | 88 |
| `packages/core/scope` | `@deepseek-ai/dsh-scope` | 宿主 | 471 | 已移植 | 681 |
| `packages/core/session` | `@deepseek-ai/dsh-session` | 宿主 | 3776 | 已移植 | 4429 |
| `packages/core/system-prompt` | `@deepseek-ai/dsh-system-prompt` | 宿主 | 1133 | 已移植 | 1541 |
| `packages/core/tool-registry-native` | `@deepseek-ai/dsh-tool-registry-native` | 宿主 | 20 | 已移植 | 46 |
| `packages/core/tool-registry-ptc` | `@deepseek-ai/dsh-tool-registry-ptc` | 宿主 | 1733 | 已移植 | 2554 |
| `packages/core/tools` | `@deepseek-ai/dsh-tools` | 宿主 | 4455 | 已移植 | 5668 |

## packages/credentials

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/credentials/authorization` | `@deepseek-ai/dsh-authorization` | 宿主 | 541 | 已移植 | 561 |
| `packages/credentials/credentials` | `@deepseek-ai/dsh-credentials` | 宿主 | 485 | 已移植 | 393 |
| `packages/credentials/credentials-local` | `@deepseek-ai/dsh-credentials-local` | 宿主 | 930 | 已移植 | 2417 |

## packages/deliverables

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/deliverables/deliverable-file-references` | `@deepseek-ai/dsh-deliverable-file-references` | 宿主 | 31 | 已移植 | 74 |
| `packages/deliverables/tool-present` | `@deepseek-ai/dsh-tool-present` | 宿主 | 127 | 已移植 | 271 |
| `packages/deliverables/workspace-changes` | `@deepseek-ai/dsh-workspace-changes` | 宿主 | 1320 | 已移植 | 2514 |

## packages/document

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/document/office-kit` | `@deepseek-ai/dsh-office-kit` | 宿主 | 1922 | 已移植 | 3551 |
| `packages/document/tool-document` | `@deepseek-ai/dsh-tool-document` | 宿主 | 791 | 已移植 | 1428 |

## packages/experimental

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/experimental/api-speech-to-text` | `@deepseek-ai/dsh-experimental-api-speech-to-text` | 宿主 | 137 | 已移植 | 292 |
| `packages/experimental/auto-review` | `@deepseek-ai/dsh-experimental-auto-review` | 宿主 | 876 | 已移植 | 1242 |
| `packages/experimental/badge-skill-bundle` | `@deepseek-ai/dsh-experimental-badge-skill-bundle` | 宿主 | 2 | 已移植 | 41 |
| `packages/experimental/browser-use-chrome-devtools-mcp` | `@deepseek-ai/dsh-experimental-browser-use-chrome-devtools-mcp` | 宿主 | 43 | 已移植 | 120 |
| `packages/experimental/browser-use-playwright-mcp` | `@deepseek-ai/dsh-experimental-browser-use-playwright-mcp` | 宿主 | 51 | 已移植 | 146 |
| `packages/experimental/browser-use-runtime` | `@deepseek-ai/dsh-experimental-browser-use-runtime` | 宿主 | 502 | 已移植 | 1136 |
| `packages/experimental/browser-use-stagehand-native` | `@deepseek-ai/dsh-experimental-browser-use-stagehand-native` | 宿主 | 738 | 已移植 | 2879 |
| `packages/experimental/claude-code-mods` | `@deepseek-ai/dsh-experimental-claude-code-mods` | 宿主 | 3818 | 不做 |  |
| `packages/experimental/client-ui-claude-code-mods` | `@deepseek-ai/dsh-experimental-client-ui-claude-code-mods` | 宿主+前端 | 4 | 不做 |  |
| `packages/experimental/client-ui-connectors` | `@deepseek-ai/dsh-client-ui-connectors` | 宿主+前端 | 932 | 已移植 | 1937 |
| `packages/experimental/client-ui-cot-translation` | `@deepseek-ai/dsh-experimental-client-ui-cot-translation` | 宿主+前端 | 141 | 已移植 | 420 |
| `packages/experimental/client-ui-forge` | `@deepseek-ai/dsh-experimental-client-ui-forge` | 宿主+前端 | 7230 | 已移植 | 10752 |
| `packages/experimental/client-ui-office-frame-forwarding` | `@deepseek-ai/dsh-client-ui-office-frame-forwarding` | 宿主+前端 | 1131 | 已移植 | 2458 |
| `packages/experimental/client-ui-read-aloud` | `@deepseek-ai/dsh-client-ui-read-aloud` | 宿主+前端 | 3 | 已移植 | 17 |
| `packages/experimental/client-ui-sidechat` | `@deepseek-ai/dsh-client-ui-sidechat` | 宿主+前端 | 4 | 不做 |  |
| `packages/experimental/client-ui-stats` | `@deepseek-ai/dsh-experimental-client-ui-stats` | 宿主+前端 | 4 | 已移植 | 18 |
| `packages/experimental/client-ui-voice-input` | `@deepseek-ai/dsh-experimental-client-ui-voice-input` | 宿主+前端 | 3 | 已移植 | 44 |
| `packages/experimental/computer-use-cua-driver-mcp` | `@deepseek-ai/dsh-experimental-computer-use-cua-driver-mcp` | 宿主 | 72 | 已移植 | 228 |
| `packages/experimental/computer-use-cua-driver-native` | `@deepseek-ai/dsh-experimental-computer-use-cua-driver-native` | 宿主 | 183 | 已移植 | 2147 |
| `packages/experimental/cot-translation-bundle` | `@deepseek-ai/dsh-experimental-cot-translation-bundle` | 宿主 | 2 | 已移植 | 30 |
| `packages/experimental/cua` | `@deepseek-ai/dsh-cua` | 宿主+前端 | 3630 | 已移植 | 7952 |
| `packages/experimental/cua-bundle` | `@deepseek-ai/dsh-cua-bundle` | 宿主 | 2 | 已移植 | 45 |
| `packages/experimental/cua-macos` | `@deepseek-ai/dsh-cua-macos` | 宿主 | 763 | 已移植 | 1809 |
| `packages/experimental/cua-mcp` | `@deepseek-ai/dsh-cua-mcp` | 宿主 | 586 | 已移植 | 2537 |
| `packages/experimental/cua-windows` | `@deepseek-ai/dsh-cua-windows` | 宿主 | 774 | 已移植 | 2230 |
| `packages/experimental/deepseek-chat-import` | `@deepseek-ai/dsh-deepseek-chat-import` | 宿主+前端 | 1959 | 已移植 | 3073 |
| `packages/experimental/environment` | `@deepseek-ai/dsh-environment` | 宿主 | 2145 | 已移植 | 4506 |
| `packages/experimental/environment-local` | `@deepseek-ai/dsh-environment-local` | 宿主 | 91 | 已移植 | 259 |
| `packages/experimental/environment-ssh` | `@deepseek-ai/dsh-environment-ssh` | 宿主 | 670 | 已移植 | 1403 |
| `packages/experimental/environment-ssh-config` | `@deepseek-ai/dsh-environment-ssh-config` | 宿主 | 379 | 已移植 | 957 |
| `packages/experimental/forge` | `@deepseek-ai/dsh-experimental-forge` | 宿主 | 2160 | 已移植 | 3062 |
| `packages/experimental/forge-bundle` | `@deepseek-ai/dsh-experimental-forge-bundle` | 宿主 | 2 | 已移植 | 47 |
| `packages/experimental/forge-github` | `@deepseek-ai/dsh-experimental-forge-github` | 宿主 | 3574 | 已移植 | 7899 |
| `packages/experimental/forge-gitlab` | `@deepseek-ai/dsh-forge-gitlab` | 宿主 | 3853 | 已移植 | 8947 |
| `packages/experimental/forge-session` | `@deepseek-ai/dsh-experimental-forge-session` | 宿主 | 1354 | 已移植 | 2533 |
| `packages/experimental/frame-forwarding` | `@deepseek-ai/dsh-frame-forwarding` | 宿主+前端 | 1186 | 已移植 | 2256 |
| `packages/experimental/hook-protocol` | `@deepseek-ai/dsh-hook-protocol` | 宿主 | 759 | 已移植 | 943 |
| `packages/experimental/hooks-claude-code` | `@deepseek-ai/dsh-hooks-claude-code` | 宿主 | 492 | 已移植 | 1016 |
| `packages/experimental/hooks-codex` | `@deepseek-ai/dsh-hooks-codex` | 宿主 | 418 | 已移植 | 863 |
| `packages/experimental/im` | `@deepseek-ai/dsh-im` | 宿主 | 6876 | 不做 |  |
| `packages/experimental/im-bundle` | `@deepseek-ai/dsh-im-bundle` | 宿主 | 2 | 不做 |  |
| `packages/experimental/im-session-commands` | `@deepseek-ai/dsh-im-session-commands` | 宿主 | 600 | 不做 |  |
| `packages/experimental/inspector` | `@deepseek-ai/dsh-experimental-inspector` | 宿主+前端 | 12811 | 已移植 | 17571 |
| `packages/experimental/inspector-profile` | `@deepseek-ai/dsh-experimental-inspector-profile` | 宿主 | 3 | 已移植 | 71 |
| `packages/experimental/liveshare` | `@deepseek-ai/dsh-experimental-liveshare` | 宿主+前端 | 13659 | 已移植 | 14466 |
| `packages/experimental/liveshare-protocol` | `@deepseek-ai/dsh-experimental-liveshare-protocol` | 宿主 | 1173 | 已移植 | 1280 |
| `packages/experimental/llm-mock` | `@deepseek-ai/dsh-llm-mock` | 宿主 | 56 | 已移植 | 128 |
| `packages/experimental/office-frame-forwarding-bundle` | `@deepseek-ai/dsh-office-frame-forwarding-bundle` | 宿主 | 2 | 已移植 | 37 |
| `packages/experimental/plugin-market-bundle` | `@deepseek-ai/dsh-experimental-plugin-market-bundle` | 宿主 | 2 | 已移植 | 69 |
| `packages/experimental/ralph-bundle` | `@deepseek-ai/dsh-experimental-ralph-bundle` | 宿主 | 2 | 已移植 | 81 |
| `packages/experimental/read-aloud` | `@deepseek-ai/dsh-read-aloud` | 宿主 | 622 | 已移植 | 2251 |
| `packages/experimental/read-aloud-bundle` | `@deepseek-ai/dsh-read-aloud-bundle` | 宿主 | 2 | 已移植 | 35 |
| `packages/experimental/sandbox-policy-git` | `@deepseek-ai/dsh-sandbox-policy-git` | 宿主 | 221 | 已移植 | 656 |
| `packages/experimental/session-inspector` | `@deepseek-ai/dsh-experimental-session-inspector` | 宿主+前端 | 4 | 已移植 | 18 |
| `packages/experimental/session-search` | `@deepseek-ai/dsh-experimental-session-search` | 宿主 | 2 | 已移植 | 83 |
| `packages/experimental/session-title-all-prompts-llm` | `@deepseek-ai/dsh-session-title-all-prompts-llm` | 宿主 | 175 | 已移植 | 294 |
| `packages/experimental/session-titles-bundle` | `@deepseek-ai/dsh-experimental-session-titles-bundle` | 宿主 | 2 | 已移植 | 88 |
| `packages/experimental/skill-badge` | `@deepseek-ai/dsh-skill-badge` | 宿主 | 60 | 已移植 | 139 |
| `packages/experimental/speech-to-text` | `@deepseek-ai/dsh-experimental-speech-to-text` | 宿主 | 468 | 已移植 | 931 |
| `packages/experimental/speech-to-text-deepseek` | `@deepseek-ai/dsh-speech-to-text-deepseek` | 宿主 | 372 | 已移植 | 667 |
| `packages/experimental/speech-to-text-sensevoice` | `@deepseek-ai/dsh-experimental-speech-to-text-sensevoice` | 宿主 | 922 | 已移植 | 1918 |
| `packages/experimental/subagent-oar` | `@deepseek-ai/dsh-experimental-subagent-oar` | 宿主 | 456 | 不做 |  |
| `packages/experimental/terminal-bundle` | `@deepseek-ai/dsh-experimental-terminal-bundle` | 宿主 | 2 | 已移植 | 61 |
| `packages/experimental/terminal-panel` | `@deepseek-ai/dsh-terminal-panel` | 宿主 | 755 | 已移植 | 1230 |
| `packages/experimental/text-to-speech` | `@deepseek-ai/dsh-text-to-speech` | 宿主 | 337 | 已移植 | 761 |
| `packages/experimental/text-to-speech-deepseek` | `@deepseek-ai/dsh-text-to-speech-deepseek` | 宿主 | 337 | 已移植 | 769 |
| `packages/experimental/timeline` | `@deepseek-ai/dsh-timeline` | 宿主+前端 | 4706 | 已移植 | 8127 |
| `packages/experimental/tool-ralph` | `@deepseek-ai/dsh-tool-ralph` | 宿主 | 525 | 已移植 | 829 |
| `packages/experimental/tool-session-query` | `@deepseek-ai/dsh-tool-session-query` | 宿主 | 1414 | 已移植 | 1786 |
| `packages/experimental/tool-subagent-oar` | `@deepseek-ai/dsh-experimental-tool-subagent-oar` | 宿主 | 103 | 不做 |  |
| `packages/experimental/tool-terminal` | `@deepseek-ai/dsh-tool-terminal` | 宿主 | 623 | 已移植 | 973 |
| `packages/experimental/tool-worktree` | `@deepseek-ai/dsh-experimental-tool-worktree` | 宿主 | 86 | 已移植 | 232 |
| `packages/experimental/translator` | `@deepseek-ai/dsh-experimental-translator` | 宿主 | 825 | 已移植 | 2052 |
| `packages/experimental/voice-input-bundle` | `@deepseek-ai/dsh-experimental-voice-input-bundle` | 宿主 | 2 | 已移植 | 48 |
| `packages/experimental/webhook` | `@deepseek-ai/dsh-webhook` | 宿主 | 457 | 已移植 | 1038 |
| `packages/experimental/webhook-github` | `@deepseek-ai/dsh-webhook-github` | 宿主 | 286 | 已移植 | 562 |
| `packages/experimental/webworker-packer` | `@deepseek-ai/dsh-experimental-webworker-packer` | 宿主 | 1452 | 不做 |  |
| `packages/experimental/webworker-runtime` | `@deepseek-ai/dsh-experimental-webworker-runtime` | 宿主 | 13659 | 不做 |  |
| `packages/experimental/worktree` | `@deepseek-ai/dsh-experimental-worktree` | 宿主 | 1445 | 已移植 | 2495 |

## packages/extensions

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/extensions/cordis-client-runner` | `@deepseek-ai/dsh-cordis-client-runner` | 宿主+前端 | 9 | 已移植 |  |
| `packages/extensions/cordis-host-runner` | `@deepseek-ai/dsh-cordis-host-runner` | 宿主 | 16990 | 已移植 | 1620 |
| `packages/extensions/creation-recommendations` | `@deepseek-ai/dsh-creation-recommendations` | 宿主 | 543 | 已移植 | 1612 |
| `packages/extensions/plugin-recommendations` | `@deepseek-ai/dsh-plugin-recommendations` | 宿主 | 453 | 已移植 | 955 |
| `packages/extensions/tool-cordis` | `@deepseek-ai/dsh-tool-cordis` | 宿主 | 72 | 已移植 | 188 |
| `packages/extensions/ui-cordis` | `@deepseek-ai/dsh-client-ui-cordis` | 宿主+前端 | 9 | 已移植 |  |

## packages/feedback

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/feedback/command-feedback` | `@deepseek-ai/dsh-command-feedback` | 宿主 | 197 | 已移植 | 255 |
| `packages/feedback/message-feedback` | `@deepseek-ai/dsh-message-feedback` | 宿主 | 490 | 已移植 | 869 |

## packages/fs

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/fs/fs` | `@deepseek-ai/dsh-fs` | 宿主 | 685 | 已移植 | 515 |
| `packages/fs/fs-local` | `@deepseek-ai/dsh-fs-local` | 宿主 | 1424 | 已移植 | 2356 |
| `packages/fs/fs-observation-policy` | `@deepseek-ai/dsh-fs-observation-policy` | 宿主 | 170 | 已移植 | 229 |
| `packages/fs/fs-patch` | `@deepseek-ai/dsh-fs-patch` | 宿主 | 350 | 已移植 | 520 |
| `packages/fs/fs-sandbox` | `@deepseek-ai/dsh-fs-sandbox` | 宿主 | 278 | 已移植 | 316 |
| `packages/fs/tool-fs` | `@deepseek-ai/dsh-tool-fs` | 宿主 | 2462 | 已移植 | 3364 |
| `packages/fs/tool-fs-search` | `@deepseek-ai/dsh-tool-fs-search` | 宿主 | 1531 | 已移植 | 1518 |
| `packages/fs/tool-str-replace-editor` | `@deepseek-ai/dsh-tool-str-replace-editor` | 宿主 | 537 | 已移植 | 672 |

## packages/goal

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/goal/command-goal` | `@deepseek-ai/dsh-command-goal` | 宿主 | 200 | 已移植 | 270 |
| `packages/goal/goal` | `@deepseek-ai/dsh-goal` | 宿主 | 1309 | 已移植 | 1488 |
| `packages/goal/goal-round-driver` | `@deepseek-ai/dsh-goal-round-driver` | 宿主 | 510 | 已移植 | 911 |
| `packages/goal/tool-goal` | `@deepseek-ai/dsh-tool-goal` | 宿主 | 483 | 已移植 | 670 |

## packages/guard

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/guard/repeat-tool-reminder` | `@deepseek-ai/dsh-repeat-tool-reminder` | 宿主 | 245 | 已移植 | 373 |
| `packages/guard/timeout-policy` | `@deepseek-ai/dsh-tool-call-timeout-policy` | 宿主 | 81 | 已移植 | 106 |

## packages/host

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/host/authentication-desktop` | `@deepseek-ai/dsh-host-authentication-desktop` | 宿主 | 42 | 已移植 | 131 |
| `packages/host/authentication-token` | `@deepseek-ai/dsh-host-authentication-token` | 宿主 | 629 | 已移植 | 1201 |
| `packages/host/directory-picker` | `@deepseek-ai/dsh-host-directory-picker` | 宿主 | 154 | 已移植 | 159 |
| `packages/host/directory-picker-auto` | `@deepseek-ai/dsh-host-directory-picker-auto` | 宿主 | 217 | 已移植 | 287 |
| `packages/host/directory-picker-browse` | `@deepseek-ai/dsh-host-directory-picker-browse` | 宿主 | 324 | 已移植 | 537 |
| `packages/host/directory-picker-native` | `@deepseek-ai/dsh-host-directory-picker-native` | 宿主 | 781 | 已移植 | 628 |
| `packages/host/frontend-static` | `@deepseek-ai/dsh-host-frontend-static` | 宿主 | 153 | 已移植 | 323 |
| `packages/host/open-in-app` | `@deepseek-ai/dsh-host-open-in-app` | 宿主 | 1663 | 已移植 | 1858 |
| `packages/host/plugin-inventory` | `@deepseek-ai/dsh-host-plugin-inventory` | 宿主 | 198 | 已移植 | 383 |
| `packages/host/product-telemetry-otel` | `@deepseek-ai/dsh-host-product-telemetry-otel` | 宿主 | 121 | 已移植 | 290 |
| `packages/host/webserver` | `@deepseek-ai/dsh-host-webserver` | 宿主 | 991 | 已移植 | 2105 |

## packages/identity

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/identity/anonymous-user-id` | `@deepseek-ai/dsh-anonymous-user-id` | 宿主 | 100 | 已移植 | 133 |

## packages/interaction

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/interaction/action-cards` | `@deepseek-ai/dsh-action-cards` | 宿主 | 638 | 已移植 | 1169 |
| `packages/interaction/commands` | `@deepseek-ai/dsh-commands` | 宿主 | 734 | 已移植 | 896 |
| `packages/interaction/permission-presets` | `@deepseek-ai/dsh-permission-presets` | 宿主 | 641 | 已移植 | 974 |
| `packages/interaction/tool-ask-user` | `@deepseek-ai/dsh-tool-ask-user` | 宿主 | 332 | 已移植 | 416 |
| `packages/interaction/user-approval` | `@deepseek-ai/dsh-user-approval` | 宿主 | 430 | 已移植 | 464 |
| `packages/interaction/user-questions` | `@deepseek-ai/dsh-user-questions` | 宿主 | 985 | 已移植 | 1640 |

## packages/jobs

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/jobs/jobs` | `@deepseek-ai/dsh-jobs` | 宿主 | 722 | 已移植 | 559 |
| `packages/jobs/jobs-local` | `@deepseek-ai/dsh-jobs-local` | 宿主 | 1055 | 已移植 | 1486 |
| `packages/jobs/tool-jobs` | `@deepseek-ai/dsh-tool-jobs` | 宿主 | 699 | 已移植 | 1196 |

## packages/llm

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/llm/deepseek-llm-api-extensions` | `@deepseek-ai/dsh-deepseek-llm-api-extensions` | 宿主 | 308 | 已移植 | 661 |
| `packages/llm/llm` | `@deepseek-ai/dsh-llm` | 宿主 | 4273 | 已移植 | 4865 |
| `packages/llm/llm-deepseek` | `@deepseek-ai/dsh-llm-deepseek` | 宿主 | 3861 | 已移植 | 6751 |
| `packages/llm/llm-deepseek-account` | `@deepseek-ai/dsh-llm-deepseek-account` | 宿主 | 272 | 已移植 | 632 |
| `packages/llm/llm-deepseek-api-key` | `@deepseek-ai/dsh-llm-deepseek-api-key` | 宿主 | 198 | 已移植 | 449 |
| `packages/llm/llm-pi-ai` | `@deepseek-ai/dsh-llm-pi-ai` | 宿主 | 5052 | 已移植 | 19390 |
| `packages/llm/llm-retry` | `@deepseek-ai/dsh-llm-retry` | 宿主 | 319 | 已移植 | 434 |
| `packages/llm/plugin-package-inventory-deepseek` | `@deepseek-ai/dsh-plugin-package-inventory-deepseek` | 宿主 | 233 | 已移植 | 623 |
| `packages/llm/token-meter` | `@deepseek-ai/dsh-token-meter` | 宿主 | 1627 | 已移植 | 2686 |

## packages/lsp

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/lsp/lsp` | `@deepseek-ai/dsh-lsp` | 宿主 | 320 | 已移植 | 370 |
| `packages/lsp/lsp-stdio` | `@deepseek-ai/dsh-lsp-stdio` | 宿主 | 1757 | 已移植 | 2400 |
| `packages/lsp/tool-lsp` | `@deepseek-ai/dsh-tool-lsp` | 宿主 | 439 | 已移植 | 1064 |

## packages/mcp

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/mcp/mcp-account` | `@deepseek-ai/dsh-mcp-account` | 宿主 | 559 | 已移植 | 716 |
| `packages/mcp/mcp-client` | `@deepseek-ai/dsh-mcp-client` | 宿主 | 3630 | 已移植 | 7688 |
| `packages/mcp/mcp-manager` | `@deepseek-ai/dsh-mcp-manager` | 宿主 | 854 | 已移植 | 1900 |
| `packages/mcp/mcp-resources` | `@deepseek-ai/dsh-mcp-resources` | 宿主 | 224 | 已移植 | 511 |

## packages/plan

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/plan/plan-mode` | `@deepseek-ai/dsh-plan-mode` | 宿主 | 617 | 已移植 | 919 |

## packages/preset

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/preset/agent-preset` | `@deepseek-ai/dsh-agent-preset` | 宿主 | 30 | 已移植 | 411 |
| `packages/preset/agent-preset-registry` | `@deepseek-ai/dsh-agent-preset-registry` | 宿主 | 1096 | 已移植 | 2080 |
| `packages/preset/agent-preset/skills/dsh-doc/templates/decoration` | `@local/my-decoration` | 前端 | 0 | 不做 |  |
| `packages/preset/agent-preset/skills/dsh-doc/templates/mcp` | `@local/demo-mcp` |  | 0 | 不做 |  |
| `packages/preset/persona` | `@deepseek-ai/dsh-persona` | 宿主 | 67 | 已移植 | 122 |

## packages/ptc-runtime

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/ptc-runtime/ptc-runtime` | `@deepseek-ai/dsh-ptc-runtime` | 宿主 | 391 | 已移植 | 365 |
| `packages/ptc-runtime/ptc-runtime-node` | `@deepseek-ai/dsh-ptc-runtime-node` | 宿主 | 4129 | 已移植 | 4211 |

## packages/sandbox

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/sandbox/sandbox` | `@deepseek-ai/dsh-sandbox` | 宿主 | 760 | 已移植 | 904 |
| `packages/sandbox/sandbox-local` | `@deepseek-ai/dsh-sandbox-local` | 宿主 | 686 | 已移植 | 1258 |
| `packages/sandbox/sandbox-policy` | `@deepseek-ai/dsh-sandbox-policy` | 宿主 | 336 | 已移植 | 462 |
| `packages/sandbox/sandbox-windows-acl` | `@deepseek-ai/dsh-sandbox-windows-acl` | 宿主 | 2194 | 已移植 | 2674 |

## packages/schedule

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/schedule/schedule` | `@deepseek-ai/dsh-schedule` | 宿主 | 3791 | 已移植 | 6132 |
| `packages/schedule/tool-schedule` | `@deepseek-ai/dsh-tool-schedule` | 宿主 | 492 | 已移植 | 762 |

## packages/sdk

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/sdk/client` | `@deepseek-ai/dsh-sdk-client` | 宿主 | 1438 | 已移植 | 2117 |
| `packages/sdk/protocol` | `@deepseek-ai/dsh-sdk-protocol` | 宿主 | 577 | 已移植 | 1092 |
| `packages/sdk/server` | `@deepseek-ai/dsh-sdk-jsonrpc-server` | 宿主 | 1299 | 已移植 | 3048 |

## packages/session

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/session/message-quotes` | `@deepseek-ai/dsh-message-quotes` | 宿主+前端 | 4 | 已移植 | 33 |
| `packages/session/session-checkpoint-policy` | `@deepseek-ai/dsh-session-checkpoint-policy` | 宿主 | 83 | 已移植 | 168 |
| `packages/session/session-format` | `@deepseek-ai/dsh-session-format` | 宿主 | 945 | 已移植 | 2033 |
| `packages/session/session-format-catalog` | `@deepseek-ai/dsh-session-format-catalog` | 宿主 | 150 | 已移植 | 235 |
| `packages/session/session-format-v0-to-v1` | `@deepseek-ai/dsh-session-format-v0-to-v1` | 宿主 | 2879 | 已移植 | 3291 |
| `packages/session/session-format-v1-to-v2` | `@deepseek-ai/dsh-session-format-v1-to-v2` | 宿主 | 1256 | 已移植 | 2003 |
| `packages/session/session-format-v2-to-v3` | `@deepseek-ai/dsh-session-format-v2-to-v3` | 宿主 | 815 | 已移植 | 1217 |
| `packages/session/session-format-v3-to-v4` | `@deepseek-ai/dsh-session-format-v3-to-v4` | 宿主 | 1717 | 已移植 | 3137 |
| `packages/session/session-log-deepseek` | `@deepseek-ai/dsh-session-log-deepseek` | 宿主 | 417 | 已移植 | 660 |
| `packages/session/session-persistence` | `@deepseek-ai/dsh-session-persistence` | 宿主 | 659 | 已移植 | 488 |
| `packages/session/session-persistence-jsonl` | `@deepseek-ai/dsh-session-persistence-jsonl` | 宿主 | 5218 | 已移植 | 5138 |
| `packages/session/session-persistence-sqlite` | `@deepseek-ai/dsh-session-persistence-sqlite` | 宿主 | 3788 | 已移植 | 6143 |
| `packages/session/session-projection` | `@deepseek-ai/dsh-session-projection` | 宿主 | 1031 | 已移植 | 1120 |
| `packages/session/session-projection-cache` | `@deepseek-ai/dsh-session-projection-cache` | 宿主 | 579 | 已移植 | 625 |
| `packages/session/session-stats` | `@deepseek-ai/dsh-session-stats` | 宿主 | 299 | 已移植 | 318 |
| `packages/session/session-telemetry` | `@deepseek-ai/dsh-session-telemetry` | 宿主 | 479 | 已移植 | 645 |
| `packages/session/session-telemetry-otel` | `@deepseek-ai/dsh-session-telemetry-otel` | 宿主 | 661 | 已移植 | 916 |
| `packages/session/session-title` | `@deepseek-ai/dsh-session-title` | 宿主 | 1025 | 已移植 | 1334 |
| `packages/session/session-title-first-prompt-llm` | `@deepseek-ai/dsh-session-title-first-prompt-llm` | 宿主 | 166 | 已移植 | 271 |
| `packages/session/session-title-llm` | `@deepseek-ai/dsh-session-title-llm` | 宿主 | 291 | 已移植 | 335 |
| `packages/session/session-turn-outline` | `@deepseek-ai/dsh-session-turn-outline` | 宿主 | 229 | 已移植 | 270 |
| `packages/session/tool-session-control` | `@deepseek-ai/dsh-tool-session-control` | 宿主 | 130 | 已移植 | 291 |
| `packages/session/working-directory` | `@deepseek-ai/dsh-working-directory` | 宿主 | 319 | 已移植 | 615 |

## packages/session-query

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/session-query/session-log-export` | `@deepseek-ai/dsh-session-log-export` | 宿主+前端 | 1326 | 已移植 | 1571 |
| `packages/session-query/session-query` | `@deepseek-ai/dsh-session-query` | 宿主 | 2285 | 已移植 | 2578 |
| `packages/session-query/session-query-sqlite` | `@deepseek-ai/dsh-session-query-sqlite` | 宿主 | 1782 | 已移植 | 2198 |
| `packages/session-query/tool-session-list` | `@deepseek-ai/dsh-tool-session-list` | 宿主 | 223 | 已移植 | 483 |

## packages/settings

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/settings/settings` | `@deepseek-ai/dsh-settings` | 宿主 | 704 | 已移植 | 1570 |

## packages/shared-texture

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/shared-texture/shared-texture` | `@deepseek-ai/dsh-shared-texture` | 宿主+前端 | 146 | 已移植 | 132 |

## packages/shell

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/shell/bash-local` | `@deepseek-ai/dsh-bash-local` | 宿主 | 404 | 已移植 | 676 |
| `packages/shell/bash-sandbox` | `@deepseek-ai/dsh-bash-sandbox` | 宿主 | 206 | 已移植 | 428 |
| `packages/shell/pwsh-local` | `@deepseek-ai/dsh-pwsh-local` | 宿主 | 528 | 已移植 | 246 |
| `packages/shell/pwsh-sandbox` | `@deepseek-ai/dsh-pwsh-sandbox` | 宿主 | 320 | 已移植 | 151 |
| `packages/shell/shell` | `@deepseek-ai/dsh-shell` | 宿主 | 377 | 已移植 | 242 |
| `packages/shell/shell-env` | `@deepseek-ai/dsh-shell-env` | 宿主 | 255 | 已移植 | 358 |
| `packages/shell/tool-bash` | `@deepseek-ai/dsh-tool-bash` | 宿主 | 872 | 已移植 | 1395 |
| `packages/shell/tool-bash-persistent` | `@deepseek-ai/dsh-tool-bash-persistent` | 宿主 | 488 | 已移植 | 812 |
| `packages/shell/tool-pwsh` | `@deepseek-ai/dsh-tool-pwsh` | 宿主 | 946 | 已移植 | 1117 |
| `packages/shell/tool-pwsh-persistent` | `@deepseek-ai/dsh-tool-pwsh-persistent` | 宿主 | 500 | 已移植 | 812 |

## packages/skill

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/skill/skill` | `@deepseek-ai/dsh-skill` | 宿主 | 902 | 已移植 | 1033 |
| `packages/skill/skill-filesystem` | `@deepseek-ai/dsh-skill-filesystem` | 宿主 | 1064 | 已移植 | 1513 |
| `packages/skill/skill-office` | `@deepseek-ai/dsh-skill-office` | 宿主 | 139 | 已移植 | 296 |
| `packages/skill/tool-skill` | `@deepseek-ai/dsh-tool-skill` | 宿主 | 453 | 已移植 | 750 |
| `packages/skill/tool-workspace-dependencies` | `@deepseek-ai/dsh-tool-workspace-dependencies` | 宿主 | 388 | 已移植 | 944 |

## packages/spill

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/spill/spill` | `@deepseek-ai/dsh-spill` | 宿主 | 138 | 已移植 | 93 |
| `packages/spill/spill-local` | `@deepseek-ai/dsh-spill-local` | 宿主 | 727 | 已移植 | 703 |
| `packages/spill/spill-policy` | `@deepseek-ai/dsh-spill-policy` | 宿主 | 346 | 已移植 | 754 |

## packages/ssh

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/ssh/fs-ssh` | `@deepseek-ai/dsh-fs-ssh` | 宿主 | 136 | 已移植 | 722 |
| `packages/ssh/sandbox-ssh` | `@deepseek-ai/dsh-sandbox-ssh` | 宿主 | 33 | 已移植 | 207 |
| `packages/ssh/ssh` | `@deepseek-ai/dsh-ssh` | 宿主 | 1527 | 已移植 | 4991 |
| `packages/ssh/ssh-helper-runtime` | `@deepseek-ai/dsh-ssh-helper-runtime` | 宿主 | 39 | 已移植 | 58 |
| `packages/ssh/subprocess-ssh` | `@deepseek-ai/dsh-subprocess-ssh` | 宿主 | 345 | 已移植 | 1327 |

## packages/storage

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/storage/storage` | `@deepseek-ai/dsh-storage` | 宿主 | 364 | 已移植 | 739 |
| `packages/storage/storage-domain` | `@deepseek-ai/dsh-storage-domain` | 宿主 | 910 | 已移植 | 981 |
| `packages/storage/storage-json` | `@deepseek-ai/dsh-storage-json` | 宿主 | 844 | 已移植 | 1164 |
| `packages/storage/storage-sqlite` | `@deepseek-ai/dsh-storage-sqlite` | 宿主 | 516 | 已移植 | 748 |

## packages/subagent

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/subagent/subagent` | `@deepseek-ai/dsh-subagent` | 宿主 | 5539 | 已移植 | 7598 |
| `packages/subagent/subagent-acp` | `@deepseek-ai/dsh-subagent-acp` | 宿主 | 747 | 已移植 | 927 |
| `packages/subagent/subagent-claude-code` | `@deepseek-ai/dsh-subagent-claude-code` | 宿主 | 893 | 已移植 | 950 |
| `packages/subagent/subagent-codex` | `@deepseek-ai/dsh-subagent-codex` | 宿主 | 1277 | 已移植 | 1772 |
| `packages/subagent/subagent-dsh-sdk` | `@deepseek-ai/dsh-subagent-dsh-sdk` | 宿主 | 561 | 已移植 | 791 |
| `packages/subagent/subagent-fork-in-process` | `@deepseek-ai/dsh-subagent-fork-in-process` | 宿主 | 83 | 已移植 | 138 |
| `packages/subagent/subagent-spawn-in-process` | `@deepseek-ai/dsh-subagent-spawn-in-process` | 宿主 | 59 | 已移植 | 105 |
| `packages/subagent/tool-subagent` | `@deepseek-ai/dsh-tool-subagent` | 宿主 | 910 | 已移植 | 1373 |
| `packages/subagent/tool-subagent-control` | `@deepseek-ai/dsh-tool-subagent-control` | 宿主 | 388 | 已移植 | 759 |

## packages/subprocess

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/subprocess/subprocess` | `@deepseek-ai/dsh-subprocess` | 宿主 | 576 | 已移植 | 612 |
| `packages/subprocess/subprocess-local` | `@deepseek-ai/dsh-subprocess-local` | 宿主 | 5139 | 已移植 | 6700 |
| `packages/subprocess/win32-process` | `@deepseek-ai/dsh-win32-process` | 宿主 | 1195 | 已移植 | 803 |

## packages/team

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/team/agent-team` | `@deepseek-ai/dsh-agent-team` | 宿主 | 1115 | 已移植 | 2021 |
| `packages/team/tool-agent-team` | `@deepseek-ai/dsh-tool-agent-team` | 宿主 | 258 | 已移植 | 607 |

## packages/telemetry

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/telemetry/otel` | `@deepseek-ai/dsh-otel` | 宿主 | 553 | 已移植 | 1696 |

## packages/terminal

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/terminal/terminal` | `@deepseek-ai/dsh-terminal` | 宿主 | 694 | 已移植 | 953 |
| `packages/terminal/terminal-bash` | `@deepseek-ai/dsh-terminal-bash` | 宿主 | 1369 | 已移植 | 2831 |

## packages/test-support

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/test-support/agent-loop-testkit` | `@deepseek-ai/dsh-agent-loop-testkit` | 宿主 | 211 | 已移植 | 798 |
| `packages/test-support/client-runtime` | `@deepseek-ai/dsh-client-test-runtime` | 宿主 | 3303 | 不做 |  |
| `packages/test-support/llm-mock-server` | `@deepseek-ai/dsh-llm-mock-server` | 宿主 | 1018 | 已移植 | 1587 |
| `packages/test-support/llm-replay` | `@deepseek-ai/dsh-llm-replay` | 宿主 | 1212 | 已移植 | 2025 |
| `packages/test-support/loader-smoke` | `@deepseek-ai/dsh-loader-smoke` | 宿主 | 375 | 已移植 | 425 |
| `packages/test-support/remote-mock` | `@deepseek-ai/dsh-remote-mock` | 宿主 | 929 | 已移植 | 839 |
| `packages/test-support/session-snapshot` | `@deepseek-ai/dsh-session-snapshot` | 宿主 | 4825 | 已移植 | 2754 |
| `packages/test-support/tool-testkit` | `@deepseek-ai/dsh-tool-testkit` | 宿主 | 141 | 已移植 | 248 |

## packages/todo

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/todo/tool-todo` | `@deepseek-ai/dsh-tool-todo` | 宿主 | 493 | 已移植 | 655 |

## packages/typert

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/typert/generator` | `@deepseek-ai/dsh-typert-generator` | 宿主 | 7602 | 不做 |  |
| `packages/typert/loader` | `@deepseek-ai/dsh-typert-loader` | 宿主 | 507 | 已移植 | 635 |
| `packages/typert/protocol` | `@deepseek-ai/dsh-typert-protocol` | 宿主 | 1805 | 已移植 | 738 |
| `packages/typert/registry` | `@deepseek-ai/dsh-typert-registry` | 宿主+前端 | 962 | 已移植 | 1393 |

## packages/util

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/util/atomic-write` | `@deepseek-ai/dsh-atomic-write` | 宿主 | 293 | 已移植 | 530 |
| `packages/util/brand` | `@deepseek-ai/dsh-brand` | 宿主 | 39 | 已移植 | 36 |
| `packages/util/chunked-list` | `@deepseek-ai/dsh-chunked-list` | 宿主 | 58 | 已移植 | 119 |
| `packages/util/code-language` | `@deepseek-ai/dsh-util-code-language` | 宿主 | 233 | 已移植 | 232 |
| `packages/util/crypto` | `@deepseek-ai/dsh-util-crypto` | 宿主 | 41 | 已移植 | 39 |
| `packages/util/deque` | `@deepseek-ai/dsh-deque` | 宿主 | 95 | 已移植 | 116 |
| `packages/util/error` | `@deepseek-ai/dsh-error` | 宿主 | 22 | 已移植 | 79 |
| `packages/util/file-drag` | `@deepseek-ai/dsh-util-file-drag` | 宿主 | 76 | 已移植 | 1231 |
| `packages/util/home-paths` | `@deepseek-ai/dsh-home-paths` | 宿主 | 238 | 已移植 | 271 |
| `packages/util/http-proxy` | `@deepseek-ai/dsh-http-proxy` | 宿主 | 737 | 已移植 | 793 |
| `packages/util/launch-environment` | `@deepseek-ai/dsh-launch-environment` | 宿主 | 137 | 已移植 | 184 |
| `packages/util/lazy-require` | `@deepseek-ai/dsh-lazy-require` | 宿主 | 24 | 不做 | 8 |
| `packages/util/native-command` | `@deepseek-ai/dsh-native-command` | 宿主 | 1052 | 已移植 | 1918 |
| `packages/util/official-bundles` | `@deepseek-ai/dsh-official-bundles` | 宿主 | 308 | 已移植 | 341 |
| `packages/util/output-retention` | `@deepseek-ai/dsh-output-retention` | 宿主 | 460 | 已移植 | 561 |
| `packages/util/package-manifest` | `@deepseek-ai/dsh-package-manifest` | 宿主 | 185 | 已移植 | 307 |
| `packages/util/plugin-detail` | `@deepseek-ai/dsh-plugin-detail` | 宿主 | 485 | 已移植 | 1022 |
| `packages/util/plugin-market-index` | `@deepseek-ai/dsh-plugin-market-index` | 宿主 | 535 | 已移植 | 2817 |
| `packages/util/ripgrep` | `@deepseek-ai/dsh-util-ripgrep` | 宿主 | 109 | 已移植 | 219 |
| `packages/util/text-search` | `@deepseek-ai/dsh-util-text-search` | 宿主 | 301 | 已移植 | 1322 |
| `packages/util/time` | `@deepseek-ai/dsh-util-time` | 宿主 | 1708 | 已移植 | 3526 |
| `packages/util/timeout` | `@deepseek-ai/dsh-timeout` | 宿主 | 212 | 已移植 | 335 |
| `packages/util/values` | `@deepseek-ai/dsh-util-values` | 宿主 | 975 | 已移植 | 1372 |
| `packages/util/workspace-path` | `@deepseek-ai/dsh-util-workspace-path` | 宿主 | 232 | 已移植 | 400 |

## packages/web

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/web/tool-web` | `@deepseek-ai/dsh-tool-web` | 宿主 | 1139 | 已移植 | 2811 |
| `packages/web/web` | `@deepseek-ai/dsh-web` | 宿主 | 545 | 已移植 | 487 |
| `packages/web/web-deepseek-api` | `@deepseek-ai/dsh-web-deepseek-api` | 宿主 | 943 | 已移植 | 1259 |
| `packages/web/web-fetch-http` | `@deepseek-ai/dsh-web-fetch-http` | 宿主 | 601 | 已移植 | 1198 |
| `packages/web/web-search-deepseek` | `@deepseek-ai/dsh-web-search-deepseek` | 宿主 | 740 | 已移植 | 1077 |

## packages/workflow

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/workflow/tool-workflow` | `@deepseek-ai/dsh-tool-workflow` | 宿主 | 621 | 已移植 | 812 |
| `packages/workflow/workflow` | `@deepseek-ai/dsh-workflow` | 宿主 | 397 | 已移植 | 377 |
| `packages/workflow/workflow-ptc` | `@deepseek-ai/dsh-workflow-ptc` | 宿主 | 1355 | 已移植 | 1617 |

## packages/workspace

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `packages/workspace/workspace` | `@deepseek-ai/dsh-workspace` | 宿主 | 1475 | 已移植 | 2139 |

## vendor

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `vendor/cordis` | `@deepseek-ai/cordis` | 宿主 | 2865 | 不做 |  |
| `vendor/cosmokit` | `@deepseek-ai/cosmokit` | 宿主 | 591 | 已移植 | 1086 |
| `vendor/element` | `@deepseek-ai/cordis-element` | 宿主 | 434 | 不做 | 7 |
| `vendor/fetch-file` | `@deepseek-ai/cordis-fetch-file` |  | 89 | 已移植 | 175 |
| `vendor/group` | `@deepseek-ai/cordis-plugin-group` | 宿主 | 3 | 已移植 | 27 |
| `vendor/hmr` | `@deepseek-ai/cordis-plugin-hmr` | 宿主 | 464 | 已移植 | 306 |
| `vendor/http` | `@deepseek-ai/cordis-plugin-http` | 宿主 | 511 | 已移植 | 987 |
| `vendor/include` | `@deepseek-ai/cordis-plugin-include` | 宿主 | 1199 | 已移植 | 2775 |
| `vendor/loader` | `@deepseek-ai/cordis-plugin-loader` | 宿主 | 1564 | 已移植 | 4831 |
| `vendor/logger-console` | `@deepseek-ai/cordis-plugin-logger-console` | 宿主 | 145 | 已移植 | 300 |
| `vendor/schemastery` | `@deepseek-ai/schemastery` | 宿主 | 962 | 已移植 | 2290 |
| `vendor/timer` | `@deepseek-ai/cordis-plugin-timer` | 宿主 | 153 | 已移植 | 349 |

## vendor/im

| DSH 目录 | 包名 | 面 | 宿主 TS 行 | 状态 | Go 行 |
| --- | --- | --- | ---: | --- | ---: |
| `vendor/im/adapter-lark` | `@deepseek-ai/cordis-plugin-im-adapter-lark` | 宿主 | 11149 | 不做 |  |
| `vendor/im/adapter-qq` | `@deepseek-ai/cordis-plugin-im-adapter-qq` | 宿主 | 4531 | 不做 |  |
| `vendor/im/core` | `@deepseek-ai/cordis-plugin-im-core` | 宿主 | 6754 | 不做 |  |
| `vendor/im/element` | `@deepseek-ai/satori-element` | 宿主 | 1279 | 不做 |  |
| `vendor/im/markdown` | `@deepseek-ai/cordis-plugin-im-markdown` | 宿主 | 500 | 不做 |  |

