// Port of DSH packages/client/ui-theme/src/boot-theme.ts.
//
// Theme bootstrap row for the browser's pre-plugin interval. Each index
// render embeds the current durable built-in preference, font sizes, and
// font-family lists. Head CSS colors the document canvas before script
// execution; the body script installs the palette selector and font variables
// that the client presenters adopt.

package uitheme

import (
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

const (
	lightBackground = "#fff"
	darkBackground  = "#151517"
)

// bootThemeStyle is the CSS that colors the document canvas before any script executes.
func bootThemeStyle(preference string) string {
	light := ":root{color-scheme:light}body{background-color:" + lightBackground + ";--dsh-boot-bg:" + lightBackground + "}"
	dark := ":root{color-scheme:dark}body{background-color:" + darkBackground + ";--dsh-boot-bg:" + darkBackground + "}"
	if preference == "light" {
		return light
	}
	if preference == "dark" {
		return dark
	}
	return light + "@media(prefers-color-scheme:dark){" + dark + "}"
}

// bootThemeBodyScript builds the body script that installs the palette selector and font variables.
func bootThemeBodyScript(preference string, fontSizes FontSizes, fontFamilies FontFamilies) string {
	var sizes, families strings.Builder
	for _, role := range FontRoles {
		sizes.WriteString("\n  document.body.style.setProperty(" + jsQuote(FontSizeSpecs[role].Variable) + ", " +
			jsQuote(strconv.FormatFloat(fontSizes[role], 'f', -1, 64)+"px") + ")")
	}
	for _, kind := range FontRoles {
		list := NormalizeFontFamily(fontFamilies[kind])
		if list != "" {
			families.WriteString("\n  document.body.style.setProperty(" + jsQuote(FontFamilyVariable(kind)) + ", " + jsQuote(list) + ")")
		}
	}
	return `(() => {
  const preference = ` + jsQuote(preference) + `
  const systemDark = preference === 'system'
    && typeof matchMedia !== 'undefined'
    && matchMedia('(prefers-color-scheme: dark)').matches
  const dark = preference === 'dark' || systemDark
  document.documentElement.dataset.dsThemeSource = preference
  document.body.toggleAttribute('data-ds-dark-theme', dark)` + sizes.String() + families.String() + `
})()`
}

// BootThemeInjections returns the theme bootstrap rows: head CSS colors the
// document canvas before first paint, then the body script installs the
// palette selector, font sizes and font families before the shell mount and
// module script. Empty/nil arguments take DSH's defaults.
func BootThemeInjections(preference string, fontSizes FontSizes, fontFamilies FontFamilies) []webserver.IndexInjection {
	if preference == "" {
		preference = DefaultPreference
	}
	if fontSizes == nil {
		fontSizes = DefaultFontSizes()
	}
	if fontFamilies == nil {
		fontFamilies = FontFamilies{"text": "", "code": "", "terminal": ""}
	}
	return []webserver.IndexInjection{
		{Kind: webserver.KindStyle, Text: bootThemeStyle(preference)},
		{Kind: webserver.KindScript, Placement: webserver.PlacementBody, Text: bootThemeBodyScript(preference, fontSizes, fontFamilies)},
	}
}
