// Go port of DSH packages/bundle/web-app/tests/public-url.spec.ts and
// tests/startup.spec.ts. DSH drives the provider through a real Loader tree
// with ESM fixture rows; Go drives the same plugin entry
// (`StartupPlugin.Activate`) over a provided `cmdlineArgs` service, which is the
// only thing the DSH fixtures add.

package webapp

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
)

func TestAcceptsCanonicalHTTPRootsAndNormalizesAMissingTrailingSlash(t *testing.T) {
	for _, row := range [][2]string{
		{"https://app.example", "https://app.example/"},
		{"https://app.example/ui", "https://app.example/ui/"},
		{"https://app.example:8443/ui", "https://app.example:8443/ui/"},
		{"https://[::1]:8443/ui", "https://[::1]:8443/ui/"},
		{"HTTPS://app.example/UI", "https://app.example/UI/"},
	} {
		parsed, err := ParsePublicURL(row[0], "publicUrl")
		if err != nil {
			t.Fatalf("%s: %v", row[0], err)
		}
		if got := parsed.String(); got != row[1] {
			t.Fatalf("%s: got %q want %q", row[0], got, row[1])
		}
	}
}

func TestRejectsEveryPublicURLHazard(t *testing.T) {
	// One row per rejection branch; the whitespace check precedes the scheme check.
	for _, row := range [][2]string{
		{"/web/ui", "publicUrl must be an absolute http or https URL of the form http(s)://host[/prefix]"},
		{"https://app.example/ui ", "publicUrl must not contain ASCII whitespace or control characters"},
		{"https://app.example/ui?x=1", "publicUrl must not include a query or fragment (? or #)"},
		{"https://app.example/ui#frag", "publicUrl must not include a query or fragment (? or #)"},
		{"https:///ui", "publicUrl must name a host after http:// or https://"},
		{"https://user@example.com/", "publicUrl must not include credentials (a username or password before @, including an empty user)"},
		{"https://@example.com/", "publicUrl must not include credentials (a username or password before @, including an empty user)"},
		{"https://[broken/", "publicUrl must be an absolute http or https URL"},
	} {
		_, err := ParsePublicURL(row[0], "publicUrl")
		if err == nil {
			t.Fatalf("%s: expected a rejection", row[0])
		}
		if err.Error() != row[1] {
			t.Fatalf("%s: got %q want %q", row[0], err.Error(), row[1])
		}
	}
}

func TestTheFlagFamilyLabelIsUsedInRejections(t *testing.T) {
	_, err := ParsePublicURL("/web/ui", "--public-url")
	if err == nil || err.Error() != "--public-url must be an absolute http or https URL of the form http(s)://host[/prefix]" {
		t.Fatalf("got %v", err)
	}
}

// bootProvider mounts the real provider over a provided `cmdlineArgs` service
// and returns the `webStartup` value (nil when the invocation failed).
func bootProvider(t *testing.T, args []string) (map[string]any, error) {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	if err := cmdline.ProvideCmdline(root, cmdline.CmdlineHost{Args: args, Exit: func(int) {}}); err != nil {
		t.Fatal(err)
	}
	fiber, err := root.Plugin(StartupPlugin{}, nil)
	if err := activationError(fiber, err); err != nil {
		return nil, err
	}
	value, ok := root.Get(WebStartupKey)
	if !ok {
		return nil, nil
	}
	return value, nil
}

func activationError(fiber *cordis.Fiber, err error) error {
	if err != nil {
		return err
	}
	if fiber.State() != cordis.Active {
		if failure := fiber.Error(); failure != nil {
			return failure
		}
		return errors.New("web-startup is not active")
	}
	return nil
}

func TestPublishesEachFlagAndTheDirectServiceExpressions(t *testing.T) {
	values, err := bootProvider(t, []string{
		"--host", "127.0.0.1",
		"--no-open",
		"--port", "8080",
		"--trusted-host", "lab.internal", "lab-2.internal",
		"--trusted-host", "10.0.0.9",
		"--tls-cert", "fullchain.pem",
		"--tls-key", "private-key.pem",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"host":         "127.0.0.1",
		"openBrowser":  false,
		"port":         8080,
		"trustedHosts": []any{"lab.internal", "lab-2.internal", "10.0.0.9"},
		"tls":          map[string]any{"certFile": "fullchain.pem", "keyFile": "private-key.pem"},
	}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("got %#v want %#v", values, want)
	}
}

func TestRejectsWildcardBindAddressesBeforeConsumersActivate(t *testing.T) {
	// The webserver suite owns the wildcard spellings; the CLI only has to
	// refuse them by address value before any consumer activates.
	for _, host := range []string{"0.0.0.0", "::ffff:0.0.0.0"} {
		values, err := bootProvider(t, []string{"--host", host})
		if err == nil || !strings.Contains(err.Error(), "error: --host "+host+" is an unspecified (wildcard) address") {
			t.Fatalf("%s: %v", host, err)
		}
		if values != nil {
			t.Fatalf("%s: the service must stay unpublished", host)
		}
	}
}

func TestLeavesDeploymentValuesToEachConsumerWhenFlagsOmitThem(t *testing.T) {
	values, err := bootProvider(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"openBrowser": true, "trustedHosts": []any{}}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("got %#v want %#v", values, want)
	}
}

func TestHelpPublishesNoServiceAndDoesNotFail(t *testing.T) {
	if _, err := ParseWebStartup([]string{"--help"}); !errors.Is(err, ErrHelp) {
		t.Fatalf("parser: %v", err)
	}
	// The plugin swallows the help request: no server binds and no service appears.
	values, err := bootProvider(t, []string{"--help"})
	if err != nil {
		t.Fatalf("activation: %v", err)
	}
	if values != nil {
		t.Fatal("--help must provide no service")
	}
	if !strings.Contains(WebHelp, "--public-url") || !strings.Contains(WebHelp, "--trusted-host") || !strings.Contains(WebHelp, "--no-open") {
		t.Fatal("help text lost a documented flag")
	}
}

func TestRejectsANonNumericPortBeforeConsumersActivate(t *testing.T) {
	values, err := bootProvider(t, []string{"--port", "abc"})
	if err == nil || !strings.Contains(err.Error(), "--port must be a number") {
		t.Fatalf("got %v", err)
	}
	if values != nil {
		t.Fatal("the service must stay unpublished")
	}
}

func TestPublishesPublicURLAsAdvertisementOnly(t *testing.T) {
	values, err := bootProvider(t, []string{
		"--public-url", "https://web.example/ui",
		"--trusted-host", "lab.internal",
	})
	if err != nil {
		t.Fatal(err)
	}
	// webStartup carries the raw string: the web-runtime row normalizes it.
	want := map[string]any{
		"openBrowser":  true,
		"publicUrl":    "https://web.example/ui",
		"trustedHosts": []any{"lab.internal"},
	}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("got %#v want %#v", values, want)
	}
}

func TestRejectsAnUnpairedTLSFlag(t *testing.T) {
	for _, flag := range []string{"--tls-cert", "--tls-key"} {
		values, err := bootProvider(t, []string{flag, "server.pem"})
		if err == nil || !strings.Contains(err.Error(), "--tls-cert and --tls-key must be supplied together") {
			t.Fatalf("%s: %v", flag, err)
		}
		if values != nil {
			t.Fatalf("%s: the service must stay unpublished", flag)
		}
	}
}

func TestRejectsAMalformedPublicURLBeforeConsumersActivate(t *testing.T) {
	values, err := bootProvider(t, []string{"--public-url", "/web/ui"})
	if err == nil || !strings.Contains(err.Error(), "error: --public-url must be an absolute http or https URL of the form http(s)://host[/prefix]") {
		t.Fatalf("got %v", err)
	}
	if values != nil {
		t.Fatal("the service must stay unpublished")
	}
}
