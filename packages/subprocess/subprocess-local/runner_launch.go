// Port of DSH packages/subprocess/subprocess-local/src/runner-launch.ts
// (target environment validation and the Windows executable search; the
// private Node runner invocation has no Go counterpart — see PARITY.md).

package subprocesslocal

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func windowsEnvironmentValue(env map[string]string, name string) (string, bool) {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.ToUpper(key) == name {
			return env[key], true
		}
	}
	return "", false
}

// executableCandidateExists reports a non-directory candidate (or a
// dangling/odd entry lstat still sees as file or link).
func executableCandidateExists(candidate string) bool {
	if info, err := os.Stat(candidate); err == nil {
		return !info.IsDir()
	}
	info, err := os.Lstat(candidate)
	return err == nil && (info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0)
}

func windowsPathDirectories(path string) []string {
	var directories []string
	start := 0
	for start < len(path) {
		if path[start] == ';' {
			start++
			continue
		}
		quote := path[start]
		quoted := quote == '"' || quote == '\''
		from := start
		if quoted {
			quoteEnd := strings.IndexByte(path[start+1:], quote)
			if quoteEnd < 0 {
				from = len(path)
			} else {
				from = start + 1 + quoteEnd
			}
		}
		end := len(path)
		if from < len(path) {
			if separator := strings.IndexByte(path[from:], ';'); separator >= 0 {
				end = from + separator
			}
		}
		directory := path[start:end]
		if strings.HasPrefix(directory, `"`) || strings.HasPrefix(directory, `'`) {
			directory = directory[1:]
		}
		if strings.HasSuffix(directory, `"`) || strings.HasSuffix(directory, `'`) {
			directory = directory[:len(directory)-1]
		}
		if directory != "" {
			directories = append(directories, directory)
		}
		start = end + 1
	}
	return directories
}

func windowsFileNameStart(command string) int {
	start := len(command)
	for start > 0 && !strings.ContainsRune(`\/:`, rune(command[start-1])) {
		start--
	}
	return start
}

func isSlash(value byte) bool { return value == '\\' || value == '/' }

func windowsSearchPathJoin(directory, name, cwd string) string {
	prefix := cwd
	adjusted := directory
	switch {
	case len(directory) > 2 && isSlash(directory[0]) && isSlash(directory[1]):
		prefix = ""
	case len(directory) >= 1 && isSlash(directory[0]):
		if len(cwd) >= 2 {
			prefix = cwd[:2]
		}
	case len(directory) >= 2 && directory[1] == ':' && (len(directory) < 3 || !isSlash(directory[2])):
		if len(cwd) < 2 || !strings.EqualFold(cwd[:2], directory[:2]) {
			prefix = ""
		} else {
			adjusted = directory[2:]
		}
	case len(directory) > 2 && directory[1] == ':':
		prefix = ""
	}
	appendPart := func(base, part string) string {
		if base == "" || part == "" {
			return base + part
		}
		if strings.ContainsRune(`\/:`, rune(base[len(base)-1])) {
			return base + part
		}
		return base + `\` + part
	}
	return appendPart(appendPart(prefix, adjusted), name)
}

func windowsExecutableNames(command, name string) []string {
	dot := strings.IndexByte(name, '.')
	hasExtension := dot >= 0 && dot < len(name)-1
	separator := "."
	if strings.HasSuffix(name, ".") {
		separator = ""
	}
	var names []string
	if hasExtension {
		names = append(names, command)
	}
	return append(names, command+separator+"com", command+separator+"exe")
}

// ResolveWindowsExecutable resolves the executable path with libuv/Node
// Windows spawn search order while preserving the caller's original argv
// entry separately. exists and currentEnv default to the host when nil.
func ResolveWindowsExecutable(command, cwd string, env map[string]string, exists func(string) bool, currentEnv map[string]string) (string, bool) {
	if exists == nil {
		exists = executableCandidateExists
	}
	if currentEnv == nil {
		currentEnv = environMap()
	}
	nameStart := windowsFileNameStart(command)
	directory, name := command[:nameStart], command[nameStart:]
	var roots []string
	if nameStart != 0 {
		roots = append(roots, directory)
	} else {
		if _, ok := windowsEnvironmentValue(currentEnv, "NODEFAULTCURRENTDIRECTORYINEXEPATH"); !ok {
			roots = append(roots, "")
		}
		path, ok := windowsEnvironmentValue(env, "PATH")
		if !ok {
			path, _ = windowsEnvironmentValue(currentEnv, "PATH")
		}
		roots = append(roots, windowsPathDirectories(path)...)
	}
	for _, root := range roots {
		base := windowsSearchPathJoin(root, name, cwd)
		for _, candidate := range windowsExecutableNames(base, name) {
			if exists(candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

func environMap() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok && key != "" {
			env[key] = value
		}
	}
	return env
}

// nullByteError mirrors Node's ERR_INVALID_ARG_VALUE text for NUL bytes.
type nullByteError struct{ message string }

func (e *nullByteError) Error() string { return e.message }

// ErrorCode reports Node's `code`.
func (e *nullByteError) ErrorCode() string { return "ERR_INVALID_ARG_VALUE" }

func validateNoNullByte(property, value string, argument bool) error {
	if !strings.ContainsRune(value, 0) {
		return nil
	}
	subject := fmt.Sprintf("The property '%s'", property)
	if argument {
		subject = fmt.Sprintf("The argument '%s'", property)
	}
	return &nullByteError{fmt.Sprintf("%s must be a string without null bytes. Received %s", subject, nodeInspectString(value))}
}

// nodeInspectString approximates util.inspect for a string.
func nodeInspectString(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", `\'`)
	escaped = strings.ReplaceAll(escaped, "\x00", `\x00`)
	return "'" + escaped + "'"
}

// TargetEnvironment materializes and synchronously validates the final
// target environment (argv, cwd, and env entries must carry no NUL byte),
// then stamps the control marker when requested.
func TargetEnvironment(argv []string, cwd string, env map[string]*string, control string) (map[string]string, error) {
	for index, value := range argv {
		property := "file"
		if index > 0 {
			property = "args[" + strconv.Itoa(index-1) + "]"
		}
		if err := validateNoNullByte(property, value, true); err != nil {
			return nil, err
		}
	}
	if err := validateNoNullByte("options.cwd", cwd, false); err != nil {
		return nil, err
	}
	target := ChildEnv(env)
	for key, value := range target {
		property := fmt.Sprintf("options.env['%s']", key)
		if err := validateNoNullByte(property, key, false); err != nil {
			return nil, err
		}
		if err := validateNoNullByte(property, value, false); err != nil {
			return nil, err
		}
	}
	return controlEnvironment(target, control)
}

// ChildEnv builds a child environment: explicit caller entries override the
// scrubbed parent base using the target platform's environment-key
// semantics; a nil value is a tombstone removing an ambient entry.
func ChildEnv(extra map[string]*string) map[string]string {
	return childEnvFor(hostPlatform(), subprocess.ScrubbedParentEnv(), extra)
}

func childEnvFor(platform string, base map[string]string, extra map[string]*string) map[string]string {
	env := make(map[string]string, len(base)+len(extra))
	for key, value := range base {
		env[key] = value
	}
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := extra[key]
		if platform == "win32" {
			for inherited := range env {
				if strings.EqualFold(inherited, key) {
					delete(env, inherited)
				}
			}
		}
		if value == nil {
			delete(env, key)
		} else {
			env[key] = *value
		}
	}
	return env
}
