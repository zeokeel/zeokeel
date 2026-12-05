// Port of DSH packages/api/workspace-controller/tests/directory-picker.host.spec.ts
// and tests/default-directory.host.spec.ts (selected cases), through the gateway.

package workspacecontroller

import (
	"context"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	directorypicker "github.com/zeokeel/zeokeel/packages/host/directory-picker"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

type browse struct{}

func (browse) Kind() string { return directorypicker.KindBrowse }
func (browse) List(_ context.Context, path *string) (directorypicker.DirectoryListing, error) {
	if path != nil && *path == "/bad" {
		return directorypicker.DirectoryListing{}, directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryUnreadable, "/bad", "cannot list /bad")
	}
	return directorypicker.DirectoryListing{Path: "/home/u", Home: "/home/u", Crumbs: []directorypicker.DirectoryEntry{}, Entries: []directorypicker.DirectoryEntry{}}, nil
}
func (browse) CreateDirectory(path, name string) (string, error) {
	if name == "exists" {
		return "", directorypicker.NewDirectoryPickerError(directorypicker.CodeDirectoryExists, path+"/exists", "exists")
	}
	return path + "/" + name, nil
}

type picker struct{ capability directorypicker.Capability }

func (p picker) Capability() directorypicker.Capability { return p.capability }

type pickerPlugin struct{}

func (pickerPlugin) Name() string { return "test-picker" }
func (pickerPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return directorypicker.Provide(ctx, picker{browse{}})
}

func TestDirectoryPickerRemotes(t *testing.T) {
	h := gatewaytest.Compose(t, gatewaytest.Step{Plugin: pickerPlugin{}}, gatewaytest.Step{Plugin: DirectoryPickerPlugin{}})
	_, body := h.Call(t, "directoryPicker/list", `{}`)
	if body != gatewaytest.Value(`{"path":"/home/u","home":"/home/u","crumbs":[],"entries":[],"truncated":false}`) {
		t.Fatalf("list: %s", body)
	}
	_, body = h.Call(t, "directoryPicker/list", `{"path":"/bad"}`)
	if !strings.Contains(body, `"code":"directory-picker/unreadable","message":"cannot list /bad","details":{"path":"/bad"}`) {
		t.Fatalf("unreadable: %s", body)
	}
	_, body = h.Call(t, "directoryPicker/createDirectory", `{"path":"/p","name":"new"}`)
	if body != gatewaytest.Value(`"/p/new"`) {
		t.Fatalf("create: %s", body)
	}
	_, body = h.Call(t, "directoryPicker/createDirectory", `{"path":"/p","name":"exists"}`)
	if !strings.Contains(body, `"code":"directory-picker/exists"`) {
		t.Fatalf("exists: %s", body)
	}
	_, body = h.Call(t, "directoryPicker/createDirectory", `{"path":"/p","name":"a/b"}`)
	if !strings.Contains(body, `"code":"gateway/bad-request","message":"invalid payload for host.createDirectory"`) {
		t.Fatalf("bad name: %s", body)
	}
	_, body = h.Call(t, "directoryPicker/pick", `{}`)
	if !strings.Contains(body, `"code":"directory-picker/unavailable","message":"directoryPicker.pick needs the native capability; the composed picker serves \"browse\"","details":{"capability":"browse"}`) {
		t.Fatalf("pick: %s", body)
	}
}

func TestDefaultWorkspaceDirectory(t *testing.T) {
	run := func(stdout string, err error) nativecommand.NativeCommandRunner {
		return func(context.Context, string, []string, nativecommand.Window) (nativecommand.NativeCommandResult, error) {
			return nativecommand.NativeCommandResult{Stdout: stdout}, err
		}
	}
	got, err := DefaultWorkspaceDirectoryPath(context.Background(), "", DocumentsDirectoryInternals{Platform: "linux", Home: "/home/u", Run: run("/home/u/Docs\n", nil)})
	if err != nil || got != "/home/u/Docs/deepseek-harness/default-workspace" {
		t.Fatalf("linux: %q %v", got, err)
	}
	if _, err := DefaultWorkspaceDirectoryPath(context.Background(), "", DocumentsDirectoryInternals{Platform: "linux", Home: "/home/u", Run: run("/home/u\n", nil)}); err == nil || err.Error() != "system Documents directory is unavailable" {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := DefaultWorkspaceDirectoryPath(context.Background(), "", DocumentsDirectoryInternals{Platform: "linux", Run: run("", errors.New("spawn xdg-user-dir ENOENT"))}); err == nil || err.Error() != "spawn xdg-user-dir ENOENT" {
		t.Fatalf("missing: %v", err)
	}
	got, err = DefaultWorkspaceDirectoryPath(context.Background(), `C:\Users\u\Documents`, DocumentsDirectoryInternals{Platform: "win32"})
	if err != nil || got != `C:\Users\u\Documents\deepseek-harness\default-workspace` {
		t.Fatalf("win32: %q %v", got, err)
	}
	if _, err := ValidateDocumentsDirectory("Docs", "linux"); err == nil || err.Error() != "Documents directory must be fully qualified: 'Docs'" {
		t.Fatalf("relative: %v", err)
	}
	if _, err := ValidateDocumentsDirectory(`\Docs`, "win32"); err == nil {
		t.Fatal("rooted win32 accepted")
	}
	if _, err := DefaultWorkspaceDirectoryPath(context.Background(), "", DocumentsDirectoryInternals{Platform: "aix"}); err == nil || err.Error() != "system Documents directory is unavailable on aix" {
		t.Fatalf("aix: %v", err)
	}
}
