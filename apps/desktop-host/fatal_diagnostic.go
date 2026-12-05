// Port of DSH apps/desktop-host/src/fatal-diagnostic.ts.
//
// Bounded Host failure details sent to the Desktop crash reporter: the
// original error plus explicitly selected startup metadata. Selected metadata
// excludes configuration values and arbitrary startup logger arguments, and
// every section is bounded so one report fits the shell's IPC budget.
//
// Go deviation (PARITY.md): DSH renders the original error with Node's
// `util.inspect` (depth 4, 50 array items). Go errors carry no stacks and no
// enumerable own properties, so the rendering below is a deterministic
// type/message/cause chain instead; the selected startup metadata and the
// three bounds are identical.

package desktophost

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
)

// MaxFatalDiagnosticChars is the maximum characters carried by one fatal
// diagnostic, including its truncation notice.
const MaxFatalDiagnosticChars = 64 * 1024

// maxOriginalErrorChars is the original-error budget when startup metadata
// needs space in the same report.
const maxOriginalErrorChars = 8 * 1024

// maxStartupEntryChars leaves room for composition and provider observations.
const maxStartupEntryChars = 8 * 1024

// FormatFatalDiagnostic renders the original error and explicitly selected
// startup metadata.
func FormatFatalDiagnostic(err error) string {
	if err == nil {
		return "Error: <nil>"
	}
	original := renderOriginalError(err)
	var sections []string
	seen := map[error]bool{}
	var visit func(error)
	visit = func(current error) {
		if current == nil || seen[current] {
			return
		}
		seen[current] = true
		if startup, ok := current.(*appboot.StartupError); ok {
			if startup.ConfigurationPath != "" {
				sections = append(sections, "Configuration file: "+startup.ConfigurationPath)
			}
			entries := renderStartupEntries(startup.Entries)
			if len(entries) <= maxStartupEntryChars {
				sections = append(sections, "--- startup entries ---", entries)
			} else {
				sections = append(sections, "--- startup entries ---",
					truncateUTF8(entries, maxStartupEntryChars)+
						fmt.Sprintf("\n… (startup entries truncated at %d characters)", maxStartupEntryChars))
			}
			sections = append(sections, renderComposition(startup.Composition)...)
		}
		visit(errors.Unwrap(current))
		if many, ok := current.(interface{ Unwrap() []error }); ok {
			for _, inner := range many.Unwrap() {
				visit(inner)
			}
		}
	}
	visit(err)
	if len(sections) == 0 || len(original) <= maxOriginalErrorChars {
		sections = append([]string{original}, sections...)
	} else {
		sections = append([]string{
			truncateUTF8(original, maxOriginalErrorChars) +
				fmt.Sprintf("\n… (original error truncated at %d characters)", maxOriginalErrorChars),
		}, sections...)
	}
	text := strings.Join(sections, "\n")
	if len(text) <= MaxFatalDiagnosticChars {
		return text
	}
	notice := fmt.Sprintf("\n… (Host diagnostic truncated at %d characters)", MaxFatalDiagnosticChars)
	return truncateUTF8(text, MaxFatalDiagnosticChars-len(notice)) + notice
}

// renderOriginalError renders one error and its cause chain deterministically.
func renderOriginalError(err error) string {
	var builder strings.Builder
	seen := map[error]bool{}
	current := err
	for current != nil && !seen[current] {
		seen[current] = true
		if builder.Len() > 0 {
			builder.WriteString("\n[cause]: ")
		}
		fmt.Fprintf(&builder, "%T: %s", current, current.Error())
		current = errors.Unwrap(current)
	}
	return builder.String()
}

// renderStartupEntries renders the inactive startup entry metadata without the
// entry's Context, Fiber, or startup logger arguments.
func renderStartupEntries(entries []appboot.StartupEntryDiagnostic) string {
	var builder strings.Builder
	builder.WriteString("[")
	for index, entry := range entries {
		if index > 0 {
			builder.WriteString(",")
		}
		builder.WriteString("\n  {")
		fmt.Fprintf(&builder, `"id":%q,"module":%q,"required":%t,"fiberState":%q`,
			entry.ID, entry.Module, entry.Required, entry.FiberState.String())
		outcome := entry.Outcome
		switch {
		case outcome.Err != nil:
			fmt.Fprintf(&builder, `,"outcome":{"kind":"failed","phase":%q,"error":%q}`,
				outcome.Phase, outcome.Err.Error())
		case outcome.Pending:
			fmt.Fprintf(&builder, `,"outcome":{"kind":"pending","missing":["%s"]}`, strings.Join(outcome.Missing, `","`))
		default:
			builder.WriteString(`,"outcome":{"kind":"inactive"}`)
		}
		builder.WriteString("}")
	}
	builder.WriteString("\n]")
	return builder.String()
}

// renderComposition renders the captured plugin and missing-service
// observations, or the explicit unavailability notice.
func renderComposition(composition *appboot.StartupCompositionDiagnostic) []string {
	if composition == nil {
		return []string{"Startup composition diagnostic unavailable."}
	}
	sources := make([]string, 0, len(composition.Plugins))
	sourceIndex := map[string]int{}
	for _, plugin := range composition.Plugins {
		if _, ok := sourceIndex[plugin.Source]; !ok {
			sourceIndex[plugin.Source] = len(sources)
			sources = append(sources, plugin.Source)
		}
	}
	out := []string{
		"--- startup composition ---",
		"Provider lists contain observed registrations only; an empty list means the provider is unknown.",
		"Source identifies the Loader tree, not necessarily the overriding patch.",
		fmt.Sprintf("Omitted plugin rows: %d; omitted missing-service observations: %d.",
			composition.OmittedPlugins, composition.OmittedServices),
		"--- missing services ---",
	}
	for _, service := range composition.Services {
		out = append(out, fmt.Sprintf(`{"consumer":%q,"service":%q,"providers":[]}`, service.Consumer, service.Service))
	}
	out = append(out, "--- plugin sources (sourceIndex) ---")
	for index, source := range sources {
		out = append(out, fmt.Sprintf(`{"index":%d,"source":%q}`, index, source))
	}
	out = append(out, "--- plugins (inactive first) ---")
	for _, plugin := range composition.Plugins {
		out = append(out, fmt.Sprintf(`{"id":%q,"module":%q,"version":%q,"state":%q,"missing":["%s"],"sourceIndex":%d}`,
			plugin.ID, plugin.Module, plugin.Version, plugin.State,
			strings.Join(plugin.Missing, `","`), sourceIndex[plugin.Source]))
	}
	return out
}

// truncateUTF8 cuts text to at most limit bytes without splitting a rune. DSH
// strips a dangling high surrogate, which cannot occur in a Go string.
func truncateUTF8(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
