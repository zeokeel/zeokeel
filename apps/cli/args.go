// Port of DSH apps/cli/src/args.ts: the launcher parses only what it owns —
// which profile to boot, which extra patch overlays to apply, and the config
// dumps — and hands **everything after its own flags** to the booted tree
// verbatim, where injected app plugins parse their own flag families and print
// their own `--help`.
//
// `zeokeel <name>` abbreviates `zeokeel --profile <name>`; `plugin` manages a
// profile's plugins (this build: list/enable/disable/config of the compiled-in
// rows, HANDOFF §7 D6).
//
// The published commander package decides the exact texts; tools/dshgolden/
// cli-args.mjs records them and testdata/cli-args.json replays every case, so
// help text, resolution order, and exit codes stay byte-identical.

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// InvocationMode is one launcher command mode (DSH `DshInvocation.mode`).
type InvocationMode string

// The invocation modes DSH resolves.
const (
	// ModeProfile boots a named profile and hands it the inner arguments.
	ModeProfile InvocationMode = "profile"
	// ModeDumpConfig prints a composed profile tree and exits without booting.
	ModeDumpConfig InvocationMode = "dump-config"
	// ModeDumpConfigSchema prints declared plugin schemas without mounting.
	ModeDumpConfigSchema InvocationMode = "dump-config-schema"
	// ModePlugin manages a profile's plugins.
	ModePlugin InvocationMode = "plugin"
	// ModeExit means help, the version, or usage diagnostics were printed.
	ModeExit InvocationMode = "exit"
)

// Invocation is the resolved launcher invocation.
type Invocation struct {
	// Mode is the resolved command mode.
	Mode InvocationMode
	// Profile is the profile to boot or manage.
	Profile string
	// FromDefaultProfile replaces a custom profile with a shipped template
	// before it loads; empty means the flag was absent.
	FromDefaultProfile string
	// Patches are the `--patch` overlay paths, in argv order.
	Patches []string
	// Args are the app arguments after the launcher's own flags, verbatim.
	Args []string
	// DefaultOnly omits the profile's user layer and `--patch` overlays from a
	// dump (the bundle layers only).
	DefaultOnly bool
	// ExitCode is the process status an `exit` invocation reports.
	ExitCode int
}

// ArgsOptions are the launcher facts argument resolution needs.
type ArgsOptions struct {
	// Version is printed by `-V`/`--version`.
	Version string
	// Stdout receives help and the version.
	Stdout io.Writer
	// Stderr receives usage diagnostics.
	Stderr io.Writer
	// ManageDesktopProfile permits plugin commands for the desktop profile.
	ManageDesktopProfile bool
}

// bootOptions are the launcher flags commander collected (DSH `BootOptions`).
type bootOptions struct {
	profile            string
	profileSet         bool
	fromDefaultProfile string
	fromDefaultSet     bool
	patches            []string
	dumpConfig         bool
	dumpDefaultConfig  bool
	dumpConfigSchema   bool
}

// usageExit is a printed usage diagnostic and its exit status.
type usageExit struct {
	text string
	code int
}

// ParseArgs resolves argv into one invocation. Help, the version, and usage
// diagnostics are printed before an `exit` invocation is returned with the
// intended status code.
func ParseArgs(argv []string, options ArgsOptions) Invocation {
	if options.Stdout == nil {
		options.Stdout = io.Discard
	}
	if options.Stderr == nil {
		options.Stderr = io.Discard
	}
	p := &argParser{options: options}
	invocation, exit := p.run(argv)
	if exit != nil {
		code := exit.code
		if exit.text != "" {
			// A printed diagnostic is a usage error unless it says otherwise.
			code = 1
		}
		fmt.Fprint(options.Stderr, exit.text)
		return Invocation{Mode: ModeExit, ExitCode: code}
	}
	return invocation
}

// argParser carries the output sinks through resolution.
type argParser struct{ options ArgsOptions }

// run dispatches to the plugin forwarder or the profile launcher.
func (p *argParser) run(argv []string) (Invocation, *usageExit) {
	// `zeokeel <name>` abbreviates `--profile <name>`; a leading `plugin`
	// reserves the management command and every later `plugin` is an app
	// argument.
	if len(argv) > 0 && argv[0] == "plugin" {
		return p.parsePlugin(argv[1:])
	}
	expanded := argv
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		expanded = append([]string{"--profile"}, argv...)
	}
	return p.parseProfile(expanded)
}

// optionSpec is one launcher option.
type optionSpec struct {
	name  string
	value bool
}

var profileOptions = []optionSpec{
	{"-V", false}, {"--version", false},
	{"--profile", true},
	{"--from-default-profile", true},
	{"--patch", true},
	{"--dump-config", false},
	{"--dump-config-schema", false},
	{"--dump-default-config", false},
}

var pluginOptions = []optionSpec{
	{"--profile", true},
	{"-h", false}, {"--help", false},
}

// parsedOptions is one command's split argv: recognized operands before the
// pass-through boundary, and the tokens that stopped option parsing.
type parsedOptions struct {
	operands []string
	unknown  []string
}

// parseProfile resolves the launcher's own flags for a profile boot or dump.
func (p *argParser) parseProfile(argv []string) (Invocation, *usageExit) {
	boot := bootOptions{}
	parsed, exit := p.parseOptions(argv, profileOptions, func(spec optionSpec, value string, hasValue bool) *usageExit {
		switch spec.name {
		case "-V", "--version":
			fmt.Fprintf(p.options.Stdout, "%s\n", p.options.Version)
			return &usageExit{code: 0}
		case "--profile":
			if boot.profileSet {
				// DSH selectProfile rejects a second selection; commander
				// reports the invalid argument.
				return &usageExit{text: fmt.Sprintf(
					"error: option '--profile <name>' argument '%s' is invalid. select a profile only once\n",
					value)}
			}
			boot.profile, boot.profileSet = value, true
		case "--from-default-profile":
			boot.fromDefaultProfile, boot.fromDefaultSet = value, true
		case "--patch":
			boot.patches = append(boot.patches, value)
		case "--dump-config":
			boot.dumpConfig = true
		case "--dump-config-schema":
			boot.dumpConfigSchema = true
		case "--dump-default-config":
			boot.dumpDefaultConfig = true
		}
		return nil
	})
	if exit != nil {
		if exit.text != "" || exit.code != 0 {
			return Invocation{}, exit
		}
		return Invocation{Mode: ModeExit, ExitCode: exit.code}, nil
	}
	appArgs := append(append([]string{}, parsed.operands...), parsed.unknown...)
	if !boot.profileSet {
		// With the app owning -h, the launcher's own help is what a bare
		// `zeokeel -h` (no profile to hand it to) must print.
		for _, argument := range appArgs {
			if argument == "-h" || argument == "--help" {
				fmt.Fprint(p.options.Stdout, rootHelpText)
				return Invocation{Mode: ModeExit}, nil
			}
		}
		return Invocation{}, &usageExit{text: "error: --profile <name> is required\n"}
	}
	if boot.profile == "" {
		return Invocation{}, &usageExit{text: "error: --profile needs a name\n"}
	}
	if exit := rejectDesktopProfile(boot.profile); exit != nil {
		return Invocation{}, exit
	}
	return resolveBoot(boot, appArgs)
}

// resolveBoot resolves a boot or dump invocation from the launcher flags and
// the leftover inner arguments.
func resolveBoot(boot bootOptions, args []string) (Invocation, *usageExit) {
	patches := boot.patches
	if patches == nil {
		patches = []string{}
	}
	for _, patch := range patches {
		if patch == "" {
			return Invocation{}, &usageExit{text: "error: --patch needs a path\n"}
		}
	}
	if boot.fromDefaultSet && boot.fromDefaultProfile == "" {
		return Invocation{}, &usageExit{text: "error: --from-default-profile needs a name\n"}
	}
	dumps := 0
	for _, set := range []bool{boot.dumpConfig, boot.dumpDefaultConfig, boot.dumpConfigSchema} {
		if set {
			dumps++
		}
	}
	if dumps == 0 {
		return Invocation{
			Mode: ModeProfile, Profile: boot.profile, Patches: patches,
			FromDefaultProfile: boot.fromDefaultProfile, Args: args,
		}, nil
	}
	if dumps > 1 {
		return Invocation{}, &usageExit{
			text: "error: --dump-config, --dump-default-config, and --dump-config-schema are mutually exclusive\n",
		}
	}
	// The dump is boot-free: it never runs app command-line providers, so it
	// cannot show what those flags would decide, and printing a tree that
	// differs from the same invocation's boot would mislead.
	if len(args) > 0 {
		quoted := make([]string, len(args))
		for index, argument := range args {
			quoted[index] = jsonString(argument)
		}
		return Invocation{}, &usageExit{text: fmt.Sprintf(
			"error: config dumps take no app arguments, got %s\n", strings.Join(quoted, " "))}
	}
	if boot.dumpConfigSchema {
		return Invocation{
			Mode: ModeDumpConfigSchema, Profile: boot.profile, Patches: patches,
			FromDefaultProfile: boot.fromDefaultProfile,
		}, nil
	}
	defaultOnly := boot.dumpDefaultConfig
	if defaultOnly && len(patches) > 0 {
		return Invocation{}, &usageExit{text: "error: --dump-default-config prints the bundle layers and takes no --patch\n"}
	}
	return Invocation{
		Mode: ModeDumpConfig, Profile: boot.profile, Patches: patches,
		FromDefaultProfile: boot.fromDefaultProfile, DefaultOnly: defaultOnly,
	}, nil
}

// parsePlugin resolves the plugin command's own arguments.
func (p *argParser) parsePlugin(argv []string) (Invocation, *usageExit) {
	profile, set := "", false
	parsed, exit := p.parseOptions(argv, pluginOptions, func(spec optionSpec, value string, _ bool) *usageExit {
		switch spec.name {
		case "-h", "--help":
			// The forwarder restores its own help; commander prints it as soon
			// as it is recognized.
			fmt.Fprint(p.options.Stdout, pluginHelpText)
			return &usageExit{code: 0}
		case "--profile":
			if set {
				return &usageExit{text: fmt.Sprintf(
					"error: option '--profile <name>' argument '%s' is invalid. select a profile only once\n",
					value)}
			}
			profile, set = value, true
		}
		return nil
	})
	if exit != nil {
		if exit.text != "" || exit.code != 0 {
			return Invocation{}, exit
		}
		return Invocation{Mode: ModeExit}, nil
	}
	// A help option among the tokens that stopped option parsing still prints
	// the forwarder's help (commander checks the unknown arguments).
	for _, argument := range parsed.unknown {
		if argument == "-h" || argument == "--help" {
			fmt.Fprint(p.options.Stdout, pluginHelpText)
			return Invocation{Mode: ModeExit}, nil
		}
	}
	args := append(append([]string{}, parsed.operands...), parsed.unknown...)
	if !set {
		return Invocation{}, &usageExit{text: "error: required option '--profile <name>' not specified\n"}
	}
	if profile == "" {
		return Invocation{}, &usageExit{text: "error: --profile needs a name\n"}
	}
	if !p.options.ManageDesktopProfile {
		if exit := rejectDesktopProfile(profile); exit != nil {
			return Invocation{}, exit
		}
	}
	if len(args) == 0 {
		return Invocation{}, &usageExit{
			text: "error: plugin needs a command (list, enable <entry-id>, disable <entry-id>, config <entry-id> [json])\n",
		}
	}
	name := profile
	if strings.ToLower(profile) == "desktop" {
		name = "desktop"
	}
	return Invocation{Mode: ModePlugin, Profile: name, Args: args}, nil
}

// rejectDesktopProfile refuses the profile the desktop application owns.
func rejectDesktopProfile(profile string) *usageExit {
	if strings.ToLower(profile) == "desktop" {
		return &usageExit{text: "error: profile \"desktop\" is managed exclusively by the ZeoKeel desktop application\n"}
	}
	return nil
}

// parseOptions walks argv the way commander does with `allowUnknownOption`,
// `passThroughOptions`, and `enablePositionalOptions`: recognized options are
// consumed with their values, and the first token that is neither consumes the
// rest of argv — into the operands when it is a plain argument, or into the
// unknown list when it looks like an option.
func (p *argParser) parseOptions(
	argv []string,
	specs []optionSpec,
	apply func(spec optionSpec, value string, hasValue bool) *usageExit,
) (parsedOptions, *usageExit) {
	parsed := parsedOptions{operands: []string{}, unknown: []string{}}
	inUnknown := false
	pushRest := func(tokens []string) {
		if inUnknown {
			parsed.unknown = append(parsed.unknown, tokens...)
			return
		}
		parsed.operands = append(parsed.operands, tokens...)
	}
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		if token == "--" {
			if inUnknown {
				parsed.unknown = append(parsed.unknown, token)
			}
			pushRest(argv[index+1:])
			return parsed, nil
		}
		if spec, found := matchOption(specs, token); found {
			value, hasValue := "", false
			if spec.value {
				if next, ok := cutOptionValue(argv, token, spec); ok {
					value, hasValue = next, true
				} else {
					if index+1 >= len(argv) {
						return parsed, &usageExit{text: fmt.Sprintf(
							"error: option '%s %s' argument missing\n", spec.name, optionValueName(spec.name))}
					}
					index++
					value, hasValue = argv[index], true
				}
			}
			if exit := apply(spec, value, hasValue); exit != nil {
				return parsed, exit
			}
			continue
		}
		if isOptionLike(token) {
			inUnknown = true
			pushRest(argv[index:])
			return parsed, nil
		}
		pushRest(argv[index:])
		return parsed, nil
	}
	return parsed, nil
}

// matchOption finds the spec a token names.
func matchOption(specs []optionSpec, token string) (optionSpec, bool) {
	for _, spec := range specs {
		if token == spec.name {
			return spec, true
		}
		if spec.value && strings.HasPrefix(token, spec.name+"=") {
			return spec, true
		}
	}
	return optionSpec{}, false
}

// cutOptionValue reads an `--option=value` form.
func cutOptionValue(argv []string, token string, spec optionSpec) (string, bool) {
	if value, found := strings.CutPrefix(token, spec.name+"="); found && len(argv) > 0 {
		return value, true
	}
	return "", false
}

// optionValueName is the placeholder a missing argument is reported with.
func optionValueName(name string) string {
	switch name {
	case "--profile":
		return "<name>"
	case "--from-default-profile":
		return "<name>"
	case "--patch":
		return "<path>"
	}
	return "<value>"
}

// isOptionLike reports whether a token would be read as an option: commander
// treats anything starting with `-` as one, except a bare `-`.
func isOptionLike(token string) bool {
	return len(token) > 1 && token[0] == '-'
}

// jsonString quotes a string the way `JSON.stringify` does in DSH's
// diagnostics.
func jsonString(value string) string {
	var b strings.Builder
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Sprintf("%q", value)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
