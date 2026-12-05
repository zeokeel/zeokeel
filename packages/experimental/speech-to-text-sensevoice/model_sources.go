// Port of DSH packages/experimental/speech-to-text-sensevoice/src/model-sources.ts.
//
// Host-side response comparison for pinned model files on Hugging
// Face-compatible origins.

package speechtotextsensevoice

import (
	"context"
	"net/http"
	"net/url"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// fetch sends one request (DSH global `fetch`); tests replace it.
var fetch = func(request *http.Request) (*http.Response, error) { return http.DefaultClient.Do(request) }

// OrderModelSources prefers the first successful HEAD response while
// retaining other sources for download fallback. All probes settle before
// returning; if every probe fails, the configured order is preserved.
// assetURL is the revision-pinned upstream file URL, origins the nonempty
// configured origins or one explicit deployment origin, and timeoutMs the
// maximum probe duration, including redirects. It returns deduplicated
// download URLs with the first responding source first; a single source
// needs no probe.
func OrderModelSources(assetURL string, origins []string, timeoutMs float64, signal context.Context) ([]string, error) {
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	asset, err := url.Parse(assetURL)
	if err != nil {
		return nil, err
	}
	path := &url.URL{Path: asset.Path, RawPath: asset.RawPath}
	var urls []string
	seen := map[string]bool{}
	for _, origin := range origins {
		base, err := url.Parse(origin)
		if err != nil {
			return nil, err
		}
		href := base.ResolveReference(path).String()
		if !seen[href] {
			seen[href] = true
			urls = append(urls, href)
		}
	}
	if len(urls) == 1 {
		return urls, nil
	}
	probeDeadline, err := timeout.NewDeadline(signal, timeoutMs, "SPEECH_SOURCE_PROBE_TIMEOUT")
	if err != nil {
		return nil, err
	}
	defer probeDeadline.Dispose()
	probing, finished := context.WithCancel(probeDeadline.Signal)
	defer finished()
	type probe struct {
		url      string
		response *http.Response
		err      error
	}
	results := make(chan probe, len(urls))
	for _, target := range urls {
		go func() {
			request, err := http.NewRequestWithContext(probing, http.MethodHead, target, nil)
			if err != nil {
				results <- probe{url: target, err: err}
				return
			}
			response, err := fetch(request)
			results <- probe{url: target, response: response, err: err}
		}()
	}
	preferred := ""
	settled := make([]probe, 0, len(urls))
	for len(settled) < len(urls) {
		result := <-results
		settled = append(settled, result)
		if preferred == "" && result.err == nil && result.response.StatusCode >= 200 && result.response.StatusCode < 300 {
			preferred = result.url
			// Downloads can still work when an origin refuses HEAD or
			// exceeds the probe deadline; the rest are joined below.
			finished()
		}
	}
	for _, result := range settled {
		if result.response != nil && result.response.Body != nil {
			_ = result.response.Body.Close()
		}
	}
	if signal.Err() != nil {
		return nil, context.Cause(signal)
	}
	if preferred == "" {
		return urls, nil
	}
	ordered := []string{preferred}
	for _, target := range urls {
		if target != preferred {
			ordered = append(ordered, target)
		}
	}
	return ordered, nil
}
