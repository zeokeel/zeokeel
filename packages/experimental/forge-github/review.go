// Port of DSH packages/experimental/forge-github/src/review.ts.
//
// GitHub review writes with commit checks and explicit treatment of uncertain
// outcomes.

package forgegithub

import (
	"context"
	"regexp"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// reviewPull is the preflight answer: the head commit and state.
type reviewPreflight struct {
	Head  string
	State string
}

// reviewReceipt is the saved review's URL.
type reviewReceipt struct{ HTMLURL string }

// reviewEvents maps a provider-neutral review event to GitHub's.
var reviewEvents = map[forge.ForgeReviewEvent]string{
	forge.ReviewEventComment: "COMMENT", forge.ReviewEventApprove: "APPROVE",
	forge.ReviewEventRequestChanges: "REQUEST_CHANGES",
}

// inlineComment is one inline comment addressed to a side of a diff.
type inlineComment struct {
	Path      string  `json:"path"`
	Side      string  `json:"side"`
	Line      int     `json:"line"`
	Body      string  `json:"body"`
	StartLine *int    `json:"start_line,omitempty"`
	StartSide *string `json:"start_side,omitempty"`
}

// inlineOf maps one provider-neutral line comment to GitHub's request shape.
func inlineOf(comment forge.ForgeLineComment) inlineComment {
	side := "RIGHT"
	if comment.Side == "L" {
		side = "LEFT"
	}
	out := inlineComment{Path: comment.Path, Side: side, Line: comment.EndLine, Body: comment.Body}
	if comment.StartLine != comment.EndLine {
		start := comment.StartLine
		startSide := side
		out.StartLine = &start
		out.StartSide = &startSide
	}
	return out
}

// failedReview is the refusal a failed request reports.
func failedReview(output GhOutput, write bool) forge.ForgeReviewResult {
	known := refusedStatus.MatchString(output.Stderr)
	code := "failed"
	if write && !known {
		code = "unknown"
	}
	message := strings.TrimSpace(output.Stderr)
	if message == "" {
		message = strings.TrimSpace(output.Stdout)
	}
	if message == "" {
		message = "GitHub request failed"
	}
	return forge.ForgeReviewResult{Code: code, Message: message}
}

// var reviewURLPattern is the scheme and host check of a returned review URL.
var reviewURLPattern = regexp.MustCompile(`^https://([^/?#]+)`)

// submitGitHubReview sends one review mutation using JSON on stdin, never shell
// or argument interpolation.
func submitGitHubReview(gh GhRunner, ref forge.ChangeRequestRef, request forge.ForgeReviewRequest, signal context.Context) (forge.ForgeReviewResult, error) {
	repository, err := CheckedRepository(ref)
	if err != nil {
		return forge.ForgeReviewResult{}, err
	}
	endpoint := "repos/" + repository.Owner + "/" + repository.Name + "/pulls/" + itoa(ref.Number)
	read, err := gh(signal, []string{"api", "--hostname", repository.Host, endpoint}, nil)
	if err != nil {
		if signal.Err() != nil {
			return forge.ForgeReviewResult{}, abortError(signal)
		}
		return forge.ForgeReviewResult{Code: "failed", Message: err.Error()}, nil
	}
	if read.ExitCode != 0 {
		return failedReview(read, false), nil
	}
	current, ok := decodeReviewPull(read.Stdout)
	if !ok {
		return forge.ForgeReviewResult{Code: "failed", Message: "unexpected GitHub pull request response"}, nil
	}
	if current.Head != request.HeadSha {
		return forge.ForgeReviewResult{OK: false, Code: "stale", Message: "The pull request head has changed"}, nil
	}
	if current.State != "open" {
		return forge.ForgeReviewResult{OK: false, Code: "failed", Message: "The pull request is not open"}, nil
	}
	if signal.Err() != nil {
		return forge.ForgeReviewResult{}, abortError(signal)
	}
	body := ""
	path := endpoint + "/reviews"
	if request.Kind == forge.ReviewRequestComment {
		if request.Comment == nil {
			return forge.ForgeReviewResult{Code: "failed", Message: "The review comment is missing"}, nil
		}
		path = endpoint + "/comments"
		body = marshalJSON(struct {
			CommitID string `json:"commit_id"`
			inlineComment
		}{CommitID: request.HeadSha, inlineComment: inlineOf(*request.Comment)})
	} else {
		comments := make([]inlineComment, 0, len(request.Comments))
		for _, comment := range request.Comments {
			comments = append(comments, inlineOf(comment))
		}
		body = marshalJSON(struct {
			CommitID string          `json:"commit_id"`
			Event    string          `json:"event"`
			Body     string          `json:"body"`
			Comments []inlineComment `json:"comments"`
		}{CommitID: request.HeadSha, Event: reviewEvents[request.Event], Body: request.Body, Comments: comments})
	}
	output, err := gh(signal, []string{"api", "--hostname", repository.Host, "--method", "POST", path, "--input", "-"}, &body)
	if err != nil {
		code := "unknown"
		var unavailable *GhUnavailableError
		if asUnavailable(err, &unavailable) {
			code = "failed"
		}
		return forge.ForgeReviewResult{Code: code, Message: err.Error()}, nil
	}
	if output.ExitCode != 0 {
		return failedReview(output, true), nil
	}
	receipt, ok := decodeReviewReceipt(output.Stdout)
	if !ok {
		return forge.ForgeReviewResult{Code: "unknown", Message: "unexpected GitHub receipt for the review"}, nil
	}
	url := reviewURLPattern.FindStringSubmatch(receipt)
	valid := url != nil && url[1] == repository.Host
	if !valid {
		return forge.ForgeReviewResult{Code: "unknown", Message: "GitHub returned an invalid review URL"}, nil
	}
	return forge.ForgeReviewResult{OK: true, URL: receipt}, nil
}

// decodeReviewPull validates the preflight answer.
func decodeReviewPull(text string) (reviewPreflight, bool) {
	body, ok := parseJSON(text)
	if !ok {
		return reviewPreflight{}, false
	}
	object, ok := asObject(body)
	if !ok {
		return reviewPreflight{}, false
	}
	head, ok := asObject(object["head"])
	if !ok {
		return reviewPreflight{}, false
	}
	sha, ok := asString(head["sha"])
	if !ok {
		return reviewPreflight{}, false
	}
	state, ok := asString(object["state"])
	if !ok {
		return reviewPreflight{}, false
	}
	return reviewPreflight{Head: sha, State: state}, true
}

// decodeReviewReceipt validates `{ html_url: url }`.
func decodeReviewReceipt(text string) (string, bool) {
	body, ok := parseJSON(text)
	if !ok {
		return "", false
	}
	object, ok := asObject(body)
	if !ok {
		return "", false
	}
	htmlURL, ok := asString(object["html_url"])
	if !ok || !isURL(htmlURL) {
		return "", false
	}
	return htmlURL, true
}

// isURL reports whether text is an absolute URL (zod `z.url()`).
func isURL(text string) bool {
	matched, err := regexp.MatchString(`^[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/?#]+[^\s]*$`, text)
	return err == nil && matched
}
