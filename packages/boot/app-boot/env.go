// Port of DSH packages/boot/app-boot/src/index.ts `loadEnv`, `readEnvLayer`
// and `loadLayeredEnv`: the gitignored `.env` layers a launch reads, in DSH's
// order and with DSH's refusals.
//
// Layers, most trusted first: the inherited process environment, the invoking
// directory's `.env` (`project-env`), and the Harness home's `.env`
// (`user-env`). An accepted value is materialized into the process environment
// only when nothing supplies it already, so the launching shell always wins.
//
// PRODUCT DEVIATION (PARITY.md): DSH reads `node:util` `parseEnv` and its
// bootstrap name list names `DSH_*`; this build refuses `ZEOKEEL_*` as well
// (HANDOFF D15 renamed the non-home switches) and resolves the Harness home
// through `homepaths` (`ZEOKEEL_HOME`).

package appboot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

// EnvFile is the filename both layers use.
const EnvFile = ".env"

// bootstrapNames are the exact names no discovered file may set. They decide
// how this process starts, where its code and instructions load from, or how
// it reaches the network, so only the launching environment may supply them.
var bootstrapNames = map[string]bool{
	// Process launch and module resolution.
	"PATH": true, "HOME": true, "USERPROFILE": true, "SHELL": true,
	"NODE_OPTIONS": true, "NODE_PATH": true, "NODE_EXTRA_CA_CERTS": true,
	"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true,
	// Interpreter startup hooks.
	"BASH_ENV": true, "ENV": true, "SHELLOPTS": true, "BASHOPTS": true,
	"PERL5OPT": true, "PERL5LIB": true, "PYTHONSTARTUP": true, "PYTHONPATH": true, "RUBYOPT": true, "RUBYLIB": true,
	"JAVA_TOOL_OPTIONS": true, "_JAVA_OPTIONS": true, "JDK_JAVA_OPTIONS": true,
	"PYTHONHOME": true,
	// Version-control hooks, config redirects, and ambient command selectors.
	"GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_EXTERNAL_DIFF": true, "GIT_PAGER": true, "GIT_EDITOR": true,
	"GIT_ASKPASS": true, "SSH_ASKPASS": true,
	"GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_SYSTEM": true, "GIT_CONFIG_COUNT": true,
	"EDITOR": true, "VISUAL": true, "PAGER": true, "BROWSER": true,
	// Network reach and trust.
	"DEEPSEEK_BASE_URL": true, "DEEPSEEK_SEARCH_BASE_URL": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"REQUESTS_CA_BUNDLE": true, "CURL_CA_BUNDLE": true,
	"NODE_TLS_REJECT_UNAUTHORIZED": true,
}

// bootstrapPrefixes are the name prefixes no discovered file may set.
var bootstrapPrefixes = []string{"ZEOKEEL_", "DSH_", "XDG_", "DYLD_", "BASH_FUNC_"}

// homeLayerProxyNames are the proxy names the Harness-home `.env` may set in
// any letter case: proxy clients read both spellings.
var homeLayerProxyNames = map[string]bool{"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true}

// homeLayerEndpointNames are the DeepSeek endpoint names the Harness-home
// `.env` may set only as spelled here: their consumers look them up by exact
// name on POSIX, so another spelling would load without effect.
var homeLayerEndpointNames = map[string]bool{"DEEPSEEK_BASE_URL": true, "DEEPSEEK_SEARCH_BASE_URL": true}

// isHomeLayerRouteName reports whether the Harness-home `.env` alone may set a
// bootstrap-only name: a proxy name in any letter case, or an endpoint name in
// its exact spelling. Each such name chooses where requests go; the invoking
// directory's file arrives with a clone and keeps refusing them.
func isHomeLayerRouteName(name string) bool {
	return homeLayerProxyNames[strings.ToUpper(name)] || homeLayerEndpointNames[name]
}

// isBootstrapOnly reports whether a name may come only from the inherited
// process environment.
func isBootstrapOnly(name string) bool {
	upper := strings.ToUpper(name)
	if bootstrapNames[upper] {
		return true
	}
	for _, prefix := range bootstrapPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// stderrWarn is DSH's default `.env` diagnostic sink.
func stderrWarn(line string) { _, _ = fmt.Fprint(os.Stderr, line) }

// LoadEnv loads the optional gitignored `.env` from dir into the process
// environment. Missing files fall back to the ambient environment; other read
// failures are reported through warn. A name the environment already supplies
// keeps its value (DSH `process.loadEnvFile`).
func LoadEnv(binName, dir string, warn func(line string)) {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if warn == nil {
		warn = stderrWarn
	}
	path := filepath.Join(dir, EnvFile)
	content, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			warn(fmt.Sprintf("%s: failed to load .env: %v\n", binName, err))
		}
		return
	}
	for name, value := range ParseEnv(string(content)) {
		if _, ok := os.LookupEnv(name); !ok {
			_ = os.Setenv(name, value)
		}
	}
}

// readEnvLayer parses one directory's `.env` without applying it, rejecting
// bootstrap-only names before any value is materialized. The returned path
// names the file and the values are the parsed entries; a nil result means the
// file is absent or unreadable.
func readEnvLayer(binName, dir string, warn func(line string), home string) (path string, values map[string]string, err error) {
	path = filepath.Join(dir, EnvFile)
	isHome := sameDir(dir, home)
	content, readErr := os.ReadFile(path)
	if readErr != nil {
		if !errors.Is(readErr, os.ErrNotExist) {
			warn(fmt.Sprintf("%s: failed to load .env: %v\n", binName, readErr))
		}
		return "", nil, nil
	}
	values = ParseEnv(string(content))
	for name := range values {
		if !isBootstrapOnly(name) {
			continue
		}
		if isHome && isHomeLayerRouteName(name) {
			continue
		}
		homeEnv := filepath.Join(home, EnvFile)
		upper := strings.ToUpper(name)
		var remedy string
		switch {
		case isHomeLayerRouteName(name):
			// A home-layer name has a second way out that the other bootstrap
			// names do not, so its message says so.
			remedy = fmt.Sprintf("export %s, or put it in %s, which does not travel with a repository", name, homeEnv)
		case homeLayerEndpointNames[upper]:
			remedy = fmt.Sprintf("spell it %s, then export it or put it in %s, which does not travel with a repository", upper, homeEnv)
		default:
			remedy = fmt.Sprintf("export %s instead of putting it in a .env file", name)
		}
		return "", nil, fmt.Errorf(
			"%s: %s sets %q, which only the launching environment may set"+
				" (it decides how this process starts, where its code and instructions load from, or how it"+
				" reaches the network); %s", binName, path, name, remedy)
	}
	return path, values, nil
}

// sameDir reports whether two paths name the same directory.
func sameDir(a, b string) bool {
	if b == "" {
		return false
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return filepath.Clean(absA) == filepath.Clean(absB)
}

// LoadLayeredEnv loads the product CLI's inherited > invoking-directory
// `.env` > Harness-home `.env` snapshot. The Harness home resolves before
// either file; both files are checked before either is applied, and accepted
// values are materialized without replacing inherited ones. The snapshot
// preserves which layer supplied each value. A home of "" resolves through
// `homepaths` (`ZEOKEEL_HOME`, then `~/.zeokeel`).
func LoadLayeredEnv(binName, cwd, home string, warn func(line string)) (launchenvironment.LaunchEnvironmentSnapshot, error) {
	if warn == nil {
		warn = stderrWarn
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if home == "" {
		home = homepaths.ResolveDshHome("", nil)
	}
	inherited := processEnvironment()
	// Parse both layers first: a rejection must not leave one file applied.
	projectPath, project, err := readEnvLayer(binName, cwd, warn, home)
	if err != nil {
		return nil, err
	}
	var userPath string
	var user map[string]string
	if !sameDir(cwd, home) && home != "" {
		if userPath, user, err = readEnvLayer(binName, home, warn, home); err != nil {
			return nil, err
		}
	}
	// Apply the checked values without replacing a higher-ranked name.
	for _, layer := range []map[string]string{project, user} {
		for name, value := range layer {
			if _, ok := os.LookupEnv(name); !ok {
				_ = os.Setenv(name, value)
			}
		}
	}
	layers := []launchenvironment.LaunchEnvironmentLayerInput{{Source: launchenvironment.SourceProcess, Values: inherited}}
	if project != nil {
		layers = append(layers, launchenvironment.LaunchEnvironmentLayerInput{
			Source: launchenvironment.SourceProjectEnv, Path: projectPath, Values: project,
		})
	}
	if user != nil {
		layers = append(layers, launchenvironment.LaunchEnvironmentLayerInput{
			Source: launchenvironment.SourceUserEnv, Path: userPath, Values: user,
		})
	}
	return launchenvironment.CreateLaunchEnvironmentSnapshot(layers), nil
}

// processEnvironment snapshots the inherited environment.
func processEnvironment() map[string]string {
	environ := os.Environ()
	values := make(map[string]string, len(environ))
	for _, entry := range environ {
		if name, value, ok := strings.Cut(entry, "="); ok {
			values[name] = value
		}
	}
	return values
}

// ParseEnv parses `.env` text the way Node's `util.parseEnv` does: one
// `key=value` pair per line, `export` prefixes accepted, `#` comments,
// `'single'`, `"double"` and `backtick`-quoted values (which may span lines),
// and `\n`/`\r` collapsed inside double quotes. A line without `=` (or without
// a valid name before it) contributes nothing; a repeated name keeps its last
// value.
func ParseEnv(content string) map[string]string {
	values := map[string]string{}
	lines := strings.Split(content, "\n")
	for index := 0; index < len(lines); index++ {
		line := strings.TrimSuffix(lines[index], "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		name, rest, ok := envPair(line)
		if !ok {
			continue
		}
		value := ""
		if rest != "" && (rest[0] == '\'' || rest[0] == '"' || rest[0] == '`') {
			quote := rest[0]
			body, found := "", false
			if end := strings.IndexByte(rest[1:], quote); end >= 0 {
				body, found = rest[1:1+end], true
			} else {
				// A quoted value may continue on later lines.
				body = rest[1:]
				for next := index + 1; next < len(lines) && !found; next++ {
					nextLine := strings.TrimSuffix(lines[next], "\r")
					if end := strings.IndexByte(nextLine, quote); end >= 0 {
						body += "\n" + nextLine[:end]
						index, found = next, true
					} else {
						body += "\n" + nextLine
					}
				}
			}
			if found {
				value = body
				if quote == '"' {
					value = strings.ReplaceAll(value, `\n`, "\n")
					value = strings.ReplaceAll(value, `\r`, "\r")
				}
			} else {
				// No closing quote: Node's reader falls back to unquoted text,
				// so the opening quote stays part of the value.
				value = unquotedEnvValue(rest)
			}
		} else {
			value = unquotedEnvValue(rest)
		}
		values[name] = value
	}
	return values
}

// unquotedEnvValue trims an unquoted value and ends it at a `#` comment.
func unquotedEnvValue(text string) string {
	if hash := strings.IndexByte(text, '#'); hash >= 0 {
		text = text[:hash]
	}
	return strings.TrimSpace(text)
}

// envPair splits one `.env` line into its name and the text after `=`. The
// name is everything before the first `=` (trimmed of trailing spaces),
// optionally preceded by `export` and spaces; Node's reader accepts any
// character in a name, including spaces and a byte-order mark.
func envPair(line string) (name, rest string, ok bool) {
	rest = strings.TrimLeft(line, " \t")
	if trimmed, found := strings.CutPrefix(rest, "export"); found && len(trimmed) > 0 && (trimmed[0] == ' ' || trimmed[0] == '\t') {
		rest = strings.TrimLeft(trimmed, " \t")
	}
	equals := strings.IndexByte(rest, '=')
	if equals < 0 {
		return "", "", false
	}
	name = strings.TrimRight(rest[:equals], " \t")
	if name == "" {
		return "", "", false
	}
	return name, strings.TrimLeft(rest[equals+1:], " \t"), true
}
