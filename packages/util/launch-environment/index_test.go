// Port of DSH packages/util/launch-environment/tests/launch-environment.spec.ts.

package launchenvironment

import (
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

var layered = CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{
	{Source: SourceProcess, Values: map[string]string{"SHARED": "from-process", "ONLY_PROCESS": "p"}},
	{Source: SourceProjectEnv, Path: "/work/.env", Values: map[string]string{"SHARED": "from-project", "ONLY_PROJECT": "j"}},
	{Source: SourceUserEnv, Path: "/home/.dsh/.env", Values: map[string]string{"SHARED": "from-user", "ONLY_USER": "u"}},
})

func expectEntry(t *testing.T, got LaunchEnvironmentEntry, ok bool, want LaunchEnvironmentEntry) {
	t.Helper()
	if !ok || got != want {
		t.Fatalf("got %+v (%v), want %+v", got, ok, want)
	}
}

func expectAbsent(t *testing.T, got LaunchEnvironmentEntry, ok bool) {
	t.Helper()
	if ok {
		t.Fatalf("unexpected %+v", got)
	}
}

func TestLaunchedThroughSshClassifiesEachMarkerBySource(t *testing.T) {
	for _, name := range []string{"SSH_CONNECTION", "SSH_TTY"} {
		for _, source := range sourceOrder {
			snapshot := CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{{Source: source, Values: map[string]string{name: "ssh-marker"}}})
			if got := LaunchedThroughSsh(snapshot); got != (source == SourceProcess) {
				t.Errorf("%s from %s: %v", name, source, got)
			}
		}
	}
}

func TestKeepsAbsentOrEmptyInheritedMarkersLocal(t *testing.T) {
	for _, values := range []map[string]string{{}, {"SSH_CONNECTION": "", "SSH_TTY": ""}} {
		snapshot := CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{
			{Source: SourceProcess, Values: values},
			{Source: SourceProjectEnv, Values: map[string]string{"SSH_CONNECTION": "stale-connection"}},
			{Source: SourceUserEnv, Values: map[string]string{"SSH_TTY": "stale-tty"}},
		})
		if LaunchedThroughSsh(snapshot) {
			t.Errorf("%v classified as SSH", values)
		}
	}
}

func TestResolvesAcrossEveryLayerMostTrustedFirst(t *testing.T) {
	got, ok := layered.Get("SHARED")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "from-process", Source: SourceProcess})
	got, ok = layered.Get("ONLY_PROJECT")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "j", Source: SourceProjectEnv, Path: "/work/.env"})
	got, ok = layered.Get("ONLY_USER")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "u", Source: SourceUserEnv, Path: "/home/.dsh/.env"})
	got, ok = layered.Get("ABSENT")
	expectAbsent(t, got, ok)
}

func TestFiltersLayersWithoutChangingTheirTrustOrder(t *testing.T) {
	got, ok := layered.GetFrom("ONLY_PROJECT", []LaunchEnvironmentSource{SourceProcess, SourceUserEnv})
	expectAbsent(t, got, ok)
	got, ok = layered.GetFrom("SHARED", []LaunchEnvironmentSource{SourceUserEnv, SourceProcess})
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "from-process", Source: SourceProcess})
	got, ok = layered.GetFrom("SHARED", nil)
	expectAbsent(t, got, ok)
}

func TestCopiesEachLayer(t *testing.T) {
	values := map[string]string{"KEY": "first"}
	snapshot := CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{{Source: SourceProcess, Values: values}})
	values["KEY"] = "second"
	values["LATE"] = "added"
	got, ok := snapshot.Get("KEY")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "first", Source: SourceProcess})
	got, ok = snapshot.Get("LATE")
	expectAbsent(t, got, ok)
}

func TestKeepsAnEmptyValueAsAPresentValue(t *testing.T) {
	snapshot := CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{{Source: SourceProcess, Values: map[string]string{"EMPTY": ""}}})
	got, ok := snapshot.Get("EMPTY")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "", Source: SourceProcess})
}

func TestOrdersLookupsCanonicallyRegardlessOfConstructionOrder(t *testing.T) {
	reversed := CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{
		{Source: SourceUserEnv, Path: "/u", Values: map[string]string{"K": "u"}},
		{Source: SourceProcess, Values: map[string]string{"K": "p"}},
	})
	got, ok := reversed.Get("K")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "p", Source: SourceProcess})
}

func TestFoldsNamesOnWindows(t *testing.T) {
	saved := goos
	goos = "windows"
	defer func() { goos = saved }()
	snapshot := CreateLaunchEnvironmentSnapshot([]LaunchEnvironmentLayerInput{{Source: SourceProcess, Values: map[string]string{"Path": "x"}}})
	got, ok := snapshot.Get("PATH")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "x", Source: SourceProcess})
}

func TestReturnsTheLauncherSnapshotWhenTheProductCLIProvidedOne(t *testing.T) {
	root := cordis.Root()
	if _, err := root.Provide(LaunchEnvironmentKey, layered); err != nil {
		t.Fatal(err)
	}
	if LaunchEnvironmentOf(root) != layered {
		t.Fatal("not the provided snapshot")
	}
}

func TestFallsBackToTheInheritedEnvironmentAsTheOnlyLayer(t *testing.T) {
	t.Setenv("DSH_ENV_SPEC_FALLBACK", "ambient")
	got, ok := LaunchEnvironmentOf(cordis.Root()).Get("DSH_ENV_SPEC_FALLBACK")
	expectEntry(t, got, ok, LaunchEnvironmentEntry{Value: "ambient", Source: SourceProcess})
}
