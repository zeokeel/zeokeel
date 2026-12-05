// `zeokeel plugin` — the profile's plugin command.
//
// DSH's `dsh plugin` forwards its arguments to pnpm inside the profile
// directory. This build runs source plugins only (HANDOFF §7 D6): the rows are
// compiled in, so the command lists them and edits the profile's own patch
// layer to enable, disable, or configure one — the same edits the client sends
// through the plugin manager. Package installation, removal, and every other
// package-manager command answer with D6's unsupported diagnostic.

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
	officialbundles "github.com/zeokeel/zeokeel/packages/util/official-bundles"
	"github.com/zeokeel/zeokeel/third_party/include"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// pluginUsage is printed when the command is missing or unknown.
const pluginUsage = `Usage: zeokeel plugin --profile <name> <command> [arguments]

Commands:
  list                       list the profile's rows and their enablement
  add <row-name>             create the profile if needed and add a compiled row
  enable <entry-id>          enable one row through the profile patch layer
  disable <entry-id>         disable one row through the profile patch layer
  config <entry-id> [json]   print, set (JSON), or clear (null) one row's config

Only compiled-in plugins exist in this build: "add" takes a row name this build
compiles in and declares it in the profile (DSH reaches the same state by
installing a package), and every npm-style package operation is refused with the
unsupported diagnostic.
`

// packageManagerCommands are the DSH forwarder's own commands, which this build
// refuses because it installs nothing (HANDOFF §7 D6).
var packageManagerCommands = map[string]bool{
	"remove": true, "rm": true, "install": true, "uninstall": true,
	"update": true, "up": true, "upgrade": true, "why": true, "link": true,
	"unlink": true, "prune": true, "publish": true, "approve-builds": true,
	"allow-version": true, "revoke-version": true, "version-exemptions": true,
}

// rowInfo is one composed Loader row.
type rowInfo struct {
	// ID is the Loader entry id a profile patch targets.
	ID string
	// Name is the module specifier the row loads.
	Name string
	// Group marks a group row, whose children are the rows inside its config.
	Group bool
	// Disabled is the row's effective `disabled` value: a bool, a
	// loader.JsExpr, or nil when the row sets none.
	Disabled any
	// Config is the row's effective config value.
	Config any
	// Depth is the nesting depth (group children are deeper).
	Depth int
}

// pluginRows composes the profile's rows over its empty root: bundle layers in
// manifest order, then the profile's own patch layer — the same composition the
// boot mounts, without mounting it.
func pluginRows(profile *appboot.Profile) ([]rowInfo, error) {
	layers := make([][]include.PatchOptions, 0, len(profile.Layers)+1)
	for _, layer := range profile.Layers {
		layers = append(layers, layer.Patches)
	}
	if profile.Patches != nil {
		layers = append(layers, profile.Patches)
	}
	composed := appboot.ComposeEntries(layers, nil)
	rows := make([]rowInfo, 0, len(composed))
	var visit func(entries []loader.EntryOptions, depth int)
	visit = func(entries []loader.EntryOptions, depth int) {
		for _, entry := range entries {
			row := rowInfo{
				ID:       entry.ID(),
				Name:     entry.Name(),
				Group:    entry.IsGroup(),
				Disabled: entry["disabled"],
				Config:   entry["config"],
				Depth:    depth,
			}
			rows = append(rows, row)
			if !row.Group {
				continue
			}
			children, ok := loader.AsSlice(entry["config"])
			if !ok {
				continue
			}
			options := make([]loader.EntryOptions, 0, len(children))
			for _, child := range children {
				if childOptions, ok := loader.ToEntryOptions(child); ok {
					options = append(options, childOptions)
				}
			}
			visit(options, depth+1)
		}
	}
	visit(composed, 0)
	return rows, nil
}

// rowState renders a row's enablement.
func rowState(row rowInfo) string {
	switch disabled := row.Disabled.(type) {
	case nil:
		return "enabled"
	case bool:
		if disabled {
			return "disabled"
		}
		return "enabled"
	}
	// `disabled: !!js …` decides at evaluation time.
	return "conditional"
}

// findRow returns the row with the given entry id.
func findRow(rows []rowInfo, id string) (rowInfo, bool) {
	for _, row := range rows {
		if row.ID == id {
			return row, true
		}
	}
	return rowInfo{}, false
}

// runPluginCommand runs one `zeokeel plugin` invocation and returns its exit
// code. Errors are reported as `zeokeel: <reason>` the way DSH's plugin command
// reports them.
func runPluginCommand(profileName, home string, packageManager *appboot.ProfilePnpmInvocation, args []string, stdout, stderr io.Writer) int {
	command, rest := args[0], args[1:]
	if packageManagerCommands[command] {
		// D6: the unsupported diagnostic states the product decision instead of
		// pretending a package manager failed.
		fmt.Fprintf(stderr, "%s: %s\n", Name, pluginmanager.UnsupportedText)
		return 1
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "%s: %v\n", Name, err)
		return 1
	}
	if command == "add" {
		return addPluginRow(profileName, home, packageManager, rest, stdout, stderr)
	}
	profile, err := appboot.LoadProfile(Name, profileName, home, appboot.ProfileOptions{})
	if err != nil {
		return fail(err)
	}
	rows, err := pluginRows(profile)
	if err != nil {
		return fail(err)
	}
	context := &appboot.ProfileContext{
		Name: profileName, Dir: profile.Dir, PatchPath: profile.PatchPath,
		InstallAnchor: appboot.NoInstallationAnchor, Home: home,
		StartedBundles: bundleNames(profile),
		PackageManager: packageManager,
		Options:        appboot.ProfileOptions{},
	}
	switch command {
	case "list":
		for _, row := range rows {
			fmt.Fprintf(stdout, "%s%s\t%s\t%s\n", strings.Repeat("  ", row.Depth), rowState(row), row.ID, row.Name)
		}
		return 0
	case "enable", "disable":
		if len(rest) != 1 {
			fmt.Fprint(stderr, pluginUsage)
			return 1
		}
		row, ok := findRow(rows, rest[0])
		if !ok {
			return fail(fmt.Errorf("unknown plugin row %s", jsonString(rest[0])))
		}
		enabled := command == "enable"
		if err := pluginmanager.WritePluginEnabled(context, row.ID, row.Name, enabled); err != nil {
			return fail(err)
		}
		state := "disabled"
		if enabled {
			state = "enabled"
		}
		fmt.Fprintf(stdout, "%s: %s %s\n", Name, state, row.ID)
		return 0
	case "config":
		if len(rest) < 1 || len(rest) > 2 {
			fmt.Fprint(stderr, pluginUsage)
			return 1
		}
		row, ok := findRow(rows, rest[0])
		if !ok {
			return fail(fmt.Errorf("unknown plugin row %s", jsonString(rest[0])))
		}
		if len(rest) == 1 {
			encoded, err := json.MarshalIndent(row.Config, "", "  ")
			if err != nil {
				return fail(err)
			}
			fmt.Fprintf(stdout, "%s\n", encoded)
			return 0
		}
		var value any
		if err := json.Unmarshal([]byte(rest[1]), &value); err != nil {
			return fail(fmt.Errorf("config must be a JSON value: %v", err))
		}
		if err := pluginmanager.WritePluginConfig(context, row.ID, row.Name, value); err != nil {
			return fail(err)
		}
		verb := "configured"
		if value == nil {
			verb = "cleared the config override for"
		}
		fmt.Fprintf(stdout, "%s: %s %s\n", Name, verb, row.ID)
		return 0
	}
	fmt.Fprintf(stderr, "%s: unknown plugin command %s\n%s", Name, jsonString(command), pluginUsage)
	return 1
}

// bundleNames lists the profile's bundle packages in manifest order.
func bundleNames(profile *appboot.Profile) []string {
	names := make([]string, len(profile.Layers))
	for index, layer := range profile.Layers {
		names[index] = layer.PackageName
	}
	return names
}

// addPluginRow runs `zeokeel plugin --profile <name> add <spec>`: DSH installs
// the named package with pnpm, and the profile then declares the row its bundle
// inserts. This build has no installer (HANDOFF §7 D6), so the command accepts
// exactly the row names it compiles in and declares that row in the profile —
// the create action the profile-missing diagnostic names. An npm-style package
// spec (a version, range, path, URL, git spec, or an unknown name) still
// answers D6's unsupported diagnostic.
func addPluginRow(profileName, home string, packageManager *appboot.ProfilePnpmInvocation, rest []string, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "%s: %v\n", Name, err)
		return 1
	}
	if len(rest) != 1 {
		fmt.Fprint(stderr, pluginUsage)
		return 1
	}
	spec := rest[0]
	if !isCompiledRowName(spec) {
		// D6: not a row this build compiles in, so it is a package operation.
		fmt.Fprintf(stderr, "%s: %s\n", Name, pluginmanager.UnsupportedText)
		return 1
	}
	// The profile-missing diagnostic tells the user to create the profile with
	// exactly this command, so `add` must be able to create it.
	if err := ensureProfile(profileName, home); err != nil {
		return fail(err)
	}
	profile, err := appboot.LoadProfile(Name, profileName, home, appboot.ProfileOptions{})
	if err != nil {
		return fail(err)
	}
	rows, err := pluginRows(profile)
	if err != nil {
		return fail(err)
	}
	context := &appboot.ProfileContext{
		Name: profileName, Dir: profile.Dir, PatchPath: profile.PatchPath,
		InstallAnchor: appboot.NoInstallationAnchor, Home: home,
		StartedBundles: bundleNames(profile), PackageManager: packageManager,
		Options: appboot.ProfileOptions{},
	}
	for _, row := range rows {
		if row.Name != spec {
			continue
		}
		// A row a bundle already declares is enabled, not duplicated.
		if state := rowState(row); state != "enabled" {
			if err := pluginmanager.WritePluginEnabled(context, row.ID, row.Name, true); err != nil {
				return fail(err)
			}
			fmt.Fprintf(stdout, "%s: enabled %s (profile %s)\n", Name, row.ID, profileName)
			return 0
		}
		fmt.Fprintf(stdout, "%s: %s is already enabled (profile %s)\n", Name, row.ID, profileName)
		return 0
	}
	id := rowIDFor(spec)
	if existing, ok := findRow(rows, id); ok && existing.Name != spec {
		return fail(fmt.Errorf("row id %s is already used by %s", jsonString(id), jsonString(existing.Name)))
	}
	if err := pluginmanager.WritePluginInsert(context, id, spec); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "%s: added %s as %s (profile %s)\n", Name, spec, id, profileName)
	return 0
}

// isCompiledRowName reports whether a spec names a row this build compiles in.
// A version, range, path, URL or git spec is an npm-style package spec (DSH
// would install it), so only an exact registered name qualifies.
func isCompiledRowName(spec string) bool {
	if spec == "" || strings.ContainsAny(spec, ":\\ ") || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") {
		return false
	}
	if strings.HasPrefix(spec, "@") && !strings.Contains(spec, "/") {
		// `@scope` with no package part is not a name.
		return false
	}
	if _, ok := Lookup(spec); ok {
		return true
	}
	return false
}

// rowIDFor derives the entry id a row's patch uses from its module name: the
// last name segment without the `dsh-` package prefix
// (`@deepseek-ai/dsh-session-title` → `session-title`).
func rowIDFor(name string) string {
	segment := name[strings.LastIndex(name, "/")+1:]
	segment = strings.TrimPrefix(segment, "dsh-")
	return segment
}

// ensureProfile initializes a missing profile from its shipped template, the
// way DSH's `initProfile` does when a package command opens a new profile.
func ensureProfile(profileName, home string) error {
	dir, err := appboot.ResolveProfileDir(profileName, home)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(filepath.Join(dir, "package.json")); statErr == nil {
		return nil
	}
	bundles := officialbundles.DefaultProfileBundles
	if template, ok := appboot.ProfileTemplates[profileName]; ok {
		bundles = template.Bundles
	}
	return appboot.InitProfile(dir, bundles)
}
