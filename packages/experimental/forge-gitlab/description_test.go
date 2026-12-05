// Port of DSH tests/description.spec.ts.

package forgegitlab

import (
	"context"
	"reflect"
	"testing"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// uploadSecret is the secret GitLab names one upload by.
const uploadSecret = "0123456789abcdef0123456789abcdef"

// descriptionAnswer is an answer with one merge request of project 278, or none.
func descriptionAnswer(mergeRequest any, id ...string) GlabOutput {
	projectID := "gid://gitlab/Project/278"
	if len(id) > 0 {
		projectID = id[0]
	}
	return jsonOutput(map[string]any{"data": map[string]any{"project": map[string]any{"id": projectID, "mergeRequest": mergeRequest}}})
}

func TestReadsTheDescriptionAndLabelsThroughOneRequest(t *testing.T) {
	description := joinLines([]string{
		"Motivation", "",
		"![shot](/uploads/" + uploadSecret + "/shot.png)",
		"[log](/uploads/" + uploadSecret + "/build.log) and <img width=\"400\" src=\"/uploads/" + uploadSecret + "/wide.png\" />",
		"![badge](https://img.shields.io/badge/x-y-blue)",
		"[guide](/help/user/index) and ![short](/uploads/0123/short.png)",
		"plain /uploads/" + uploadSecret + "/plain.png",
	})
	labels := []any{
		map[string]any{"title": "kind::feature", "color": "#A2EEEF"},
		map[string]any{"title": "area/web", "color": "red"},
		map[string]any{"title": "short", "color": "#fff"},
	}
	glab := staticGlab(descriptionAnswer(map[string]any{"description": description, "createdAt": "2026-11-08T12:00:00Z",
		"labels": map[string]any{"count": 4, "nodes": labels}}))
	result, failure, err := ReadDescription(context.Background(), NewGitLabApi(glab.run), merge(6))
	if err != nil || failure != nil {
		t.Fatalf("ReadDescription = %v, %v", failure, err)
	}
	wantArgs := []string{"api", "graphql", "--hostname", host, "--input", "-", "-H", "Content-Type: application/json"}
	if !reflect.DeepEqual(glab.recorded()[0].Args, wantArgs) {
		t.Errorf("args = %v", glab.recorded()[0].Args)
	}
	body := sentBodyOf(t, glab.recorded()[0])
	if body.Query != DescriptionQuery || !reflect.DeepEqual(body.Variables, map[string]any{"path": "group/sub/app", "iid": "6"}) {
		t.Errorf("sent = %+v", body)
	}
	uploads := "https://" + host + "/-/project/278/uploads/" + uploadSecret
	featureColor, webColor, shortColor := "a2eeef", (*string)(nil), (*string)(nil)
	want := forge.ChangeRequestDescription{
		Body: joinLines([]string{
			"Motivation", "",
			"![shot](" + uploads + "/shot.png)",
			"[log](" + uploads + "/build.log) and <img width=\"400\" src=\"" + uploads + "/wide.png\" />",
			"![badge](https://img.shields.io/badge/x-y-blue)",
			"[guide](/help/user/index) and ![short](/uploads/0123/short.png)",
			"plain /uploads/" + uploadSecret + "/plain.png",
		}),
		Labels: []forge.ChangeRequestLabel{
			{Name: "kind::feature", Color: &featureColor}, {Name: "area/web", Color: webColor}, {Name: "short", Color: shortColor},
		},
		LabelsTruncated: true,
		Images:          map[string]string{},
		CreatedAt:       "2026-11-08T12:00:00Z",
	}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("description = %#v; want %#v", result, want)
	}
}

func TestReadsAMergeRequestWithoutADescriptionOrLabels(t *testing.T) {
	glab := staticGlab(descriptionAnswer(map[string]any{"description": nil, "createdAt": "2026-11-08T12:00:00Z",
		"labels": map[string]any{"count": 0, "nodes": []any{}}}))
	result, failure, err := ReadDescription(context.Background(), NewGitLabApi(glab.run), merge(6))
	if err != nil || failure != nil {
		t.Fatalf("ReadDescription = %v, %v", failure, err)
	}
	want := forge.ChangeRequestDescription{Body: "", Labels: []forge.ChangeRequestLabel{}, Images: map[string]string{},
		CreatedAt: "2026-11-08T12:00:00Z"}
	if !reflect.DeepEqual(result, want) {
		t.Errorf("description = %#v; want %#v", result, want)
	}
}

func TestReportsDescriptionsGitLabDidNotProvide(t *testing.T) {
	cases := []struct {
		label  string
		answer GlabOutput
		want   forge.ForgeFailure
	}{
		{"a missing merge request", descriptionAnswer(nil), forge.ForgeFailure{Code: forge.FailureNotFound, Message: "merge request 3 was not found"}},
		{"a missing project", jsonOutput(map[string]any{"data": map[string]any{"project": nil}}),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "merge request 3 was not found"}},
		{"an unexpected answer", descriptionAnswer(map[string]any{"description": 1}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the description read"}},
		{"a project id that names no number", descriptionAnswer(nil, "gid://gitlab/Project/"),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitLab response to the description read"}},
		{"a refusal", failed("", 1, "glab: 502 Bad Gateway (HTTP 502)"),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "502 Bad Gateway (HTTP 502)"}},
	}
	for _, entry := range cases {
		_, failure, err := ReadDescription(context.Background(), NewGitLabApi(staticGlab(entry.answer).run), merge(3))
		if err != nil || failure == nil || *failure != entry.want {
			t.Errorf("%s: failure = %v, %v; want %+v", entry.label, failure, err, entry.want)
		}
	}
}

func TestRejectsAProjectPathGitLabCannotHoldBeforeAnyRequest(t *testing.T) {
	glab := staticGlab(descriptionAnswer(nil))
	_, _, err := ReadDescription(context.Background(), NewGitLabApi(glab.run),
		merge(6, forge.ForgeRepository{Forge: "gitlab", Host: host, Owner: "group/sub", Name: "a b"}))
	if err == nil || err.Error() != `forge-gitlab: invalid project "group/sub/a b"` {
		t.Fatalf("error = %v", err)
	}
	if len(glab.recorded()) != 0 {
		t.Errorf("calls = %d; want none", len(glab.recorded()))
	}
}

// joinLines joins lines with newlines.
func joinLines(lines []string) string {
	result := ""
	for index, line := range lines {
		if index > 0 {
			result += "\n"
		}
		result += line
	}
	return result
}
