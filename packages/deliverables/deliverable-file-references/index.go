// Port of DSH packages/deliverables/deliverable-file-references/src/index.ts.
//
// Shared file-delivery guidance for clients that render desktop-style file
// references.

package deliverablefilereferences

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
)

// Name is the stable Loader identity.
const Name = "deliverable-file-references"

// SectionName is the system-prompt section this plugin contributes.
const SectionName = "ui:deliverable-file-references"

// FileReferencePrompt is the static Web guidance for primary outputs and
// existing-file references.
const FileReferencePrompt = "Prefer showing the primary results within your final response alongside a brief explanation. " +
	"Use ![Description](</absolute/path/to/image.png>) when an image supports an explanation or comparison. Use [Description](</absolute/path/to/image.png>) when referring to an image or listing files. Enclose Markdown file destinations in angle brackets, especially paths containing spaces. " +
	"Do not call present just to list edited source files, or run commands to check whether a diff view will appear. " +
	"Use present to publish complete deliverables, including images, Office documents, spreadsheets, and slide decks, when separate access helps the user. Hosts that support file cards can show the presented file with preview and open actions. " +
	"Avoid repeating results already shown inline unless the separate card adds useful access. " +
	"Outside commands, configuration expressions, and code blocks, link every mention of an existing file, including repeats and tables, to its absolute path; append #L24 or #L24-L30 to the target for known lines. " +
	"Use the filename or a clear alias as the label, adding only enough parent directories to distinguish files; keep full paths out of labels. Default to the name alone; when precise locations matter, append :24 or :24–30, with no # or L in the line suffix."

const retirement = "The instructions for ui:deliverable-file-references no longer apply."

// Plugin is the Loader row `@deepseek-ai/dsh-deliverable-file-references`
// (inject `systemPrompt`).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return Name }

// Inject implements cordis.Plugin.
func (Plugin) Inject() []string { return []string{systemprompt.ServiceName} }

// Activate registers the desktop file-reference guidance without mounting a GUI.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	prompt, err := cordis.Require(ctx, systemprompt.Key)
	if err != nil {
		return err
	}
	text := retirement
	_, err = prompt.Section(ctx, systemprompt.PromptSection{
		Name:       SectionName,
		Order:      prompt.GetSectionOrder("DELIVERABLE_FILE_REFERENCES"),
		Text:       FileReferencePrompt,
		Retirement: &text,
	})
	return err
}
