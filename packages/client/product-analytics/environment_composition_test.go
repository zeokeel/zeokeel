// Port of DSH packages/client/product-analytics/tests/environment-composition.host.e2e.ts:
// a real Host composition (otel + product-telemetry-otel + product analytics)
// adds real system metadata to one `desktop_app_launch` event and sends it to
// an isolated OTLP receiver.
//
// DSH drives this through `@deepseek-ai/dsh-loader-smoke` in a Node child with
// a `cordis.patch.yml` overlay; Go composes the same three rows directly on one
// kernel root (the patch overlay itself is the loader's business, already
// covered by third_party/loader and apps/cli).

//go:build linux || darwin || windows

package productanalytics

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	producttelemetryotel "github.com/zeokeel/zeokeel/packages/host/product-telemetry-otel"
	"github.com/zeokeel/zeokeel/packages/telemetry/otel"
)

// identityProvider is DSH's fixture `{ getDeviceIdentity: async () =>
// undefined }`: no device or user identity reaches the event.
type identityProvider struct{}

func (identityProvider) GetDeviceIdentity(context.Context) (map[string]any, error) { return nil, nil }

type identityPlugin struct{}

func (identityPlugin) Name() string { return "deepseekAccount-fixture" }
func (identityPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(cordis.NewServiceKey[DeviceIdentityProvider](DeepseekAccountServiceName), DeviceIdentityProvider(identityProvider{}))
	return err
}

// capturedBatch is one OTLP logs request the receiver saw.
type capturedBatch struct {
	ResourceLogs []struct {
		Resource struct {
			Attributes []struct {
				Key   string `json:"key"`
				Value struct {
					StringValue string `json:"stringValue"`
				} `json:"value"`
			} `json:"attributes"`
		} `json:"resource"`
		ScopeLogs []struct {
			LogRecords []struct {
				EventName  string `json:"eventName"`
				Attributes []struct {
					Key   string `json:"key"`
					Value struct {
						StringValue *string  `json:"stringValue"`
						IntValue    *float64 `json:"intValue"`
					} `json:"value"`
				} `json:"attributes"`
			} `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

func (b capturedBatch) fields() (map[string]any, []string) {
	fields := map[string]any{}
	var names []string
	for _, resource := range b.ResourceLogs {
		for _, scope := range resource.ScopeLogs {
			for _, record := range scope.LogRecords {
				names = append(names, record.EventName)
				for _, attribute := range record.Attributes {
					switch {
					case attribute.Value.StringValue != nil:
						fields[attribute.Key] = *attribute.Value.StringValue
					case attribute.Value.IntValue != nil:
						fields[attribute.Key] = *attribute.Value.IntValue
					default:
						fields[attribute.Key] = nil
					}
				}
			}
		}
	}
	return fields, names
}

func TestE2EEnvironmentCompositionThroughOTLP(t *testing.T) {
	var mu sync.Mutex
	var captured []capturedBatch
	received := make(chan struct{}, 4)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var batch capturedBatch
		if err := json.Unmarshal(body, &batch); err != nil {
			t.Errorf("collector body: %v", err)
		}
		mu.Lock()
		captured = append(captured, batch)
		mu.Unlock()
		select {
		case received <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	root := cordis.Root()
	defer func() { _ = root.DisposeAll() }()
	for _, step := range []struct {
		plugin cordis.Plugin
		config cordis.Value
	}{
		{identityPlugin{}, nil},
		{otel.Plugin{}, nil},
		{producttelemetryotel.Plugin{}, map[string]any{
			"endpoint": receiver.URL + "/logs", "serviceName": "dsh-environment-test",
			"serviceVersion": "synthetic-release", "compression": "none",
			"maxExportBatchSize": 1, "maxQueueSize": 8, "scheduledDelayMillis": 10,
		}},
		{&Plugin{}, map[string]any{"enabled": true, "appVersion": "synthetic-release"}},
	} {
		fiber, err := root.Plugin(step.plugin, step.config)
		if err == nil && fiber.State() != cordis.Active {
			err = fiber.Error()
		}
		if err != nil {
			t.Fatalf("%s: %v", step.plugin.Name(), err)
		}
	}
	analytics, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("environment analytics did not mount")
	}
	analytics.Report(ProductEvent{EventName: "desktop_app_launch", Timestamp: 1_800_000_000_000, Attributes: map[string]any{}})
	select {
	case <-received:
	case <-time.After(20 * time.Second):
		t.Fatal("the collector received no batch")
	}

	mu.Lock()
	batches := append([]capturedBatch(nil), captured...)
	mu.Unlock()
	var fields map[string]any
	var names []string
	for _, batch := range batches {
		next, nextNames := batch.fields()
		if fields == nil {
			fields = next
		}
		names = append(names, nextNames...)
	}
	if len(names) != 1 || names[0] != "desktop_app_launch" {
		t.Fatalf("events = %v", names)
	}
	// Real system metadata: DSH's reference map (memory_total_bytes and
	// cpu_logical_count come from the same `node:os` facts).
	reference := independentSystemReadings()
	for key, want := range reference {
		got, ok := fields[key].(float64)
		if !ok || got != want {
			t.Fatalf("%s = %v, want %v (fields %v)", key, fields[key], want, fields)
		}
	}
	if fields["app_version"] != "synthetic-release" {
		t.Fatalf("app_version = %v", fields["app_version"])
	}
	// Linux has no `sw_vers`-style static sources: those fields carry fixed
	// reasons in `missing_fields` (DSH's spec asserts their absence only on
	// macOS/Windows).
	if model, _ := fields["cpu_model"].(string); model == "" {
		t.Fatalf("cpu_model missing: %v", fields)
	}
	if name, _ := fields["os_name"].(string); name == "" {
		t.Fatalf("os_name missing: %v", fields)
	}
	if runtime.GOOS != "linux" {
		if _, ok := fields["os_arch"]; !ok {
			t.Fatalf("os_arch missing: %v", fields)
		}
		if _, ok := fields["missing_fields"]; ok {
			t.Fatalf("missing_fields on %s: %v", runtime.GOOS, fields)
		}
	}
	for _, absent := range []string{"device_id", "user_id"} {
		if _, ok := fields[absent]; ok {
			t.Fatalf("%s must be omitted", absent)
		}
	}
	encoded, _ := json.Marshal(batches)
	for _, forbidden := range []string{"serial_number", "hostname", "device_uuid", "environment_schema_version"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("the batch carries %s", forbidden)
		}
	}
}
