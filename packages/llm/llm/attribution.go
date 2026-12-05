// Port of DSH packages/llm/llm/src/attribution.ts.
//
// The non-secret product identity every provider request sends as
// `User-Agent`, keeping adapters from drifting.

package llm

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
)

// PackageVersion is the DSH package.json `version` this port mirrors; it is
// the single source of the User-Agent version (DSH reads its own manifest).
const PackageVersion = "0.2.3-alpha.3"

// AppIdentity is the static public application identity sent to providers.
type AppIdentity struct {
	// Product is the `User-Agent` product token (lowercase, hyphenated).
	Product string
	// Version is the product version.
	Version string
	// URL is the repository home URL, used as the `User-Agent` comment.
	URL string
	// Suffix returns the RFC 9110 product token appended after the comment
	// ("" = none); nil means none. DSH's getter may throw; here it errors.
	Suffix func() (string, error)
}

// RFC 9110 §10.1.5 `product = token ["/" product-version]`.
var productToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+(?:/[!#$%&'*+.^_`|~0-9A-Za-z-]+)?$")

// launchSuffix reads DSH_USER_AGENT_SUFFIX on each use.
func launchSuffix() (string, error) {
	value := os.Getenv("DSH_USER_AGENT_SUFFIX")
	if value == "" {
		return "", nil
	}
	if !productToken.MatchString(value) {
		return "", fmt.Errorf("DSH_USER_AGENT_SUFFIX must be an RFC 9110 product token; got %s", strconv.Quote(value))
	}
	return value, nil
}

// AppIdentityDefault is the harness's own identity (DSH APP_IDENTITY); its
// suffix reads DSH_USER_AGENT_SUFFIX.
var AppIdentityDefault = AppIdentity{
	Product: "deepseek-harness",
	Version: PackageVersion,
	URL:     "https://github.com/deepseek-ai/deepseek-harness",
	Suffix:  launchSuffix,
}

// UserAgent renders `product/version (+url)`, then ` suffix` when present.
// A nil identity uses AppIdentityDefault.
func UserAgent(identity *AppIdentity) (string, error) {
	if identity == nil {
		identity = &AppIdentityDefault
	}
	base := fmt.Sprintf("%s/%s (+%s)", identity.Product, identity.Version, identity.URL)
	if identity.Suffix == nil {
		return base, nil
	}
	suffix, err := identity.Suffix()
	if err != nil {
		return "", err
	}
	if suffix == "" {
		return base, nil
	}
	return base + " " + suffix, nil
}

// AttributionHeaders builds the headers an adapter must send on every
// provider request (currently just `user-agent`). Omission cannot suppress
// attribution: nil uses AppIdentityDefault.
func AttributionHeaders(identity *AppIdentity) (map[string]string, error) {
	agent, err := UserAgent(identity)
	if err != nil {
		return nil, err
	}
	return map[string]string{"user-agent": agent}, nil
}
