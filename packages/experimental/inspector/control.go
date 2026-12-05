// Port of DSH packages/experimental/inspector/src/shared/bridge/messages/control.ts
// and src/shared/bridge/control-codec.ts.
//
// Host-to-Worker lifecycle messages, Worker readiness results, and the browser
// bootstrap injected into the page. Each decoder requires DSH's exact field set
// and renders DSH's error text.

package inspector

import (
	"net/url"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// WorkerConfig is the fully resolved Worker configuration.
type WorkerConfig struct {
	// Host is the loopback address the Worker binds.
	Host string
	// StartPort is the first port to bind; zero delegates to the OS.
	StartPort int64
	// TargetID is the synthetic page-target identity.
	TargetID string
	// ClientToken is the Client ingest protocol token.
	ClientToken string
	// ClientOrigins are the extra exact origins admitted to Client ingest.
	ClientOrigins []string
	// MaxSourceFrameBytes is the source-frame byte limit.
	MaxSourceFrameBytes int
	// MaxSourceRecordsPerFrame is the per-frame record bound.
	MaxSourceRecordsPerFrame int
	// MaxRetainedRequests is the retained fetch request bound.
	MaxRetainedRequests int
	// MaxJournalBytes is the retained fetch journal bound.
	MaxJournalBytes int
	// ClientRuntimeTimeoutMs bounds one Worker-to-Client Runtime request.
	ClientRuntimeTimeoutMs int
	// MaxClientSourceBytes bounds one Client script read.
	MaxClientSourceBytes int
	// MaxCordisNodes bounds one realm snapshot.
	MaxCordisNodes int
	// MaxDisconnectedCordisTrees bounds retained disconnected snapshots.
	MaxDisconnectedCordisTrees int
}

// Object renders the configuration in DSH field order.
func (c WorkerConfig) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"host", c.Host,
		"startPort", c.StartPort,
		"targetId", c.TargetID,
		"clientToken", c.ClientToken,
		"clientOrigins", stringValues(c.ClientOrigins),
		"maxSourceFrameBytes", c.MaxSourceFrameBytes,
		"maxSourceRecordsPerFrame", c.MaxSourceRecordsPerFrame,
		"maxRetainedRequests", c.MaxRetainedRequests,
		"maxJournalBytes", c.MaxJournalBytes,
		"clientRuntimeTimeoutMs", c.ClientRuntimeTimeoutMs,
		"maxClientSourceBytes", c.MaxClientSourceBytes,
		"maxCordisNodes", c.MaxCordisNodes,
		"maxDisconnectedCordisTrees", c.MaxDisconnectedCordisTrees,
	)
}

// ClientBootstrap is the browser bootstrap injected by the Host plugin.
type ClientBootstrap struct {
	// Endpoint is the Client ingest WebSocket URL.
	Endpoint string
	// Protocol is the per-start protocol token.
	Protocol string
	// MaxQueuedRecords bounds one Client producer queue.
	MaxQueuedRecords int
	// MaxQueuedBytes bounds one Client producer queue in bytes.
	MaxQueuedBytes int
	// MaxRecordsPerFrame bounds one Client batch.
	MaxRecordsPerFrame int
	// MaxFrameBytes bounds one Client frame.
	MaxFrameBytes int
	// ReconnectBaseMs is the initial reconnect backoff bound.
	ReconnectBaseMs int
	// ReconnectMaxMs is the maximum reconnect backoff bound.
	ReconnectMaxMs int
	// QueryTimeoutMs bounds one Client query.
	QueryTimeoutMs int
	// MaxRuntimeObjectsPerSession bounds retained Client Runtime handles.
	MaxRuntimeObjectsPerSession int
	// MaxRuntimePropertiesPerResult bounds one property result.
	MaxRuntimePropertiesPerResult int
	// MaxClientSourceBytes bounds one Client script read.
	MaxClientSourceBytes int
	// MaxCordisNodes bounds one Client realm snapshot.
	MaxCordisNodes int
}

// Object renders the bootstrap in DSH field order.
func (b ClientBootstrap) Object() *sessionformat.Object {
	return sessionformat.NewObject(
		"endpoint", b.Endpoint,
		"protocol", b.Protocol,
		"maxQueuedRecords", b.MaxQueuedRecords,
		"maxQueuedBytes", b.MaxQueuedBytes,
		"maxRecordsPerFrame", b.MaxRecordsPerFrame,
		"maxFrameBytes", b.MaxFrameBytes,
		"reconnectBaseMs", b.ReconnectBaseMs,
		"reconnectMaxMs", b.ReconnectMaxMs,
		"queryTimeoutMs", b.QueryTimeoutMs,
		"maxRuntimeObjectsPerSession", b.MaxRuntimeObjectsPerSession,
		"maxRuntimePropertiesPerResult", b.MaxRuntimePropertiesPerResult,
		"maxClientSourceBytes", b.MaxClientSourceBytes,
		"maxCordisNodes", b.MaxCordisNodes,
	)
}

// WorkerReady is the Worker endpoint readiness message.
type WorkerReady struct {
	// Host is the bound loopback address.
	Host string
	// Port is the bound port.
	Port int64
	// TargetID is the synthetic page-target identity.
	TargetID string
}

// Object renders the message in DSH field order.
func (r WorkerReady) Object() *sessionformat.Object {
	return sessionformat.NewObject("type", "ready", "host", r.Host, "port", r.Port, "targetId", r.TargetID)
}

// WorkerControl is one decoded Worker-to-Host control message. Type selects
// which field is meaningful.
type WorkerControl struct {
	// Type is "ready", "failure" or "stopped".
	Type string
	// Ready is set for "ready".
	Ready *WorkerReady
	// Failure is the startup or runtime failure text for "failure".
	Failure string
}

// ParseWorkerConfig decodes the structured Worker configuration.
func ParseWorkerConfig(value sessionformat.Value) (WorkerConfig, error) {
	record, err := ExactObject(value, []string{
		"host", "startPort", "targetId", "clientToken", "clientOrigins", "maxSourceFrameBytes",
		"maxSourceRecordsPerFrame", "maxRetainedRequests", "maxJournalBytes", "clientRuntimeTimeoutMs", "maxCordisNodes",
		"maxDisconnectedCordisTrees", "maxClientSourceBytes",
	}, "Worker config")
	if err != nil {
		return WorkerConfig{}, err
	}
	host, _ := record.Get("host")
	if hostText, ok := host.(string); !ok || hostText != "127.0.0.1" {
		return WorkerConfig{}, protocolError("Worker host must be 127.0.0.1")
	}
	targetID, _ := record.Get("targetId")
	targetText, targetOK := targetID.(string)
	if !targetOK || targetText == "" {
		return WorkerConfig{}, protocolError("Worker targetId must be a non-empty string")
	}
	clientToken, _ := record.Get("clientToken")
	tokenText, tokenOK := clientToken.(string)
	if !tokenOK || tokenText == "" {
		return WorkerConfig{}, protocolError("Worker clientToken must be a non-empty string")
	}
	origins, err := stringList(record.At("clientOrigins"), "Worker clientOrigins must be strings")
	if err != nil {
		return WorkerConfig{}, err
	}
	startPort, err := naturalProtocol(record.At("startPort"), "startPort", true)
	if err != nil {
		return WorkerConfig{}, err
	}
	if startPort > 65_535 {
		return WorkerConfig{}, protocolError("Worker startPort must not exceed 65535")
	}
	config := WorkerConfig{Host: host.(string), StartPort: startPort, TargetID: targetText,
		ClientToken: tokenText, ClientOrigins: origins}
	for _, field := range []struct {
		key   string
		zero  bool
		write func(int64)
	}{
		{"maxSourceFrameBytes", false, func(v int64) { config.MaxSourceFrameBytes = int(v) }},
		{"maxSourceRecordsPerFrame", false, func(v int64) { config.MaxSourceRecordsPerFrame = int(v) }},
		{"maxRetainedRequests", false, func(v int64) { config.MaxRetainedRequests = int(v) }},
		{"maxJournalBytes", false, func(v int64) { config.MaxJournalBytes = int(v) }},
		{"clientRuntimeTimeoutMs", false, func(v int64) { config.ClientRuntimeTimeoutMs = int(v) }},
		{"maxClientSourceBytes", false, func(v int64) { config.MaxClientSourceBytes = int(v) }},
		{"maxCordisNodes", false, func(v int64) { config.MaxCordisNodes = int(v) }},
		{"maxDisconnectedCordisTrees", true, func(v int64) { config.MaxDisconnectedCordisTrees = int(v) }},
	} {
		parsed, err := naturalProtocol(record.At(field.key), field.key, field.zero)
		if err != nil {
			return WorkerConfig{}, err
		}
		field.write(parsed)
	}
	return config, nil
}

// ParseHostControl decodes one Host-to-Worker lifecycle command.
func ParseHostControl(value sessionformat.Value) error {
	record, err := ExactObject(value, []string{"type"}, "Host control message")
	if err != nil {
		return err
	}
	kind, _ := record.Get("type")
	if kind != "shutdown" {
		return protocolError("unknown Host control message")
	}
	return nil
}

// ParseWorkerControl decodes one Worker-to-Host lifecycle event.
func ParseWorkerControl(value sessionformat.Value) (WorkerControl, error) {
	record, ok := plainObject(value)
	if !ok {
		return WorkerControl{}, protocolError("Worker control message must have a type")
	}
	kind, _ := record.Get("type")
	kindText, kindOK := kind.(string)
	if !kindOK {
		return WorkerControl{}, protocolError("Worker control message must have a type")
	}
	switch kindText {
	case "ready":
		if err := ExactKeys(record, []string{"type", "host", "port", "targetId"}, "Worker ready message"); err != nil {
			return WorkerControl{}, err
		}
		host, _ := record.Get("host")
		target, _ := record.Get("targetId")
		hostText, hostOK := host.(string)
		targetText, targetOK := target.(string)
		if !hostOK || !targetOK {
			return WorkerControl{}, protocolError("invalid Worker ready identity")
		}
		port, err := naturalProtocol(record.At("port"), "port", true)
		if err != nil {
			return WorkerControl{}, err
		}
		return WorkerControl{Type: kindText, Ready: &WorkerReady{Host: hostText, Port: port, TargetID: targetText}}, nil
	case "failure":
		if err := ExactKeys(record, []string{"type", "message"}, "Worker failure message"); err != nil {
			return WorkerControl{}, err
		}
		message, _ := record.Get("message")
		messageText, messageOK := message.(string)
		if !messageOK {
			return WorkerControl{}, protocolError("invalid Worker failure")
		}
		return WorkerControl{Type: kindText, Failure: messageText}, nil
	case "stopped":
		if err := ExactKeys(record, []string{"type"}, "Worker stopped message"); err != nil {
			return WorkerControl{}, err
		}
		return WorkerControl{Type: kindText}, nil
	default:
		return WorkerControl{}, protocolError("unknown Worker control message")
	}
}

// ParseClientBootstrap decodes the browser bootstrap and enforces DSH's
// loopback WebSocket endpoint rule.
func ParseClientBootstrap(value sessionformat.Value) (ClientBootstrap, error) {
	record, err := ExactObject(value, []string{
		"endpoint", "protocol", "maxQueuedRecords", "maxQueuedBytes", "maxRecordsPerFrame", "maxFrameBytes",
		"reconnectBaseMs", "reconnectMaxMs", "queryTimeoutMs", "maxRuntimeObjectsPerSession",
		"maxRuntimePropertiesPerResult", "maxCordisNodes", "maxClientSourceBytes",
	}, "Client bootstrap")
	if err != nil {
		return ClientBootstrap{}, err
	}
	endpointValue, _ := record.Get("endpoint")
	protocolValue, _ := record.Get("protocol")
	endpoint, endpointOK := endpointValue.(string)
	protocol, protocolOK := protocolValue.(string)
	if !endpointOK || !protocolOK {
		return ClientBootstrap{}, protocolError("Client bootstrap endpoint and protocol must be strings")
	}
	parsed, parseErr := url.Parse(endpoint)
	if parseErr != nil || !parsed.IsAbs() {
		return ClientBootstrap{}, protocolError("Client bootstrap endpoint must be an absolute URL")
	}
	if parsed.Scheme != "ws" || parsed.Hostname() != "127.0.0.1" {
		return ClientBootstrap{}, protocolError("Client bootstrap endpoint must use ws on 127.0.0.1")
	}
	if length := UTF16Length(protocol); length == 0 || length > 256 {
		return ClientBootstrap{}, protocolError("Client bootstrap protocol must contain 1 to 256 characters")
	}
	bootstrap := ClientBootstrap{Endpoint: endpoint, Protocol: protocol}
	for _, field := range []struct {
		key   string
		write func(int64)
	}{
		{"maxQueuedRecords", func(v int64) { bootstrap.MaxQueuedRecords = int(v) }},
		{"maxQueuedBytes", func(v int64) { bootstrap.MaxQueuedBytes = int(v) }},
		{"maxRecordsPerFrame", func(v int64) { bootstrap.MaxRecordsPerFrame = int(v) }},
		{"maxFrameBytes", func(v int64) { bootstrap.MaxFrameBytes = int(v) }},
		{"reconnectBaseMs", func(v int64) { bootstrap.ReconnectBaseMs = int(v) }},
		{"reconnectMaxMs", func(v int64) { bootstrap.ReconnectMaxMs = int(v) }},
		{"queryTimeoutMs", func(v int64) { bootstrap.QueryTimeoutMs = int(v) }},
		{"maxRuntimeObjectsPerSession", func(v int64) { bootstrap.MaxRuntimeObjectsPerSession = int(v) }},
		{"maxRuntimePropertiesPerResult", func(v int64) { bootstrap.MaxRuntimePropertiesPerResult = int(v) }},
		{"maxClientSourceBytes", func(v int64) { bootstrap.MaxClientSourceBytes = int(v) }},
		{"maxCordisNodes", func(v int64) { bootstrap.MaxCordisNodes = int(v) }},
	} {
		parsedValue, err := naturalProtocol(record.At(field.key), field.key, false)
		if err != nil {
			return ClientBootstrap{}, err
		}
		field.write(parsedValue)
	}
	if bootstrap.ReconnectMaxMs < bootstrap.ReconnectBaseMs {
		return ClientBootstrap{}, protocolError("reconnectMaxMs must be at least reconnectBaseMs")
	}
	return bootstrap, nil
}

func stringValues(values []string) []sessionformat.Value {
	items := make([]sessionformat.Value, len(values))
	for index, value := range values {
		items[index] = value
	}
	return items
}

func stringList(value sessionformat.Value, message string) ([]string, error) {
	switch items := value.(type) {
	case nil:
		return nil, protocolError(message)
	case []any:
		values := make([]string, len(items))
		for index, item := range items {
			text, ok := item.(string)
			if !ok {
				return nil, protocolError(message)
			}
			values[index] = text
		}
		return values, nil
	default:
		return nil, protocolError(message)
	}
}
