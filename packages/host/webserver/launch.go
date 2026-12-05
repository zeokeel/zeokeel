// Go integration glue with no file counterpart in this DSH package: DSH's
// WebApp (packages/bundle/web-app) reads `ctx.webServer.getOrigin()` after
// readiness, emits `webserver/entry-url`, prints the entries, and opens the
// first eligible one. Launch exposes that same sequence to Go embedders
// (apps/cli, apps/desktop, tests); printing and browser handoff stay with the
// caller. See PARITY.md.

package webserver

import (
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// LaunchInfo describes a listening WebServer.
type LaunchInfo struct {
	// Addr is the bound listener address (host:port).
	Addr string
	// Origin is GetOrigin(), e.g. http://127.0.0.1:3080.
	Origin string
	// BaseURL is the advertised base URL entries were collected for
	// (Origin + "/").
	BaseURL string
	// Entries are the `webserver/entry-url` contributions in listener order.
	Entries []WebEntryURL
	// LoginURL is the first entry eligible for browser handoff (with the
	// token provider mounted: BaseURL plus `?token=<launch token>`), or
	// BaseURL when no entry is.
	LoginURL string
}

// Launch reads the `webServer` service from ctx and returns its bound address
// and the login URL collected through `webserver/entry-url`.
func Launch(ctx cordis.Context) (LaunchInfo, error) {
	server, ok := ctx.Get(Key)
	if !ok || server == nil {
		return LaunchInfo{}, errors.New("webserver: the webServer service is not available")
	}
	return server.Launch()
}

// Launch is the method form of Launch for a WebServer already in hand.
func (s *WebServer) Launch() (LaunchInfo, error) {
	origin, err := s.GetOrigin()
	if err != nil {
		return LaunchInfo{}, err
	}
	info := LaunchInfo{Addr: s.Addr(), Origin: origin, BaseURL: origin + "/"}
	info.Entries = s.CollectEntryURLs(info.BaseURL)
	info.LoginURL = info.BaseURL
	for _, entry := range info.Entries {
		if entry.Open {
			info.LoginURL = entry.URL
			break
		}
	}
	return info, nil
}
