//go:build linux

// Port of DSH packages/util/native-command/tests/file-applications-linux-native.spec.ts.
//
// Real GIO discovery and desktop-entry launch in private XDG data/config
// roots. DSH's handler is a Node script; this one is a POSIX shell script.

package nativecommand

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// quoted is desktop Exec quoted-argument syntax; GIO performs its expansion.
func quoted(value string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range value {
		if strings.ContainsRune("\\\"`$", r) {
			sb.WriteByte('\\')
		}
		sb.WriteRune(r)
	}
	sb.WriteByte('"')
	return sb.String()
}

func TestQueriesAndLaunchesInstalledDesktopEntryThroughGIO(t *testing.T) {
	if _, err := exec.LookPath("gio"); err != nil {
		t.Skip("gio is not installed")
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not installed")
	}
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	data := filepath.Join(root, "data")
	config := filepath.Join(root, "config")
	empty := filepath.Join(root, "empty")
	must(t, os.MkdirAll(filepath.Join(data, "applications"), 0o755))
	must(t, os.Mkdir(config, 0o755))
	must(t, os.Mkdir(empty, 0o755))
	path := filepath.Join(root, "测试 ' file.txt")
	script := filepath.Join(root, "handler.sh")
	marker := filepath.Join(root, "opened")
	must(t, os.WriteFile(path, []byte("plain text"), 0o644))
	must(t, os.WriteFile(script, []byte("printf '%s\\n%s\\n' \"$1\" \"$$\" > "+quoted(marker+".tmp")+" && mv "+quoted(marker+".tmp")+" "+quoted(marker)+"\n"), 0o755))
	desktop := filepath.Join(data, "applications", "dsh-test.desktop")
	must(t, os.WriteFile(desktop, []byte("[Desktop Entry]\nType=Application\nName=DSH Test Handler\nExec="+quoted(shell)+" "+quoted(script)+" %f\nMimeType=text/plain;\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(data, "applications", "mimeinfo.cache"), []byte("[MIME Cache]\ntext/plain=dsh-test.desktop;\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(config, "mimeapps.list"), []byte("[Default Applications]\ntext/plain=dsh-test.desktop;\n"), 0o644))
	env := processEnv()
	for k, v := range map[string]string{"XDG_DATA_HOME": data, "XDG_DATA_DIRS": empty, "XDG_CONFIG_HOME": config, "XDG_CONFIG_DIRS": empty, "LC_ALL": "C"} {
		env[k] = v
	}
	environ := []string{}
	for k, v := range env {
		environ = append(environ, k+"="+v)
	}
	run := func(ctx context.Context, command string, args []string, _ Window) (NativeCommandResult, error) {
		cmd := exec.CommandContext(ctx, command, args...)
		cmd.Env = environ
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return NativeCommandResult{Stdout: stdout.String(), Stderr: stderr.String()}, err
	}
	facts := PathOpenerInternals{Platform: PlatformLinux, OSRelease: "linux", Env: env, Run: run}
	apps, err := NativeFileApplications(ctx, path, facts)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, app := range apps {
		if app == (NativeFileApplication{ID: desktop, Name: "DSH Test Handler", Default: true}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("apps = %#v", apps)
	}
	if err := OpenNativeFileApplication(ctx, path, desktop, facts); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var lines []string
	for {
		if data, err := os.ReadFile(marker); err == nil {
			lines = strings.Split(strings.TrimSpace(string(data)), "\n")
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("handler did not run")
		}
		time.Sleep(20 * time.Millisecond)
	}
	eq(t, lines[0], path)
	pid, err := strconv.Atoi(lines[1])
	if err != nil {
		t.Fatal(err)
	}
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatal("handler did not exit")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
