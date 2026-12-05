// Tests for the installation-owned runtime options an installed carrier
// supplies (DSH `RunCliOptions` from apps/cli/src/installed-bin.ts): the
// bundled package manager invocation reaches `profileContext.packageManager`,
// is omitted from the context's JSON when absent, and changes nothing this
// build does (HANDOFF §7 D6: no package operations exist).

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// bundledPackageManager is what a packaged launcher would hand the host.
func bundledPackageManager() *appboot.ProfilePnpmInvocation {
	return &appboot.ProfilePnpmInvocation{
		Command: "/opt/zeokeel/runtime/node",
		Args:    []string{"--expose-internals", "/opt/zeokeel/runtime/pnpm.mjs"},
		Env:     map[string]string{"ELECTRON_RUN_AS_NODE": "1"},
	}
}

func TestProfileContextCarriesTheInstalledPackageManager(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	session, err := StartProfile(ProfileOptions{
		Profile: "web", Args: []string{"--port", "0", "--no-open"},
		Home: home, PackageManager: bundledPackageManager(),
	})
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() { _ = session.Dispose() })
	context, ok := session.App.Ctx.Get(appboot.ProfileContextKey)
	if !ok || context == nil {
		t.Fatal("the booted tree provides no profileContext")
	}
	manager := context.PackageManager
	if manager == nil {
		t.Fatal("profileContext lost the installed package manager")
	}
	if manager.Command != "/opt/zeokeel/runtime/node" || len(manager.Args) != 2 ||
		manager.Env["ELECTRON_RUN_AS_NODE"] != "1" {
		t.Fatalf("packageManager = %+v", manager)
	}
}

func TestProfileContextOmitsAnAbsentPackageManager(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEOKEEL_HOME", home)
	session, err := StartProfile(ProfileOptions{
		Profile: "web", Args: []string{"--port", "0", "--no-open"}, Home: home,
	})
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() { _ = session.Dispose() })
	context, ok := session.App.Ctx.Get(appboot.ProfileContextKey)
	if !ok || context == nil {
		t.Fatal("the booted tree provides no profileContext")
	}
	encoded, err := json.Marshal(context)
	if err != nil {
		t.Fatal(err)
	}
	// DSH's `packageManager` is optional: the profile context's wire shape must
	// not gain a null member for builds that supply none.
	if strings.Contains(string(encoded), "packageManager") {
		t.Fatalf("profileContext JSON carries an absent packageManager: %s", encoded)
	}
}

func TestPackageManagerOptionDoesNotChangeThePluginSurface(t *testing.T) {
	home := withHome(t)
	var out, errOut strings.Builder
	code := RunWithOptions([]string{"plugin", "--profile", "web", "install", "left-pad"},
		&out, &errOut, nil, RunOptions{PackageManager: bundledPackageManager()})
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(errOut.String(), "installs no packages") {
		t.Fatalf("stderr: %s", errOut.String())
	}
	_ = home
}
