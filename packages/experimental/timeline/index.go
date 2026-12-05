// Port of DSH packages/experimental/timeline/src/index.ts.

package timeline

import (
	"os"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	"github.com/zeokeel/zeokeel/third_party/loader"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the DSH plugin name.
const Name = "timeline"

// standalonePlugin is the separately published Timeline plugin that cannot
// share a profile with this one.
const standalonePlugin = "@magolor/dsh-timeline"

// Inject is the DSH `inject` list.
var Inject = []string{
	coreagent.ServiceName, session.ServiceName, sessionprojection.ServiceName,
	tools.ServiceName, llm.ServiceName, systemprompt.ServiceName,
}

// Plugin is the Loader row `@deepseek-ai/dsh-timeline`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (*Plugin) Inject() []string { return slicesClone(Inject) }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

func slicesClone(values []string) []string { return append([]string(nil), values...) }

// pluginConfigOf decodes the loader-resolved config, which keeps its
// volatile references; a raw value is validated first.
func pluginConfigOf(value cordis.Value) (*PluginConfig, error) {
	if value != nil {
		out := &PluginConfig{}
		if err := schemastery.Decode(value, out); err == nil && out.IntervalMs != nil {
			return out, nil
		}
	}
	return ParsePluginConfig(value)
}

// systemLocale is the process locale (`Intl.DateTimeFormat().resolvedOptions().locale`).
func systemLocale() string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		value := os.Getenv(name)
		if value == "" {
			continue
		}
		value, _, _ = strings.Cut(value, ".")
		value, _, _ = strings.Cut(value, "@")
		if value == "C" || value == "POSIX" {
			break
		}
		return strings.ReplaceAll(value, "_", "-")
	}
	return "en-US"
}

// localePreference reads the settings `locale` page preference.
func localePreference(ctx cordis.Context) (string, bool) {
	forms, ok := cordis.Get(ctx, settings.Key)
	if !ok || forms == nil {
		return "", false
	}
	descriptors, err := forms.Describe(settings.SettingsDescribeOptions{RedactSecrets: true})
	if err != nil {
		return "", false
	}
	for _, item := range descriptors {
		if item.NS != "locale" {
			continue
		}
		value, err := toJSONValue(item.Value)
		if err != nil {
			return "", false
		}
		object, _ := sf.AsObject(value)
		if object == nil {
			return "", false
		}
		preference, ok := object.At("preference").(string)
		return preference, ok
	}
	return "", false
}

// Activate installs Timeline for the profile's agents and client.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if entries, ok := cordis.Get(ctx, loader.ServiceKey); ok && entries != nil {
		for _, entry := range entries.Entries() {
			if !entry.Disabled() && strings.TrimPrefix(entry.Name(), "cordis:") == standalonePlugin {
				return NewTimelineError("Disable the standalone Timeline plugin before enabling experimental Timeline.", CodePluginConflict, nil)
			}
		}
	}
	input, err := pluginConfigOf(value)
	if err != nil {
		return err
	}
	var (
		languageMu      sync.Mutex
		browserLanguage string
	)
	config := liveConfig(input, func() string {
		if preference, ok := localePreference(ctx); ok {
			return preference
		}
		languageMu.Lock()
		language := browserLanguage
		languageMu.Unlock()
		if language != "" {
			return language
		}
		return systemLocale()
	})
	projection, err := registerProjection(ctx)
	if err != nil {
		return err
	}
	storage, err := newTimelineStorage(ctx, projection, config, func(language string) {
		languageMu.Lock()
		browserLanguage = language
		languageMu.Unlock()
	})
	if err != nil {
		return err
	}
	if _, err := ctx.Provide(Key, storage); err != nil {
		return err
	}
	if err := installTools(ctx, config, storage); err != nil {
		return err
	}
	owns, err := planningOwner(ctx)
	if err != nil {
		return err
	}
	if err := installDelegation(ctx, owns); err != nil {
		return err
	}
	if err := installCommand(ctx, storage); err != nil {
		return err
	}
	if err := installGuidance(ctx, config, storage, owns); err != nil {
		return err
	}
	if err := installReminders(ctx, config, storage, owns); err != nil {
		return err
	}
	storage.reports, err = installReports(ctx, config, storage, owns)
	return err
}
