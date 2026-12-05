// Port of DSH packages/client/ui-theme/src/index.ts.
//
// Host registration for the browser theme preference and pre-plugin palette.

package uitheme

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"

	dshsettings "github.com/zeokeel/zeokeel/packages/settings/settings"
)

// Name is the Cordis plugin name.
const Name = "client-ui-theme"

// Config is the live theme and typography preferences.
var Config = schemastery.Object(
	schemastery.Field("preference", schemastery.Union(anyStrings(ThemePreferences)...).Default(DefaultPreference).Volatile()),
	schemastery.Field("fontSize", FontSizeSchema(FontSizeSpecs["text"]).Volatile()),
	schemastery.Field("codeFontSize", FontSizeSchema(FontSizeSpecs["code"]).Volatile()),
	schemastery.Field("terminalFontSize", FontSizeSchema(FontSizeSpecs["terminal"]).Volatile()),
	schemastery.Field("textFontFamily", schemastery.String().Default("").Volatile()),
	schemastery.Field("codeFontFamily", schemastery.String().Default("").Volatile()),
	schemastery.Field("terminalFontFamily", schemastery.String().Default("").Volatile()),
)

// Options is the decoded Config; every field is a live (volatile) value.
type Options struct {
	Preference         *cosmokit.Volatile `json:"preference"`
	FontSize           *cosmokit.Volatile `json:"fontSize"`
	CodeFontSize       *cosmokit.Volatile `json:"codeFontSize"`
	TerminalFontSize   *cosmokit.Volatile `json:"terminalFontSize"`
	TextFontFamily     *cosmokit.Volatile `json:"textFontFamily"`
	CodeFontFamily     *cosmokit.Volatile `json:"codeFontFamily"`
	TerminalFontFamily *cosmokit.Volatile `json:"terminalFontFamily"`
}

// Plugin is the ui-theme Host plugin.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate supplies the current palette before browser plugins start.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var options Options
	if err := schemastery.Decode(value, &options); err != nil {
		return err
	}
	if err := dshsettings.ConfigurePresentation(ctx, dshsettings.Presentation{Auto: dshsettings.Bool(false)}); err != nil {
		return err
	}
	_, err := ctx.OnWith(webserver.EventIndexInject, true, false, func(args []cordis.Value) cordis.EventResult {
		if len(args) > 0 {
			if table, ok := args[0].(*webserver.IndexInjectionTable); ok {
				table.Push(BootThemeInjections(volatileString(options.Preference), FontSizes{
					"text":     volatileNumber(options.FontSize),
					"code":     volatileNumber(options.CodeFontSize),
					"terminal": volatileNumber(options.TerminalFontSize),
				}, FontFamilies{
					"text":     volatileString(options.TextFontFamily),
					"code":     volatileString(options.CodeFontFamily),
					"terminal": volatileString(options.TerminalFontFamily),
				})...)
			}
		}
		return cordis.Continue()
	})
	return err
}

func volatileString(v *cosmokit.Volatile) string {
	if v == nil {
		return ""
	}
	s, _ := v.Get().(string)
	return s
}

func volatileNumber(v *cosmokit.Volatile) float64 {
	if v == nil {
		return 0
	}
	f, _ := v.Get().(float64)
	return f
}
