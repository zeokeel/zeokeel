// Port of DSH packages/connector/cli-account/src/context.ts.
//
// Runtime context that tells the model the absolute path of an app plugin's CLI.

package cliaccount

import (
	"fmt"
	"runtime"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
)

// CliPathContext is what one app plugin states about its CLI.
type CliPathContext struct {
	// Product is the product name in the text, such as `Feishu`.
	Product string
	// Program is the name the CLI's guides and skills run it by.
	Program string
	// Executable is the absolute path of the executable.
	Executable string
	// Scripts is whether the plugin's skill has scripts that run Program by
	// name; the text then gives their PATH prefix.
	Scripts bool
}

// hostPlatform is Node's `process.platform` for the running Host.
func hostPlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// CliPathContextText writes the runtime-context text in the dialect of the
// shell shipped compositions give the model on platform (a Node
// `process.platform` value): PowerShell on Windows (`win32`), where
// `tool-pwsh` replaces `tool-bash`, and a POSIX shell elsewhere. Paths are
// quoted as literals of that shell, so a path keeps its exact characters.
func CliPathContextText(cli CliPathContext, platform string) string {
	product, program, executable := cli.Product, cli.Program, cli.Executable
	if platform == "win32" {
		lines := []string{fmt.Sprintf("%s CLI: run `%s` by its absolute path with the call operator, & %s; the bare name may resolve to another installation or to none.", product, program, pwshLiteral(executable))}
		if cli.Scripts {
			lines = append(lines, fmt.Sprintf("Scripts in the %s skill call `%s` by name; start only the commands that run them with $env:PATH = %s + $env:PATH, and never run `%s` by name yourself.", product, program, pwshLiteral(win32Dirname(executable)+";"), program))
		}
		return strings.Join(lines, "\n")
	}
	lines := []string{fmt.Sprintf("%s CLI: run `%s` by its absolute path %s; the bare name may resolve to another installation or to none.", product, program, jsonString(executable))}
	if cli.Scripts {
		lines = append(lines, fmt.Sprintf("Scripts in the %s skill call `%s` by name; prefix only the commands that run them with PATH=%s, and never export PATH or run `%s` by name yourself.", product, program, jsonString(posixDirname(executable)+":$PATH"), program))
	}
	return strings.Join(lines, "\n")
}

// pwshLiteral is a PowerShell single-quoted string, which expands nothing; an
// embedded quote is doubled.
func pwshLiteral(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "''") + "'"
}

// jsonString is JavaScript `JSON.stringify` of a string (no HTML or
// U+2028/U+2029 escaping, unlike encoding/json).
func jsonString(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// posixDirname is Node `path.posix.dirname`.
func posixDirname(p string) string {
	if p == "" {
		return "."
	}
	hasRoot := p[0] == '/'
	end := -1
	matchedSlash := true
	for i := len(p) - 1; i >= 1; i-- {
		if p[i] == '/' {
			if !matchedSlash {
				end = i
				break
			}
		} else {
			matchedSlash = false
		}
	}
	if end == -1 {
		if hasRoot {
			return "/"
		}
		return "."
	}
	if hasRoot && end == 1 {
		return "//"
	}
	return p[:end]
}

// win32Dirname is Node `path.win32.dirname` for drive-letter, UNC-less and
// relative paths.
func win32Dirname(p string) string {
	isSep := func(c byte) bool { return c == '/' || c == '\\' }
	if p == "" {
		return "."
	}
	rootEnd := 0
	if len(p) >= 2 && p[1] == ':' {
		rootEnd = 2
		if len(p) >= 3 && isSep(p[2]) {
			rootEnd = 3
		}
	} else if isSep(p[0]) {
		rootEnd = 1
	}
	end := -1
	matchedSlash := true
	for i := len(p) - 1; i >= rootEnd && i >= 1; i-- {
		if isSep(p[i]) {
			if !matchedSlash {
				end = i
				break
			}
		} else {
			matchedSlash = false
		}
	}
	if end == -1 {
		if rootEnd == 0 {
			return "."
		}
		return p[:rootEnd]
	}
	return p[:end]
}

// RegisterCliPathContext registers required runtime context that tells the
// model to run the CLI by its absolute path, not by name, and, when the skill
// has scripts, to put the executable's directory first on PATH only in the
// commands that run them. The text uses the Host platform's shell dialect and
// is never interpolated. ctx is the registering plugin's context (disposing it
// removes the context); name is unique across plugins, such as `feishu:cli`;
// while ready (nil = always) returns false the context contributes nothing.
func RegisterCliPathContext(ctx cordis.Context, prompt *systemprompt.SystemPrompt, name string, cli CliPathContext, ready func() bool) (*cordis.Disposer, error) {
	text := CliPathContextText(cli, hostPlatform())
	interpolate := false
	entry := systemprompt.PromptContext{
		Name:        name,
		Order:       prompt.GetContextOrder("PLUGIN_CLIS"),
		Required:    true,
		Interpolate: &interpolate,
		Text:        text,
	}
	if ready != nil {
		entry.TextFunc = func(*systemprompt.AssembleContext) string {
			if ready() {
				return text
			}
			return ""
		}
	}
	return prompt.Context(ctx, entry)
}
