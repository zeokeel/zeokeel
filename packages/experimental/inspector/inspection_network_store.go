// Port of DSH packages/experimental/inspector/src/worker/inspection/network-store.ts.
//
// Worker-owned repository of normalized fetch observations and captured bodies.

package inspector

import (
	"encoding/base64"
	"fmt"
	"sync"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// NetworkStoreOptions is the bounded retention policy for observed requests.
type NetworkStoreOptions struct {
	// MaxRetainedRequests bounds live requests.
	MaxRetainedRequests int
	// MaxJournalBytes bounds retained lifecycle events and body bytes.
	MaxJournalBytes int
}

// CapturedNetworkBody is captured body data returned without a CDP
// representation.
type CapturedNetworkBody struct {
	// Bytes is the retained body prefix.
	Bytes []byte
	// Truncated reports omitted bytes.
	Truncated bool
	// CaptureError explains a capture failure.
	CaptureError *string
	// Complete reports a finished request.
	Complete bool
}

// NetworkStoreEvent is one transport-independent change emitted by the network
// repository.
type NetworkStoreEvent struct {
	// Type is the event kind.
	Type string
	// RequestKey is the Worker-owned request identity.
	RequestKey string
	// RequestID is the public request id.
	RequestID string
	// TimestampMs is the wall-clock observation time.
	TimestampMs float64
	// WallTimeMs is the request wall-clock start.
	WallTimeMs float64
	// URL is the request URL.
	URL string
	// Method is the request method.
	Method string
	// Headers are the ordered header entries.
	Headers [][2]string
	// HasBody reports a request body.
	HasBody bool
	// Status is the response status.
	Status int64
	// StatusText is the response status text.
	StatusText string
	// MimeType is the normalized response MIME type.
	MimeType string
	// Data is one captured body chunk (base64).
	Data string
	// ByteLength is the chunk length.
	ByteLength int64
	// EventName is the SSE event type.
	EventName string
	// EventID is the SSE event id.
	EventID string
	// EncodedDataLength is the transferred length.
	EncodedDataLength int64
	// Truncated reports omitted body bytes.
	Truncated bool
	// ErrorText explains a failure.
	ErrorText string
	// Canceled reports an aborted request.
	Canceled bool
}

// Network event types.
const (
	NetworkEventRequestStarted   = "request-started"
	NetworkEventResponseReceived = "response-received"
	NetworkEventResponseData     = "response-data"
	NetworkEventSourceMessage    = "event-source-message"
	NetworkEventRequestFinished  = "request-finished"
	NetworkEventRequestFailed    = "request-failed"
	NetworkEventRequestEvicted   = "request-evicted"
)

type capturedRequest struct {
	key                  string
	requestID            string
	sourceID             string
	requestBody          []byte
	responseBody         []byte
	requestBodyBytes     int
	responseBodyBytes    int
	requestBodyTruncated bool
	responseBodyTrunc    bool
	requestCaptureError  *string
	responseCaptureError *string
	responseSeen         bool
	completed            bool
	eventSourceParser    *InspectorEventSourceParser
	nextEventSourceID    int
}

// NetworkStore is a validated Network observation store independent of CDP
// connection state.
type NetworkStore struct {
	options NetworkStoreOptions
	mutex   sync.Mutex

	topics       map[string]struct{}
	requests     map[string]*capturedRequest
	order        []string
	journal      []NetworkStoreEvent
	completed    []string
	listeners    []func(NetworkStoreEvent)
	journalBytes int
}

// NewNetworkStore creates an empty store.
func NewNetworkStore(options NetworkStoreOptions) *NetworkStore {
	topics := map[string]struct{}{}
	for _, topic := range FetchTopics {
		topics[topic] = struct{}{}
	}
	return &NetworkStore{options: options, topics: topics, requests: map[string]*capturedRequest{}}
}

// Topics implements RecordConsumer.
func (s *NetworkStore) Topics() []string { return FetchTopics }

// Replace replaces all retained state for one source generation.
func (s *NetworkStore) Replace(source SourceDescriptor, records []IngestedRecord) {
	s.Close(source, "source state replaced")
	s.Append(source, records)
}

// Append applies later records.
func (s *NetworkStore) Append(source SourceDescriptor, records []IngestedRecord) {
	for _, record := range records {
		if _, accepted := s.topics[record.Topic]; !accepted {
			continue
		}
		func() {
			// A malformed domain payload loses only that observation; later
			// records remain independently useful.
			defer func() { _ = recover() }()
			_ = s.ingest(source, record)
		}()
	}
}

// Close fails every unfinished request of one closed generation.
func (s *NetworkStore) Close(source SourceDescriptor, reason string) {
	s.mutex.Lock()
	var events []NetworkStoreEvent
	for _, request := range s.requests {
		if request.sourceID != source.SourceID || request.completed {
			continue
		}
		request.completed = true
		events = append(events, NetworkStoreEvent{
			Type: NetworkEventRequestFailed, RequestKey: request.key, RequestID: request.requestID,
			TimestampMs: TimeOriginMs() + nowMonotonicMs(), ErrorText: reason, Canceled: true,
		})
		s.completed = append(s.completed, request.key)
	}
	s.mutex.Unlock()
	for _, event := range events {
		s.publish(event)
	}
	s.enforceRetention()
}

// Replay reads retained request lifecycle events in observation order.
func (s *NetworkStore) Replay() []NetworkStoreEvent {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	events := make([]NetworkStoreEvent, len(s.journal))
	copy(events, s.journal)
	return events
}

// Subscribe observes live request changes and eviction.
func (s *NetworkStore) Subscribe(listener func(NetworkStoreEvent)) func() {
	s.mutex.Lock()
	s.listeners = append(s.listeners, listener)
	index := len(s.listeners) - 1
	s.mutex.Unlock()
	return func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		if index < len(s.listeners) {
			s.listeners = append(s.listeners[:index], s.listeners[index+1:]...)
		}
	}
}

// RequestBody reads one retained request body.
func (s *NetworkStore) RequestBody(requestID sessionformat.Value) (CapturedNetworkBody, error) {
	request, err := s.requestByID(requestID)
	if err != nil {
		return CapturedNetworkBody{}, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return capturedBody(request.requestBody, request.requestBodyTruncated, request.requestCaptureError, request.completed), nil
}

// ResponseBody reads one retained response body after response headers arrived.
func (s *NetworkStore) ResponseBody(requestID sessionformat.Value) (CapturedNetworkBody, error) {
	request, err := s.requestByID(requestID)
	if err != nil {
		return CapturedNetworkBody{}, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if !request.responseSeen {
		return CapturedNetworkBody{}, fmt.Errorf("response headers have not arrived")
	}
	return capturedBody(request.responseBody, request.responseBodyTrunc, request.responseCaptureError, request.completed), nil
}

// Dispose releases subscribers and all retained request data.
func (s *NetworkStore) Dispose() {
	s.mutex.Lock()
	s.listeners = nil
	s.requests = map[string]*capturedRequest{}
	s.order = nil
	s.journal = nil
	s.completed = nil
	s.journalBytes = 0
	s.mutex.Unlock()
}

func (s *NetworkStore) ingest(source SourceDescriptor, record IngestedRecord) error {
	payload, ok := plainObject(record.Payload)
	if !ok {
		return fmt.Errorf("fetch payload must be an object")
	}
	localID, err := networkStringField(payload, "requestId")
	if err != nil {
		return err
	}
	key := source.SourceID + ":" + source.Generation + ":" + localID
	timestampMs := source.TimeOriginMs + record.MonotonicMs
	s.mutex.Lock()
	_, exists := s.requests[key]
	s.mutex.Unlock()
	if record.Topic == "fetch/start" {
		if exists {
			return fmt.Errorf("fetch observation reused an active request id")
		}
		wallTime, err := networkNumberField(payload, "wallTimeMs")
		if err != nil {
			return err
		}
		url, err := networkStringField(payload, "url")
		if err != nil {
			return err
		}
		method, err := networkStringField(payload, "method")
		if err != nil {
			return err
		}
		headers, err := networkHeaderField(payload, "headers")
		if err != nil {
			return err
		}
		hasBody, err := networkBooleanField(payload, "hasBody")
		if err != nil {
			return err
		}
		s.mutex.Lock()
		s.requests[key] = &capturedRequest{key: key, requestID: key, sourceID: source.SourceID}
		s.order = append(s.order, key)
		s.mutex.Unlock()
		s.publish(NetworkStoreEvent{
			Type: NetworkEventRequestStarted, RequestKey: key, RequestID: key, TimestampMs: timestampMs,
			WallTimeMs: wallTime, URL: url, Method: method, Headers: headers, HasBody: hasBody,
		})
		s.enforceRetention()
		return nil
	}
	s.mutex.Lock()
	request := s.requests[key]
	s.mutex.Unlock()
	if request == nil {
		return nil
	}
	switch record.Topic {
	case "fetch/request-body-chunk":
		data, err := networkStringField(payload, "data")
		if err != nil {
			return err
		}
		_, err = s.appendBody(request, "request", data)
		return err
	case "fetch/request-body-end":
		truncated, err := networkBooleanField(payload, "truncated")
		if err != nil {
			return err
		}
		captureError, err := networkOptionalStringField(payload, "captureError")
		if err != nil {
			return err
		}
		s.mutex.Lock()
		request.requestBodyTruncated = request.requestBodyTruncated || truncated
		if captureError != nil {
			request.requestCaptureError = captureError
		}
		s.mutex.Unlock()
		return nil
	case "fetch/response":
		url, err := networkStringField(payload, "url")
		if err != nil {
			return err
		}
		status, err := networkNumberField(payload, "status")
		if err != nil {
			return err
		}
		statusText, err := networkStringField(payload, "statusText")
		if err != nil {
			return err
		}
		headers, err := networkHeaderField(payload, "headers")
		if err != nil {
			return err
		}
		mimeType, err := networkStringField(payload, "mimeType")
		if err != nil {
			return err
		}
		lowered := lowerASCII(mimeType)
		s.mutex.Lock()
		request.responseSeen = true
		if lowered == "text/event-stream" {
			request.eventSourceParser = NewInspectorEventSourceParser()
		} else {
			request.eventSourceParser = nil
		}
		s.mutex.Unlock()
		s.publish(NetworkStoreEvent{
			Type: NetworkEventResponseReceived, RequestKey: key, RequestID: request.requestID,
			TimestampMs: timestampMs, URL: url, Status: int64(status), StatusText: statusText,
			Headers: headers, MimeType: lowered,
		})
		return nil
	case "fetch/response-body-chunk":
		data, err := networkStringField(payload, "data")
		if err != nil {
			return err
		}
		bytes, err := s.appendBody(request, "response", data)
		if err != nil {
			return err
		}
		s.mutex.Lock()
		parser := request.eventSourceParser
		var parsed []InspectorEventSourceMessage
		if parser != nil {
			parsed = parser.Push(bytes)
		}
		messages := make([]NetworkStoreEvent, 0, len(parsed))
		for _, message := range parsed {
			request.nextEventSourceID++
			messages = append(messages, NetworkStoreEvent{
				Type: NetworkEventSourceMessage, RequestKey: key, RequestID: request.requestID,
				TimestampMs: timestampMs, EventName: message.EventName,
				EventID: fmt.Sprintf("%d", request.nextEventSourceID), Data: message.Data,
			})
		}
		s.mutex.Unlock()
		for _, message := range messages {
			s.publish(message)
		}
		s.emit(NetworkStoreEvent{
			Type: NetworkEventResponseData, RequestKey: key, RequestID: request.requestID,
			TimestampMs: timestampMs, Data: data, ByteLength: int64(len(bytes)),
		})
		return nil
	case "fetch/end":
		truncated, err := networkBooleanField(payload, "responseBodyTruncated")
		if err != nil {
			return err
		}
		captureError, err := networkOptionalStringField(payload, "responseCaptureError")
		if err != nil {
			return err
		}
		s.mutex.Lock()
		request.responseBodyTrunc = request.responseBodyTrunc || truncated
		if captureError != nil {
			request.responseCaptureError = captureError
		}
		encoded := int64(request.responseBodyBytes)
		trunc := request.responseBodyTrunc
		s.mutex.Unlock()
		s.complete(request, NetworkStoreEvent{
			Type: NetworkEventRequestFinished, RequestKey: key, RequestID: request.requestID,
			TimestampMs: timestampMs, EncodedDataLength: encoded, Truncated: trunc,
		})
		return nil
	case "fetch/error":
		s.mutex.Lock()
		completed := request.completed
		s.mutex.Unlock()
		if completed {
			return nil
		}
		message, err := networkStringField(payload, "message")
		if err != nil {
			return err
		}
		canceled, err := networkBooleanField(payload, "canceled")
		if err != nil {
			return err
		}
		s.mutex.Lock()
		if request.responseSeen {
			request.responseBodyTrunc = true
			captureError := message
			request.responseCaptureError = &captureError
		}
		s.mutex.Unlock()
		s.complete(request, NetworkStoreEvent{
			Type: NetworkEventRequestFailed, RequestKey: key, RequestID: request.requestID,
			TimestampMs: timestampMs, ErrorText: message, Canceled: canceled,
		})
		return nil
	}
	return nil
}

func (s *NetworkStore) appendBody(request *capturedRequest, side string, encoded string) ([]byte, error) {
	bytes, err := decodeCanonicalBase64(encoded)
	if err != nil {
		return nil, err
	}
	s.evictCompletedFor(len(bytes), request.key)
	s.mutex.Lock()
	remaining := s.options.MaxJournalBytes - s.journalBytes
	if remaining < 0 {
		remaining = 0
	}
	retained := len(bytes)
	if retained > remaining {
		retained = remaining
	}
	if side == "request" {
		if retained > 0 {
			request.requestBody = append(request.requestBody, bytes[:retained]...)
		}
		request.requestBodyBytes += retained
		if retained < len(bytes) {
			request.requestBodyTruncated = true
		}
	} else {
		if retained > 0 {
			request.responseBody = append(request.responseBody, bytes[:retained]...)
		}
		request.responseBodyBytes += retained
		if retained < len(bytes) {
			request.responseBodyTrunc = true
		}
	}
	s.journalBytes += retained
	s.mutex.Unlock()
	s.enforceRetention()
	return bytes, nil
}

func (s *NetworkStore) complete(request *capturedRequest, event NetworkStoreEvent) {
	s.mutex.Lock()
	completed := request.completed
	if !completed {
		request.completed = true
	}
	s.mutex.Unlock()
	if completed {
		return
	}
	s.publish(event)
	s.mutex.Lock()
	s.completed = append(s.completed, request.key)
	s.mutex.Unlock()
	s.enforceRetention()
}

func (s *NetworkStore) publish(event NetworkStoreEvent) {
	s.mutex.Lock()
	s.journal = append(s.journal, event)
	s.mutex.Unlock()
	s.emit(event)
}

func (s *NetworkStore) emit(event NetworkStoreEvent) {
	s.mutex.Lock()
	listeners := append([]func(NetworkStoreEvent){}, s.listeners...)
	s.mutex.Unlock()
	for _, listener := range listeners {
		func() {
			defer func() { _ = recover() }()
			listener(event)
		}()
	}
}

func (s *NetworkStore) enforceRetention() {
	for {
		s.mutex.Lock()
		exceeded := len(s.requests) > s.options.MaxRetainedRequests || s.journalBytes > s.options.MaxJournalBytes
		if !exceeded {
			s.mutex.Unlock()
			return
		}
		key := ""
		if len(s.completed) > 0 {
			key = s.completed[0]
			s.completed = s.completed[1:]
		} else {
			for _, candidate := range s.order {
				if _, ok := s.requests[candidate]; ok {
					key = candidate
					break
				}
			}
		}
		request := s.requests[key]
		if request == nil {
			s.mutex.Unlock()
			return
		}
		completed := request.completed
		if !completed {
			request.completed = true
		}
		requestID := request.requestID
		s.mutex.Unlock()
		if !completed {
			s.publish(NetworkStoreEvent{
				Type: NetworkEventRequestFailed, RequestKey: request.key, RequestID: requestID,
				TimestampMs: TimeOriginMs() + nowMonotonicMs(),
				ErrorText:   "Inspector retained-request limit exceeded", Canceled: true,
			})
		}
		s.evict(request)
	}
}

func (s *NetworkStore) evictCompletedFor(bytes int, protectedKey string) {
	for {
		s.mutex.Lock()
		if s.journalBytes+bytes <= s.options.MaxJournalBytes {
			s.mutex.Unlock()
			return
		}
		index := -1
		for candidate, key := range s.completed {
			if key != protectedKey {
				index = candidate
				break
			}
		}
		if index == -1 {
			s.mutex.Unlock()
			return
		}
		key := s.completed[index]
		s.completed = append(s.completed[:index], s.completed[index+1:]...)
		request := s.requests[key]
		s.mutex.Unlock()
		if request == nil {
			continue
		}
		s.evict(request)
	}
}

func (s *NetworkStore) evict(request *capturedRequest) {
	s.mutex.Lock()
	s.journalBytes -= request.requestBodyBytes + request.responseBodyBytes
	delete(s.requests, request.key)
	s.order = removeString(s.order, request.key)
	retained := make([]NetworkStoreEvent, 0, len(s.journal))
	for _, event := range s.journal {
		if event.RequestKey != request.key {
			retained = append(retained, event)
		}
	}
	s.journal = retained
	s.mutex.Unlock()
	s.emit(NetworkStoreEvent{Type: NetworkEventRequestEvicted, RequestKey: request.key})
}

func (s *NetworkStore) requestByID(value sessionformat.Value) (*capturedRequest, error) {
	text, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("Network requestId must be a string")
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, key := range s.order {
		request := s.requests[key]
		if request != nil && request.requestID == text {
			return request, nil
		}
	}
	return nil, fmt.Errorf("No resource with given identifier: %s", text)
}

func capturedBody(bytes []byte, truncated bool, captureError *string, complete bool) CapturedNetworkBody {
	body := make([]byte, len(bytes))
	copy(body, bytes)
	return CapturedNetworkBody{Bytes: body, Truncated: truncated, CaptureError: captureError, Complete: complete}
}

func decodeCanonicalBase64(value string) ([]byte, error) {
	if value == "" || len(value)%4 != 0 || !isCanonicalBase64Text(value) {
		return nil, fmt.Errorf("fetch payload body chunk must be canonical base64")
	}
	bytes, err := base64.StdEncoding.DecodeString(value)
	if err != nil || base64.StdEncoding.EncodeToString(bytes) != value {
		return nil, fmt.Errorf("fetch payload body chunk must be canonical base64")
	}
	return bytes, nil
}

func networkStringField(value *sessionformat.Object, name string) (string, error) {
	field, _ := value.Get(name)
	text, ok := field.(string)
	if !ok {
		return "", fmt.Errorf("fetch payload %s must be a string", name)
	}
	return text, nil
}

func networkOptionalStringField(value *sessionformat.Object, name string) (*string, error) {
	field, has := value.Get(name)
	if !has || field == nil {
		return nil, nil
	}
	text, ok := field.(string)
	if !ok {
		return nil, fmt.Errorf("fetch payload %s must be a string", name)
	}
	return &text, nil
}

func networkNumberField(value *sessionformat.Object, name string) (float64, error) {
	field, _ := value.Get(name)
	number, ok := field.(float64)
	if !ok || isNotFinite(number) {
		return 0, fmt.Errorf("fetch payload %s must be finite", name)
	}
	return number, nil
}

func networkBooleanField(value *sessionformat.Object, name string) (bool, error) {
	field, _ := value.Get(name)
	boolean, ok := field.(bool)
	if !ok {
		return false, fmt.Errorf("fetch payload %s must be boolean", name)
	}
	return boolean, nil
}

func networkHeaderField(value *sessionformat.Object, name string) ([][2]string, error) {
	field, _ := value.Get(name)
	items, ok := field.([]any)
	if !ok {
		return nil, fmt.Errorf("fetch payload %s must be a header list", name)
	}
	headers := make([][2]string, len(items))
	for index, item := range items {
		entry, ok := item.([]any)
		if !ok || len(entry) != 2 {
			return nil, fmt.Errorf("fetch payload %s contains an invalid header", name)
		}
		headerName, nameOK := entry[0].(string)
		headerValue, valueOK := entry[1].(string)
		if !nameOK || !valueOK {
			return nil, fmt.Errorf("fetch payload %s contains an invalid header", name)
		}
		headers[index] = [2]string{headerName, headerValue}
	}
	return headers, nil
}

func lowerASCII(value string) string {
	bytes := []byte(value)
	for index, character := range bytes {
		if character >= 'A' && character <= 'Z' {
			bytes[index] = character + ('a' - 'A')
		}
	}
	return string(bytes)
}
