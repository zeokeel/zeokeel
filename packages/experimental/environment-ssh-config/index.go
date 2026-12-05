// Port of DSH packages/experimental/environment-ssh-config/src/index.ts.
//
// Contribute SSH-config aliases through the single-destination SSH provider and
// follow changes to the configuration.
//
// Go mapping (PARITY.md): a child fiber is `ctx.Plugin` (the kernel's dynamic
// plugin load, DSH's `ctx.plugin`), and the debounced reload chain is a goroutine
// with a timer instead of a promise chain.

package environmentsshconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	environment "github.com/zeokeel/zeokeel/packages/experimental/environment"
	environmentssh "github.com/zeokeel/zeokeel/packages/experimental/environment-ssh"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name.
const Name = "environment-ssh-config"

// Inject declares the registry populated by the SSH child providers.
func Inject() []string { return []string{environment.ServiceName} }

// Plugin is the Loader row `@deepseek-ai/dsh-environment-ssh-config`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.PluginInject.
func (*Plugin) Inject() []string { return Inject() }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the discovered aliases.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config Config
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	return Apply(ctx, config)
}

// Config is the discovery source and the common SSH-provider configuration.
type Config struct {
	// File is the user SSH configuration; Include paths follow OpenSSH's
	// user-directory rules.
	File string `json:"file"`
	// HandlePrefix is the stable prefix used before each declared Host alias.
	HandlePrefix string `json:"handlePrefix"`
	// Hosts is the optional alias allowlist; an empty list selects all concrete
	// aliases.
	Hosts []string `json:"hosts"`
	// DebounceMs is the settling time before discovery runs again.
	DebounceMs float64 `json:"debounceMs"`
	// Ssh is the common daemon and transport settings; each alias supplies
	// host, handle, displayName and configFile.
	Ssh map[string]any `json:"ssh"`
}

// sshSharedFields are the SSH provider's fields this provider does not supply
// per alias.
var sshSharedFields = []string{
	"daemonPath", "node", "hostKeys", "knownHostsFile", "ssh", "sshKeygen", "killGraceMs", "maxOutputBytes",
}

// ConfigSchema is the Loader schema, identical to DSH's: the `ssh` object is
// the SSH provider's schema minus the alias-supplied fields.
var ConfigSchema = sshConfigSchema()

func sshConfigSchema() *schemastery.Schema {
	fields := make([]schemastery.Prop, 0, 5)
	fields = append(fields,
		schemastery.Field("file", schemastery.String().Default(defaultConfigPath())),
		schemastery.Field("handlePrefix", schemastery.String().Default("ssh-")),
		schemastery.Field("hosts", schemastery.Array(schemastery.String()).Default([]any{})),
		schemastery.Field("debounceMs", schemastery.Natural().Max(2147483647).Default(100)),
	)
	shared := make([]schemastery.Prop, 0, len(sshSharedFields))
	for _, name := range sshSharedFields {
		if inner, ok := sshProviderField(name); ok {
			shared = append(shared, schemastery.Field(name, inner))
		}
	}
	fields = append(fields, schemastery.Field("ssh", schemastery.Object(shared...).Default(map[string]any{})))
	return schemastery.Object(fields...)
}

// sshProviderField reads one field schema from the SSH provider's own schema, so
// validation and defaults stay in one place (DSH's `sharedSshFields`
// projection).
func sshProviderField(name string) (any, bool) {
	dict := environmentssh.ConfigSchema.Dict
	inner, ok := dict[name]
	if !ok {
		return nil, false
	}
	return inner, true
}

// defaultConfigPath is DSH's `join(homedir(), '.ssh', 'config')`.
func defaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".ssh", "config")
	}
	return filepath.Join(home, ".ssh", "config")
}

// resolveConfig is DSH's zod parse of the resolved configuration.
func resolveConfig(config Config) (Config, error) {
	if config.File == "" {
		return Config{}, errors.New("file: Too small: expected string to have >=1 characters")
	}
	if config.HandlePrefix == "" {
		config.HandlePrefix = "ssh-"
	}
	if config.DebounceMs < 0 || config.DebounceMs > 2147483647 {
		return Config{}, errors.New("debounceMs: Too big: expected number to be <=2147483647")
	}
	for _, field := range []string{"host", "handle", "displayName", "configFile"} {
		if _, present := config.Ssh[field]; present {
			return Config{}, fmt.Errorf("ssh.%s is supplied by the SSH configuration provider", field)
		}
	}
	for field := range config.Ssh {
		known := false
		for _, name := range sshSharedFields {
			if name == field {
				known = true
				break
			}
		}
		if !known {
			return Config{}, fmt.Errorf("Unknown SSH configuration field: %s", field)
		}
	}
	return config, nil
}

// Apply registers the configured aliases without connecting to their
// destinations, then follows changes to the configuration files until the
// provider is disposed.
func Apply(ctx cordis.Context, config Config) error {
	parsed, err := resolveConfig(config)
	if err != nil {
		return err
	}
	// Validate the shared settings even when discovery contributes no
	// environments (DSH resolves the SSH schema with a placeholder host).
	common := map[string]any{"host": "configuration-validation"}
	for key, value := range parsed.Ssh {
		common[key] = value
	}
	resolvedCommon, err := environmentssh.ConfigSchema.Validate(common)
	if err != nil {
		return err
	}
	shared, _ := resolvedCommon.(map[string]any)
	file := resolvePath(homepaths.ExpandHomePath(parsed.File))
	// OpenSSH reads no user configuration when ~/.ssh/config is absent; any
	// other configured file must exist.
	optional := file == defaultConfigPath()

	state := &reconciler{
		ctx: ctx, config: parsed, file: file, shared: shared,
		children: map[string]*cordis.Fiber{}, logger: loggerOf(ctx),
	}
	selectAliases := func(aliases []string) []string {
		if len(parsed.Hosts) == 0 {
			return aliases
		}
		selected := make([]string, 0, len(parsed.Hosts))
		for _, requested := range parsed.Hosts {
			for _, alias := range aliases {
				if alias == requested {
					selected = append(selected, requested)
					break
				}
			}
		}
		return selected
	}

	watched := map[string]struct{}{}
	aliases, err := DiscoverHosts(file, DiscoveryOptions{Optional: optional, Directories: watched})
	if err != nil {
		return err
	}
	for _, requested := range parsed.Hosts {
		found := false
		for _, alias := range aliases {
			if alias == requested {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("SSH Host alias %q is not declared in %s", requested, file)
		}
	}
	if err := state.reconcile(ctx, selectAliases(aliases), true); err != nil {
		return err
	}

	loop := &watchLoop{state: state, config: parsed, file: file, optional: optional, selectAliases: selectAliases, watched: watched}
	if err := loop.start(ctx); err != nil {
		return err
	}
	return nil
}

// reconciler owns the child SSH providers.
type reconciler struct {
	ctx      cordis.Context
	config   Config
	file     string
	shared   map[string]any
	children map[string]*cordis.Fiber
	logger   func() Logger
	mu       sync.Mutex
	disposed bool
}

// Logger is the minimum logger surface used here.
type Logger interface {
	Warn(message string, fields cordis.Value)
}

func loggerOf(ctx cordis.Context) func() Logger {
	return func() Logger { return ctx.Logger() }
}

// reconcile removes the children of unselected aliases, then adds children for
// selected aliases whose handles are free.
func (r *reconciler) reconcile(ctx cordis.Context, selected []string, loading bool) error {
	r.mu.Lock()
	disposed := r.disposed
	r.mu.Unlock()
	if disposed {
		return nil
	}
	registries, ok := cordis.Get(ctx, environment.Key)
	for host, child := range r.children {
		keep := false
		for _, name := range selected {
			if name == host {
				keep = true
				break
			}
		}
		if keep {
			continue
		}
		delete(r.children, host)
		for _, requested := range r.config.Hosts {
			if requested == host {
				r.warn("SSH Host alias %q is no longer declared in %s; its environment is removed", host, r.file)
				break
			}
		}
		_ = child.Dispose()
	}
	for _, host := range selected {
		r.mu.Lock()
		disposed = r.disposed
		r.mu.Unlock()
		if disposed {
			return nil
		}
		handleValue := r.config.HandlePrefix + host
		if _, exists := r.children[host]; exists {
			continue
		}
		if ok && registries != nil {
			if handle, err := registries.Handle(handleValue); err == nil {
				// A handle registered by another provider stays with that
				// provider.
				taken := false
				for _, info := range registries.List() {
					if info.Handle == handle {
						taken = true
						break
					}
				}
				if taken {
					continue
				}
			}
		}
		config := make(map[string]any, len(r.shared)+4)
		for key, value := range r.shared {
			config[key] = value
		}
		config["host"] = host
		config["handle"] = handleValue
		config["displayName"] = host
		config["configFile"] = r.file
		child, err := ctx.Plugin(&environmentssh.Plugin{}, config)
		if err != nil {
			if loading {
				return err
			}
			r.warn("Cannot add SSH Host alias %q from %s: %s", host, r.file, err.Error())
			continue
		}
		r.children[host] = child
		if err := child.AwaitSettled(); err != nil {
			if loading {
				return err
			}
			_ = child.Dispose()
			delete(r.children, host)
			r.warn("Cannot add SSH Host alias %q from %s: %s", host, r.file, err.Error())
		}
	}
	return nil
}

// warn logs one formatted warning.
func (r *reconciler) warn(format string, args ...any) {
	defer func() { _ = recover() }()
	logger := loggerOf(r.ctx)()
	if logger == nil {
		return
	}
	logger.Warn(fmt.Sprintf(format, args...), nil)
}

// watchLoop follows the configuration files and rediscovers after a debounce.
type watchLoop struct {
	state         *reconciler
	config        Config
	file          string
	optional      bool
	selectAliases func([]string) []string
	watched       map[string]struct{}

	mu      sync.Mutex
	timer   *time.Timer
	pending bool
	closed  bool
	watches *DirectoryWatch
	work    sync.WaitGroup
}

// start begins watching and schedules one discovery after the debounce.
func (l *watchLoop) start(ctx cordis.Context) error {
	l.watches = NewDirectoryWatch(l.schedule, func(directory string, err error) {
		l.state.warn("Cannot watch %s for SSH configuration changes: %s", directory, err.Error())
	})
	_, err := ctx.EffectLabeled("environment-ssh-config.watch", func() cordis.Effect {
		return cordis.Effect{func() {
			l.mu.Lock()
			l.closed = true
			if l.timer != nil {
				l.timer.Stop()
			}
			l.mu.Unlock()
			l.watches.Close()
		}}
	})
	if err != nil {
		return err
	}
	l.watches.Update(l.watched)
	// A change made before a new watcher started reporting is read by one more
	// discovery after the debounce time.
	l.schedule()
	return nil
}

// schedule queues one debounced reload.
func (l *watchLoop) schedule() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.timer != nil {
		l.timer.Stop()
	}
	l.timer = time.AfterFunc(time.Duration(l.config.DebounceMs)*time.Millisecond, func() {
		l.work.Add(1)
		defer l.work.Done()
		l.reload()
	})
}

// reload discovers again; a failure keeps the current aliases and adds the
// directories it reached to the watched set.
func (l *watchLoop) reload() {
	found := map[string]struct{}{}
	aliases, err := DiscoverHosts(l.file, DiscoveryOptions{Optional: l.optional, Directories: found})
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return
	}
	if err != nil {
		l.state.warn("Keeping the SSH Host aliases discovered before the last change: %s", err.Error())
		for directory := range found {
			l.watched[directory] = struct{}{}
		}
	} else {
		l.watched = found
	}
	rewatched := l.watches.Update(l.watched)
	if err == nil {
		if reconcileErr := l.state.reconcile(l.state.ctx, l.selectAliases(aliases), false); reconcileErr != nil {
			l.state.warn("SSH configuration rediscovery failed: %s", reconcileErr.Error())
		}
	}
	// A new watcher can miss a change made while it starts, so rediscover once
	// more even when reconciling failed.
	if rewatched {
		l.schedule()
	}
}

// resolvePath is Node's `path.resolve`.
func resolvePath(path string) string {
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return path
}

// describeSshTargets renders the selected aliases for diagnostics.
func describeSshTargets(aliases []string) string { return strings.Join(aliases, ", ") }
