// Shared fixtures for the forge-gitlab tests (DSH tests/fixtures.ts).

package forgegitlab

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// host is the host the provider tests serve.
const host = "gitlab.example.test"

// app is a project in a nested group on host.
var app = forge.ForgeRepository{Forge: "gitlab", Host: host, Owner: "group/sub", Name: "app"}

// mrPath is the REST path prefix of merge request number in app.
func mrPath(number int) string {
	return "projects/group%2Fsub%2Fapp/merge_requests/" + jsInt(number)
}

// merge builds a merge request reference in app or another project.
func merge(number int, repositories ...forge.ForgeRepository) forge.ChangeRequestRef {
	repository := app
	if len(repositories) > 0 {
		repository = repositories[0]
	}
	return forge.ChangeRequestRef{Repository: repository, Number: number}
}

// repeated is a full commit object name made of one repeated hexadecimal digit.
func repeated(digit string) string { return strings.Repeat(digit, 40) }

// output is the output of one `glab` run that exited 0.
func output(stdout string) GlabOutput {
	return GlabOutput{ExitCode: 0, Stdout: stdout}
}

// failed is the output of one `glab` run that exited with code and stderr.
func failed(stdout string, code int, stderr string) GlabOutput {
	return GlabOutput{ExitCode: code, Stdout: stdout, Stderr: stderr}
}

// jsonOutput is the JSON output of a successful run.
func jsonOutput(body any) GlabOutput {
	encoded, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return output(string(encoded))
}

// glabCall is one recorded `glab` call.
type glabCall struct {
	Args  []string
	Input *string
}

// fakeGlab is a scripted `glab` that answers each call through answer, keyed by
// the request path, and records every call.
type fakeGlab struct {
	answer func(path string, call glabCall) (GlabOutput, error)

	mu    sync.Mutex
	calls []glabCall
}

// newFakeGlab builds the scripted runner.
func newFakeGlab(answer func(path string, call glabCall) (GlabOutput, error)) *fakeGlab {
	return &fakeGlab{answer: answer}
}

// run is the GlabRunner.
func (g *fakeGlab) run(ctx context.Context, args []string, input *string) (GlabOutput, error) {
	call := glabCall{Args: args, Input: input}
	g.mu.Lock()
	g.calls = append(g.calls, call)
	g.mu.Unlock()
	return g.answer(pathOf(args), call)
}

// recorded returns a copy of every recorded call.
func (g *fakeGlab) recorded() []glabCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]glabCall{}, g.calls...)
}

// staticGlab answers every call with one output.
func staticGlab(body GlabOutput) *fakeGlab {
	return newFakeGlab(func(string, glabCall) (GlabOutput, error) { return body, nil })
}

// pathOf is the request path of `glab api` arguments: `graphql`, or the REST
// path.
func pathOf(args []string) string {
	valued := map[string]bool{"--hostname": true, "--input": true, "-H": true, "-X": true, "-f": true, "-F": true}
	positional := []string{}
	for index := 1; index < len(args); index++ {
		arg := args[index]
		if valued[arg] {
			index++
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
		}
	}
	if len(positional) == 0 {
		return ""
	}
	return positional[len(positional)-1]
}

// jsonValue is value as JSON decoding produces it (numbers become float64), so
// test fixtures reach the schemas the way GitLab's answers do.
func jsonValue(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("fixture is not JSON: %v", err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("fixture is not JSON: %v", err)
	}
	return decoded
}

// sentBody is the parsed JSON body a call sent on stdin.
type sentBody struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// sentBodyOf parses the JSON body a call sent on stdin.
func sentBodyOf(t *testing.T, call glabCall) sentBody {
	t.Helper()
	var body sentBody
	text := "{}"
	if call.Input != nil {
		text = *call.Input
	}
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatalf("call input is not JSON: %v (%q)", err, text)
	}
	if body.Variables == nil {
		body.Variables = map[string]any{}
	}
	return body
}

// lastArg is the last argument of a call, empty when it has none.
func lastArg(call glabCall) string {
	if len(call.Args) == 0 {
		return ""
	}
	return call.Args[len(call.Args)-1]
}

// calledPaths lists the request path of every recorded call.
func (g *fakeGlab) calledPaths() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	paths := make([]string, 0, len(g.calls))
	for _, call := range g.calls {
		paths = append(paths, pathOf(call.Args))
	}
	return paths
}
