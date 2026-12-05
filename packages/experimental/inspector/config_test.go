// DSH tests/plugin.host.spec.ts, tests/port-selection.host.spec.ts and the
// option-validation cases of tests/shared-validation.host.spec.ts.

package inspector

import (
	"strings"
	"testing"
)

func intPointer(value int) *int { return &value }

func TestResolveInspectorOptionsAppliesLibraryDefaults(t *testing.T) {
	spec, err := ResolveInspectorOptions(nil)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Host != "127.0.0.1" || spec.Port != 0 || !spec.CaptureFetch || spec.ClientOrigins == nil {
		t.Fatalf("defaults: %+v", spec)
	}
	checks := map[string][2]int{
		"maxRequestBodyBytes":        {spec.MaxRequestBodyBytes, 8 * 1024 * 1024},
		"maxResponseBodyBytes":       {spec.MaxResponseBodyBytes, 32 * 1024 * 1024},
		"maxBodyChunkBytes":          {spec.MaxBodyChunkBytes, 48 * 1024},
		"maxJournalBytes":            {spec.MaxJournalBytes, 256 * 1024 * 1024},
		"maxRetainedRequests":        {spec.MaxRetainedRequests, 2_000},
		"maxSourceFrameBytes":        {spec.MaxSourceFrameBytes, 128 * 1024},
		"maxSourceRecordsPerFrame":   {spec.MaxSourceRecordsPerFrame, 128},
		"maxQueuedRecords":           {spec.MaxQueuedRecords, 2_048},
		"maxQueuedBytes":             {spec.MaxQueuedBytes, 16 * 1024 * 1024},
		"startupTimeoutMs":           {spec.StartupTimeoutMs, 10_000},
		"stopTimeoutMs":              {spec.StopTimeoutMs, 5_000},
		"clientReconnectBaseMs":      {spec.ClientReconnectBaseMs, 250},
		"clientReconnectMaxMs":       {spec.ClientReconnectMaxMs, 5_000},
		"clientRuntimeTimeoutMs":     {spec.ClientRuntimeTimeoutMs, 30_000},
		"queryTimeoutMs":             {spec.QueryTimeoutMs, 10_000},
		"maxClientRuntimeObjects":    {spec.MaxClientRuntimeObjects, 10_000},
		"maxClientRuntimeProperties": {spec.MaxClientRuntimeProperties, 2_000},
		"maxClientSourceBytes":       {spec.MaxClientSourceBytes, 8 * 1024 * 1024},
		"maxCordisNodes":             {spec.MaxCordisNodes, 2_048},
		"maxDisconnectedCordisTrees": {spec.MaxDisconnectedCordisTrees, 8},
	}
	for name, pair := range checks {
		if pair[0] != pair[1] {
			t.Fatalf("%s = %d, want %d", name, pair[0], pair[1])
		}
	}
}

func TestResolveInspectorOptionsRejectsContradictions(t *testing.T) {
	cases := []struct {
		name    string
		options *InspectorOptions
		want    string
	}{
		{"port", &InspectorOptions{Port: intPointer(65_536)}, "port must not exceed 65535"},
		{"chunk frame", &InspectorOptions{MaxBodyChunkBytes: intPointer(96 * 1024)}, "cannot carry one base64 body chunk"},
		{"frame state", &InspectorOptions{MaxSourceFrameBytes: intPointer(5_000), MaxBodyChunkBytes: intPointer(1)}, "cannot carry a Cordis tree snapshot"},
		{"reconnect", &InspectorOptions{
			ClientReconnectBaseMs: intPointer(500), ClientReconnectMaxMs: intPointer(250),
		}, "clientReconnectMaxMs must be at least clientReconnectBaseMs"},
		{"origin", &InspectorOptions{ClientOrigins: []string{"http://localhost:3000/"}}, "client origin must be canonical"},
		{"negative", &InspectorOptions{MaxQueuedRecords: intPointer(-1)}, "maxQueuedRecords must be a positive safe integer"},
	}
	for _, testCase := range cases {
		_, err := ResolveInspectorOptions(testCase.options)
		if err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Fatalf("%s: want %q, got %v", testCase.name, testCase.want, err)
		}
	}
}

func TestResolveInspectorOptionsAcceptsCanonicalLoopbackOrigin(t *testing.T) {
	spec, err := ResolveInspectorOptions(&InspectorOptions{ClientOrigins: []string{"http://127.0.0.1:5173"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.ClientOrigins) != 1 || spec.ClientOrigins[0] != "http://127.0.0.1:5173" {
		t.Fatalf("origins = %v", spec.ClientOrigins)
	}
}

func TestConfigSchemaMatchesDSHDefaults(t *testing.T) {
	config, err := ResolveConfig(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if config.Host != "127.0.0.1" || config.Port != 9_230 || !config.CaptureFetch {
		t.Fatalf("config defaults: %+v", config)
	}
	if config.MaxSourceFrameBytes != DefaultMaxSourceFrameBytes || config.MaxCordisNodes != DefaultMaxCordisNodes {
		t.Fatalf("limit defaults: %+v", config)
	}
	if config.ClientOrigins == nil || len(config.ClientOrigins) != 0 {
		t.Fatalf("clientOrigins = %v", config.ClientOrigins)
	}
	resolved, err := ConfigSchema.Validate(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	shape := resolved.(map[string]any)
	for _, key := range []string{
		"host", "port", "clientOrigins", "captureFetch", "maxRequestBodyBytes", "maxResponseBodyBytes",
		"maxBodyChunkBytes", "maxJournalBytes", "maxRetainedRequests", "maxSourceFrameBytes",
		"maxSourceRecordsPerFrame", "maxQueuedRecords", "maxQueuedBytes", "startupTimeoutMs", "stopTimeoutMs",
		"clientReconnectBaseMs", "clientReconnectMaxMs", "clientRuntimeTimeoutMs", "queryTimeoutMs",
		"maxClientRuntimeObjects", "maxClientRuntimeProperties", "maxClientSourceBytes", "maxCordisNodes",
		"maxDisconnectedCordisTrees",
	} {
		if _, ok := shape[key]; !ok {
			t.Fatalf("Config schema is missing %s", key)
		}
	}
}

func TestPluginNameAndInjection(t *testing.T) {
	if Name != "experimental-inspector" {
		t.Fatalf("name = %s", Name)
	}
	injection := (&Plugin{}).Inject()
	if len(injection) != 2 || injection[0] != "webServer" || injection[1] != "connection" {
		t.Fatalf("inject = %v", injection)
	}
	if PackageName != "@deepseek-ai/dsh-experimental-inspector" {
		t.Fatalf("package name = %s", PackageName)
	}
}
