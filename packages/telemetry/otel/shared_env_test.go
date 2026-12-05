// Go-only: the SDK shared environment configuration DSH inherits through
// getSharedConfigurationFromEnvironment('LOGS') (otlp-exporter-base 0.222.0).

package otel

import (
	"testing"
	"time"
)

func withEnv(t *testing.T, env map[string]string) {
	t.Helper()
	previous := lookupEnv
	lookupEnv = func(key string) (string, bool) { value, ok := env[key]; return value, ok }
	t.Cleanup(func() { lookupEnv = previous })
}

func TestSharedEnvironmentConfiguration(t *testing.T) {
	cases := []struct {
		name        string
		env         map[string]string
		options     LogExporterOptions
		timeout     time.Duration
		compression string
	}{
		{"defaults", nil, LogExporterOptions{}, 10 * time.Second, "none"},
		{"generic", map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "2500", "OTEL_EXPORTER_OTLP_COMPRESSION": " gzip "}, LogExporterOptions{}, 2500 * time.Millisecond, "gzip"},
		{"signal wins", map[string]string{
			"OTEL_EXPORTER_OTLP_TIMEOUT": "2500", "OTEL_EXPORTER_OTLP_LOGS_TIMEOUT": "0x10",
			"OTEL_EXPORTER_OTLP_COMPRESSION": "gzip", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION": "none",
		}, LogExporterOptions{}, 16 * time.Millisecond, "none"},
		{"invalid signal falls through", map[string]string{
			"OTEL_EXPORTER_OTLP_LOGS_TIMEOUT": "-1", "OTEL_EXPORTER_OTLP_TIMEOUT": "1e3",
			"OTEL_EXPORTER_OTLP_LOGS_COMPRESSION": "br", "OTEL_EXPORTER_OTLP_COMPRESSION": "gzip",
		}, LogExporterOptions{}, time.Second, "gzip"},
		{"invalid ignored", map[string]string{
			"OTEL_EXPORTER_OTLP_TIMEOUT": "Infinity", "OTEL_EXPORTER_OTLP_LOGS_TIMEOUT": "1_000",
			"OTEL_EXPORTER_OTLP_COMPRESSION": "GZIP", "OTEL_EXPORTER_OTLP_LOGS_COMPRESSION": "  ",
		}, LogExporterOptions{}, 10 * time.Second, "none"},
		{"fractional", map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": " 1.5 "}, LogExporterOptions{}, 1500 * time.Microsecond, "none"},
		{"explicit wins", map[string]string{"OTEL_EXPORTER_OTLP_TIMEOUT": "2500", "OTEL_EXPORTER_OTLP_COMPRESSION": "gzip"},
			LogExporterOptions{TimeoutMillis: 700, Compression: "none"}, 700 * time.Millisecond, "none"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withEnv(t, c.env)
			sender := newHTTPSender(c.options, 0)
			if sender.timeout != c.timeout || sender.options.Compression != c.compression {
				t.Fatalf("got %v %q, want %v %q", sender.timeout, sender.options.Compression, c.timeout, c.compression)
			}
		})
	}
}
