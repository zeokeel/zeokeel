// Port of DSH packages/experimental/inspector/src/host/bridge/controller.ts
// (options and defaults) and src/index.ts (the plugin config schema).
//
// Every deployment-varying Inspector choice is validated here with DSH's
// messages and defaults; the plugin's Schemastery config resolves to the same
// values through ConfigSchema.

package inspector

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Library defaults (DSH controller.ts constants).
const (
	DefaultMaxRequestBodyBytes        = 8 * 1024 * 1024
	DefaultMaxResponseBodyBytes       = 32 * 1024 * 1024
	DefaultMaxBodyChunkBytes          = 48 * 1024
	DefaultMaxJournalBytes            = 256 * 1024 * 1024
	DefaultMaxRetainedRequests        = 2_000
	DefaultMaxSourceFrameBytes        = 128 * 1024
	DefaultMaxSourceRecordsPerFrame   = 128
	DefaultMaxQueuedRecords           = 2_048
	DefaultMaxQueuedBytes             = 16 * 1024 * 1024
	DefaultStartupTimeoutMs           = 10_000
	DefaultStopTimeoutMs              = 5_000
	DefaultClientReconnectBaseMs      = 250
	DefaultClientReconnectMaxMs       = 5_000
	DefaultClientRuntimeTimeoutMs     = 30_000
	DefaultQueryTimeoutMs             = 10_000
	DefaultMaxClientRuntimeObjects    = 10_000
	DefaultMaxClientRuntimeProperties = 2_000
	DefaultMaxClientSourceBytes       = 8 * 1024 * 1024
	DefaultMaxCordisNodes             = 2_048
	DefaultMaxDisconnectedCordisTrees = 8
	// DefaultPort is the plugin config's first port to bind.
	DefaultPort = 9_230
	// MaxPort is the largest accepted port.
	MaxPort = 65_535
)

// InspectorOptions are the user-facing Host options; every memory and lifecycle
// bound is configurable. A nil pointer means "use the library default", which is
// DSH's `undefined` member.
type InspectorOptions struct {
	// Host is the loopback address used by the Worker endpoint.
	Host *string
	// Port is the first port to bind; occupied ports advance until one is free.
	Port *int
	// ClientOrigins are extra exact browser origins admitted to Client ingest.
	ClientOrigins []string
	// CaptureFetch observes outbound HTTP made through the process default
	// transport.
	CaptureFetch *bool
	// MaxRequestBodyBytes is the request-body prefix retained for one fetch.
	MaxRequestBodyBytes *int
	// MaxResponseBodyBytes is the response-body prefix retained for one fetch.
	MaxResponseBodyBytes *int
	// MaxBodyChunkBytes is the largest raw slice encoded into one observation.
	MaxBodyChunkBytes *int
	// MaxJournalBytes is the total retained request and response body budget.
	MaxJournalBytes *int
	// MaxRetainedRequests bounds active and completed retained fetches.
	MaxRetainedRequests *int
	// MaxSourceFrameBytes bounds one source transport frame.
	MaxSourceFrameBytes *int
	// MaxSourceRecordsPerFrame bounds one observation batch.
	MaxSourceRecordsPerFrame *int
	// MaxQueuedRecords bounds one producer queue.
	MaxQueuedRecords *int
	// MaxQueuedBytes bounds one producer queue in bytes.
	MaxQueuedBytes *int
	// StartupTimeoutMs bounds Worker readiness.
	StartupTimeoutMs *int
	// StopTimeoutMs is the grace period before a stopping Worker is terminated.
	StopTimeoutMs *int
	// ClientReconnectBaseMs bounds the initial randomized reconnect delay.
	ClientReconnectBaseMs *int
	// ClientReconnectMaxMs bounds the maximum randomized reconnect delay.
	ClientReconnectMaxMs *int
	// ClientRuntimeTimeoutMs bounds one Worker-to-Client Runtime request.
	ClientRuntimeTimeoutMs *int
	// QueryTimeoutMs bounds one non-CDP semantic query.
	QueryTimeoutMs *int
	// MaxClientRuntimeObjects bounds retained Client Runtime handles.
	MaxClientRuntimeObjects *int
	// MaxClientRuntimeProperties bounds one Client property result.
	MaxClientRuntimeProperties *int
	// MaxClientSourceBytes bounds one Client script or source-map read.
	MaxClientSourceBytes *int
	// MaxCordisNodes bounds one realm snapshot.
	MaxCordisNodes *int
	// MaxDisconnectedCordisTrees bounds retained disconnected snapshots.
	MaxDisconnectedCordisTrees *int
}

// InspectorSpec is the fully resolved configuration of one running Inspector.
type InspectorSpec struct {
	Host                       string
	Port                       int
	ClientOrigins              []string
	CaptureFetch               bool
	MaxRequestBodyBytes        int
	MaxResponseBodyBytes       int
	MaxBodyChunkBytes          int
	MaxJournalBytes            int
	MaxRetainedRequests        int
	MaxSourceFrameBytes        int
	MaxSourceRecordsPerFrame   int
	MaxQueuedRecords           int
	MaxQueuedBytes             int
	StartupTimeoutMs           int
	StopTimeoutMs              int
	ClientReconnectBaseMs      int
	ClientReconnectMaxMs       int
	ClientRuntimeTimeoutMs     int
	QueryTimeoutMs             int
	MaxClientRuntimeObjects    int
	MaxClientRuntimeProperties int
	MaxClientSourceBytes       int
	MaxCordisNodes             int
	MaxDisconnectedCordisTrees int
}

// ResolveInspectorOptions resolves and validates all deployment-varying choices.
func ResolveInspectorOptions(options *InspectorOptions) (InspectorSpec, error) {
	if options == nil {
		options = &InspectorOptions{}
	}
	spec := InspectorSpec{
		Host:                       "127.0.0.1",
		ClientOrigins:              append([]string{}, options.ClientOrigins...),
		CaptureFetch:               true,
		MaxRequestBodyBytes:        DefaultMaxRequestBodyBytes,
		MaxResponseBodyBytes:       DefaultMaxResponseBodyBytes,
		MaxBodyChunkBytes:          DefaultMaxBodyChunkBytes,
		MaxJournalBytes:            DefaultMaxJournalBytes,
		MaxRetainedRequests:        DefaultMaxRetainedRequests,
		MaxSourceFrameBytes:        DefaultMaxSourceFrameBytes,
		MaxSourceRecordsPerFrame:   DefaultMaxSourceRecordsPerFrame,
		MaxQueuedRecords:           DefaultMaxQueuedRecords,
		MaxQueuedBytes:             DefaultMaxQueuedBytes,
		StartupTimeoutMs:           DefaultStartupTimeoutMs,
		StopTimeoutMs:              DefaultStopTimeoutMs,
		ClientReconnectBaseMs:      DefaultClientReconnectBaseMs,
		ClientReconnectMaxMs:       DefaultClientReconnectMaxMs,
		ClientRuntimeTimeoutMs:     DefaultClientRuntimeTimeoutMs,
		QueryTimeoutMs:             DefaultQueryTimeoutMs,
		MaxClientRuntimeObjects:    DefaultMaxClientRuntimeObjects,
		MaxClientRuntimeProperties: DefaultMaxClientRuntimeProperties,
		MaxClientSourceBytes:       DefaultMaxClientSourceBytes,
		MaxCordisNodes:             DefaultMaxCordisNodes,
		MaxDisconnectedCordisTrees: DefaultMaxDisconnectedCordisTrees,
	}
	if options.Host != nil {
		spec.Host = *options.Host
	}
	if options.CaptureFetch != nil {
		spec.CaptureFetch = *options.CaptureFetch
	}
	if err := resolveNatural("port", options.Port, true, &spec.Port); err != nil {
		return InspectorSpec{}, err
	}
	if spec.Port > MaxPort {
		return InspectorSpec{}, fmt.Errorf("inspector: port must not exceed 65535")
	}
	for _, field := range []struct {
		name   string
		value  *int
		zero   bool
		target *int
	}{
		{"maxRequestBodyBytes", options.MaxRequestBodyBytes, false, &spec.MaxRequestBodyBytes},
		{"maxResponseBodyBytes", options.MaxResponseBodyBytes, false, &spec.MaxResponseBodyBytes},
		{"maxBodyChunkBytes", options.MaxBodyChunkBytes, false, &spec.MaxBodyChunkBytes},
		{"maxJournalBytes", options.MaxJournalBytes, false, &spec.MaxJournalBytes},
		{"maxRetainedRequests", options.MaxRetainedRequests, false, &spec.MaxRetainedRequests},
		{"maxSourceFrameBytes", options.MaxSourceFrameBytes, false, &spec.MaxSourceFrameBytes},
		{"maxSourceRecordsPerFrame", options.MaxSourceRecordsPerFrame, false, &spec.MaxSourceRecordsPerFrame},
		{"maxQueuedRecords", options.MaxQueuedRecords, false, &spec.MaxQueuedRecords},
		{"maxQueuedBytes", options.MaxQueuedBytes, false, &spec.MaxQueuedBytes},
		{"startupTimeoutMs", options.StartupTimeoutMs, false, &spec.StartupTimeoutMs},
		{"stopTimeoutMs", options.StopTimeoutMs, false, &spec.StopTimeoutMs},
		{"clientReconnectBaseMs", options.ClientReconnectBaseMs, false, &spec.ClientReconnectBaseMs},
		{"clientReconnectMaxMs", options.ClientReconnectMaxMs, false, &spec.ClientReconnectMaxMs},
		{"clientRuntimeTimeoutMs", options.ClientRuntimeTimeoutMs, false, &spec.ClientRuntimeTimeoutMs},
		{"queryTimeoutMs", options.QueryTimeoutMs, false, &spec.QueryTimeoutMs},
		{"maxClientRuntimeObjects", options.MaxClientRuntimeObjects, false, &spec.MaxClientRuntimeObjects},
		{"maxClientRuntimeProperties", options.MaxClientRuntimeProperties, false, &spec.MaxClientRuntimeProperties},
		{"maxClientSourceBytes", options.MaxClientSourceBytes, false, &spec.MaxClientSourceBytes},
		{"maxCordisNodes", options.MaxCordisNodes, false, &spec.MaxCordisNodes},
		{"maxDisconnectedCordisTrees", options.MaxDisconnectedCordisTrees, true, &spec.MaxDisconnectedCordisTrees},
	} {
		if err := resolveNatural(field.name, field.value, field.zero, field.target); err != nil {
			return InspectorSpec{}, err
		}
	}
	largestEncodedChunk := (spec.MaxBodyChunkBytes+2)/3*4 + 4_096
	if largestEncodedChunk > spec.MaxSourceFrameBytes {
		return InspectorSpec{}, fmt.Errorf("inspector: maxSourceFrameBytes cannot carry one base64 body chunk")
	}
	if MaxStatePayloadBytes(spec.MaxSourceFrameBytes) <= 0 {
		return InspectorSpec{}, fmt.Errorf("inspector: maxSourceFrameBytes cannot carry a Cordis tree snapshot")
	}
	if spec.ClientReconnectMaxMs < spec.ClientReconnectBaseMs {
		return InspectorSpec{}, fmt.Errorf("inspector: clientReconnectMaxMs must be at least clientReconnectBaseMs")
	}
	for _, origin := range spec.ClientOrigins {
		canonical, err := canonicalOrigin(origin)
		if err != nil || canonical != origin {
			return InspectorSpec{}, fmt.Errorf("inspector: client origin must be canonical: %s", origin)
		}
	}
	return spec, nil
}

func resolveNatural(name string, value *int, zero bool, target *int) error {
	if value == nil {
		return nil
	}
	number, err := naturalInspector(float64(*value), name, zero)
	if err != nil {
		return err
	}
	*target = int(number)
	return nil
}

// canonicalOrigin serializes a WHATWG origin: lowercased scheme and host with
// default ports removed.
func canonicalOrigin(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("missing scheme or host")
	}
	host := strings.ToLower(parsed.Host)
	if (scheme == "http" && strings.HasSuffix(host, ":80")) ||
		(scheme == "https" && strings.HasSuffix(host, ":443")) {
		host = host[:strings.LastIndex(host, ":")]
	}
	if parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", fmt.Errorf("not an origin")
	}
	return scheme + "://" + host, nil
}

// Config is the Host plugin configuration: the resolved options plus the exact
// browser origins admitted to the Client ingest socket.
type Config struct {
	// Host is the loopback address used by the Worker endpoint.
	Host string `json:"host"`
	// Port is the first port to bind; occupied ports advance until one is free.
	Port int `json:"port"`
	// ClientOrigins are extra exact browser origins admitted to Client ingest.
	ClientOrigins []string `json:"clientOrigins"`
	// CaptureFetch observes outbound HTTP through the process default transport.
	CaptureFetch bool `json:"captureFetch"`
	// MaxRequestBodyBytes is the request-body prefix retained for one fetch.
	MaxRequestBodyBytes int `json:"maxRequestBodyBytes"`
	// MaxResponseBodyBytes is the response-body prefix retained for one fetch.
	MaxResponseBodyBytes int `json:"maxResponseBodyBytes"`
	// MaxBodyChunkBytes is the largest raw slice encoded into one observation.
	MaxBodyChunkBytes int `json:"maxBodyChunkBytes"`
	// MaxJournalBytes is the total retained request and response body budget.
	MaxJournalBytes int `json:"maxJournalBytes"`
	// MaxRetainedRequests bounds active and completed retained fetches.
	MaxRetainedRequests int `json:"maxRetainedRequests"`
	// MaxSourceFrameBytes bounds one source transport frame.
	MaxSourceFrameBytes int `json:"maxSourceFrameBytes"`
	// MaxSourceRecordsPerFrame bounds one observation batch.
	MaxSourceRecordsPerFrame int `json:"maxSourceRecordsPerFrame"`
	// MaxQueuedRecords bounds one producer queue.
	MaxQueuedRecords int `json:"maxQueuedRecords"`
	// MaxQueuedBytes bounds one producer queue in bytes.
	MaxQueuedBytes int `json:"maxQueuedBytes"`
	// StartupTimeoutMs bounds Worker readiness.
	StartupTimeoutMs int `json:"startupTimeoutMs"`
	// StopTimeoutMs is the grace period before a stopping Worker is terminated.
	StopTimeoutMs int `json:"stopTimeoutMs"`
	// ClientReconnectBaseMs bounds the initial randomized reconnect delay.
	ClientReconnectBaseMs int `json:"clientReconnectBaseMs"`
	// ClientReconnectMaxMs bounds the maximum randomized reconnect delay.
	ClientReconnectMaxMs int `json:"clientReconnectMaxMs"`
	// ClientRuntimeTimeoutMs bounds one Worker-to-Client Runtime request.
	ClientRuntimeTimeoutMs int `json:"clientRuntimeTimeoutMs"`
	// QueryTimeoutMs bounds one non-CDP semantic query.
	QueryTimeoutMs int `json:"queryTimeoutMs"`
	// MaxClientRuntimeObjects bounds retained Client Runtime handles.
	MaxClientRuntimeObjects int `json:"maxClientRuntimeObjects"`
	// MaxClientRuntimeProperties bounds one Client property result.
	MaxClientRuntimeProperties int `json:"maxClientRuntimeProperties"`
	// MaxClientSourceBytes bounds one Client script or source-map read.
	MaxClientSourceBytes int `json:"maxClientSourceBytes"`
	// MaxCordisNodes bounds one realm snapshot.
	MaxCordisNodes int `json:"maxCordisNodes"`
	// MaxDisconnectedCordisTrees bounds retained disconnected snapshots.
	MaxDisconnectedCordisTrees int `json:"maxDisconnectedCordisTrees"`
}

// ConfigSchema is DSH `Config` (src/index.ts).
var ConfigSchema = schemastery.Object(
	schemastery.Field("host", schemastery.Const("127.0.0.1").Default("127.0.0.1")),
	schemastery.Field("port", schemastery.Natural().Max(MaxPort).Default(DefaultPort)),
	schemastery.Field("clientOrigins", schemastery.Array(schemastery.String()).Default([]any{})),
	schemastery.Field("captureFetch", schemastery.Boolean().Default(true)),
	schemastery.Field("maxRequestBodyBytes", schemastery.Natural().Min(1).Default(DefaultMaxRequestBodyBytes)),
	schemastery.Field("maxResponseBodyBytes", schemastery.Natural().Min(1).Default(DefaultMaxResponseBodyBytes)),
	schemastery.Field("maxBodyChunkBytes", schemastery.Natural().Min(1).Default(DefaultMaxBodyChunkBytes)),
	schemastery.Field("maxJournalBytes", schemastery.Natural().Min(1).Default(DefaultMaxJournalBytes)),
	schemastery.Field("maxRetainedRequests", schemastery.Natural().Min(1).Default(DefaultMaxRetainedRequests)),
	schemastery.Field("maxSourceFrameBytes", schemastery.Natural().Min(1).Default(DefaultMaxSourceFrameBytes)),
	schemastery.Field("maxSourceRecordsPerFrame", schemastery.Natural().Min(1).Default(DefaultMaxSourceRecordsPerFrame)),
	schemastery.Field("maxQueuedRecords", schemastery.Natural().Min(1).Default(DefaultMaxQueuedRecords)),
	schemastery.Field("maxQueuedBytes", schemastery.Natural().Min(1).Default(DefaultMaxQueuedBytes)),
	schemastery.Field("startupTimeoutMs", schemastery.Natural().Min(1).Default(DefaultStartupTimeoutMs)),
	schemastery.Field("stopTimeoutMs", schemastery.Natural().Min(1).Default(DefaultStopTimeoutMs)),
	schemastery.Field("clientReconnectBaseMs", schemastery.Natural().Min(1).Default(DefaultClientReconnectBaseMs)),
	schemastery.Field("clientReconnectMaxMs", schemastery.Natural().Min(1).Default(DefaultClientReconnectMaxMs)),
	schemastery.Field("clientRuntimeTimeoutMs", schemastery.Natural().Min(1).Default(DefaultClientRuntimeTimeoutMs)),
	schemastery.Field("queryTimeoutMs", schemastery.Natural().Min(1).Default(DefaultQueryTimeoutMs)),
	schemastery.Field("maxClientRuntimeObjects", schemastery.Natural().Min(1).Default(DefaultMaxClientRuntimeObjects)),
	schemastery.Field("maxClientRuntimeProperties", schemastery.Natural().Min(1).Default(DefaultMaxClientRuntimeProperties)),
	schemastery.Field("maxClientSourceBytes", schemastery.Natural().Min(1).Default(DefaultMaxClientSourceBytes)),
	schemastery.Field("maxCordisNodes", schemastery.Natural().Min(1).Default(DefaultMaxCordisNodes)),
	schemastery.Field("maxDisconnectedCordisTrees", schemastery.Natural().Default(DefaultMaxDisconnectedCordisTrees)),
)

// ResolveConfig validates a raw config against ConfigSchema, fills the defaults
// and decodes it.
func ResolveConfig(value any) (Config, error) {
	resolved, err := ConfigSchema.Validate(value)
	if err != nil {
		return Config{}, err
	}
	var config Config
	if err := schemastery.Decode(resolved, &config); err != nil {
		return Config{}, err
	}
	return config, nil
}

// Options converts the resolved plugin config into InspectorOptions.
func (c Config) Options() InspectorOptions {
	return InspectorOptions{
		Host:                       &c.Host,
		Port:                       &c.Port,
		ClientOrigins:              c.ClientOrigins,
		CaptureFetch:               &c.CaptureFetch,
		MaxRequestBodyBytes:        &c.MaxRequestBodyBytes,
		MaxResponseBodyBytes:       &c.MaxResponseBodyBytes,
		MaxBodyChunkBytes:          &c.MaxBodyChunkBytes,
		MaxJournalBytes:            &c.MaxJournalBytes,
		MaxRetainedRequests:        &c.MaxRetainedRequests,
		MaxSourceFrameBytes:        &c.MaxSourceFrameBytes,
		MaxSourceRecordsPerFrame:   &c.MaxSourceRecordsPerFrame,
		MaxQueuedRecords:           &c.MaxQueuedRecords,
		MaxQueuedBytes:             &c.MaxQueuedBytes,
		StartupTimeoutMs:           &c.StartupTimeoutMs,
		StopTimeoutMs:              &c.StopTimeoutMs,
		ClientReconnectBaseMs:      &c.ClientReconnectBaseMs,
		ClientReconnectMaxMs:       &c.ClientReconnectMaxMs,
		ClientRuntimeTimeoutMs:     &c.ClientRuntimeTimeoutMs,
		QueryTimeoutMs:             &c.QueryTimeoutMs,
		MaxClientRuntimeObjects:    &c.MaxClientRuntimeObjects,
		MaxClientRuntimeProperties: &c.MaxClientRuntimeProperties,
		MaxClientSourceBytes:       &c.MaxClientSourceBytes,
		MaxCordisNodes:             &c.MaxCordisNodes,
		MaxDisconnectedCordisTrees: &c.MaxDisconnectedCordisTrees,
	}
}
