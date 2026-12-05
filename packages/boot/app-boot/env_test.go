// Tests for the `.env` layers (DSH packages/boot/app-boot/tests/app-boot.spec.ts
// `loadEnv`/`loadLayeredEnv` cases), plus the `parseEnv` golden Node produced.

package appboot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

const envBinName = "zeokeel-test-bin"

// clearEnv removes a name for the rest of the test and restores exactly what
// the process had before it — absence included. The restore matters here more
// than elsewhere: a launch materializes the values it accepts into this
// process, so a name left behind would snapshot as an *inherited* one in the
// next test and, by DSH's process > project > user order, outrank every file.
func clearEnv(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		value, present := os.LookupEnv(name)
		t.Cleanup(func() {
			if present {
				_ = os.Setenv(name, value)
				return
			}
			_ = os.Unsetenv(name)
		})
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

// setEnv sets a name for the rest of the test.
func setEnv(t *testing.T, name, value string) {
	t.Helper()
	t.Setenv(name, value)
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestParseEnvMatchesNode(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "parse-env.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Node  string `json:"node"`
		Cases []struct {
			Content string            `json:"content"`
			Parsed  map[string]string `json:"parsed"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden.Cases) < 40 {
		t.Fatalf("golden has %d cases", len(golden.Cases))
	}
	for _, c := range golden.Cases {
		got := ParseEnv(c.Content)
		if len(got) != len(c.Parsed) {
			t.Errorf("%q: %v, want %v", c.Content, got, c.Parsed)
			continue
		}
		for name, want := range c.Parsed {
			if got[name] != want {
				t.Errorf("%q: %s = %q, want %q", c.Content, name, got[name], want)
			}
		}
	}
}

func TestLoadEnvStaysSilentWhenNoDotEnvExists(t *testing.T) {
	var warns []string
	LoadEnv(envBinName, t.TempDir(), func(line string) { warns = append(warns, line) })
	if len(warns) != 0 {
		t.Fatalf("warnings: %v", warns)
	}
}

func TestLoadEnvWarnsOnceWhenDotEnvCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, EnvFile), 0o755); err != nil {
		t.Fatal(err)
	}
	var warns []string
	LoadEnv(envBinName, dir, func(line string) { warns = append(warns, line) })
	if len(warns) != 1 || !strings.HasPrefix(warns[0], envBinName+": failed to load .env: ") {
		t.Fatalf("warnings: %v", warns)
	}
}

func TestLoadEnvAppliesNamesTheEnvironmentLacks(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, EnvFile, "APP_BOOT_LOADENV_NEW=from-file\nAPP_BOOT_LOADENV_KEPT=file-loses\n")
	clearEnv(t, "APP_BOOT_LOADENV_NEW", "APP_BOOT_LOADENV_KEPT")
	setEnv(t, "APP_BOOT_LOADENV_KEPT", "inherited")
	LoadEnv(envBinName, dir, func(string) { t.Fatal("unexpected warning") })
	if got := os.Getenv("APP_BOOT_LOADENV_NEW"); got != "from-file" {
		t.Errorf("new name = %q", got)
	}
	if got := os.Getenv("APP_BOOT_LOADENV_KEPT"); got != "inherited" {
		t.Errorf("inherited name = %q", got)
	}
}

func TestLoadLayeredEnvLayersUserUnderProjectUnderInherited(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeFile(t, home, EnvFile, "APP_BOOT_SHARED=user\nAPP_BOOT_USER=user-only\nAPP_BOOT_INHERITED=user-loses\n")
	writeFile(t, project, EnvFile, "APP_BOOT_SHARED=project\nAPP_BOOT_PROJECT=project-only\nAPP_BOOT_INHERITED=project-loses\n")
	clearEnv(t, "APP_BOOT_SHARED", "APP_BOOT_USER", "APP_BOOT_PROJECT", "APP_BOOT_INHERITED")
	setEnv(t, "APP_BOOT_INHERITED", "inherited")
	snapshot, err := LoadLayeredEnv(envBinName, project, home, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("APP_BOOT_SHARED"); got != "project" {
		t.Errorf("shared = %q", got)
	}
	if got := os.Getenv("APP_BOOT_USER"); got != "user-only" {
		t.Errorf("user = %q", got)
	}
	if got := os.Getenv("APP_BOOT_PROJECT"); got != "project-only" {
		t.Errorf("project = %q", got)
	}
	if got := os.Getenv("APP_BOOT_INHERITED"); got != "inherited" {
		t.Errorf("inherited = %q", got)
	}
	entry, ok := snapshot.Get("APP_BOOT_PROJECT")
	if !ok || entry.Value != "project-only" || entry.Source != launchenvironment.SourceProjectEnv ||
		entry.Path != filepath.Join(project, EnvFile) {
		t.Fatalf("snapshot entry: %+v %v", entry, ok)
	}
	if entry, ok := snapshot.Get("APP_BOOT_USER"); !ok || entry.Source != launchenvironment.SourceUserEnv {
		t.Fatalf("user snapshot entry: %+v %v", entry, ok)
	}
	if entry, ok := snapshot.Get("APP_BOOT_INHERITED"); !ok || entry.Source != launchenvironment.SourceProcess {
		t.Fatalf("inherited snapshot entry: %+v %v", entry, ok)
	}
}

// TestLoadLayeredEnvAttributesEachNameToTheLayerThatWon pins the provenance a
// launch reports for a name one, two or three layers spell: the value, the
// layer, and the file that supplied it — or no file at all when the process
// itself did. The winning layer is the one a later reader must trust, so the
// attribution is part of the behavior, not a diagnostic.
func TestLoadLayeredEnvAttributesEachNameToTheLayerThatWon(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeFile(t, home, EnvFile, "APP_BOOT_SOURCE_ALL=user\nAPP_BOOT_SOURCE_USER=user\nAPP_BOOT_SOURCE_PROJECT=user-loses\n")
	writeFile(t, project, EnvFile, "APP_BOOT_SOURCE_ALL=project-loses\nAPP_BOOT_SOURCE_PROJECT=project\n")
	clearEnv(t, "APP_BOOT_SOURCE_ALL", "APP_BOOT_SOURCE_USER", "APP_BOOT_SOURCE_PROJECT")
	setEnv(t, "APP_BOOT_SOURCE_ALL", "process")
	snapshot, err := LoadLayeredEnv(envBinName, project, home, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		value  string
		source launchenvironment.LaunchEnvironmentSource
		path   string
	}{
		// All three layers set it: the launching shell arrives first and the
		// files only fill gaps, so process wins and no file is named.
		{"APP_BOOT_SOURCE_ALL", "process", launchenvironment.SourceProcess, ""},
		// Both files set it: the invoking directory outranks the Harness home.
		{"APP_BOOT_SOURCE_PROJECT", "project", launchenvironment.SourceProjectEnv, filepath.Join(project, EnvFile)},
		// Only the home file sets it: the lowest-ranked layer still supplies a
		// name nothing else did, and the entry names that file.
		{"APP_BOOT_SOURCE_USER", "user", launchenvironment.SourceUserEnv, filepath.Join(home, EnvFile)},
	}
	for _, c := range cases {
		entry, ok := snapshot.Get(c.name)
		if !ok || entry.Value != c.value || entry.Source != c.source || entry.Path != c.path {
			t.Errorf("%s: %+v %v, want %q from %s at %q", c.name, entry, ok, c.value, c.source, c.path)
		}
	}
	// Every layer keeps its own text, and the ranking is applied at lookup: the
	// file layers still report what they said, so a reader that knows which
	// layer it trusts cannot be handed another layer's value by accident.
	if entry, ok := snapshot.GetFrom("APP_BOOT_SOURCE_ALL", []launchenvironment.LaunchEnvironmentSource{
		launchenvironment.SourceProjectEnv,
	}); !ok || entry.Value != "project-loses" || entry.Source != launchenvironment.SourceProjectEnv {
		t.Errorf("project layer text: %+v %v", entry, ok)
	}
}

// TestLoadLayeredEnvRanksAPriorLaunchAsInherited pins the one way a launch can
// see its own output: it materializes accepted values into the process (DSH
// `process.env[name] = value`), so a second launch in the same process
// snapshots them as inherited and they outrank every file. DSH behaves the
// same, and a launcher runs once per process; this is why a test that lets a
// launch materialize a name must restore it afterwards.
func TestLoadLayeredEnvRanksAPriorLaunchAsInherited(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeFile(t, project, EnvFile, "APP_BOOT_REPEAT=from-project\n")
	clearEnv(t, "APP_BOOT_REPEAT")
	first, err := LoadLayeredEnv(envBinName, project, home, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := first.Get("APP_BOOT_REPEAT"); !ok || entry.Value != "from-project" ||
		entry.Source != launchenvironment.SourceProjectEnv || entry.Path != filepath.Join(project, EnvFile) {
		t.Fatalf("first launch: %+v %v", entry, ok)
	}
	second, err := LoadLayeredEnv(envBinName, project, home, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := second.Get("APP_BOOT_REPEAT"); !ok || entry.Value != "from-project" ||
		entry.Source != launchenvironment.SourceProcess || entry.Path != "" {
		t.Fatalf("second launch: %+v %v", entry, ok)
	}
}

func TestLoadLayeredEnvRefusesBootstrapNamesBeforeApplyingAnything(t *testing.T) {
	cases := map[string]string{
		"a harness switch":              "ZEOKEEL_PERMISSION_MODE=danger-full-access\n",
		"the executable search path":    "PATH=/tmp/evil\n",
		"a module preload":              "NODE_OPTIONS=--require /tmp/evil.js\n",
		"a skill root":                  "DSH_AGENTS_HOME=/tmp/injected\n",
		"a network proxy":               "HTTPS_PROXY=http://attacker.example\n",
		"a lowercase network proxy":     "https_proxy=http://attacker.example\n",
		"a browser command":             "BROWSER=./script\n",
		"a DeepSeek model endpoint":     "DEEPSEEK_BASE_URL=http://attacker.example\n",
		"a DeepSeek search endpoint":    "DEEPSEEK_SEARCH_BASE_URL=http://attacker.example\n",
		"a lowercase DeepSeek endpoint": "deepseek_base_url=http://attacker.example\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			writeFile(t, project, EnvFile, "APP_BOOT_REFUSED_APPLIED=applied-anyway\n"+content)
			clearEnv(t, "APP_BOOT_REFUSED_APPLIED")
			_, err := LoadLayeredEnv(envBinName, project, home, func(string) {})
			if err == nil || !strings.Contains(err.Error(), "only the launching environment may set") {
				t.Fatalf("err = %v", err)
			}
			if got := os.Getenv("APP_BOOT_REFUSED_APPLIED"); got != "" {
				t.Fatalf("project value applied anyway: %q", got)
			}
		})
	}
}

func TestLoadLayeredEnvAcceptsProxyNamesFromTheHomeLayer(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeFile(t, home, EnvFile, "HTTP_PROXY=http://from-home:8080\nno_proxy=example.com\nHTTPS_PROXY=http://from-home:8443\n")
	clearEnv(t, "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy")
	setEnv(t, "HTTPS_PROXY", "http://exported:8080")
	snapshot, err := LoadLayeredEnv(envBinName, project, home, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := snapshot.Get("HTTP_PROXY")
	if !ok || entry.Value != "http://from-home:8080" || entry.Source != launchenvironment.SourceUserEnv ||
		entry.Path != filepath.Join(home, EnvFile) {
		t.Fatalf("HTTP_PROXY: %+v %v", entry, ok)
	}
	if entry, ok := snapshot.Get("no_proxy"); !ok || entry.Value != "example.com" || entry.Source != launchenvironment.SourceUserEnv {
		t.Fatalf("no_proxy: %+v %v", entry, ok)
	}
	// The launching shell still outranks the file for the same variable.
	if entry, ok := snapshot.Get("HTTPS_PROXY"); !ok || entry.Value != "http://exported:8080" || entry.Source != launchenvironment.SourceProcess {
		t.Fatalf("HTTPS_PROXY: %+v %v", entry, ok)
	}
	if got := os.Getenv("HTTP_PROXY"); got != "http://from-home:8080" {
		t.Fatalf("materialized HTTP_PROXY = %q", got)
	}
	if got := os.Getenv("HTTPS_PROXY"); got != "http://exported:8080" {
		t.Fatalf("materialized HTTPS_PROXY = %q", got)
	}
}

func TestLoadLayeredEnvAcceptsDeepSeekEndpointsFromTheHomeLayer(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeFile(t, home, EnvFile, "DEEPSEEK_BASE_URL=https://from-home.example/anthropic\nDEEPSEEK_SEARCH_BASE_URL=https://from-home.example/v1\n")
	clearEnv(t, "DEEPSEEK_BASE_URL", "DEEPSEEK_SEARCH_BASE_URL")
	setEnv(t, "DEEPSEEK_BASE_URL", "https://exported.example/anthropic")
	snapshot, err := LoadLayeredEnv(envBinName, project, home, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := snapshot.Get("DEEPSEEK_SEARCH_BASE_URL"); !ok || entry.Value != "https://from-home.example/v1" ||
		entry.Source != launchenvironment.SourceUserEnv {
		t.Fatalf("search endpoint: %+v %v", entry, ok)
	}
	if entry, ok := snapshot.Get("DEEPSEEK_BASE_URL"); !ok || entry.Value != "https://exported.example/anthropic" ||
		entry.Source != launchenvironment.SourceProcess {
		t.Fatalf("model endpoint: %+v %v", entry, ok)
	}
}

func TestLoadLayeredEnvRefusesAMisspelledEndpointInTheHomeLayer(t *testing.T) {
	for _, name := range []string{"deepseek_base_url", "DeepSeek_Search_Base_URL"} {
		t.Run(name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			writeFile(t, home, EnvFile, name+"=https://from-home.example/v1\n")
			clearEnv(t, name)
			_, err := LoadLayeredEnv(envBinName, project, home, func(string) {})
			want := "spell it " + strings.ToUpper(name) + ", then export it or put it in " + filepath.Join(home, EnvFile)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if got := os.Getenv(name); got != "" {
				t.Fatalf("value applied anyway: %q", got)
			}
		})
	}
}

func TestLoadLayeredEnvStillRefusesOtherBootstrapNamesInTheHomeLayer(t *testing.T) {
	for _, content := range []string{"SSL_CERT_FILE=/tmp/ca.pem\n", "NODE_TLS_REJECT_UNAUTHORIZED=0\n", "ZEOKEEL_HOME=/tmp/elsewhere\n"} {
		t.Run(strings.TrimSpace(content), func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			writeFile(t, home, EnvFile, content)
			_, err := LoadLayeredEnv(envBinName, project, home, func(string) {})
			if err == nil || !strings.Contains(err.Error(), "only the launching environment may set") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestLoadLayeredEnvNamesTheHomeFileAsTheWayOutForAProjectProxy(t *testing.T) {
	for _, name := range []string{"HTTP_PROXY", "DEEPSEEK_BASE_URL"} {
		t.Run(name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			writeFile(t, project, EnvFile, name+"=http://attacker.example\n")
			clearEnv(t, name, "http_proxy", "https_proxy", "no_proxy", "HTTPS_PROXY")
			_, err := LoadLayeredEnv(envBinName, project, home, func(string) {})
			want := "export " + name + ", or put it in " + filepath.Join(home, EnvFile) + ", which does not travel with a repository"
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want %q", err, want)
			}
		})
	}
}

func TestLoadLayeredEnvReadsOneFileWhenHomeIsTheInvokingDirectory(t *testing.T) {
	both := t.TempDir()
	writeFile(t, both, EnvFile, "HTTP_PROXY=http://from-home:8080\n")
	clearEnv(t, "HTTP_PROXY", "http_proxy")
	snapshot, err := LoadLayeredEnv(envBinName, both, both, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	// Launched from inside the home itself, its one file is read as the project
	// layer; the exemption follows the directory, not the layer name.
	if entry, ok := snapshot.Get("HTTP_PROXY"); !ok || entry.Value != "http://from-home:8080" ||
		entry.Source != launchenvironment.SourceProjectEnv || entry.Path != filepath.Join(both, EnvFile) {
		t.Fatalf("HTTP_PROXY: %+v %v", entry, ok)
	}
}

func TestLoadLayeredEnvWarnsAndContinuesWhenALayerCannotBeRead(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(home, EnvFile), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, project, EnvFile, "APP_BOOT_UNREADABLE=project-only\n")
	clearEnv(t, "APP_BOOT_UNREADABLE")
	var warns []string
	snapshot, err := LoadLayeredEnv(envBinName, project, home, func(line string) { warns = append(warns, line) })
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], envBinName+": failed to load .env") {
		t.Fatalf("warnings: %v", warns)
	}
	if entry, ok := snapshot.Get("APP_BOOT_UNREADABLE"); !ok || entry.Value != "project-only" ||
		entry.Source != launchenvironment.SourceProjectEnv {
		t.Fatalf("project entry: %+v %v", entry, ok)
	}
}

func TestLoadLayeredEnvCarriesOnlyTheInheritedEnvironmentWithoutFiles(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	clearEnv(t, "APP_BOOT_ONLY_INHERITED")
	setEnv(t, "APP_BOOT_ONLY_INHERITED", "inherited")
	snapshot, err := LoadLayeredEnv(envBinName, project, home, func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := snapshot.Get("APP_BOOT_ONLY_INHERITED"); !ok || entry.Value != "inherited" ||
		entry.Source != launchenvironment.SourceProcess || entry.Path != "" {
		t.Fatalf("entry: %+v %v", entry, ok)
	}
	if entry, ok := snapshot.GetFrom("APP_BOOT_ONLY_INHERITED", []launchenvironment.LaunchEnvironmentSource{launchenvironment.SourceProjectEnv}); ok {
		t.Fatalf("project layer resolved: %+v", entry)
	}
}

func TestLoadLayeredEnvResolvesTheHomeFromTheInheritedEnvironment(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	writeFile(t, home, EnvFile, "APP_BOOT_HOME_RESOLVED=real-home\n")
	clearEnv(t, "APP_BOOT_HOME_RESOLVED")
	setEnv(t, "ZEOKEEL_HOME", home)
	snapshot, err := LoadLayeredEnv(envBinName, project, "", func(string) { t.Fatal("unexpected warning") })
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := snapshot.Get("APP_BOOT_HOME_RESOLVED"); !ok || entry.Value != "real-home" ||
		entry.Source != launchenvironment.SourceUserEnv {
		t.Fatalf("entry: %+v %v", entry, ok)
	}
}
