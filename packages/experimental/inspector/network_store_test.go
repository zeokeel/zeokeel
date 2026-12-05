// Outbound HTTP capture (DSH `installFetchObserver`) and the retained Cordis
// tree store: both are exercised through their real mechanism (a real HTTP
// server, a real kernel tree) instead of stubs of the behaviour under test.

package inspector

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

type recordedObservation struct {
	topic   string
	payload *sessionformat.Object
}

type recordingPublisher struct {
	mutex  sync.Mutex
	record []recordedObservation
}

func (p *recordingPublisher) Publish(topic string, payload sessionformat.Value, _ float64) error {
	object, _ := plainObject(payload)
	p.mutex.Lock()
	p.record = append(p.record, recordedObservation{topic: topic, payload: object})
	p.mutex.Unlock()
	return nil
}

func (p *recordingPublisher) topics() []string {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	names := make([]string, len(p.record))
	for index, item := range p.record {
		names[index] = item.topic
	}
	return names
}

func TestFetchCapturePublishesDSHNetworkTopics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("content-type", "application/json; charset=utf-8")
		_, _ = writer.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	publisher := &recordingPublisher{}
	observer, err := InstallFetchObserver(publisher, FetchCaptureOptions{
		MaxRequestBodyBytes: 1_024, MaxResponseBodyBytes: 1_024, MaxChunkBytes: 8,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = observer.Stop() })

	response, err := http.Post(server.URL+"/records", "text/plain", strings.NewReader("hello-body"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if string(body) != `{"ok":true}` {
		t.Fatalf("body = %s", body)
	}

	topics := publisher.topics()
	if topics[0] != "fetch/start" || topics[len(topics)-1] != "fetch/end" {
		t.Fatalf("topics = %v", topics)
	}
	indexOf := func(name string) int {
		for index, topic := range topics {
			if topic == name {
				return index
			}
		}
		return -1
	}
	requestEndIndex := indexOf("fetch/request-body-end")
	responseIndex := indexOf("fetch/response")
	responseChunkIndex := indexOf("fetch/response-body-chunk")
	if requestEndIndex < 1 || responseIndex != requestEndIndex+1 || responseChunkIndex <= responseIndex ||
		topics[responseChunkIndex-1] != "fetch/response" {
		t.Fatalf("topic order = %v", topics)
	}
	for index := 0; index < requestEndIndex; index++ {
		if index > 0 && topics[index] != "fetch/request-body-chunk" {
			t.Fatalf("unexpected request topic %v", topics)
		}
	}

	start := publisher.record[0].payload
	if url, _ := start.Get("url"); url != server.URL+"/records" {
		t.Fatalf("start url = %v", url)
	}
	if method, _ := start.Get("method"); method != "POST" {
		t.Fatalf("start method = %v", method)
	}
	if hasBody, _ := start.Get("hasBody"); hasBody != true {
		t.Fatalf("start hasBody = %v", hasBody)
	}
	requestEnd := publisher.record[requestEndIndex].payload
	if captured, _ := requestEnd.Get("capturedBytes"); captured != float64(len("hello-body")) {
		t.Fatalf("request capturedBytes = %v", captured)
	}
	responsePayload := publisher.record[responseIndex].payload
	if status, _ := responsePayload.Get("status"); status != float64(200) {
		t.Fatalf("response status = %v", status)
	}
	if mime, _ := responsePayload.Get("mimeType"); mime != "application/json" {
		t.Fatalf("response mimeType = %v", mime)
	}
	end := publisher.record[len(publisher.record)-1].payload
	if captured, _ := end.Get("capturedBytes"); captured != float64(len(`{"ok":true}`)) {
		t.Fatalf("response capturedBytes = %v", captured)
	}
}

func TestFetchObserverRestoresTheDefaultTransport(t *testing.T) {
	before := http.DefaultTransport
	observer, err := InstallFetchObserver(&recordingPublisher{}, FetchCaptureOptions{
		MaxRequestBodyBytes: 16, MaxResponseBodyBytes: 16, MaxChunkBytes: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	if http.DefaultTransport == before {
		t.Fatal("capture did not install a transport")
	}
	if err := observer.Stop(); err != nil {
		t.Fatal(err)
	}
	if http.DefaultTransport != before {
		t.Fatal("stop must restore the previous transport")
	}
	if err := observer.Stop(); err != nil {
		t.Fatalf("stop must be idempotent: %v", err)
	}
}

func TestCordisTreeStoreKeepsTheLatestRevisionAndProjectsIt(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, name := range []string{"one", "two"} {
		if _, err := root.Plugin(&testPlugin{name: name}, nil); err != nil {
			t.Fatal(err)
		}
	}
	collector := NewCordisTreeCollector(root, CordisTreeLimits{MaxNodes: 256, MaxBytes: 64 * 1024})
	t.Cleanup(collector.Close)
	snapshot, err := collector.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Revision != 1 || snapshot.ObjectRegistryID == "" || snapshot.Truncated {
		t.Fatalf("snapshot = %+v", snapshot)
	}

	store := NewCordisTreeStore(CordisStoreOptions{MaxNodes: 256, MaxDisconnectedTrees: 1})
	source := CreateHostRealmSource("Host")
	store.Replace(source, []IngestedRecord{{RecordInput: RecordInput{
		MonotonicMs: 1, Topic: CordisTreeTopic, Payload: snapshot.Object(),
	}, Sequence: 1}})
	tree := store.ReadTree()
	if tree.Host == nil || tree.Host.Revision != 1 || len(tree.Host.Root.Children) < 2 {
		t.Fatalf("tree = %+v", tree.Host)
	}
	if tree.Host.Connection.State != "connected" {
		t.Fatalf("connection = %+v", tree.Host.Connection)
	}

	// A stale revision cannot replace a newer one.
	store.Append(source, []IngestedRecord{{RecordInput: RecordInput{
		MonotonicMs: 2, Topic: CordisTreeTopic, Payload: snapshot.Object(),
	}, Sequence: 2}})
	if store.ReadTree().Host.Revision != 1 {
		t.Fatalf("stale append replaced the tree")
	}

	store.Close(source, "source closed")
	frozen := store.ReadTree().Host
	if frozen.Connection.State != "disconnected" || frozen.Connection.Reason != "source closed" {
		t.Fatalf("frozen connection = %+v", frozen.Connection)
	}
}
