// Port of DSH packages/api/terminal-controller/src/shells.ts.
//
// Shell selection and executable verification use the target execution
// provider (`subprocess` from the Agent context).

package terminalcontroller

import (
	"context"
	"strings"
	"sync"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// resolveShell resolves the configured shell or the execution environment's
// default shell; a declared default that cannot resolve fails.
func resolveShell(signal context.Context, runtime subprocess.Runtime, configured *TerminalShell) (TerminalShell, error) {
	var shell TerminalShell
	if configured != nil {
		shell = *configured
	} else {
		environment, err := runtime.TerminalEnvironment(signal)
		if err != nil {
			return TerminalShell{}, err
		}
		defaultShell := environment.DefaultShell
		if defaultShell == "" {
			defaultShell = "/bin/sh"
			if environment.Platform == "windows" {
				defaultShell = "cmd.exe"
			}
		}
		shell = profile(defaultShell)
	}
	path, err := runtime.ResolveExecutable(signal, shell.Path, nil)
	if err != nil {
		return TerminalShell{}, err
	}
	shell.Path = path
	if shell.Args == nil {
		shell.Args = []string{}
	}
	return shell, nil
}

func profile(path string) TerminalShell {
	kind := shellKind(path)
	args := []string{"-i"}
	switch kind {
	case "cmd":
		args = []string{}
	case "pwsh", "powershell":
		args = []string{"-NoLogo"}
	}
	return TerminalShell{Path: path, Name: executableName(path), Args: args}
}

// findShell finds a discovered shell by executable name, ignoring letter
// case and `.exe`.
func findShell(shells []TerminalShell, name string) *TerminalShell {
	kind := shellKind(name)
	for i := range shells {
		if shellKind(shells[i].Path) == kind {
			return &shells[i]
		}
	}
	return nil
}

func executableName(path string) string {
	return path[max(strings.LastIndex(path, "/"), strings.LastIndex(path, "\\"))+1:]
}

func shellKind(path string) string {
	return strings.TrimSuffix(strings.ToLower(executableName(path)), ".exe")
}

func isExecutableNotFound(err error) bool {
	named, ok := err.(interface{ ErrorName() string })
	return ok && named.ErrorName() == "SubprocessExecutableNotFoundError"
}

// discoverShells lists verified candidates after the configured or
// environment-default shell, one per executable name ignoring case and
// `.exe`; transport failures fail.
func discoverShells(signal context.Context, runtime subprocess.Runtime, configured *TerminalShell, candidates []string) ([]TerminalShell, error) {
	preferred, err := resolveShell(signal, runtime, configured)
	if err != nil {
		return nil, err
	}
	found := make([]*TerminalShell, len(candidates))
	errs := make([]error, len(candidates))
	var wg sync.WaitGroup
	for i, candidate := range candidates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := profile(candidate)
			shell, err := resolveShell(signal, runtime, &p)
			if err != nil {
				if !isExecutableNotFound(err) {
					errs[i] = err
				}
				return
			}
			found[i] = &shell
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	shells := []TerminalShell{preferred}
	seen := map[string]bool{shellKind(preferred.Path): true}
	for _, shell := range found {
		if shell == nil {
			continue
		}
		if kind := shellKind(shell.Path); !seen[kind] {
			seen[kind] = true
			shells = append(shells, *shell)
		}
	}
	return shells, nil
}
