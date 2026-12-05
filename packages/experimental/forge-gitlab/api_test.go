// Port of DSH tests/api.spec.ts.

package forgegitlab

import (
	"context"
	"errors"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

func TestRestNamesTheHostAndParsesJSON(t *testing.T) {
	glab := staticGlab(jsonOutput(map[string]any{"id": 1}))
	result := NewGitLabApi(glab.run).Rest(context.Background(), host, "user")
	if !result.OK || !reflect.DeepEqual(result.Body, map[string]any{"id": float64(1)}) {
		t.Fatalf("Rest = %+v", result)
	}
	want := []string{"api", "--hostname", host, "user"}
	if !reflect.DeepEqual(glab.recorded()[0].Args, want) {
		t.Errorf("args = %v; want %v", glab.recorded()[0].Args, want)
	}
}

func TestRestReportsOutputThatIsNotJSON(t *testing.T) {
	result := NewGitLabApi(staticGlab(output("<html>")).run).Rest(context.Background(), host, "user")
	want := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "GitLab returned output that is not JSON"}
	if result.OK || result.Failure == nil || *result.Failure != want {
		t.Fatalf("Rest = %+v; want %+v", result, want)
	}
}

func TestMapsAFailedRunToAForgeFailure(t *testing.T) {
	cases := []struct {
		run  GlabOutput
		want forge.ForgeFailure
	}{
		{failed(`{"message":"404 Project Not Found"}`, 1, "glab: 404 Project Not Found (HTTP 404)"),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "404 Project Not Found (HTTP 404)"}},
		{failed("", 1, "          \n   ERROR  \n          \n Unauthenticated. "),
			forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "Unauthenticated."}},
		{failed("", 1, "glab: 401 Unauthorized (HTTP 401)"),
			forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: "401 Unauthorized (HTTP 401)"}},
		{failed("", 1, "glab: Not Acceptable (HTTP 406)"),
			forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "Not Acceptable (HTTP 406)"}},
		{failed("", 1, "glab: Payload Too Large (HTTP 413)"),
			forge.ForgeFailure{Code: forge.FailureTooLarge, Message: "Payload Too Large (HTTP 413)"}},
		{failed("", 1, "glab: 500 Internal Server Error (HTTP 500)"),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "500 Internal Server Error (HTTP 500)"}},
		{failed(`{"message":"busy"}`, 2, ""), forge.ForgeFailure{Code: forge.FailureUnavailable, Message: `{"message":"busy"}`}},
		{failed("", 2, ""), forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "glab exited with status 2"}},
	}
	for _, entry := range cases {
		if got := FailureOf(entry.run); got != entry.want {
			t.Errorf("FailureOf(%+v) = %+v; want %+v", entry.run, got, entry.want)
		}
		result := NewGitLabApi(staticGlab(entry.run).run).Rest(context.Background(), host, "user")
		if result.OK || result.Failure == nil || *result.Failure != entry.want {
			t.Errorf("Rest = %+v; want %+v", result, entry.want)
		}
	}
}

func TestMapsARunnerThatCannotFinish(t *testing.T) {
	cases := []struct {
		err  error
		code forge.FailureCode
	}{
		{&GlabOutputLimitError{Message: "glab api output exceeds maxOutputBytes"}, forge.FailureTooLarge},
		{&GlabUnavailableError{Message: "glab could not start: spawn glab ENOENT"}, forge.FailureUnavailable},
		{&GlabTimeoutError{Message: "glab api timed out after 10ms"}, forge.FailureUnavailable},
	}
	for _, entry := range cases {
		glab := newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, entry.err })
		result := NewGitLabApi(glab.run).Rest(context.Background(), host, "user")
		if result.OK || result.Failure == nil || result.Failure.Code != entry.code || result.Failure.Message != entry.err.Error() {
			t.Errorf("Rest(%v) = %+v; want code %q", entry.err, result, entry.code)
		}
	}
}

func TestRethrowsOtherRunnerErrorsAndTheAbortReason(t *testing.T) {
	glab := newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, errors.New("bug") })
	result := NewGitLabApi(glab.run).Rest(context.Background(), host, "user")
	if result.Err == nil || result.Err.Error() != "bug" {
		t.Fatalf("Rest error = %v; want bug", result.Err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("stopped"))
	glab = newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, &GlabTimeoutError{Message: "late"} })
	result = NewGitLabApi(glab.run).Rest(ctx, host, "user")
	if result.Err == nil || result.Err.Error() != "stopped" {
		t.Fatalf("Rest error = %v; want stopped", result.Err)
	}
}

func TestReadsTextAndItsFailures(t *testing.T) {
	text, failure, err := NewGitLabApi(staticGlab(output("a\nb")).run).RestText(context.Background(), host, "raw")
	if err != nil || failure != nil || text != "a\nb" {
		t.Fatalf("RestText = %q, %v, %v", text, failure, err)
	}
	_, failure, err = NewGitLabApi(staticGlab(failed("", 1, "glab: 404 File Not Found (HTTP 404)")).run).RestText(context.Background(), host, "raw")
	want := forge.ForgeFailure{Code: forge.FailureNotFound, Message: "404 File Not Found (HTTP 404)"}
	if err != nil || failure == nil || *failure != want {
		t.Fatalf("RestText failure = %v, %v", failure, err)
	}
	glab := newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, &GlabTimeoutError{Message: "late"} })
	_, failure, err = NewGitLabApi(glab.run).RestText(context.Background(), host, "raw")
	want = forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "late"}
	if err != nil || failure == nil || *failure != want {
		t.Fatalf("RestText failure = %v, %v", failure, err)
	}
}

func TestReadsAPageWithGitLabsTotalCount(t *testing.T) {
	glab := newFakeGlab(func(path string, _ glabCall) (GlabOutput, error) {
		switch {
		case contains(path, "total"):
			return output("HTTP/1.1 200 OK\nX-Page: 1\r\nX-Total: 150\r\n\r\n[1,2]"), nil
		case contains(path, "none"):
			return output("HTTP/1.1 200 OK\r\nX-Page: 1\r\n\r\n[3]"), nil
		}
		return output("[4]"), nil
	})
	api := NewGitLabApi(glab.run)
	total := api.RestPage(context.Background(), host, "list?total")
	if !total.OK || total.Total == nil || *total.Total != 150 || !reflect.DeepEqual(total.Body, []any{float64(1), float64(2)}) {
		t.Errorf("page with total = %+v", total)
	}
	none := api.RestPage(context.Background(), host, "list?none")
	if !none.OK || none.Total != nil || !reflect.DeepEqual(none.Body, []any{float64(3)}) {
		t.Errorf("page without total = %+v", none)
	}
	bare := api.RestPage(context.Background(), host, "list?bare")
	if !bare.OK || bare.Total != nil || !reflect.DeepEqual(bare.Body, []any{float64(4)}) {
		t.Errorf("bare page = %+v", bare)
	}
	want := []string{"api", "-i", "--hostname", host, "list?total"}
	if !reflect.DeepEqual(glab.recorded()[0].Args, want) {
		t.Errorf("args = %v; want %v", glab.recorded()[0].Args, want)
	}
}

func TestReportsAPageThatFailedOrIsNotJSON(t *testing.T) {
	notFound := forge.ForgeFailure{Code: forge.FailureNotFound, Message: "(HTTP 404)"}
	page := NewGitLabApi(staticGlab(failed("", 1, "glab: (HTTP 404)")).run).RestPage(context.Background(), host, "list")
	if page.OK || page.Failure == nil || *page.Failure != notFound {
		t.Errorf("RestPage = %+v", page)
	}
	notJSON := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "GitLab returned output that is not JSON"}
	page = NewGitLabApi(staticGlab(output("HTTP/1.1 200 OK\r\n\r\nnot json")).run).RestPage(context.Background(), host, "list")
	if page.OK || page.Failure == nil || *page.Failure != notJSON {
		t.Errorf("RestPage = %+v", page)
	}
	glab := newFakeGlab(func(string, glabCall) (GlabOutput, error) {
		return GlabOutput{}, &GlabUnavailableError{Message: "gone"}
	})
	page = NewGitLabApi(glab.run).RestPage(context.Background(), host, "list")
	if page.OK || page.Failure == nil || *page.Failure != (forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "gone"}) {
		t.Errorf("RestPage = %+v", page)
	}
}

func TestGraphqlSendsTheDocumentAndVariablesOnStdin(t *testing.T) {
	glab := staticGlab(jsonOutput(map[string]any{"data": map[string]any{"currentUser": map[string]any{"username": "lin"}}}))
	result := NewGitLabApi(glab.run).Graphql(context.Background(), host, "query { currentUser { username } }", map[string]any{"a": 1})
	if !result.OK || !reflect.DeepEqual(result.Body, map[string]any{"currentUser": map[string]any{"username": "lin"}}) {
		t.Fatalf("Graphql = %+v", result)
	}
	want := []string{"api", "graphql", "--hostname", host, "--input", "-", "-H", "Content-Type: application/json"}
	if !reflect.DeepEqual(glab.recorded()[0].Args, want) {
		t.Errorf("args = %v; want %v", glab.recorded()[0].Args, want)
	}
	body := sentBodyOf(t, glab.recorded()[0])
	if body.Query != "query { currentUser { username } }" || !reflect.DeepEqual(body.Variables, map[string]any{"a": float64(1)}) {
		t.Errorf("sent = %+v", body)
	}
}

func TestMapsGraphQLErrors(t *testing.T) {
	cases := []struct {
		message string
		code    forge.FailureCode
	}{
		{"Query has complexity of 270, which exceeds max complexity of 250", forge.FailureTooLarge},
		{"Query too large", forge.FailureTooLarge},
		{"Unauthenticated", forge.FailureUnauthenticated},
	}
	for _, entry := range cases {
		body := jsonOutput(map[string]any{"errors": []any{map[string]any{"message": entry.message}}})
		result := NewGitLabApi(staticGlab(GlabOutput{ExitCode: 1, Stdout: body.Stdout, Stderr: "glab: error"}).run).
			Graphql(context.Background(), host, "q", nil)
		if result.OK || result.Failure == nil || result.Failure.Code != entry.code || result.Failure.Message != entry.message {
			t.Errorf("Graphql(%q) = %+v", entry.message, result)
		}
	}
	body := jsonOutput(map[string]any{"errors": []any{map[string]any{"message": "Field x does not exist"}, map[string]any{"code": 1}}})
	result := NewGitLabApi(staticGlab(GlabOutput{ExitCode: 1, Stdout: body.Stdout, Stderr: "glab: error"}).run).
		Graphql(context.Background(), host, "q", nil)
	if result.OK || result.Failure == nil || result.Failure.Code != forge.FailureUnavailable {
		t.Errorf("Graphql = %+v", result)
	}
	// An error without a message reads as GitLab's generic wording.
	body = jsonOutput(map[string]any{"errors": []any{map[string]any{"code": 1}}})
	result = NewGitLabApi(staticGlab(GlabOutput{ExitCode: 1, Stdout: body.Stdout}).run).
		Graphql(context.Background(), host, "q", nil)
	if result.Failure == nil || result.Failure.Message != "GitLab reported a GraphQL error" {
		t.Errorf("Graphql = %+v", result)
	}
}

func TestReportsAFailedGraphqlRunWithoutErrors(t *testing.T) {
	want := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "502 Bad Gateway (HTTP 502)"}
	result := NewGitLabApi(staticGlab(failed("", 1, "glab: 502 Bad Gateway (HTTP 502)")).run).Graphql(context.Background(), host, "q", nil)
	if result.Failure == nil || *result.Failure != want {
		t.Errorf("Graphql = %+v", result)
	}
	noData := forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "GitLab returned no GraphQL data"}
	for _, run := range []GlabOutput{jsonOutput(map[string]any{"data": nil}), output("nope")} {
		result = NewGitLabApi(staticGlab(run).run).Graphql(context.Background(), host, "q", nil)
		if result.Failure == nil || *result.Failure != noData {
			t.Errorf("Graphql(%+v) = %+v", run, result)
		}
	}
	glab := newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, &GlabTimeoutError{Message: "late"} })
	result = NewGitLabApi(glab.run).Graphql(context.Background(), host, "q", nil)
	if result.Failure == nil || *result.Failure != (forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "late"}) {
		t.Errorf("Graphql = %+v", result)
	}
}

func TestWriteSendsOneRequestAndReturnsItsAnswer(t *testing.T) {
	glab := staticGlab(jsonOutput(map[string]any{"state": "merged"}))
	input := "{}"
	result := NewGitLabApi(glab.run).Write(context.Background(), host, []string{"-X", "PUT", "merge"}, &input)
	if !result.OK || !reflect.DeepEqual(result.Body, map[string]any{"state": "merged"}) {
		t.Fatalf("Write = %+v", result)
	}
	if len(glab.recorded()) != 1 {
		t.Fatalf("calls = %d", len(glab.recorded()))
	}
	want := []string{"api", "--hostname", host, "-X", "PUT", "merge"}
	if !reflect.DeepEqual(glab.recorded()[0].Args, want) || glab.recorded()[0].Input == nil || *glab.recorded()[0].Input != input {
		t.Errorf("call = %+v", glab.recorded()[0])
	}
}

func TestMapsAWriteAnswerByItsStatus(t *testing.T) {
	cases := []struct {
		run    GlabOutput
		status *int
		code   forge.ActionFailureCode
	}{
		{failed(`{"message":"SHA does not match"}`, 1, "glab: 409 SHA does not match HEAD of source branch (HTTP 409)"), intPtr(409), forge.ActionFailed},
		{failed("", 1, "glab: 401 Unauthorized (HTTP 401)"), intPtr(401), forge.ActionUnauthenticated},
		{failed("", 1, "glab: 405 Method Not Allowed (HTTP 405)"), intPtr(405), forge.ActionFailed},
		{failed("", 1, "glab: 502 Bad Gateway (HTTP 502)"), intPtr(502), forge.ActionUnknown},
		{failed("", 1, "glab: Unauthenticated"), nil, forge.ActionUnauthenticated},
		{failed("", 1, "glab: connection reset by peer"), nil, forge.ActionUnknown},
	}
	for _, entry := range cases {
		result := NewGitLabApi(staticGlab(entry.run).run).Write(context.Background(), host, []string{"merge"}, nil)
		if result.OK || result.Failure == nil || result.Failure.Code != entry.code {
			t.Errorf("Write(%+v) = %+v; want %q", entry.run, result, entry.code)
		}
		if entry.status == nil {
			if result.Status != nil {
				t.Errorf("status = %v; want none", *result.Status)
			}
		} else if result.Status == nil || *result.Status != *entry.status {
			t.Errorf("status = %v; want %d", result.Status, *entry.status)
		}
	}
}

func TestKeepsTheBodyGitLabAnsweredARefusalWith(t *testing.T) {
	result := NewGitLabApi(staticGlab(failed(`{"message":"no"}`, 1, "glab: (HTTP 400)")).run).
		Write(context.Background(), host, []string{"x"}, nil)
	if result.OK || result.Status == nil || *result.Status != 400 ||
		!reflect.DeepEqual(result.Body, map[string]any{"message": "no"}) ||
		result.Failure == nil || result.Failure.Code != forge.ActionFailed || result.Failure.Message != "(HTTP 400)" {
		t.Fatalf("Write = %+v", result)
	}
}

func TestMapsARunnerThatCannotFinishAWrite(t *testing.T) {
	cases := []struct {
		err  error
		code forge.ActionFailureCode
	}{
		{&GlabTimeoutError{Message: "late"}, forge.ActionUnknown},
		{&GlabOutputLimitError{Message: "big"}, forge.ActionUnknown},
		{&GlabUnavailableError{Message: "gone"}, forge.ActionFailed},
	}
	for _, entry := range cases {
		glab := newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, entry.err })
		result := NewGitLabApi(glab.run).Write(context.Background(), host, []string{"merge"}, nil)
		if result.OK || result.Status != nil || result.Failure == nil || result.Failure.Code != entry.code ||
			result.Failure.Message != entry.err.Error() {
			t.Errorf("Write(%v) = %+v", entry.err, result)
		}
	}
}

func TestWriteRethrowsOtherRunnerErrorsAndTheAbortReason(t *testing.T) {
	glab := newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, errors.New("bug") })
	result := NewGitLabApi(glab.run).Write(context.Background(), host, []string{"merge"}, nil)
	if result.Err == nil || result.Err.Error() != "bug" {
		t.Fatalf("Write error = %v", result.Err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errors.New("stopped"))
	glab = newFakeGlab(func(string, glabCall) (GlabOutput, error) { return GlabOutput{}, &GlabTimeoutError{Message: "late"} })
	result = NewGitLabApi(glab.run).Write(ctx, host, []string{"merge"}, nil)
	if result.Err == nil || result.Err.Error() != "stopped" {
		t.Fatalf("Write error = %v", result.Err)
	}
}

func TestMutateSendsTheDocumentAndReturnsThePayload(t *testing.T) {
	glab := staticGlab(jsonOutput(map[string]any{"data": map[string]any{"m": map[string]any{"errors": []any{}, "id": 1}}}))
	result := NewGitLabApi(glab.run).Mutate(context.Background(), host, "mutation { m }", map[string]any{"a": 1}, "m")
	if !result.OK || !reflect.DeepEqual(result.Payload, map[string]any{"errors": []any{}, "id": float64(1)}) {
		t.Fatalf("Mutate = %+v", result)
	}
	want := []string{"api", "--hostname", host, "graphql", "--input", "-", "-H", "Content-Type: application/json"}
	if !reflect.DeepEqual(glab.recorded()[0].Args, want) {
		t.Errorf("args = %v", glab.recorded()[0].Args)
	}
	body := sentBodyOf(t, glab.recorded()[0])
	if body.Query != "mutation { m }" || !reflect.DeepEqual(body.Variables, map[string]any{"a": float64(1)}) {
		t.Errorf("sent = %+v", body)
	}
}

func TestMapsAMutationsAnswers(t *testing.T) {
	cases := []struct {
		label string
		run   GlabOutput
		want  forge.ForgeActionFailure
	}{
		{"payload errors", jsonOutput(map[string]any{"data": map[string]any{"m": map[string]any{"errors": []any{"Reviewer is invalid"}}}}),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "Reviewer is invalid"}},
		{"GraphQL errors", failed(`{"errors":[{"message":"does not exist"},{"message":"or no permission"}],"data":{"m":null}}`, 1, "glab: does not exist"),
			forge.ForgeActionFailure{Code: forge.ActionFailed, Message: "does not exist; or no permission"}},
		{"credentials", failed(`{"errors":[{"message":"Unauthenticated"}]}`, 1, ""),
			forge.ForgeActionFailure{Code: forge.ActionUnauthenticated, Message: "Unauthenticated"}},
		{"a payload beside a failed run", failed(`{"data":{"m":{"errors":[]}}}`, 1, "glab: (HTTP 502)"),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "(HTTP 502)"}},
		{"a run without an answer", failed("", 1, "glab: (HTTP 502)"),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "(HTTP 502)"}},
		{"an answer without the field", jsonOutput(map[string]any{"data": map[string]any{}}),
			forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "unexpected GitLab response to m"}},
	}
	for _, entry := range cases {
		result := NewGitLabApi(staticGlab(entry.run).run).Mutate(context.Background(), host, "mutation { m }", nil, "m")
		if result.OK || result.Failure == nil || *result.Failure != entry.want {
			t.Errorf("Mutate(%s) = %+v; want %+v", entry.label, result, entry.want)
		}
	}
}

// intPtr is a pointer to value.
func intPtr(value int) *int { return &value }

// contains reports whether text contains fragment.
func contains(text, fragment string) bool {
	return len(fragment) == 0 || (len(text) >= len(fragment) && indexOf(text, fragment) >= 0)
}

func indexOf(text, fragment string) int {
	for index := 0; index+len(fragment) <= len(text); index++ {
		if text[index:index+len(fragment)] == fragment {
			return index
		}
	}
	return -1
}
