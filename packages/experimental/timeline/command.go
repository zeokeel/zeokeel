// Port of DSH packages/experimental/timeline/src/command.ts.

package timeline

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/interaction/commands"
)

const commandUsage = `Use /timeline @plan.timeline.json [--continue] [--copy]. Quote paths with spaces: @"my plan.timeline.json".`

// matchReference is `/^@(?:"[^"\r\n]+"|[^\s"]+)(?=\s|$)/u`; it returns the
// matched reference or "".
func matchReference(input string) string {
	if !strings.HasPrefix(input, "@") {
		return ""
	}
	rest := input[1:]
	end := 0
	if strings.HasPrefix(rest, `"`) {
		closing := strings.IndexByte(rest[1:], '"')
		if closing <= 0 || strings.ContainsAny(rest[1:1+closing], "\r\n") {
			return ""
		}
		end = closing + 2
	} else {
		for index, r := range rest {
			if isJSWhitespace(r) || r == '"' {
				break
			}
			end = index + utf8.RuneLen(r)
		}
		if end == 0 {
			return ""
		}
	}
	if end < len(rest) {
		if r, _ := utf8.DecodeRuneInString(rest[end:]); !isJSWhitespace(r) {
			return ""
		}
	}
	return input[:1+end]
}

// installCommand registers a human command; importing needs no model or new
// agent tool.
func installCommand(ctx cordis.Context, storage *TimelineStorage) error {
	_, err := ctx.Inject([]string{commands.ServiceName}, func(scope cordis.Context) error {
		runtime, ok := cordis.Get(scope, commands.Key)
		if !ok || runtime == nil {
			return errors.New("timeline: the commands service is not available")
		}
		_, err := runtime.Register(scope, commands.CommandDefinition{
			Name:        "timeline",
			Description: "Open Timeline or import a task-tree checkpoint",
			Input:       &commands.CommandInputDescriptor{Hint: "@checkpoint.timeline.json [--continue] [--copy]"},
			Handler: func(invocation commands.CommandInvocation) (commands.CommandResult, error) {
				return runCommand(storage, invocation), nil
			},
		})
		return err
	})
	return err
}

func runCommand(storage *TimelineStorage, invocation commands.CommandInvocation) commands.CommandResult {
	input := trimJS(invocation.RawInput)
	if input == "" {
		return commands.Success(commandUsage)
	}
	reference := matchReference(input)
	if reference == "" {
		return commands.Failure(commandUsage)
	}
	path := reference[1:]
	if strings.HasPrefix(reference, `@"`) {
		path = reference[2 : len(reference)-1]
	}
	options := strings.FieldsFunc(input[len(reference):], isJSWhitespace)
	seen := map[string]bool{}
	for _, flag := range options {
		if (flag != "--continue" && flag != "--copy") || seen[flag] {
			return commands.Failure(commandUsage)
		}
		seen[flag] = true
	}
	agent := invocation.Agent
	if agent == nil || agent.Status() != coreagent.StatusIdle {
		return commands.Failure("Wait for the current turn to finish, or stop it before importing a task tree.")
	}
	fs, ok := cordis.Get(agent.Ctx(), dshfs.Key)
	if !ok || fs == nil {
		return commands.Failure("The filesystem is unavailable. Import the checkpoint with the Timeline file picker.")
	}
	signal := invocation.Signal
	if signal == nil {
		signal = context.Background()
	}
	result, err := func() (ImportResult, error) {
		target, err := fs.Resolve(signal, path, dshfs.ResolveOptions{Cwd: agent.Session().Header().Cwd})
		if err != nil {
			return ImportResult{}, err
		}
		bytes, err := fs.ReadBytes(signal, target, CheckpointBytes)
		if err != nil {
			return ImportResult{}, err
		}
		if !utf8.Valid(bytes) {
			return ImportResult{}, errors.New("The encoded data was not valid for encoding utf-8")
		}
		// TextDecoder drops one leading byte order mark.
		content := strings.TrimPrefix(string(bytes), "\uFEFF")
		if err := signalErr(signal); err != nil {
			return ImportResult{}, err
		}
		raw, err := storage.Edit(UserEdit{
			Action: "import", SessionID: string(agent.Session().ID()), ID: string(invocation.CommandID), Content: content,
			Copy: slices.Contains(options, "--copy"), Continue: slices.Contains(options, "--continue"),
		})
		if err != nil {
			return ImportResult{}, err
		}
		result, ok := raw.(*ImportResult)
		if !ok || result == nil || result.Action != "import" {
			return ImportResult{}, errors.New("Invalid Timeline import response")
		}
		return *result, nil
	}()
	if err != nil {
		return commands.Failure(err.Error())
	}
	continued := ""
	if slices.Contains(options, "--continue") {
		if result.Notified {
			continued = " Continuation requested."
		} else {
			continued = " Check the conversation before requesting continuation again."
		}
	}
	verb := "Imported the task tree"
	if result.Reused {
		verb = "Opened the existing copy"
	}
	return commands.Success(verb + " (" + result.Tree + ")." + continued)
}
