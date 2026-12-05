// Ports of DSH's host/relay-authority, owner-gateway retry/registration
// checks, and the Relay-facing half of tunnel-supervision.

package liveshare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/experimental/liveshare-protocol"
)

func TestRetryBackoffDoublesAtItsOwnCeiling(t *testing.T) {
	state := InitialRetryBackoff
	if state.DelayMs != 500*time.Millisecond || state.Attempt != 0 {
		t.Fatalf("initial = %+v", state)
	}
	delays := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	for index, want := range delays {
		state = RetryBackoffNext(state, RetryBackoffMax)
		if state.DelayMs != want || state.Attempt != index+1 {
			t.Fatalf("step %d = %+v, want %v", index, state, want)
		}
	}
	// The Relay connection ceiling is reached by doubling from 500 ms.
	for state.DelayMs < RetryBackoffMax {
		state = RetryBackoffNext(state, RetryBackoffMax)
	}
	next := RetryBackoffNext(state, RetryBackoffMax)
	if next.DelayMs != RetryBackoffMax {
		t.Fatalf("ceiling = %v", next.DelayMs)
	}
	if settled := RetryBackoffSettled(); settled != InitialRetryBackoff {
		t.Fatalf("settled = %+v", settled)
	}
}

func TestRegistrationURLStatesTheWholeHandshake(t *testing.T) {
	version := "0.2.3-alpha.3"
	platform := "linux"
	instance := "instance-1"
	provider := "example"
	tenant := "tenant-a"
	expires := "2027-01-01T00:00:00.000Z"
	mode := string(SessionModeWrite)
	allowsFork := true
	spec := &liveshareprotocol.TunnelShareSpec{
		ShareID: "share-1", SessionID: "session-1", SessionTitle: "A title with spaces & symbols",
		Relay: "https://relay.example/base/", GatewayToken: "token-1",
		OwnerDisplayName: "Owner Name", DshVersion: &version, Platform: &platform,
		OwnerInstanceID: &instance, OwnerProviderID: &provider, OwnerTenantID: &tenant,
		AllowedSubjectIDs: []string{"subject-a", "subject-b"}, ExpiresAt: &expires,
	}
	spec.AccessMode = liveshareprotocol.AccessModeSelected
	spec.AllowsFork = &allowsFork
	spec.SessionMode = &mode
	parsed, err := RegistrationURL(spec)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "wss" || parsed.Host != "relay.example" || parsed.Path != "/base/__tunnel_gateway__" {
		t.Fatalf("url = %s", parsed.String())
	}
	// The parameter order is the handshake's own, and absent optionals stay
	// absent.
	order := []string{"shareId", "sessionId", "sessionTitle", "accessMode", "ownerDisplayName", "dshVersion",
		"platform", "ownerInstanceId", "protocolVersion", "capabilities", "allowsFork", "sessionMode",
		"ownerProviderId", "ownerTenantId", "allowedSubjectId", "allowedSubjectId", "expiresAt"}
	if got := strings.Split(parsed.RawQuery, "&"); len(got) != len(order) {
		t.Fatalf("query = %s", parsed.RawQuery)
	}
	for index, pair := range strings.Split(parsed.RawQuery, "&") {
		name := strings.SplitN(pair, "=", 2)[0]
		if name != order[index] {
			t.Fatalf("parameter %d = %s, want %s (%s)", index, name, order[index], parsed.RawQuery)
		}
	}
	query := parsed.Query()
	if query.Get("protocolVersion") != "1" || query.Get("capabilities") != strings.Join(liveshareprotocol.Capabilities, ",") {
		t.Fatalf("protocol = %s capabilities = %s", query.Get("protocolVersion"), query.Get("capabilities"))
	}
	if query.Get("allowsFork") != "1" || query.Get("sessionMode") != "write" {
		t.Fatalf("switch = %s mode = %s", query.Get("allowsFork"), query.Get("sessionMode"))
	}
	if got := query["allowedSubjectId"]; len(got) != 2 || got[0] != "subject-a" || got[1] != "subject-b" {
		t.Fatalf("subjects = %v", got)
	}
	// A form-encoded value uses `+` for a space, exactly as URLSearchParams.
	if !strings.Contains(parsed.RawQuery, "sessionTitle=A+title+with+spaces+%26+symbols") {
		t.Fatalf("title encoding = %s", parsed.RawQuery)
	}
	// An http Relay registers over ws and an absent switch stays absent.
	minimal := &liveshareprotocol.TunnelShareSpec{ShareID: "s", SessionID: "x", Relay: "http://relay.example",
		AccessMode: liveshareprotocol.AccessModeOpen}
	minimalURL, err := RegistrationURL(minimal)
	if err != nil {
		t.Fatal(err)
	}
	if minimalURL.Scheme != "ws" || strings.Contains(minimalURL.RawQuery, "allowsFork") ||
		strings.Contains(minimalURL.RawQuery, "sessionMode") {
		t.Fatalf("minimal url = %s", minimalURL.String())
	}
}

func TestRelayRefusalEndsOnlyItsOwnStatuses(t *testing.T) {
	for _, status := range []int{401, 403, 404, 410, 426} {
		message, refused := RelayRefusal(status, true)
		if !refused || message != "relay refused registration status="+itoa(status) {
			t.Fatalf("status %d = %q %v", status, message, refused)
		}
	}
	for _, status := range []int{0, 200, 302, 500, 503} {
		if _, refused := RelayRefusal(status, true); refused {
			t.Fatalf("status %d should be transient", status)
		}
	}
	if _, refused := RelayRefusal(401, false); refused {
		t.Fatal("an unanswered handshake is transient")
	}
}

func TestPendingRpcCorrelatesByTokenShareAndSocket(t *testing.T) {
	pending := NewPendingRpc[string]()
	request, err := pending.Add("share-1", 7, "socket-a")
	if err != nil {
		t.Fatal(err)
	}
	if request.Token == "" || request.ShareID != "share-1" || request.ID != 7 || request.Owner != "socket-a" {
		t.Fatalf("request = %+v", request)
	}
	// A different share, id, or socket never takes the answer.
	if _, ok := pending.Take(request.Token, "share-2", 7); ok {
		t.Fatal("mismatched share took the answer")
	}
	if _, ok := pending.Take(request.Token, "share-1", 8); ok {
		t.Fatal("mismatched id took the answer")
	}
	if _, ok := pending.Take("other-token", "share-1", 7); ok {
		t.Fatal("mismatched token took the answer")
	}
	taken, ok := pending.Take(request.Token, "share-1", 7)
	if !ok || taken.Owner != "socket-a" {
		t.Fatalf("take = %+v %v", taken, ok)
	}
	if _, ok := pending.Take(request.Token, "share-1", 7); ok {
		t.Fatal("an answered request settled twice")
	}
	// A Relay that reconnects and reuses the id keeps both identities distinct
	// until the old socket is cleared.
	first, _ := pending.Add("share-1", 1, "socket-a")
	second, _ := pending.Add("share-1", 1, "socket-b")
	if first.Token == second.Token {
		t.Fatal("two sockets shared one token")
	}
	if _, err := pending.Add("share-1", 1, "socket-a"); err == nil {
		t.Fatal("a reused id on one socket was accepted while pending")
	}
	cleared := pending.Clear("socket-b")
	if len(cleared) != 1 || cleared[0].Token != second.Token {
		t.Fatalf("cleared = %+v", cleared)
	}
	if _, ok := pending.Take(first.Token, "share-1", 1); !ok {
		t.Fatal("clearing one socket cancelled another")
	}
}

func TestRequesterStillAdmittedUsesTheRelaysOwnRule(t *testing.T) {
	viewer := liveshareprotocol.ShareRpcActor{ProviderID: "p", TenantID: "t", SubjectID: "subject-a"}
	key := liveshareprotocol.IdentityKeyOf(liveshareprotocol.IdentityTriple{ProviderID: "p", TenantID: "t", SubjectID: "subject-a"})
	if !RequesterStillAdmitted(liveshareprotocol.AccessModeOpen, nil, viewer) {
		t.Fatal("an open share admits the organization")
	}
	if RequesterStillAdmitted(liveshareprotocol.AccessModeSelected, nil, viewer) {
		t.Fatal("a selected share naming nobody admits nobody")
	}
	if !RequesterStillAdmitted(liveshareprotocol.AccessModeSelected, []string{key}, viewer) {
		t.Fatal("an identity-key ACL admits its subject")
	}
	if !RequesterStillAdmitted(liveshareprotocol.AccessModeSelected, []string{"subject-a"}, viewer) {
		t.Fatal("a bare subject ACL admits its subject")
	}
	if RequesterStillAdmitted(liveshareprotocol.AccessModeSelected, []string{"subject-b"}, viewer) {
		t.Fatal("an unrelated subject admitted the viewer")
	}
	otherTenant := liveshareprotocol.ShareRpcActor{ProviderID: "p", TenantID: "t2", SubjectID: "subject-a"}
	if RequesterStillAdmitted(liveshareprotocol.AccessModeSelected, []string{key}, otherTenant) {
		t.Fatal("the same subject in another tenant admitted the viewer")
	}
}

// recordedRelay is one Relay HTTP server the authority and supervision tests read.
type recordedRelay struct {
	server  *httptest.Server
	mu      chan struct{}
	status  int
	body    string
	headers http.Header
	path    string
	method  string
}

func newRecordedRelay(t *testing.T, status int, body string) *recordedRelay {
	t.Helper()
	relay := &recordedRelay{mu: make(chan struct{}, 1), status: status, body: body}
	relay.mu <- struct{}{}
	relay.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		<-relay.mu
		relay.path = request.URL.Path
		relay.method = request.Method
		relay.headers = request.Header.Clone()
		status := relay.status
		body := relay.body
		relay.mu <- struct{}{}
		if body != "" {
			writer.Header().Set("content-type", "application/json")
		}
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(body))
	}))
	t.Cleanup(relay.server.Close)
	return relay
}

func (r *recordedRelay) URL() string { return r.server.URL }

func (r *recordedRelay) Set(status int, body string) {
	<-r.mu
	r.status, r.body = status, body
	r.mu <- struct{}{}
}

func (r *recordedRelay) LastRequest() (string, string, http.Header) {
	<-r.mu
	defer func() { r.mu <- struct{}{} }()
	return r.method, r.path, r.headers.Clone()
}

func accessStateBody(version int64, mode, sessionMode string, subjects []string, allowsFork bool) string {
	if subjects == nil {
		subjects = []string{}
	}
	encoded, _ := json.Marshal(map[string]any{"type": "share-access-state", "version": version,
		"accessMode": mode, "allowedSubjectIds": subjects, "sessionMode": sessionMode, "allowsFork": allowsFork})
	return string(encoded)
}

func TestRelayAuthorityReadsAndAdopts(t *testing.T) {
	relay := newRecordedRelay(t, 200, accessStateBody(3, "selected", "write", []string{"subject-a"}, true))
	shares := NewOrderedMap[OwnerShare]()
	shares.Set("share-1", OwnerShare{ShareID: "share-1", SessionIDs: []string{"session-1"}, Relay: relay.URL(),
		GatewayToken: "token-1", AccessMode: "open", SessionMode: SessionModeView})
	cancelled := []string{}
	reconciled := []string{}
	authority := NewRelayAuthority(RelayAuthorityDeps{OwnerShares: shares,
		Disposed: func() bool { return false }, Forks: NewForkRegistry(t.TempDir() + "/forks.json"),
		ViewerRead:            func() ViewerReadService { return &stubViewerRead{} },
		AccessChanged:         func() {},
		CancelShareTurn:       func(shareID string) { cancelled = append(cancelled, shareID) },
		CancelChildTurns:      func(string, *liveshareprotocol.ShareRpcActor) {},
		ScheduleShareExpiry:   func(OwnerShare) {},
		ReconcileSourceAccess: func(sessionID string) { reconciled = append(reconciled, sessionID) }})
	share, _ := shares.Get("share-1")
	read := authority.ReadRelayAuthority(context.Background(), share)
	if !read.OK || read.State == nil || read.State.Version != 3 {
		t.Fatalf("read = %+v", read)
	}
	method, path, headers := relay.LastRequest()
	if method != http.MethodGet || path != "/__liveshare/requests" || headers.Get("authorization") != "Bearer token-1" {
		t.Fatalf("request = %s %s %v", method, path, headers)
	}
	updated, _ := shares.Get("share-1")
	if updated.AccessMode != "selected" || !updated.AllowsFork || updated.Revision != 1 ||
		len(updated.AllowedSubjectIDs) != 1 || updated.Access == nil || !updated.Access.IdentityKeyACL {
		t.Fatalf("adopted = %+v", updated)
	}
	// The tier is the narrower of the owner's record and the Relay's answer.
	mode := authority.DrivableModeOf("share-1")
	if mode == nil || *mode != SessionModeView {
		t.Fatalf("drivable = %v", mode)
	}
	// The first frame had no previous statement, so it ends nothing.
	if len(cancelled) != 0 || len(reconciled) != 0 {
		t.Fatalf("first frame cancelled = %v reconciled = %v", cancelled, reconciled)
	}
	// A later frame that removes the named subject narrows admission: the
	// running turn is stopped and the Session's layer reconciled.
	relay.Set(200, accessStateBody(4, "selected", "write", []string{"subject-b"}, true))
	if read := authority.ReadRelayAuthority(context.Background(), updated); !read.OK {
		t.Fatalf("second read = %+v", read)
	}
	if len(cancelled) != 1 || cancelled[0] != "share-1" || len(reconciled) != 1 || reconciled[0] != "session-1" {
		t.Fatalf("narrowed cancelled = %v reconciled = %v", cancelled, reconciled)
	}
	// A stale version states nothing new: the read reports what the Relay
	// answered, while the held authority keeps its newer frame.
	beforeStale, _ := shares.Get("share-1")
	relay.Set(200, accessStateBody(2, "open", "view", nil, false))
	read = authority.ReadRelayAuthority(context.Background(), beforeStale)
	if !read.OK || read.State.Version != 2 {
		t.Fatalf("stale read = %+v", read)
	}
	current, _ := shares.Get("share-1")
	if current.AccessMode != "selected" || current.Revision != beforeStale.Revision {
		t.Fatalf("a stale frame replaced the held one: %+v", current)
	}
}

func TestRelayAuthorityStatesEachFailure(t *testing.T) {
	cases := []struct {
		status  int
		body    string
		failure string
	}{
		{404, "", "missing"},
		{410, "", "missing"},
		{401, "", "refused"},
		{403, "", "refused"},
		{500, "", "unavailable"},
		{200, "not json", "unavailable"},
		{200, `{"type":"share-access-state"}`, "unavailable"},
	}
	for _, testCase := range cases {
		relay := newRecordedRelay(t, testCase.status, testCase.body)
		shares := NewOrderedMap[OwnerShare]()
		shares.Set("share-1", OwnerShare{ShareID: "share-1", SessionIDs: []string{"session-1"},
			Relay: relay.URL(), GatewayToken: "token", AccessMode: "open"})
		closed := 0
		authority := NewRelayAuthority(RelayAuthorityDeps{OwnerShares: shares,
			Disposed: func() bool { return false }, Forks: NewForkRegistry(t.TempDir() + "/forks.json"),
			ViewerRead:    func() ViewerReadService { return &countingViewerRead{closed: &closed} },
			AccessChanged: func() {}, CancelShareTurn: func(string) {},
			CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {}, ScheduleShareExpiry: func(OwnerShare) {},
			ReconcileSourceAccess: func(string) {}})
		share, _ := shares.Get("share-1")
		read := authority.ReadRelayAuthority(context.Background(), share)
		if read.OK || read.Failure != testCase.failure {
			t.Fatalf("status %d = %+v, want failure %s", testCase.status, read, testCase.failure)
		}
	}
	// A transport failure is unavailable and changes nothing.
	shares := NewOrderedMap[OwnerShare]()
	shares.Set("share-1", OwnerShare{ShareID: "share-1", SessionIDs: []string{"session-1"},
		Relay: "http://127.0.0.1:1", GatewayToken: "token", AccessMode: "open"})
	authority := NewRelayAuthority(RelayAuthorityDeps{OwnerShares: shares, Disposed: func() bool { return false },
		Forks: NewForkRegistry(t.TempDir() + "/forks.json"), ViewerRead: func() ViewerReadService { return &stubViewerRead{} },
		AccessChanged: func() {}, CancelShareTurn: func(string) {}, CancelChildTurns: func(string, *liveshareprotocol.ShareRpcActor) {},
		ScheduleShareExpiry: func(OwnerShare) {}, ReconcileSourceAccess: func(string) {}})
	share, _ := shares.Get("share-1")
	if read := authority.ReadRelayAuthority(context.Background(), share); read.OK || read.Failure != "unavailable" {
		t.Fatalf("unreachable relay = %+v", read)
	}
}

// countingViewerRead counts share closures the authority requests.
type countingViewerRead struct{ closed *int }

func (c *countingViewerRead) Close() {}
func (c *countingViewerRead) CloseShare(string) {
	*c.closed = *c.closed + 1
}
func (c *countingViewerRead) CancelPendingCalls(string) {}
func (c *countingViewerRead) RecheckAdmission(string)   {}
func (c *countingViewerRead) CloseViewerStreams(string, liveshareprotocol.ShareRpcActor) int {
	return 0
}
func (c *countingViewerRead) Answer(context.Context, string, ViewerRequest,
	liveshareprotocol.ShareRpcActor) (ViewerAnswer, error) {
	return ViewerAnswer{}, nil
}

func TestAdmissionNarrowedDetectsEndedGrants(t *testing.T) {
	open := &liveshareprotocol.ShareAccessStateFrame{AccessMode: "open", SessionMode: "view"}
	selected := &liveshareprotocol.ShareAccessStateFrame{AccessMode: "selected",
		AllowedSubjectIDs: []string{"subject-a"}, SessionMode: "view"}
	if !AdmissionNarrowed(open, selected) {
		t.Fatal("open → selected did not narrow")
	}
	wider := &liveshareprotocol.ShareAccessStateFrame{AccessMode: "selected",
		AllowedSubjectIDs: []string{"subject-a", "subject-b"}, SessionMode: "view"}
	if AdmissionNarrowed(selected, wider) {
		t.Fatal("adding a subject narrowed")
	}
	if !AdmissionNarrowed(wider, selected) {
		t.Fatal("removing a subject did not narrow")
	}
	if AdmissionNarrowed(selected, selected) {
		t.Fatal("an identical frame narrowed")
	}
}
