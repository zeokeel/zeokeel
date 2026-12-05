// Go-only helper: convert a `file://` URL from the Loader to a filesystem
// path (Node `fileURLToPath`).

package pluginpackageinventorydeepseek

import (
	"net/url"
)

// urlToPath converts a `file://` URL to the local path it names.
func urlToPath(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != "file" {
		return "", &url.Error{Op: "fileURLToPath", URL: raw, Err: errNotAFileURL}
	}
	return parsed.Path, nil
}

// errNotAFileURL is returned for a non-file URL.
var errNotAFileURL = notFileURLError("the URL scheme is not file:")

// notFileURLError is a constant error type for URL scheme failures.
type notFileURLError string

func (e notFileURLError) Error() string { return string(e) }
