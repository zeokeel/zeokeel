// Shared seams for the DSH specs whose composition includes the shipping
// rows. They live in the external test package because the ported rows
// (`llm-deepseek-api-key`, `deepseek-auth`) import this package.

package llmdeepseek_test

import "net/http"

// doerFunc adapts a function to the adapter's HTTP transport seam.
type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(request *http.Request) (*http.Response, error) { return f(request) }
