// Port of DSH packages/experimental/inspector/src/worker/cdp/domains/network/session.ts.
//
// CDP Network projection over the Worker-owned normalized network store.

package inspector

import (
	"encoding/base64"
	"fmt"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// NetworkSink is the CDP session slice used by the Network domain.
type NetworkSink interface {
	// SendEvent pushes one CDP event.
	SendEvent(method string, params *sessionformat.Object)
}

type pendingNetworkStart struct {
	event NetworkStoreEvent
}

// NetworkDomain projects retained and live network observations into
// connection-local CDP state.
type NetworkDomain struct {
	store *NetworkStore

	mutex            sync.Mutex
	enabled          map[NetworkSink]struct{}
	streamedRequests map[NetworkSink]map[string]struct{}
	pendingStarts    map[NetworkSink]map[string]pendingNetworkStart
	requestTypes     map[NetworkSink]map[string]string
	unsubscribe      func()
}

// NewNetworkDomain creates the projection over the normalized store.
func NewNetworkDomain(store *NetworkStore) *NetworkDomain {
	domain := &NetworkDomain{
		store: store, enabled: map[NetworkSink]struct{}{},
		streamedRequests: map[NetworkSink]map[string]struct{}{},
		pendingStarts:    map[NetworkSink]map[string]pendingNetworkStart{},
		requestTypes:     map[NetworkSink]map[string]string{},
	}
	domain.unsubscribe = store.Subscribe(func(event NetworkStoreEvent) { domain.receive(event) })
	return domain
}

// Enable enables Network for one DevTools connection and replays retained
// lifecycle events.
func (d *NetworkDomain) Enable(session NetworkSink) {
	d.mutex.Lock()
	if _, exists := d.enabled[session]; exists {
		d.mutex.Unlock()
		return
	}
	d.enabled[session] = struct{}{}
	d.pendingStarts[session] = map[string]pendingNetworkStart{}
	d.requestTypes[session] = map[string]string{}
	d.mutex.Unlock()
	for _, event := range d.store.Replay() {
		d.send(session, event)
	}
}

// Disable stops Network events for one DevTools connection.
func (d *NetworkDomain) Disable(session NetworkSink) {
	d.mutex.Lock()
	delete(d.enabled, session)
	delete(d.streamedRequests, session)
	delete(d.pendingStarts, session)
	delete(d.requestTypes, session)
	d.mutex.Unlock()
}

// Detach forgets a closed DevTools connection.
func (d *NetworkDomain) Detach(session NetworkSink) { d.Disable(session) }

// Close releases the repository subscription and every connection-local state.
func (d *NetworkDomain) Close() {
	if d.unsubscribe != nil {
		d.unsubscribe()
		d.unsubscribe = nil
	}
	d.mutex.Lock()
	d.enabled = map[NetworkSink]struct{}{}
	d.streamedRequests = map[NetworkSink]map[string]struct{}{}
	d.pendingStarts = map[NetworkSink]map[string]pendingNetworkStart{}
	d.requestTypes = map[NetworkSink]map[string]string{}
	d.mutex.Unlock()
}

// Handle handles one Worker-local Network method.
func (d *NetworkDomain) Handle(
	method string,
	params *sessionformat.Object,
	session NetworkSink,
) (*sessionformat.Object, error) {
	switch method {
	case "Network.enable":
		d.Enable(session)
		return sessionformat.NewObject(), nil
	case "Network.disable":
		d.Disable(session)
		return sessionformat.NewObject(), nil
	case "Network.getResponseBody":
		body, err := d.store.ResponseBody(params.At("requestId"))
		if err != nil {
			return nil, err
		}
		result := sessionformat.NewObject(
			"body", base64.StdEncoding.EncodeToString(body.Bytes),
			"base64Encoded", true,
			"dshInspectorTruncated", body.Truncated,
		)
		if body.CaptureError != nil {
			result.Set("dshInspectorCaptureError", *body.CaptureError)
		}
		return result, nil
	case "Network.getRequestPostData":
		body, err := d.store.RequestBody(params.At("requestId"))
		if err != nil {
			return nil, err
		}
		result := sessionformat.NewObject(
			"postData", string(body.Bytes),
			"dshInspectorTruncated", body.Truncated,
		)
		if body.CaptureError != nil {
			result.Set("dshInspectorCaptureError", *body.CaptureError)
		}
		return result, nil
	case "Network.streamResourceContent":
		requestID, ok := params.At("requestId").(string)
		if !ok {
			return nil, fmt.Errorf("Network requestId must be a string")
		}
		body, err := d.store.ResponseBody(params.At("requestId"))
		if err != nil {
			return nil, err
		}
		if !body.Complete {
			d.mutex.Lock()
			requests, ok := d.streamedRequests[session]
			if !ok {
				requests = map[string]struct{}{}
				d.streamedRequests[session] = requests
			}
			requests[requestID] = struct{}{}
			d.mutex.Unlock()
		}
		return sessionformat.NewObject("bufferedData", base64.StdEncoding.EncodeToString(body.Bytes)), nil
	case "Network.setCacheDisabled", "Network.setBypassServiceWorker", "Network.setExtraHTTPHeaders",
		"Network.clearBrowserCache", "Network.clearBrowserCookies":
		return sessionformat.NewObject(), nil
	default:
		return nil, fmt.Errorf("unsupported Network method %s", method)
	}
}

func (d *NetworkDomain) receive(event NetworkStoreEvent) {
	if event.Type == NetworkEventRequestEvicted {
		d.mutex.Lock()
		for session, requests := range d.streamedRequests {
			delete(requests, event.RequestKey)
			if len(requests) == 0 {
				delete(d.streamedRequests, session)
			}
		}
		for _, requests := range d.pendingStarts {
			delete(requests, event.RequestKey)
		}
		for _, requests := range d.requestTypes {
			delete(requests, event.RequestKey)
		}
		sessions := make([]NetworkSink, 0, len(d.enabled))
		for session := range d.enabled {
			sessions = append(sessions, session)
		}
		d.mutex.Unlock()
		_ = sessions
		return
	}
	d.mutex.Lock()
	sessions := make([]NetworkSink, 0, len(d.enabled))
	for session := range d.enabled {
		sessions = append(sessions, session)
	}
	d.mutex.Unlock()
	for _, session := range sessions {
		d.send(session, event)
	}
}

func (d *NetworkDomain) send(session NetworkSink, event NetworkStoreEvent) {
	timestamp := (event.TimestampMs - TimeOriginMs()) / 1_000
	switch event.Type {
	case NetworkEventRequestStarted:
		d.mutex.Lock()
		if pending, ok := d.pendingStarts[session]; ok {
			pending[event.RequestKey] = pendingNetworkStart{event: event}
		}
		d.mutex.Unlock()
		return
	case NetworkEventResponseReceived:
		resourceType := "Fetch"
		if event.MimeType == "text/event-stream" {
			resourceType = "EventSource"
		}
		d.sendRequestStart(session, event.RequestKey, resourceType)
		encodedDataLength := float64(0)
		if resourceType == "EventSource" {
			encodedDataLength = -1
		}
		session.SendEvent("Network.responseReceived", sessionformat.NewObject(
			"requestId", event.RequestID,
			"loaderId", "dsh-inspector-loader",
			"frameId", "dsh-inspector-host-frame",
			"timestamp", timestamp,
			"type", resourceType,
			"response", sessionformat.NewObject(
				"url", event.URL,
				"status", float64(event.Status),
				"statusText", event.StatusText,
				"headers", cdpHeaders(event.Headers),
				"mimeType", event.MimeType,
				"connectionReused", false,
				"connectionId", float64(0),
				"encodedDataLength", encodedDataLength,
				"securityState", "neutral",
			),
		))
		return
	case NetworkEventSourceMessage:
		session.SendEvent("Network.eventSourceMessageReceived", sessionformat.NewObject(
			"requestId", event.RequestID,
			"timestamp", timestamp,
			"eventName", event.EventName,
			"eventId", event.EventID,
			"data", event.Data,
		))
		return
	case NetworkEventResponseData:
		params := sessionformat.NewObject(
			"requestId", event.RequestID,
			"timestamp", timestamp,
			"dataLength", float64(event.ByteLength),
			"encodedDataLength", float64(event.ByteLength),
		)
		d.mutex.Lock()
		streamed := d.streamedRequests[session]
		_, isStreamed := streamed[event.RequestKey]
		d.mutex.Unlock()
		if isStreamed {
			params.Set("data", event.Data)
		}
		session.SendEvent("Network.dataReceived", params)
		return
	case NetworkEventRequestFinished:
		d.sendRequestStart(session, event.RequestKey, "Fetch")
		session.SendEvent("Network.loadingFinished", sessionformat.NewObject(
			"requestId", event.RequestID,
			"timestamp", timestamp,
			"encodedDataLength", float64(event.EncodedDataLength),
			"dshInspectorTruncated", event.Truncated,
		))
		d.stopRequest(session, event.RequestKey)
		return
	case NetworkEventRequestFailed:
		d.sendRequestStart(session, event.RequestKey, "Fetch")
		resourceType := "Fetch"
		d.mutex.Lock()
		if types, ok := d.requestTypes[session]; ok {
			if recorded, ok := types[event.RequestKey]; ok {
				resourceType = recorded
			}
		}
		d.mutex.Unlock()
		session.SendEvent("Network.loadingFailed", sessionformat.NewObject(
			"requestId", event.RequestID,
			"timestamp", timestamp,
			"type", resourceType,
			"errorText", event.ErrorText,
			"canceled", event.Canceled,
		))
		d.stopRequest(session, event.RequestKey)
		return
	}
}

func (d *NetworkDomain) sendRequestStart(session NetworkSink, requestKey string, resourceType string) {
	d.mutex.Lock()
	pending, ok := d.pendingStarts[session]
	if !ok {
		d.mutex.Unlock()
		return
	}
	start, started := pending[requestKey]
	if !started {
		d.mutex.Unlock()
		return
	}
	delete(pending, requestKey)
	if types, ok := d.requestTypes[session]; ok {
		types[requestKey] = resourceType
	}
	d.mutex.Unlock()
	session.SendEvent("Network.requestWillBeSent", sessionformat.NewObject(
		"requestId", start.event.RequestID,
		"loaderId", "dsh-inspector-loader",
		"documentURL", "dsh://host",
		"request", sessionformat.NewObject(
			"url", start.event.URL,
			"method", start.event.Method,
			"headers", cdpHeaders(start.event.Headers),
			"hasPostData", start.event.HasBody,
		),
		"timestamp", (start.event.TimestampMs-TimeOriginMs())/1_000,
		"wallTime", start.event.WallTimeMs/1_000,
		"initiator", sessionformat.NewObject("type", "other"),
		"type", resourceType,
	))
}

func (d *NetworkDomain) stopRequest(session NetworkSink, requestKey string) {
	d.mutex.Lock()
	if streamed, ok := d.streamedRequests[session]; ok {
		delete(streamed, requestKey)
		if len(streamed) == 0 {
			delete(d.streamedRequests, session)
		}
	}
	if pending, ok := d.pendingStarts[session]; ok {
		delete(pending, requestKey)
	}
	if types, ok := d.requestTypes[session]; ok {
		delete(types, requestKey)
	}
	d.mutex.Unlock()
}

func cdpHeaders(entries [][2]string) *sessionformat.Object {
	headers := sessionformat.NewObject()
	for _, entry := range entries {
		if previous, ok := headers.Get(entry[0]); ok {
			headers.Set(entry[0], fmt.Sprintf("%v\n%s", previous, entry[1]))
			continue
		}
		headers.Set(entry[0], entry[1])
	}
	return headers
}
