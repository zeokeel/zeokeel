status: done

# PARITY — @deepseek-ai/cordis-plugin-group (DSH `vendor/group`)

| DSH file | Go file | Status |
| --- | --- | --- |
| `src/index.ts` (`export default Group` from the loader) | `index.go` | ported; `Group` aliases `loader.Group` |

The group semantics (child entry list as `config`, `group: true` always
enabled, a disabled group disabling its children, config updates reconciling
children without restarting the group) live in `third_party/loader`
(`config_group.go`); see that package's PARITY.md. The package registers
`@deepseek-ai/cordis-plugin-group` in `internal/registry`; DSH profiles use
the `cordis:group` builtin, which the host maps with
`Loader.Builtins["group"] = group.New`.
