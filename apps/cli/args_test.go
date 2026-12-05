// Golden replay of the launcher's argv surface (DSH apps/cli/tests/args.spec.ts
// cases plus the edge cases the golden corpus adds). Every expectation —
// resolution, help text, usage diagnostics, exit codes — comes from
// testdata/cli-args.json, recorded from the published commander package by
// tools/dshgolden/cli-args.mjs.

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type cliArgsGolden struct {
	Version string `json:"version"`
	Cases   []struct {
		Argv               []string `json:"argv"`
		Mode               string   `json:"mode"`
		Profile            string   `json:"profile"`
		FromDefaultProfile string   `json:"fromDefaultProfile"`
		Patches            []string `json:"patches"`
		DefaultOnly        bool     `json:"defaultOnly"`
		Args               []string `json:"args"`
		ExitCode           *int     `json:"exitCode"`
		Stdout             string   `json:"stdout"`
		Stderr             string   `json:"stderr"`
	} `json:"cases"`
}

func loadArgsGolden(t *testing.T) cliArgsGolden {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "cli-args.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden cliArgsGolden
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Cases) < 100 {
		t.Fatalf("golden holds %d cases", len(golden.Cases))
	}
	return golden
}

func TestParseArgsMatchesTheLauncherGolden(t *testing.T) {
	golden := loadArgsGolden(t)
	for _, c := range golden.Cases {
		t.Run(strings.Join(c.Argv, " "), func(t *testing.T) {
			var stdout, stderr strings.Builder
			invocation := ParseArgs(c.Argv, ArgsOptions{Version: golden.Version, Stdout: &stdout, Stderr: &stderr})
			if string(invocation.Mode) != c.Mode {
				t.Fatalf("mode = %q, want %q", invocation.Mode, c.Mode)
			}
			if invocation.Profile != c.Profile {
				t.Errorf("profile = %q, want %q", invocation.Profile, c.Profile)
			}
			if invocation.FromDefaultProfile != c.FromDefaultProfile {
				t.Errorf("fromDefaultProfile = %q, want %q", invocation.FromDefaultProfile, c.FromDefaultProfile)
			}
			if c.Mode != "profile" && c.Mode != "dump-config" && c.Mode != "dump-config-schema" && invocation.Patches != nil {
				t.Errorf("patches = %v, want nil", invocation.Patches)
			}
			if c.Mode == "profile" || c.Mode == "dump-config" || c.Mode == "dump-config-schema" {
				want := c.Patches
				if want == nil {
					want = []string{}
				}
				if !reflect.DeepEqual(invocation.Patches, want) {
					t.Errorf("patches = %v, want %v", invocation.Patches, want)
				}
			}
			if invocation.DefaultOnly != c.DefaultOnly {
				t.Errorf("defaultOnly = %v, want %v", invocation.DefaultOnly, c.DefaultOnly)
			}
			if c.Mode == "profile" || c.Mode == "plugin" || c.Mode == "dump-config" || c.Mode == "dump-config-schema" {
				want := c.Args
				if want == nil {
					want = []string{}
				}
				if len(want) > 0 && !reflect.DeepEqual(invocation.Args, want) {
					t.Errorf("args = %v, want %v", invocation.Args, want)
				}
			}
			if c.ExitCode != nil {
				if invocation.ExitCode != *c.ExitCode {
					t.Errorf("exitCode = %d, want %d", invocation.ExitCode, *c.ExitCode)
				}
			} else if invocation.ExitCode != 0 {
				t.Errorf("exitCode = %d, want 0", invocation.ExitCode)
			}
			if stdout.String() != c.Stdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), c.Stdout)
			}
			if stderr.String() != c.Stderr {
				t.Errorf("stderr = %q, want %q", stderr.String(), c.Stderr)
			}
		})
	}
}

func TestParseArgsHelpTextsAreTheGoldenOnes(t *testing.T) {
	if !strings.Contains(rootHelpText, "Usage: zeokeel [--profile] <name> [options] [app-args...]") {
		t.Fatal("root help lost its usage line")
	}
	if !strings.Contains(pluginHelpText, "Usage: zeokeel plugin [options] [args...]") {
		t.Fatal("plugin help lost its usage line")
	}
	// The root help never advertises a help option of its own: the app owns -h.
	if strings.Contains(rootHelpText, "-h, --help") {
		t.Fatal("root help advertises a help option")
	}
	if !strings.Contains(pluginHelpText, "-h, --help") {
		t.Fatal("plugin help lost its own help option")
	}
}

func TestParseArgsKeepsTheAppFlagsAfterTheFirstUnknownToken(t *testing.T) {
	var stdout, stderr strings.Builder
	invocation := ParseArgs([]string{"web", "--host", "10.0.0.7", "--port", "0", "--no-open", "--patch", "late.yml"},
		ArgsOptions{Version: "1.2.3", Stdout: &stdout, Stderr: &stderr})
	if invocation.Mode != ModeProfile || invocation.Profile != "web" {
		t.Fatalf("%+v", invocation)
	}
	// Launcher flags after the boundary belong to the app, like DSH's.
	if len(invocation.Patches) != 0 {
		t.Fatalf("patches = %v", invocation.Patches)
	}
	want := []string{"--host", "10.0.0.7", "--port", "0", "--no-open", "--patch", "late.yml"}
	if !reflect.DeepEqual(invocation.Args, want) {
		t.Fatalf("args = %v, want %v", invocation.Args, want)
	}
}
