// Port of DSH packages/experimental/environment-ssh-config/tests/discover.spec.ts
// and tests/watch.spec.ts, plus the configuration validation half of
// tests/loader-composition.spec.ts.

package environmentsshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeConfig writes one file under dir and returns its path.
func writeConfig(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestDiscoverHostsCollectsConcreteAliases(t *testing.T) {
	dir := t.TempDir()
	file := writeConfig(t, dir, "config", `
# a comment
Host alpha
  HostName 10.0.0.1
Host beta gamma
  User deploy
Host *.wild !excluded
Match host somehost
  HostName ignored
Host "*"
Host delta
`)
	directories := map[string]struct{}{}
	aliases, err := DiscoverHosts(file, DiscoveryOptions{Directories: directories})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	want := []string{"alpha", "beta", "gamma", "delta"}
	if strings.Join(aliases, ",") != strings.Join(want, ",") {
		t.Fatalf("aliases %v, want %v", aliases, want)
	}
	if _, ok := directories[dir]; !ok {
		t.Fatalf("directories %v lack the config directory", directories)
	}
}

func TestDiscoverHostsFollowsTopLevelIncludes(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "conf.d/work", "Host work\n")
	writeConfig(t, dir, "conf.d/home", "Host home\n")
	file := writeConfig(t, dir, "config", "Include "+filepath.Join(dir, "conf.d")+"/*\nHost base\n")
	aliases, err := DiscoverHosts(file, DiscoveryOptions{Directories: map[string]struct{}{}})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if strings.Join(aliases, ",") != "home,work,base" {
		t.Fatalf("aliases %v", aliases)
	}
}

func TestDiscoverHostsSkipsIncludesInsideNonWildcardHost(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "extra", "Host extra\n")
	include := "Include " + filepath.Join(dir, "extra")
	file := writeConfig(t, dir, "config", "Host specific\n  "+include+"\nHost *\n  "+include+"\n")
	aliases, err := DiscoverHosts(file, DiscoveryOptions{Directories: map[string]struct{}{}})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	// Only the `Host *` block's include is followed.
	if strings.Join(aliases, ",") != "specific,extra" {
		t.Fatalf("aliases %v", aliases)
	}
}

func TestDiscoverHostsReportsIncludeCycles(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "other")
	file := writeConfig(t, dir, "config", "Include "+other+"\nHost base\n")
	writeConfig(t, dir, "other", "Include "+file+"\nHost other\n")
	_, err := DiscoverHosts(file, DiscoveryOptions{Directories: map[string]struct{}{}})
	if err == nil || !strings.Contains(err.Error(), "Include cycle") {
		t.Fatalf("error %v", err)
	}
}

func TestDiscoverHostsMissingOptionalFile(t *testing.T) {
	dir := t.TempDir()
	directories := map[string]struct{}{}
	aliases, err := DiscoverHosts(filepath.Join(dir, ".ssh", "config"), DiscoveryOptions{Optional: true, Directories: directories})
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(aliases) != 0 {
		t.Fatalf("aliases %v", aliases)
	}
	if _, ok := directories[dir]; !ok {
		t.Fatalf("directories %v lack the nearest existing directory", directories)
	}
}

func TestDiscoverHostsRequiresConfiguredFile(t *testing.T) {
	dir := t.TempDir()
	_, err := DiscoverHosts(filepath.Join(dir, "absent"), DiscoveryOptions{Directories: map[string]struct{}{}})
	if err == nil {
		t.Fatal("expected a missing required file to fail")
	}
}

func TestDiscoverHostsReportsParseErrors(t *testing.T) {
	dir := t.TempDir()
	file := writeConfig(t, dir, "config", "Host \"unterminated\n")
	_, err := DiscoverHosts(file, DiscoveryOptions{Directories: map[string]struct{}{}})
	if err == nil || !strings.Contains(err.Error(), "Cannot parse SSH configuration") {
		t.Fatalf("error %v", err)
	}
}

func TestSplitWords(t *testing.T) {
	words, err := splitWords(`Host "two words" plain "it's" # trailing`)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	want := []string{"Host", "two words", "plain", "it's"}
	if strings.Join(words, "|") != strings.Join(want, "|") {
		t.Fatalf("words %v", words)
	}
	if _, err := splitWords(`Host "open`); err == nil {
		t.Fatal("expected an unterminated quote to fail")
	}
}

func TestDirectoryWatchReportsChanges(t *testing.T) {
	dir := t.TempDir()
	reported := make(chan string, 8)
	watch := NewDirectoryWatch(func() { reported <- "changed" }, func(directory string, err error) {
		t.Errorf("watch failed for %s: %v", directory, err)
	})
	defer watch.Close()
	if updated := watch.Update(map[string]struct{}{dir: {}}); !updated {
		t.Fatal("expected the first update to add a watcher")
	}
	if updated := watch.Update(map[string]struct{}{dir: {}}); updated {
		t.Fatal("expected an unchanged update to keep its watcher")
	}
	if err := os.WriteFile(filepath.Join(dir, "new"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case <-reported:
	case <-time.After(5 * time.Second):
		t.Fatal("no change was reported")
	}
	// Removing the directory from the set closes its watcher.
	if updated := watch.Update(map[string]struct{}{}); !updated {
		t.Fatal("expected the removal to close the watcher")
	}
}

func TestDirectoryWatchReportsUnwatchableDirectory(t *testing.T) {
	failures := make(chan string, 4)
	watch := NewDirectoryWatch(func() {}, func(directory string, err error) {
		failures <- directory
	})
	defer watch.Close()
	watch.Update(map[string]struct{}{filepath.Join(t.TempDir(), "absent"): {}})
	select {
	case directory := <-failures:
		if !strings.Contains(directory, "absent") {
			t.Fatalf("failure %q", directory)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no failure was reported")
	}
}

func TestConfigSchemaDefaults(t *testing.T) {
	resolved, err := ConfigSchema.Validate(map[string]any{})
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	fields := resolved.(map[string]any)
	if !strings.HasSuffix(fields["file"].(string), filepath.Join(".ssh", "config")) {
		t.Fatalf("file %v", fields["file"])
	}
	if fields["handlePrefix"] != "ssh-" || fields["debounceMs"] != float64(100) {
		t.Fatalf("defaults %#v", fields)
	}
	ssh, ok := fields["ssh"].(map[string]any)
	if !ok || ssh["node"] != "node" || ssh["killGraceMs"] != float64(2000) {
		t.Fatalf("ssh defaults %#v", fields["ssh"])
	}
}

func TestResolveConfigRejectsAliasFields(t *testing.T) {
	for _, field := range []string{"host", "handle", "displayName", "configFile"} {
		_, err := resolveConfig(Config{File: "/tmp/config", Ssh: map[string]any{field: "x"}})
		if err == nil || !strings.Contains(err.Error(), "ssh."+field+" is supplied by the SSH configuration provider") {
			t.Fatalf("%s: error %v", field, err)
		}
	}
	_, err := resolveConfig(Config{File: "/tmp/config", Ssh: map[string]any{"teleport": true}})
	if err == nil || !strings.Contains(err.Error(), "Unknown SSH configuration field: teleport") {
		t.Fatalf("error %v", err)
	}
	if _, err := resolveConfig(Config{File: ""}); err == nil {
		t.Fatal("expected an empty file to fail")
	}
}

func TestDefaultConfigPathIsUnderDotSSH(t *testing.T) {
	path := defaultConfigPath()
	if !strings.HasSuffix(path, filepath.Join(".ssh", "config")) {
		t.Fatalf("path %q", path)
	}
}
