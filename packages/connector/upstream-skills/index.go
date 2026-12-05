// Port of DSH packages/connector/upstream-skills/src/index.ts.
//
// Upstream skills of CLI app plugins: the Host Service `ctx.upstreamSkills`
// downloads the files that a plugin's entry skill indexes, verifies them,
// publishes them in the DSH cache, and lists the entry skill over them once
// they are there. In a profile, each plugin's files have a directory of their
// own, from which a registration deletes the other pins once its own pin is
// in place.

package upstreamskills

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"gopkg.in/yaml.v3"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/skill/skill"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the DSH service name.
const ServiceName = "upstreamSkills"

// Key is the `upstreamSkills` service key.
var Key = cordis.NewServiceKey[*UpstreamSkills](ServiceName)

var httpsURL = regexp.MustCompile(`^https://[^\s?#@]+$`)

// skillsURL accepts a download prefix that parses as an HTTPS URL without
// credentials, a query, or a fragment.
func skillsURL(value any, _ *schemastery.Options) (any, error) {
	text, _ := value.(string)
	if _, err := url.Parse(text); err != nil || !httpsURL.MatchString(text) {
		return nil, fmt.Errorf("skillsUrls: %s is not an HTTPS URL without credentials, a query, or a fragment", text)
	}
	return text, nil
}

// Config is where every registered plugin's upstream files are downloaded
// from; `skillsUrls` defaults to GitHub's archive host.
var Config = schemastery.Object(
	schemastery.Field("skillsUrls", schemastery.Array(schemastery.Transform(schemastery.String(), skillsURL)).Min(1).Default([]any{"https://codeload.github.com"})),
	schemastery.Field("skillsTimeoutMs", schemastery.Natural().Min(1).Max(timeout.MaxTimerDelayMs).Default(120_000)),
)

// Options is the decoded Config.
type Options struct {
	// SkillsURLs are archive download prefixes tried in order; each serves
	// `<owner>/<repository>/tar.gz/<commit>`.
	SkillsURLs []string `json:"skillsUrls"`
	// SkillsTimeoutMs is how long one prefix may take to deliver the whole
	// archive before the next one is tried.
	SkillsTimeoutMs int64 `json:"skillsTimeoutMs"`
}

// UpstreamSkills holds what CLI app plugins register: for each plugin, the
// entry skill and the download of the upstream files it indexes.
type UpstreamSkills struct {
	config Options
}

// Name implements the service's name.
func (*UpstreamSkills) Name() string { return ServiceName }

// UpstreamSkillsHandle is the upstream files of one registered entry skill,
// which the provider lists only while they are in Directory.
type UpstreamSkillsHandle struct {
	// Directory is the directory the entry skill resolves relative paths
	// against: SkillsDir, or the published cache directory.
	Directory string
	provider  *upstreamSkillProvider
	disposer  *cordis.Disposer
}

// Installed tells whether the upstream files are in place.
func (h *UpstreamSkillsHandle) Installed() bool { return h.provider.installed() }

// Install waits until the upstream files are in place: it returns at once
// when they are, otherwise waits for the running download, or starts one when
// none runs. Cancelling signal stops that download, also for every other
// caller that waits for it. It fails with the cause of signal after it is
// cancelled; the withdrawal reason after the registration is withdrawn; when
// the configured SkillsDir is no longer a directory, without a download;
// otherwise with what failed the download, which is also logged.
func (h *UpstreamSkillsHandle) Install(signal context.Context) error {
	return h.provider.install(signal)
}

// Dispose withdraws the registration before the plugin unloads: it aborts a
// running download and removes the entry skill.
func (h *UpstreamSkillsHandle) Dispose() { h.disposer.Dispose() }

// Register registers the calling plugin's (ctx) entry skill and starts
// downloading the upstream files unless they are in place. In a profile, the
// files go to that profile's own directory for the plugin, and the
// registration deletes the other pins there once, the first time its own pin
// is in place. Unloading ctx aborts the download and removes the entry skill.
// It fails when the entry has no skill name or description in its
// frontmatter, SkillsDir is not a directory, or a skill provider named Name
// is already registered.
func (s *UpstreamSkills) Register(ctx cordis.Context, registration UpstreamSkillsRegistration) (*UpstreamSkillsHandle, error) {
	skills, err := cordis.Require(ctx, skill.Key)
	if err != nil {
		return nil, err
	}
	var profile *appboot.ProfileContext
	if value, ok := cordis.Get(ctx, appboot.ProfileContextKey); ok {
		profile = value
	}
	var provider *upstreamSkillProvider
	disposer, err := skills.RegisterProvider(ctx, func(control skill.SkillProviderControl) (skill.SkillProvider, error) {
		created, err := newUpstreamSkillProvider(registration, s.config, control, ctx.Logger(), profile)
		provider = created
		return created, err
	})
	if err != nil {
		return nil, err
	}
	provider.start()
	provider.prune()
	return &UpstreamSkillsHandle{Directory: provider.directory, provider: provider, disposer: disposer}, nil
}

// pinPrefix is the prefix of the directory name a pin is published under; the
// first 16 digits of its digest follow.
const pinPrefix = "skills-"

// download is one download of the upstream files.
type download struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
	err    error
}

// upstreamSkillProvider lists the entry skill while its upstream files are in
// place, and owns their download.
type upstreamSkillProvider struct {
	options   UpstreamSkillsRegistration
	config    Options
	control   skill.SkillProviderControl
	logger    *cordis.Logger
	name      string
	directory string
	// pins is the profile's own directory for this plugin ("" for a
	// configured SkillsDir and without a profile).
	pins      string
	candidate skill.SkillCandidate
	content   string

	mu       sync.Mutex
	pruned   bool
	download *download
}

func newUpstreamSkillProvider(options UpstreamSkillsRegistration, config Options, control skill.SkillProviderControl, logger *cordis.Logger, profile *appboot.ProfileContext) (*upstreamSkillProvider, error) {
	p := &upstreamSkillProvider{options: options, config: config, control: control, logger: logger, name: options.Name}
	sha := options.Set.Sha256
	if len(sha) > 16 {
		sha = sha[:16]
	}
	pin := pinPrefix + sha
	switch {
	case options.SkillsDir != "":
		directory, err := filepath.Abs(options.SkillsDir)
		if err != nil {
			return nil, err
		}
		p.directory = directory
		if !p.installed() {
			return nil, p.missing(options.SkillsDir)
		}
	case profile == nil:
		p.directory = homepaths.DshCachePath(options.Name, pin)
	default:
		// Only this profile's processes read these pins.
		p.pins = homepaths.DshCachePathIn(profile.Home, options.Name, profile.Name)
		p.directory = filepath.Join(p.pins, pin)
	}
	name, description, content, err := readEntry(options)
	if err != nil {
		return nil, err
	}
	p.content = content
	p.candidate = skill.SkillCandidate{
		SkillSummary: skill.SkillSummary{
			Path: options.Entry, Name: name, Description: description,
			Invocation: skill.SkillInvocationPolicy{ModelInvocable: true, UserInvocable: true},
			Source:     "bundled", Provider: options.Name,
			ResourceBase: &skill.SkillResourceBase{Kind: "directory", Path: p.directory},
		},
		Rank:    skill.BUNDLED_SKILL_RANK,
		Locator: options.Entry,
	}
	return p, nil
}

func (p *upstreamSkillProvider) Name() string { return p.name }

func (p *upstreamSkillProvider) List(skill.SkillLookupOptions) (skill.SkillProviderObservation, error) {
	if p.installed() {
		return skill.CompleteObservation(p.candidate), nil
	}
	return skill.CompleteObservation(), nil
}

func (p *upstreamSkillProvider) Get(skill.SkillCandidate, skill.SkillLookupOptions) (*skill.SkillDefinition, error) {
	if !p.installed() {
		return nil, nil
	}
	return &skill.SkillDefinition{SkillSummary: p.candidate.SkillSummary, Content: p.content}, nil
}

func (p *upstreamSkillProvider) installed() bool {
	info, err := os.Stat(p.directory)
	return err == nil && info.IsDir()
}

// start starts the download at load unless the files are in place. No caller
// waits for it; its failure is logged.
func (p *upstreamSkillProvider) start() {
	if !p.installed() {
		p.mu.Lock()
		p.begin()
		p.mu.Unlock()
	}
}

func (p *upstreamSkillProvider) install(signal context.Context) error {
	if signal == nil {
		signal = context.Background()
	}
	if p.installed() {
		return nil
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	if p.control.Signal.Err() != nil {
		return context.Cause(p.control.Signal)
	}
	if p.options.SkillsDir != "" {
		return p.missing(p.options.SkillsDir)
	}
	p.mu.Lock()
	d := p.download
	if d == nil {
		d = p.begin()
	}
	p.mu.Unlock()
	select {
	case <-d.done:
	case <-signal.Done():
		d.cancel(context.Cause(signal))
		<-d.done
	}
	return d.err
}

// prune starts deleting the other pins from the profile's own directory, once
// per registration: the first time this pin is in place there. It returns at
// once. A pin that cannot be deleted is logged and stays until a later load.
func (p *upstreamSkillProvider) prune() {
	p.mu.Lock()
	if p.pins == "" || p.pruned || !p.installed() {
		p.mu.Unlock()
		return
	}
	p.pruned = true
	p.mu.Unlock()
	pins, current := p.pins, filepath.Base(p.directory)
	go func() {
		entries, err := os.ReadDir(pins)
		if err == nil {
			for _, entry := range entries {
				name := entry.Name()
				if name != current && strings.HasPrefix(name, pinPrefix) {
					if err = os.RemoveAll(filepath.Join(pins, name)); err != nil {
						break
					}
				}
			}
		}
		if err != nil {
			p.warn(p.name+": could not delete the upstream skills this pin replaces", err)
		}
	}()
}

func (p *upstreamSkillProvider) warn(message string, err error) {
	p.logger.Warn(message, map[string]any{"error": err.Error()})
}

// missing is the error for a configured SkillsDir that is not a directory.
func (p *upstreamSkillProvider) missing(skillsDir string) error {
	remedy := "set it to a directory holding the files of " + p.options.Set.Directory + " at their repository paths"
	return fmt.Errorf("%s: skillsDir %s is not a directory; %s", p.name, skillsDir, remedy)
}

// begin starts one download; p.mu is held.
func (p *upstreamSkillProvider) begin() *download {
	ctx, cancel := context.WithCancelCause(context.Background())
	stop := context.AfterFunc(p.control.Signal, func() { cancel(context.Cause(p.control.Signal)) })
	d := &download{cancel: cancel, done: make(chan struct{})}
	p.download = d
	go func() {
		defer stop()
		d.err = p.run(ctx)
		p.mu.Lock()
		if p.download == d {
			p.download = nil
		}
		p.mu.Unlock()
		close(d.done)
		cancel(nil)
	}()
	return d
}

// run runs one download to its end. It stops when signal is cancelled
// (controller or withdrawal), neither of which is logged; any other failure is
// logged as a warning.
func (p *upstreamSkillProvider) run(signal context.Context) error {
	if err := p.publish(signal); err != nil {
		// Another process may have published the directory while this download failed.
		if !p.installed() {
			if signal.Err() == nil {
				p.warn(p.name+": the upstream skills are not available", err)
			} else {
				err = context.Cause(signal)
			}
			return err
		}
	}
	if p.control.Signal.Err() != nil {
		return nil
	}
	p.control.Invalidate()
	p.prune()
	return nil
}

// publish downloads and verifies the files, then publishes them by renaming
// a sibling staging directory.
func (p *upstreamSkillProvider) publish(signal context.Context) error {
	files, err := DownloadSkillSet(signal, p.options.Set, p.config.SkillsURLs, p.config.SkillsTimeoutMs, func(message string, err error) {
		p.warn(p.name+": "+message, err)
	})
	if err != nil {
		return err
	}
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	staging := filepath.Join(filepath.Dir(p.directory), "."+filepath.Base(p.directory)+"-"+hex.EncodeToString(random))
	if err := os.MkdirAll(staging, 0o777); err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err := WriteFiles(files, staging); err != nil {
		return err
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	// A directory another process published first is kept.
	if err := os.Rename(staging, p.directory); err != nil && !p.installed() {
		return err
	}
	return nil
}

var frontmatterPattern = regexp.MustCompile(`^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)`)

// readEntry reads the entry's skill name and description from its YAML
// frontmatter, and its body after the frontmatter.
func readEntry(options UpstreamSkillsRegistration) (name, description, content string, err error) {
	raw, err := os.ReadFile(options.Entry)
	if err != nil {
		return "", "", "", err
	}
	text := string(raw)
	invalid := fmt.Errorf("%s: %s needs YAML frontmatter with a skill name and a description", options.Name, options.Entry)
	match := frontmatterPattern.FindStringSubmatchIndex(text)
	if match == nil {
		return "", "", "", invalid
	}
	var metadata map[string]any
	if yaml.Unmarshal([]byte(text[match[2]:match[3]]), &metadata) != nil {
		metadata = nil
	}
	name, _ = metadata["name"].(string)
	description, _ = metadata["description"].(string)
	if !skill.IsSkillName(name) || description == "" {
		return "", "", "", invalid
	}
	return name, description, strings.TrimSpace(text[match[1]:]), nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-upstream-skills` (DSH default
// export UpstreamSkills, inject ['skills']).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return []string{skill.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// ParseOptions validates config against Config and applies its defaults.
func ParseOptions(value cordis.Value) (Options, error) {
	return schemastery.Parse[Options](Config, value)
}

// Activate provides `upstreamSkills`.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	options, err := ParseOptions(value)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, &UpstreamSkills{config: options})
	return err
}
