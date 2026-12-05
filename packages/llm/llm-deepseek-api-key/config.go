// Port of DSH packages/llm/llm-deepseek-api-key/src/config.ts.
//
// API-key configuration resolved together with one Messages endpoint
// generation and its model listing.

package llmdeepseekapikey

import (
	"net/url"
	"strings"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	llmdeepseek "github.com/zeokeel/zeokeel/packages/llm/llm-deepseek"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
	schema "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// officialOrigin is the origin of the official API, the only endpoint whose
// `/models` listing this route follows.
var officialOrigin = func() string {
	parsed, _ := url.Parse(llmdeepseek.PublicBaseURL)
	return parsed.Scheme + "://" + parsed.Host
}()

// Config is the Messages configuration with a per-request API-key reference.
var Config = schema.Object(append(append(llmdeepseek.DeepSeekConfigFields(), llmdeepseek.ModelListingConfigFields()...),
	schema.Field("apiKeyEnv", schema.String().Role("credential-ref").Default("DEEPSEEK_API_KEY").Volatile()))...)

// Options are the plain deployment inputs for the API-key provider
// (protocol options plus modelsTimeoutMs, modelsMaxAgeMs, apiKeyEnv).
type Options = llmdeepseek.Options

// ResolvedDeepSeekOptions is the endpoint and credential reference captured
// from the same configuration generation.
type ResolvedDeepSeekOptions struct {
	llmdeepseek.DeepSeekConnectionOptions
	// APIKeyEnv is the credential reference used only for this connection snapshot.
	APIKeyEnv credentials.CredentialRef
	// Listing is the official `/models` listing this generation follows; nil
	// when `models` differs from the built-in catalog or the endpoint is not
	// the official API.
	Listing *llmdeepseek.ListingSettings
}

// PlainOptions reads one validated provider configuration.
func PlainOptions(config map[string]any) Options {
	return llmdeepseek.PlainOptions(config)
}

// ResolveAdapterOptions resolves API-key, listing, and protocol settings together.
func ResolveAdapterOptions(config Options, environment launchenvironment.LaunchEnvironmentSnapshot) (*ResolvedDeepSeekOptions, error) {
	messages := Options{}
	for key, value := range config {
		switch key {
		case "modelsTimeoutMs", "modelsMaxAgeMs", "apiKeyEnv":
		default:
			messages[key] = value
		}
	}
	timing, err := llmdeepseek.ResolveListingTiming(config, Name)
	if err != nil {
		return nil, err
	}
	connection, err := llmdeepseek.ResolveAdapterOptions(messages, environment)
	if err != nil {
		return nil, err
	}
	reference := "DEEPSEEK_API_KEY"
	if value, ok := config["apiKeyEnv"].(string); ok {
		reference = value
	}
	ref, err := credentials.NewCredentialRef(reference)
	if err != nil {
		return nil, err
	}
	resolved := &ResolvedDeepSeekOptions{DeepSeekConnectionOptions: *connection, APIKeyEnv: ref}
	if originOf(connection.BaseURL) == officialOrigin && llmdeepseek.IsBuiltInCatalog(connection.Models) {
		listingURL, err := llmdeepseek.ModelListingURL(connection.BaseURL)
		if err != nil {
			return nil, err
		}
		resolved.Listing = &llmdeepseek.ListingSettings{ListingTiming: timing, URL: listingURL}
	}
	return resolved, nil
}

// originOf is WHATWG URL.origin for http(s) URLs (default ports dropped).
func originOf(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "null"
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}
