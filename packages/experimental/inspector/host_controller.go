// Port of DSH packages/experimental/inspector/src/host/bridge/controller.ts
// (startInspector and closeInspector).
//
// The Host controller owns the Worker and the Host observation source.

package inspector

import (
	"fmt"
)

// InspectorEndpoint is the addresses and browser bootstrap of one bound Worker.
type InspectorEndpoint struct {
	// HTTPURL is the Worker's discovery base URL.
	HTTPURL string
	// WebSocketDebuggerURL is the DevTools CDP WebSocket URL.
	WebSocketDebuggerURL string
	// DevtoolsFrontendURL is the devtools:// URL a browser can open.
	DevtoolsFrontendURL string
	// Client is the bootstrap injected into the browser page.
	Client ClientBootstrap
}

// InspectorHandle is the running Host-side Inspector owner.
type InspectorHandle struct {
	// Endpoint is the bound Worker's addresses.
	Endpoint InspectorEndpoint
	// Source is the Host observation source.
	Source *HostInspectorSource

	lifecycle *WorkerLifecycle
	observer  *FetchObserver
	stopMs    int
	closeOnce bool
	closed    error
}

// StartInspector starts the Worker, creates the Host source, and installs full
// fetch capture when configured.
func StartInspector(options *InspectorOptions) (*InspectorHandle, error) {
	spec, err := ResolveInspectorOptions(options)
	if err != nil {
		return nil, err
	}
	hostPort, workerPort := NewMessageChannel()
	clientProtocol := fmt.Sprintf("dsh-inspector-v%d-%s", InspectorProtocolVersion, RandomBase64URL(32))
	config := WorkerConfig{
		Host:                       spec.Host,
		StartPort:                  int64(spec.Port),
		TargetID:                   RandomUUID(),
		ClientToken:                clientProtocol,
		ClientOrigins:              spec.ClientOrigins,
		MaxSourceFrameBytes:        spec.MaxSourceFrameBytes,
		MaxSourceRecordsPerFrame:   spec.MaxSourceRecordsPerFrame,
		MaxRetainedRequests:        spec.MaxRetainedRequests,
		MaxJournalBytes:            spec.MaxJournalBytes,
		ClientRuntimeTimeoutMs:     spec.ClientRuntimeTimeoutMs,
		MaxClientSourceBytes:       spec.MaxClientSourceBytes,
		MaxCordisNodes:             spec.MaxCordisNodes,
		MaxDisconnectedCordisTrees: spec.MaxDisconnectedCordisTrees,
	}
	if _, err := ParseWorkerConfig(config.Object()); err != nil {
		return nil, err
	}
	lifecycle := StartWorkerLifecycle(config, workerPort)
	ready, err := lifecycle.WaitForReady(spec.StartupTimeoutMs)
	if err != nil {
		_ = lifecycle.Terminate()
		return nil, err
	}
	topics := append([]string{"*"}, NetworkTopics...)
	source, err := NewHostInspectorSource(hostPort, HostSourceOptions{
		Label:              "Host",
		Topics:             topics,
		MaxQueuedRecords:   spec.MaxQueuedRecords,
		MaxQueuedBytes:     spec.MaxQueuedBytes,
		MaxRecordsPerFrame: spec.MaxSourceRecordsPerFrame,
		MaxFrameBytes:      spec.MaxSourceFrameBytes,
		QueryTimeoutMs:     spec.QueryTimeoutMs,
	})
	if err != nil {
		hostPort.Close()
		_ = lifecycle.Terminate()
		return nil, err
	}
	authority := fmt.Sprintf("%s:%d", ready.Host, ready.Port)
	endpoint := InspectorEndpoint{
		HTTPURL:              fmt.Sprintf("http://%s/", authority),
		WebSocketDebuggerURL: fmt.Sprintf("ws://%s/devtools/page/%s", authority, ready.TargetID),
		DevtoolsFrontendURL: fmt.Sprintf(
			"devtools://devtools/bundled/devtools_app.html?ws=%s/devtools/page/%s&panel=elements&noJavaScriptCompletion=true",
			authority, ready.TargetID),
		Client: ClientBootstrap{
			Endpoint:                      fmt.Sprintf("ws://%s/ingest", authority),
			Protocol:                      clientProtocol,
			MaxQueuedRecords:              spec.MaxQueuedRecords,
			MaxQueuedBytes:                spec.MaxQueuedBytes,
			MaxRecordsPerFrame:            spec.MaxSourceRecordsPerFrame,
			MaxFrameBytes:                 spec.MaxSourceFrameBytes,
			ReconnectBaseMs:               spec.ClientReconnectBaseMs,
			ReconnectMaxMs:                spec.ClientReconnectMaxMs,
			QueryTimeoutMs:                spec.QueryTimeoutMs,
			MaxRuntimeObjectsPerSession:   spec.MaxClientRuntimeObjects,
			MaxRuntimePropertiesPerResult: spec.MaxClientRuntimeProperties,
			MaxClientSourceBytes:          spec.MaxClientSourceBytes,
			MaxCordisNodes:                spec.MaxCordisNodes,
		},
	}
	handle := &InspectorHandle{Endpoint: endpoint, Source: source, lifecycle: lifecycle, stopMs: spec.StopTimeoutMs}
	if spec.CaptureFetch {
		observer, err := InstallFetchObserver(source, FetchCaptureOptions{
			MaxRequestBodyBytes:  spec.MaxRequestBodyBytes,
			MaxResponseBodyBytes: spec.MaxResponseBodyBytes,
			MaxChunkBytes:        spec.MaxBodyChunkBytes,
		})
		if err != nil {
			source.Close()
			_ = lifecycle.Terminate()
			return nil, err
		}
		handle.observer = observer
	}
	return handle, nil
}

// Close stops capture, closes the Host source, and stops the Worker, reporting
// every failure in release order.
func (h *InspectorHandle) Close() error {
	if h.closeOnce {
		return h.closed
	}
	h.closeOnce = true
	failures := make([]error, 0, 3)
	if h.observer != nil {
		if err := h.observer.Stop(); err != nil {
			failures = append(failures, err)
		}
	}
	if h.Source != nil {
		h.Source.Close()
	}
	if h.lifecycle != nil {
		if err := h.lifecycle.Stop(h.stopMs); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		h.closed = fmt.Errorf("inspector: shutdown failed: %v", failures)
	}
	return h.closed
}
