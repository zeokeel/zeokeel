// Port of DSH packages/client/product-analytics/tests/environment.host.spec.ts.
// `node:os` and `queryEnvironment` are replaced through environmentHost.

package productanalytics

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"
)

type queryCall struct {
	command string
	args    []string
}

type fakeHost struct {
	environmentHost
	mu      sync.Mutex
	calls   []queryCall
	results []QueryResult
	all     *QueryResult
}

func newFakeHost() *fakeHost {
	h := &fakeHost{}
	cpus := make([]string, 20)
	for i := range cpus {
		cpus[i] = "Fixture CPU"
	}
	env := map[string]string{"SystemRoot": `C:\Windows`}
	h.environmentHost = environmentHost{
		platform: func() string { return "win32" },
		release:  func() (string, error) { return "10.0.26300", nil },
		totalmem: func() (uint64, error) { return 32 << 30, nil },
		cpus:     func() ([]string, error) { return cpus, nil },
		getenv:   func(key string) string { return env[key] },
		arch:     "x64",
	}
	h.query = func(command string, args []string, _ QueryOptions) QueryResult {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.calls = append(h.calls, queryCall{command, args})
		if h.all != nil {
			return *h.all
		}
		// Results are matched to the query script, since queries run in parallel.
		index := 0
		if len(args) == 4 && strings.Contains(decodeScript(args[3]), "Win32_Processor") {
			index = 1
		}
		if len(args) > 0 && args[0] == "-i" {
			index = 1
		}
		if index < len(h.results) {
			return h.results[index]
		}
		return QueryResult{Missing: ReasonQueryFailed}
	}
	return h
}

func decodeScript(encoded string) string {
	data, _ := base64.StdEncoding.DecodeString(encoded)
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(data[2*i:])
	}
	return string(utf16.Decode(units))
}

func (h *fakeHost) outputs(version, cpu any) {
	v, _ := json.Marshal(version)
	c, _ := json.Marshal(cpu)
	h.results = []QueryResult{{Stdout: string(v)}, {Stdout: string(c)}}
}

var (
	windowsFixture    = map[string]any{"major": 10, "minor": 0, "build": "26300", "revision": 9457}
	processorsFixture = []any{map[string]any{"cores": 8, "architecture": 9}, map[string]any{"cores": 6, "architecture": 9}}
)

const (
	macVersion = "ProductName: macOS\nProductVersion: 27.0.1\nBuildVersion: 26A434\n"
	macCPU     = "hw.physicalcpu: 8\nhw.optional.arm64: 1\n"
)

func with(base map[string]any, key string, value any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	out[key] = value
	return out
}

func toJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	data, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out
}

func expectMissing(t *testing.T, got EnvironmentAttributes, want map[string]MissingReason) {
	t.Helper()
	if !reflect.DeepEqual(got.MissingFields, want) {
		t.Fatalf("missing %v want %v", got.MissingFields, want)
	}
}

func TestWindowsRevisionAndPhysicalCores(t *testing.T) {
	h := newFakeHost()
	h.outputs(windowsFixture, processorsFixture)
	got := toJSON(t, h.collect(queryOptions()))
	want := map[string]any{
		"os_name": "windows", "os_version": "win32 10.0.26300", "os_version_full": "10.0.26300.9457", "os_build": "26300",
		"os_arch": "x64", "app_arch": "x64", "cpu_model": "Fixture CPU", "cpu_logical_count": float64(20),
		"cpu_physical_core_count": float64(14), "memory_total_bytes": float64(34359738368), "missing_fields": map[string]any{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	for _, call := range h.calls {
		if !strings.Contains(call.command, "powershell.exe") || !reflect.DeepEqual(call.args[:3], []string{"-NoProfile", "-NonInteractive", "-EncodedCommand"}) {
			t.Fatalf("call %+v", call)
		}
		script := decodeScript(call.args[3])
		for _, forbidden := range []string{"UUID", "SerialNumber", "ProductId", "Hostname", "Win32_ComputerSystemProduct"} {
			if strings.Contains(strings.ToLower(script), strings.ToLower(forbidden)) {
				t.Fatalf("script reads %s", forbidden)
			}
		}
	}
}

func TestWindowsRevisions(t *testing.T) {
	for _, revision := range []int{0, 9457, 9458} {
		h := newFakeHost()
		h.outputs(with(windowsFixture, "revision", revision), processorsFixture)
		if got := *h.collect(queryOptions()).OSVersionFull; got != "10.0.26300."+itoa(revision) {
			t.Fatalf("revision %d: %s", revision, got)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestWindowsMissingRevision(t *testing.T) {
	h := newFakeHost()
	h.outputs(with(windowsFixture, "revision", nil), processorsFixture)
	got := h.collect(queryOptions())
	if *got.OSBuild != "26300" || got.OSVersionFull != nil {
		t.Fatalf("%+v", got)
	}
	expectMissing(t, got, map[string]MissingReason{"os_version_full": "unavailable"})
}

func TestWindowsMissingBuildMajorMinor(t *testing.T) {
	h := newFakeHost()
	h.outputs(map[string]any{"major": nil, "minor": nil, "build": nil, "revision": nil}, processorsFixture)
	got := h.collect(queryOptions())
	expectMissing(t, got, map[string]MissingReason{"os_version_full": "unavailable", "os_build": "unavailable"})
	if *got.CPUPhysicalCoreCount != 14 {
		t.Fatal("cpu metadata discarded")
	}
}

func TestWindowsInvalidVersionJSON(t *testing.T) {
	for _, version := range []map[string]any{
		{"major": -1, "minor": 0, "build": "26300", "revision": 9457},
		with(windowsFixture, "revision", "9457"), with(windowsFixture, "build", "26300.9457"),
	} {
		h := newFakeHost()
		h.outputs(version, processorsFixture)
		got := h.collect(queryOptions())
		if got.MissingFields["os_version_full"] != "invalid-value" || got.MissingFields["os_build"] != "invalid-value" {
			t.Fatalf("%v: %v", version, got.MissingFields)
		}
	}
}

func TestWindowsInvalidCPUFields(t *testing.T) {
	for _, cpu := range []any{[]any{}, []any{map[string]any{"cores": 0, "architecture": 9}}, []any{map[string]any{"cores": "8", "architecture": 9}}} {
		h := newFakeHost()
		h.outputs(windowsFixture, cpu)
		expectMissing(t, h.collect(queryOptions()), map[string]MissingReason{"os_arch": "invalid-value", "cpu_physical_core_count": "invalid-value"})
	}
}

func TestWindowsUnavailableArchitecture(t *testing.T) {
	for _, architecture := range []any{nil, 99} {
		h := newFakeHost()
		h.outputs(windowsFixture, []any{map[string]any{"cores": nil, "architecture": architecture}})
		got := h.collect(queryOptions())
		expectMissing(t, got, map[string]MissingReason{"os_arch": "unavailable", "cpu_physical_core_count": "unavailable"})
		if got.CPUPhysicalCoreCount != nil {
			t.Fatal("cores reported")
		}
	}
}

func TestWindowsConflictingSocketArchitectures(t *testing.T) {
	h := newFakeHost()
	h.outputs(windowsFixture, []any{map[string]any{"cores": 4, "architecture": 9}, map[string]any{"cores": 4, "architecture": 12}})
	if h.collect(queryOptions()).MissingFields["os_arch"] != "unavailable" {
		t.Fatal("conflicting architectures merged")
	}
}

func TestWindowsNativeARM64(t *testing.T) {
	h := newFakeHost()
	h.outputs(windowsFixture, []any{map[string]any{"cores": 8, "architecture": 12}})
	got := h.collect(queryOptions())
	if *got.OSArch != "arm64" || got.AppArch != "x64" {
		t.Fatalf("%+v", got)
	}
}

func TestWindowsWithoutSystemRoot(t *testing.T) {
	h := newFakeHost()
	h.getenv = func(string) string { return "" }
	got := h.collect(queryOptions())
	if len(h.calls) != 0 {
		t.Fatal("queried without SystemRoot")
	}
	expectMissing(t, got, map[string]MissingReason{"os_version_full": "unavailable", "os_build": "unavailable", "os_arch": "unavailable", "cpu_physical_core_count": "unavailable"})
}

func TestQueryFailuresAreIsolated(t *testing.T) {
	for _, reason := range []MissingReason{ReasonTimeout, ReasonOutputLimit, ReasonQueryFailed} {
		h := newFakeHost()
		h.all = &QueryResult{Missing: reason}
		got := h.collect(queryOptions())
		if *got.CPUModel != "Fixture CPU" || *got.MemoryTotalBytes != 34359738368 {
			t.Fatal("local fields lost")
		}
		expectMissing(t, got, map[string]MissingReason{"os_version_full": reason, "os_build": reason, "os_arch": reason, "cpu_physical_core_count": reason})
	}
}

func TestMalformedJSONIsNotExposed(t *testing.T) {
	h := newFakeHost()
	h.all = &QueryResult{Stdout: "private output"}
	got := h.collect(queryOptions())
	data, _ := json.Marshal(got)
	if got.MissingFields["os_version_full"] != "invalid-value" || strings.Contains(string(data), "private") {
		t.Fatalf("%s", data)
	}
}

func darwinHost(version, cpu string) *fakeHost {
	h := newFakeHost()
	h.platform = func() string { return "darwin" }
	h.release = func() (string, error) { return "26.0.0", nil }
	h.results = []QueryResult{{Stdout: version}, {Stdout: cpu}}
	return h
}

func TestMacOSVersionAndArchitecture(t *testing.T) {
	for _, arm := range []string{"1", "", "0"} {
		cpu := "hw.physicalcpu: 8\n"
		if arm != "" {
			cpu = strings.Replace(macCPU, "arm64: 1", "arm64: "+arm, 1)
		}
		h := darwinHost(macVersion, cpu)
		got := h.collect(queryOptions())
		wantArch := "x64"
		if arm == "1" {
			wantArch = "arm64"
		}
		if got.OSName != "macos" || *got.OSVersion != "darwin 26.0.0" || *got.OSVersionFull != "27.0.1" || *got.OSBuild != "26A434" ||
			*got.OSArch != wantArch || *got.CPUPhysicalCoreCount != 8 || len(got.MissingFields) != 0 {
			t.Fatalf("arm=%q: %s", arm, toJSON(t, got))
		}
		calls := map[string][]string{}
		for _, call := range h.calls {
			calls[call.command] = call.args
		}
		if !reflect.DeepEqual(calls, map[string][]string{"/usr/bin/sw_vers": {}, "/usr/sbin/sysctl": {"-i", "hw.physicalcpu", "hw.optional.arm64"}}) {
			t.Fatalf("calls %v", calls)
		}
	}
}

func TestMacOSSecurityResponseSuffixes(t *testing.T) {
	if got := *darwinHost(macVersion+"ProductVersionExtra: (a)\n", macCPU).collect(queryOptions()).OSVersionFull; got != "27.0.1 (a)" {
		t.Fatal(got)
	}
	for _, extra := range []string{"", "ProductVersionExtra: (a)\n", "ProductVersionExtra:\n"} {
		version := strings.Replace(macVersion, "27.0.1", "13.4.1 (a)", 1) + extra
		if got := darwinHost(version, macCPU).collect(queryOptions()).OSVersionFull; got == nil || *got != "13.4.1 (a)" {
			t.Fatalf("extra %q: %v", extra, got)
		}
	}
	conflicting := strings.Replace(macVersion, "27.0.1", "13.4.1 (a)", 1) + "ProductVersionExtra: (b)\n"
	if darwinHost(conflicting, macCPU).collect(queryOptions()).MissingFields["os_version_full"] != "invalid-value" {
		t.Fatal("conflicting suffixes accepted")
	}
}

func TestMacOSInvalidMetadata(t *testing.T) {
	for _, stdout := range []string{"", "ProductVersion: garbage\nBuildVersion: private\nProductVersionExtra: invalid",
		"ProductVersion: 27.0.1\nBuildVersion: bad\nProductVersionExtra: invalid"} {
		got := darwinHost(stdout, "hw.physicalcpu: 0\nhw.optional.arm64: unknown").collect(queryOptions())
		expectMissing(t, got, map[string]MissingReason{"os_version_full": "invalid-value", "os_build": "invalid-value", "cpu_physical_core_count": "invalid-value", "os_arch": "invalid-value"})
	}
}

func TestMacOSQueryFailure(t *testing.T) {
	h := darwinHost("", "")
	h.all = &QueryResult{Missing: ReasonTimeout}
	expectMissing(t, h.collect(queryOptions()), map[string]MissingReason{"os_version_full": "timeout", "os_build": "timeout", "os_arch": "timeout", "cpu_physical_core_count": "timeout"})
}

func TestUnavailableMemoryAndCPUs(t *testing.T) {
	h := newFakeHost()
	h.totalmem = func() (uint64, error) { return 0, nil }
	h.cpus = func() ([]string, error) { return nil, nil }
	h.outputs(windowsFixture, processorsFixture)
	got := h.collect(queryOptions())
	if got.MemoryTotalBytes != nil {
		t.Fatal("zero memory reported")
	}
	for _, key := range []string{"memory_total_bytes", "cpu_model", "cpu_logical_count"} {
		if got.MissingFields[key] != "unavailable" {
			t.Fatalf("%s: %v", key, got.MissingFields)
		}
	}
}

func TestRefusedSynchronousSources(t *testing.T) {
	h := newFakeHost()
	refused := errors.New("source refused")
	h.totalmem = func() (uint64, error) { return 0, refused }
	h.cpus = func() ([]string, error) { return nil, refused }
	h.release = func() (string, error) { return "", refused }
	h.outputs(windowsFixture, processorsFixture)
	got := h.collect(queryOptions())
	for _, key := range []string{"os_version", "memory_total_bytes", "cpu_model", "cpu_logical_count"} {
		if got.MissingFields[key] != "unavailable" {
			t.Fatalf("%s: %v", key, got.MissingFields)
		}
	}
}

func TestUnsupportedPlatformQueriesNothing(t *testing.T) {
	h := newFakeHost()
	h.platform = func() string { return "linux" }
	got := h.collect(queryOptions())
	expectMissing(t, got, map[string]MissingReason{"os_version_full": "unsupported", "os_build": "unsupported", "os_arch": "unsupported", "cpu_physical_core_count": "unsupported"})
	if len(h.calls) != 0 {
		t.Fatal("queried on an unsupported platform")
	}
}

func TestRealHostCollectionDoesNotFail(t *testing.T) {
	got := CollectEnvironment(queryOptions())
	if got.OSName == "" || got.AppArch == "" {
		t.Fatalf("%+v", got)
	}
}
