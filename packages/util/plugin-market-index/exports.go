// Go-only glue (no DSH counterpart): exported views of this package's WHATWG
// URL parser and node-semver comparisons, for DSH consumers that call
// `new URL(...)` and `semver` directly beside this package
// (`@deepseek-ai/dsh-plugin-market` reads index URLs, hosted Git addresses,
// and listed versions with them). The behaviour is the one this package's own
// validation already uses.

package pluginmarketindex

// WHATWGURL is a URL parsed as DSH's `new URL(input)` parses it.
type WHATWGURL struct{ u *whatwgURL }

// ParseWHATWGURL is `new URL(input)`; ok=false where DSH throws a TypeError
// (`URL.canParse(input)` is false).
func ParseWHATWGURL(input string) (*WHATWGURL, bool) {
	u, ok := newURL(input, "")
	if !ok {
		return nil, false
	}
	return &WHATWGURL{u: u}, true
}

// Href is the `href` getter.
func (u *WHATWGURL) Href() string { return u.u.href() }

// Protocol is the `protocol` getter, such as `https:`.
func (u *WHATWGURL) Protocol() string { return u.u.protocol() }

// Username is the `username` getter.
func (u *WHATWGURL) Username() string { return u.u.username }

// Password is the `password` getter.
func (u *WHATWGURL) Password() string { return u.u.password }

// Hostname is the `hostname` getter.
func (u *WHATWGURL) Hostname() string { return u.u.hostname() }

// Host is the `host` getter: the hostname and a non-default port.
func (u *WHATWGURL) Host() string { return u.u.hostWithPort() }

// Pathname is the `pathname` getter.
func (u *WHATWGURL) Pathname() string { return u.u.pathname() }

// Origin is the `origin` getter.
func (u *WHATWGURL) Origin() string { return u.u.origin() }

// Search is the `search` getter: `?` and the query, or "" for no or an empty
// query.
func (u *WHATWGURL) Search() string {
	if u.u.query == nil || *u.u.query == "" {
		return ""
	}
	return "?" + *u.u.query
}

// Hash is the `hash` getter: `#` and the fragment, or "" for no or an empty
// fragment.
func (u *WHATWGURL) Hash() string {
	if u.u.fragment == nil || *u.u.fragment == "" {
		return ""
	}
	return "#" + *u.u.fragment
}

// SemverValid reports whether `semver.valid(version)` is not null.
func SemverValid(version string) bool {
	_, err := parseSemver(version)
	return err == nil
}

// SemverPrerelease reports whether `semver.prerelease(version)` is not null:
// the version is valid and carries a prerelease tag.
func SemverPrerelease(version string) bool {
	parsed, err := parseSemver(version)
	return err == nil && len(parsed.prerelease) > 0
}

// SemverGt is `semver.gt(a, b)`; it fails as DSH throws (`Invalid Version:
// ...`) for an invalid version.
func SemverGt(a, b string) (bool, error) {
	left, err := parseSemver(a)
	if err != nil {
		return false, err
	}
	right, err := parseSemver(b)
	if err != nil {
		return false, err
	}
	return left.compare(right) > 0, nil
}
