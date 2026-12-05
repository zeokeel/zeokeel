// Port of DSH packages/experimental/forge-github/tests/description.spec.ts.

package forgegithub

import (
	"context"
	"encoding/base64"
	"reflect"
	"testing"
	"time"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

const (
	firstUUID  = "07901e44-8333-47f0-9422-94a73c19d18c"
	secondUUID = "389b0451-394a-434e-b4e5-76a74f021acf"
	thirdUUID  = "bc19499b-80a6-4aaf-bd24-313216c9863c"
)

// jwtToken builds a JSON Web Token whose payload is claims.
func jwtToken(claims any) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(marshalJSON(claims)))
	return "eyJhbGciOiJIUzI1NiJ9." + encoded + ".c2ln"
}

// signedURL builds a signed private image address.
func signedURL(uuid, jwt, extension string) string {
	return "https://private-user-images.githubusercontent.com/1/2-" + uuid + "." + extension + "?jwt=" + jwt
}

func TestReadDescriptionMapsLabelsAndImages(t *testing.T) {
	body := "Motivation\n\n" +
		"![shot](https://github.com/user-attachments/assets/" + firstUUID + ")\n" +
		`<img width="400" src="https://github.com/user-attachments/assets/` + secondUUID + `" />` + "\n" +
		"![gif](https://github.com/user-attachments/assets/" + thirdUUID + ")\n" +
		"![badge](https://img.shields.io/badge/x-y-blue)\n" +
		"again https://github.com/user-attachments/assets/" + firstUUID
	html := `<p><a href="x"><img src="` + signedURL(firstUUID, jwtToken(map[string]any{"exp": 1794367597, "nbf": 1794367297}), "png") + `" alt="shot"></a></p>` + "\n" +
		`<img width="400" src="` + signedURL(upper(secondUUID), jwtToken(map[string]any{"exp": 1794367500}), "png") + `&amp;size=2">` + "\n" +
		`<img src="` + signedURL(thirdUUID, jwtToken(map[string]any{"nbf": 1}), "gif") + `">` + "\n" +
		`<img src="https://camo.githubusercontent.com/abc" data-canonical-src="https://img.shields.io/badge/x-y-blue">`
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) {
		return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"body": body, "bodyHTML": html, "createdAt": "2026-11-08T12:00:00Z",
			"labels": map[string]any{"totalCount": 3, "nodes": []any{
				map[string]any{"name": "kind/feature", "color": "A2EEEF"},
				map[string]any{"name": "area/web", "color": "not-a-color"}}}}}}}), nil
	})
	result := provider.ReadDescription(context.Background(), pull(8149))
	if result.Failure != nil {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(gh.recorded()[0].args, []string{"api", "graphql", "--hostname", "github.com",
		"-f", "query=" + descriptionQuery, "-f", "owner=octo", "-f", "name=demo", "-F", "number=8149"}) {
		t.Fatalf("call = %v", gh.recorded()[0].args)
	}
	wantLabels := []forge.ChangeRequestLabel{{Name: "kind/feature", Color: strPtr("a2eeef")}, {Name: "area/web", Color: nil}}
	wantImages := map[string]string{
		"https://github.com/user-attachments/assets/" + firstUUID: signedURL(firstUUID,
			jwtToken(map[string]any{"exp": 1794367597, "nbf": 1794367297}), "png"),
		"https://github.com/user-attachments/assets/" + secondUUID: signedURL(upper(secondUUID),
			jwtToken(map[string]any{"exp": 1794367500}), "png") + "&size=2",
		"https://github.com/user-attachments/assets/" + thirdUUID: signedURL(thirdUUID, jwtToken(map[string]any{"nbf": 1}), "gif"),
	}
	if result.Value.Body != body || !reflect.DeepEqual(result.Value.Labels, wantLabels) || !result.Value.LabelsTruncated ||
		!reflect.DeepEqual(result.Value.Images, wantImages) || result.Value.ImagesExpireAt == nil ||
		*result.Value.ImagesExpireAt != time.Unix(1794367500, 0).UTC().Format("2006-01-02T15:04:05.000Z") || result.Value.CreatedAt != "2026-11-08T12:00:00Z" {
		t.Fatalf("description = %+v", result.Value)
	}
}

func TestReadDescriptionIgnoresUnsignedAddresses(t *testing.T) {
	attachment := "https://github.com/user-attachments/assets/" + firstUUID
	read := func(html string) forge.Result[forge.ChangeRequestDescription] {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) {
			return outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
				"body": "![a](" + attachment + ")", "bodyHTML": html, "createdAt": "2026-11-08T12:00:00Z",
				"labels": map[string]any{"totalCount": 0, "nodes": []any{}}}}}}), nil
		})
		return provider.ReadDescription(context.Background(), pull(1))
	}
	if result := read("<img src=\"" + attachment + "\">"); len(result.Value.Images) != 0 || result.Value.ImagesExpireAt != nil ||
		result.Value.LabelsTruncated {
		t.Fatalf("unsigned = %+v", result.Value)
	}
	if result := read(`<img src="` + signedURL(secondUUID, jwtToken(map[string]any{"exp": 1}), "png") + `">`); len(result.Value.Images) != 0 {
		t.Fatalf("other upload = %+v", result.Value)
	}
	for _, token := range []string{"no-dot", "a.!!!.c", "a." + base64.RawURLEncoding.EncodeToString([]byte("not json")) + ".c",
		jwtToken(map[string]any{"exp": "soon"})} {
		result := read(`<img src="` + signedURL(firstUUID, token, "png") + `">`)
		if result.Failure != nil || len(result.Value.Images) != 1 || result.Value.ImagesExpireAt != nil {
			t.Fatalf("token %s: %+v", token, result.Value)
		}
	}
}

func TestReadDescriptionReportsFailures(t *testing.T) {
	cases := []struct {
		answer  GhOutput
		failure forge.ForgeFailure
	}{
		{outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": nil}}}),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 3 was not found"}},
		{outputOf(map[string]any{"data": map[string]any{"repository": nil}}),
			forge.ForgeFailure{Code: forge.FailureNotFound, Message: "pull request 3 was not found"}},
		{outputOf(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{"body": 1}}}}),
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "unexpected GitHub response to the description read"}},
		{GhOutput{ExitCode: 1, Stderr: "gh: Something went wrong (HTTP 502)"},
			forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "gh: Something went wrong (HTTP 502)"}},
	}
	for _, entry := range cases {
		provider, _ := providerFor(func([]string, *string) (GhOutput, error) { return entry.answer, nil })
		result := provider.ReadDescription(context.Background(), pull(3))
		if result.Failure == nil || !reflect.DeepEqual(*result.Failure, entry.failure) {
			t.Fatalf("%+v: %+v", entry.failure, result)
		}
	}
	provider, gh := providerFor(func([]string, *string) (GhOutput, error) { return outputOf(""), nil })
	foreign := forge.ForgeRepository{Forge: "github", Host: "other.example", Owner: "o", Name: "n"}
	result := provider.ReadDescription(context.Background(), forge.ChangeRequestRef{Repository: foreign, Number: 1})
	if result.Failure == nil || result.Failure.Message != `forge-github: host "other.example" is not configured` ||
		len(gh.recorded()) != 0 {
		t.Fatalf("foreign = %+v", result)
	}
}
