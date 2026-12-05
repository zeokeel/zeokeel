// DSH packages/bundle/web-app/src/startup.ts 与 src/public-url.ts（`@deepseek-ai/dsh-web-app/startup`，
// `web-startup` 行）：从 `cmdlineArgs` 解析 web 参数族，提供 webserver、web-runtime 与 connection
// 所注入的 `webStartup` 服务。

package webapp

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// WebStartupRow 是本包子路径入口的 Loader 行名。
const WebStartupRow = "@deepseek-ai/dsh-web-app/startup"

// WebStartupKey is the `webStartup` service. Its value is a map holding only
// the keys the invocation named (DSH spreads absent flags away), so
// `ctx.webStartup.host ?? '127.0.0.1'` sees `undefined`.
var WebStartupKey = cordis.NewServiceKey[map[string]any]("webStartup")

// WebStartup is the parsed `web` flag family.
type WebStartup struct {
	OpenBrowser  bool
	Host         *string
	Port         *int
	PublicURL    *string
	TrustedHosts []string
	TLSCert      *string
	TLSKey       *string
}

// Values renders the `webStartup` service value.
func (w *WebStartup) Values() map[string]any {
	trusted := make([]any, len(w.TrustedHosts))
	for i, h := range w.TrustedHosts {
		trusted[i] = h
	}
	values := map[string]any{"openBrowser": w.OpenBrowser, "trustedHosts": trusted}
	if w.Host != nil {
		values["host"] = *w.Host
	}
	if w.Port != nil {
		values["port"] = *w.Port
	}
	if w.PublicURL != nil {
		values["publicUrl"] = *w.PublicURL
	}
	if w.TLSCert != nil && w.TLSKey != nil {
		values["tls"] = map[string]any{"certFile": *w.TLSCert, "keyFile": *w.TLSKey}
	}
	return values
}

// WebHelp is the `web` command's help text: the byte-for-byte stdout of
// `dsh web --help`, recorded in testdata/dsh/web-help.txt and pinned by
// `TestWebHelpMatchesTheRecordedDSHText`. Commander renders it from the option
// table in DSH's webCommand() — one `term  description` line per flag, wrapped
// at 80 columns with a 33-column continuation indent — and appends the
// Examples block DSH supplies through addHelpText('after', …).
//
// The one deviation is the command name: DSH names the same profile
// `dsh --profile web`, ZeoKeel's launcher names it `zeokeel web` (root help:
// "zeokeel web — boot the web profile (same as: zeokeel --profile web)").
// Every other byte — option order, wording, wrap points, indentation, blank
// lines, and the trailing blank line — is DSH's.
//
// The launcher's own `--patch <path>` overlay is NOT listed here: it belongs to
// the launcher flag surface (`zeokeel --help`), is stripped by
// splitLauncherArgs before the app parses its flags, and DSH's web command has
// no such option.
const WebHelp = `Usage: zeokeel web [options]

Serve the DeepSeek Harness browser UI.

Options:
  --host <host>                  bind address: one concrete IPv4 or IPv6 literal
                                 of a local interface; wildcard addresses are
                                 rejected
  --no-open                      do not open the Web UI in the default browser
  --port <port>                  listen port; pass 0 to let the OS pick a free
                                 one
  --public-url <url>             advertise this HTTP(S) root in the printed,
                                 opened, runtime-context, and DSH_WEB_URL forms;
                                 grants no trust
  --trusted-host <authority...>  extra authority the /api browser-trust fence
                                 accepts (host or host:port; repeatable)
  --tls-cert <file>              PEM server certificate chain; requires
                                 --tls-key
  --tls-key <file>               unencrypted PEM private key; requires
                                 --tls-cert
  -h, --help                     show this help

Examples:
  zeokeel web                                serve on the composed host and port
  zeokeel web --no-open                      serve without opening a browser
  zeokeel web --port 8080                    serve on another port
  zeokeel web --host 10.0.0.7                bind one local interface address
  zeokeel web --public-url https://app.example/ui/ --trusted-host app.example
                                             advertise a prefix-stripping HTTPS proxy entry and admit its authority
  zeokeel web --tls-cert ./server-chain.pem --tls-key ./server-key.pem
                                             serve HTTPS with an existing certificate and key

`

// ErrHelp is returned for -h/--help.
var ErrHelp = errors.New("help requested")

var digits = regexp.MustCompile(`^\d+$`)

// ParseWebStartup parses the web flag family with DSH's validation texts.
func ParseWebStartup(args []string) (*WebStartup, error) {
	w := &WebStartup{OpenBrowser: true, TrustedHosts: []string{}}
	var port *string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, inline := strings.Cut(arg, "=")
		takeValue := func() (string, error) {
			if inline {
				return value, nil
			}
			// A required option-argument takes the next argument, dash or not.
			if i+1 >= len(args) {
				return "", fmt.Errorf("error: option '%s' argument missing", optionSpec(name))
			}
			i++
			return args[i], nil
		}
		switch name {
		case "-h", "--help":
			return nil, ErrHelp
		case "--no-open":
			w.OpenBrowser = false
		case "--host", "--port", "--public-url", "--tls-cert", "--tls-key":
			v, err := takeValue()
			if err != nil {
				return nil, err
			}
			switch name {
			case "--host":
				w.Host = &v
			case "--port":
				port = &v
			case "--public-url":
				w.PublicURL = &v
			case "--tls-cert":
				w.TLSCert = &v
			case "--tls-key":
				w.TLSKey = &v
			}
		case "--trusted-host":
			v, err := takeValue()
			if err != nil {
				return nil, err
			}
			w.TrustedHosts = append(w.TrustedHosts, v)
			// Variadic: following non-option arguments are more authorities.
			for !inline && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				w.TrustedHosts = append(w.TrustedHosts, args[i])
			}
		default:
			if strings.HasPrefix(arg, "-") {
				return nil, fmt.Errorf("error: unknown option '%s'", arg)
			}
			return nil, fmt.Errorf("error: too many arguments. Expected 0 arguments but got %d.", len(args)-i)
		}
	}
	if w.Host != nil && webserver.IsWildcardHost(*w.Host) {
		return nil, fmt.Errorf("error: --host %s is an unspecified (wildcard) address, which is not supported: binding every interface would expose remote code execution to the network; bind one concrete IPv4 or IPv6 address instead", *w.Host)
	}
	if port != nil {
		if !digits.MatchString(*port) {
			return nil, fmt.Errorf("error: --port must be a number, got %s", jsonQuote(*port))
		}
		n, err := strconv.Atoi(*port)
		if err != nil {
			return nil, fmt.Errorf("error: --port must be a number, got %s", jsonQuote(*port))
		}
		w.Port = &n
	}
	if (w.TLSCert == nil) != (w.TLSKey == nil) {
		return nil, errors.New("error: --tls-cert and --tls-key must be supplied together")
	}
	if w.PublicURL != nil {
		if _, err := ParsePublicURL(*w.PublicURL, "--public-url"); err != nil {
			return nil, fmt.Errorf("error: %s", err.Error())
		}
	}
	return w, nil
}

func optionSpec(name string) string {
	switch name {
	case "--trusted-host":
		return "--trusted-host <authority...>"
	case "--public-url":
		return "--public-url <url>"
	case "--tls-cert", "--tls-key":
		return name + " <file>"
	}
	return name + " <" + strings.TrimPrefix(name, "--") + ">"
}

func jsonQuote(s string) string {
	return strconv.Quote(s)
}

var (
	controlChars = regexp.MustCompile("[\x00-\x20\x7f]")
	httpScheme   = regexp.MustCompile(`(?i)^https?://`)
)

// ParsePublicURL parses an advertised public HTTP(S) root (DSH parsePublicUrl).
func ParsePublicURL(value, label string) (*url.URL, error) {
	if controlChars.MatchString(value) {
		return nil, fmt.Errorf("%s must not contain ASCII whitespace or control characters", label)
	}
	if !httpScheme.MatchString(value) {
		return nil, fmt.Errorf("%s must be an absolute http or https URL of the form http(s)://host[/prefix]", label)
	}
	if strings.ContainsAny(value, "?#") {
		return nil, fmt.Errorf("%s must not include a query or fragment (? or #)", label)
	}
	rest := value[strings.Index(value, "://")+3:]
	authority := rest
	if at := strings.IndexAny(rest, `/\`); at >= 0 {
		authority = rest[:at]
	}
	if authority == "" {
		return nil, fmt.Errorf("%s must name a host after http:// or https://", label)
	}
	if strings.Contains(authority, "@") {
		return nil, fmt.Errorf("%s must not include credentials (a username or password before @, including an empty user)", label)
	}
	parsed, err := url.Parse(strings.ReplaceAll(value, `\`, "/"))
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("%s must be an absolute http or https URL", label)
	}
	if !strings.HasSuffix(parsed.Path, "/") {
		parsed.Path += "/"
	}
	return parsed, nil
}

// StartupPlugin is the `web-startup` glue plugin.
type StartupPlugin struct{}

func (StartupPlugin) Name() string     { return "web-startup" }
func (StartupPlugin) Inject() []string { return []string{cmdline.CmdlineArgsName} }

func (StartupPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	args, err := ctx.Require(cmdline.CmdlineArgsKey)
	if err != nil {
		return err
	}
	startup, err := ParseWebStartup(args.Get())
	if errors.Is(err, ErrHelp) {
		// `--help` provides no service, so no server binds.
		return nil
	}
	if err != nil {
		return err
	}
	_, err = ctx.Provide(WebStartupKey, startup.Values())
	return err
}
