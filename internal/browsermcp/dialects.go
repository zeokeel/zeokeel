// Go-only: the tool catalogs of the built-in browser MCP server — the subset
// of the upstream chrome-devtools-mcp 1.9.0 and @playwright/mcp tool sets this
// port implements, with the upstream names, parameter names, and required
// fields. Which upstream tools are not served is listed in PARITY.md.

package browsermcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// toolDefinition is one served tool.
type toolDefinition struct {
	description string
	schema      map[string]any
	run         func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error)
}

// catalogFor returns the catalog of one dialect.
func catalogFor(dialect Dialect) map[string]toolDefinition {
	if dialect == DialectPlaywright {
		return playwrightCatalog
	}
	return chromeDevToolsCatalog
}

// schema builds one object schema with ordered properties.
func schema(properties map[string]any, required ...string) map[string]any {
	ordered := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		ordered["required"] = required
	}
	ordered["additionalProperties"] = false
	return ordered
}

// stringProperty is one string parameter.
func stringProperty(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// numberProperty is one number parameter.
func numberProperty(description string) map[string]any {
	return map[string]any{"type": "number", "description": description}
}

// booleanProperty is one boolean parameter.
func booleanProperty(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

// stringArrayProperty is one array-of-strings parameter.
func stringArrayProperty(description string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": description}
}

// decodeArguments reads one tool's arguments.
func decodeArguments[T any](arguments json.RawMessage) (T, error) {
	var value T
	if len(arguments) == 0 || string(arguments) == "null" {
		return value, nil
	}
	if err := json.Unmarshal(arguments, &value); err != nil {
		return value, fmt.Errorf("invalid tool arguments: %s", err)
	}
	return value, nil
}

// requireArgument refuses an empty required argument (the MCP client validates
// the schema, but a direct caller may not).
func requireArgument(name, value string) error {
	if value == "" {
		return fmt.Errorf("invalid tool arguments: %s is required", name)
	}
	return nil
}

// pagesText renders `list_pages`.
func pagesText(pages []PageInfo) string {
	if len(pages) == 0 {
		return "No pages are open."
	}
	text := ""
	for _, page := range pages {
		marker := "  "
		if page.Selected {
			marker = "* "
		}
		text += fmt.Sprintf("%s%d: %s — %s\n", marker, page.Index, page.Title, page.URL)
	}
	return text
}

// chromeDevToolsCatalog is the chrome-devtools-mcp subset.
var chromeDevToolsCatalog = map[string]toolDefinition{
	"navigate_page": {
		description: "Navigates the selected page to a URL.",
		schema: schema(map[string]any{
			"url": stringProperty("The URL to navigate to."),
		}, "url"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				URL string `json:"url"`
			}](arguments)
			if err != nil {
				return "", err
			}
			if err := requireArgument("url", args.URL); err != nil {
				return "", err
			}
			if _, err := browser.Navigate(ctx, args.URL, 30*time.Second); err != nil {
				return "", err
			}
			return "Navigated to " + args.URL, nil
		},
	},
	"reload": {
		description: "Reloads the selected page.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			if err := browser.Reload(ctx, 30*time.Second); err != nil {
				return "", err
			}
			return "Reloaded the page", nil
		},
	},
	"go_back": {
		description: "Navigates the selected page back in its history.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			if err := browser.History(ctx, -1, 30*time.Second); err != nil {
				return "", err
			}
			return "Navigated back", nil
		},
	},
	"go_forward": {
		description: "Navigates the selected page forward in its history.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			if err := browser.History(ctx, 1, 30*time.Second); err != nil {
				return "", err
			}
			return "Navigated forward", nil
		},
	},
	"list_pages": {
		description: "Lists the open browser pages.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			pages, err := browser.Pages(ctx)
			if err != nil {
				return "", err
			}
			return pagesText(pages), nil
		},
	},
	"select_page": {
		description: "Selects the page the following tools act on.",
		schema: schema(map[string]any{
			"pageIdx": numberProperty("The index of the page to select."),
		}, "pageIdx"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				PageIdx float64 `json:"pageIdx"`
			}](arguments)
			if err != nil {
				return "", err
			}
			page, err := browser.SelectPage(ctx, int(args.PageIdx))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Selected page %d: %s", page.Index, page.URL), nil
		},
	},
	"new_page": {
		description: "Opens a new page and selects it.",
		schema: schema(map[string]any{
			"url": stringProperty("The URL to open; about:blank when omitted."),
		}),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				URL string `json:"url"`
			}](arguments)
			if err != nil {
				return "", err
			}
			page, err := browser.NewPage(ctx, args.URL)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Opened page %d: %s", page.Index, page.URL), nil
		},
	},
	"close_page": {
		description: "Closes the page at the given index.",
		schema: schema(map[string]any{
			"pageIdx": numberProperty("The index of the page to close."),
		}, "pageIdx"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				PageIdx float64 `json:"pageIdx"`
			}](arguments)
			if err != nil {
				return "", err
			}
			if err := browser.ClosePage(ctx, int(args.PageIdx)); err != nil {
				return "", err
			}
			return fmt.Sprintf("Closed page %d", int(args.PageIdx)), nil
		},
	},
	"take_snapshot": {
		description: "Captures the page's accessibility tree with stable element uids.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			return browser.Snapshot(ctx)
		},
	},
	"click": {
		description: "Clicks an element identified by a snapshot uid or a CSS selector.",
		schema: schema(map[string]any{
			"uid":      stringProperty("The uid of the element in the latest snapshot."),
			"selector": stringProperty("A CSS selector, when no uid is available."),
		}),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				UID      string `json:"uid"`
				Selector string `json:"selector"`
			}](arguments)
			if err != nil {
				return "", err
			}
			if err := browser.Click(ctx, args.UID, args.Selector); err != nil {
				return "", err
			}
			return "Clicked", nil
		},
	},
	"type_text": {
		description: "Types text into the element with the given uid, or into the focused element.",
		schema: schema(map[string]any{
			"text": stringProperty("The text to type."),
			"uid":  stringProperty("The uid of the field in the latest snapshot."),
		}, "text"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Text string `json:"text"`
				UID  string `json:"uid"`
			}](arguments)
			if err != nil {
				return "", err
			}
			if err := browser.TypeText(ctx, args.Text, args.UID, ""); err != nil {
				return "", err
			}
			return "Typed", nil
		},
	},
	"evaluate_script": {
		description: "Evaluates a JavaScript expression in the selected page and returns its value.",
		schema: schema(map[string]any{
			"function": stringProperty("The JavaScript expression or function body to evaluate."),
		}, "function"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Function string `json:"function"`
			}](arguments)
			if err != nil {
				return "", err
			}
			value, err := browser.Evaluate(ctx, args.Function)
			if err != nil {
				return "", err
			}
			return string(value), nil
		},
	},
	"take_screenshot": {
		description: "Takes a screenshot of the selected page as a PNG image.",
		schema: schema(map[string]any{
			"fullPage": booleanProperty("Capture the full scrollable page, not only the viewport."),
		}),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				FullPage bool `json:"fullPage"`
			}](arguments)
			if err != nil {
				return "", err
			}
			data, err := browser.Screenshot(ctx, args.FullPage)
			if err != nil {
				return "", err
			}
			return data, nil
		},
	},
	"wait_for": {
		description: "Waits for the given texts to appear in the page.",
		schema: schema(map[string]any{
			"text":    stringArrayProperty("The texts to wait for."),
			"timeout": numberProperty("Maximum wait in milliseconds."),
		}, "text"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Text    []string `json:"text"`
				Timeout float64  `json:"timeout"`
			}](arguments)
			if err != nil {
				return "", err
			}
			timeout := 10 * time.Second
			if args.Timeout > 0 {
				timeout = time.Duration(args.Timeout) * time.Millisecond
			}
			if err := browser.WaitFor(ctx, args.Text, timeout); err != nil {
				return "", err
			}
			return "The text is present", nil
		},
	},
}

// playwrightCatalog is the Playwright MCP subset, mapped onto the same
// operations.
var playwrightCatalog = map[string]toolDefinition{
	"browser_navigate": {
		description: "Navigates the page to a URL.",
		schema: schema(map[string]any{
			"url": stringProperty("The URL to navigate to."),
		}, "url"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				URL string `json:"url"`
			}](arguments)
			if err != nil {
				return "", err
			}
			if err := requireArgument("url", args.URL); err != nil {
				return "", err
			}
			if _, err := browser.Navigate(ctx, args.URL, 30*time.Second); err != nil {
				return "", err
			}
			return "Navigated to " + args.URL, nil
		},
	},
	"browser_navigate_back": {
		description: "Navigates back in the page's history.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			if err := browser.History(ctx, -1, 30*time.Second); err != nil {
				return "", err
			}
			return "Navigated back", nil
		},
	},
	"browser_navigate_forward": {
		description: "Navigates forward in the page's history.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			if err := browser.History(ctx, 1, 30*time.Second); err != nil {
				return "", err
			}
			return "Navigated forward", nil
		},
	},
	"browser_snapshot": {
		description: "Captures the page's accessibility snapshot with element refs.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			return browser.Snapshot(ctx)
		},
	},
	"browser_click": {
		description: "Clicks an element identified by a snapshot ref or a CSS selector.",
		schema: schema(map[string]any{
			"element":  stringProperty("The element description, echoed in the result."),
			"ref":      stringProperty("The element ref from the latest snapshot."),
			"selector": stringProperty("A CSS selector, when no ref is available."),
		}, "element"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Element  string `json:"element"`
				Ref      string `json:"ref"`
				Selector string `json:"selector"`
			}](arguments)
			if err != nil {
				return "", err
			}
			if err := browser.Click(ctx, args.Ref, args.Selector); err != nil {
				return "", err
			}
			return "Clicked " + args.Element, nil
		},
	},
	"browser_type": {
		description: "Types text into an element identified by a snapshot ref.",
		schema: schema(map[string]any{
			"element": stringProperty("The element description, echoed in the result."),
			"ref":     stringProperty("The element ref from the latest snapshot."),
			"text":    stringProperty("The text to type."),
		}, "element", "text"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Element string `json:"element"`
				Ref     string `json:"ref"`
				Text    string `json:"text"`
			}](arguments)
			if err != nil {
				return "", err
			}
			if err := browser.TypeText(ctx, args.Text, args.Ref, ""); err != nil {
				return "", err
			}
			return "Typed into " + args.Element, nil
		},
	},
	"browser_evaluate": {
		description: "Evaluates a JavaScript expression in the page and returns its value.",
		schema: schema(map[string]any{
			"function": stringProperty("The JavaScript expression or function body to evaluate."),
		}, "function"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Function string `json:"function"`
			}](arguments)
			if err != nil {
				return "", err
			}
			value, err := browser.Evaluate(ctx, args.Function)
			if err != nil {
				return "", err
			}
			return string(value), nil
		},
	},
	"browser_take_screenshot": {
		description: "Takes a PNG screenshot of the page.",
		schema: schema(map[string]any{
			"fullPage": booleanProperty("Capture the full scrollable page."),
		}),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				FullPage bool `json:"fullPage"`
			}](arguments)
			if err != nil {
				return "", err
			}
			return browser.Screenshot(ctx, args.FullPage)
		},
	},
	"browser_wait_for": {
		description: "Waits for texts to appear in the page.",
		schema: schema(map[string]any{
			"text":    stringArrayProperty("The texts to wait for."),
			"timeout": numberProperty("Maximum wait in milliseconds."),
		}, "text"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Text    []string `json:"text"`
				Timeout float64  `json:"timeout"`
			}](arguments)
			if err != nil {
				return "", err
			}
			wait := 10 * time.Second
			if args.Timeout > 0 {
				wait = time.Duration(args.Timeout) * time.Millisecond
			}
			if err := browser.WaitFor(ctx, args.Text, wait); err != nil {
				return "", err
			}
			return "The text is present", nil
		},
	},
	"browser_tabs": {
		description: "Lists, opens, selects, or closes browser tabs (`action`).",
		schema: schema(map[string]any{
			"action": stringProperty("One of list, new, select, close."),
			"index":  numberProperty("The tab index for select or close."),
			"url":    stringProperty("The URL for a new tab."),
		}, "action"),
		run: func(ctx context.Context, browser *Browser, arguments json.RawMessage) (string, error) {
			args, err := decodeArguments[struct {
				Action string  `json:"action"`
				Index  float64 `json:"index"`
				URL    string  `json:"url"`
			}](arguments)
			if err != nil {
				return "", err
			}
			switch args.Action {
			case "list":
				pages, err := browser.Pages(ctx)
				if err != nil {
					return "", err
				}
				return pagesText(pages), nil
			case "new":
				page, err := browser.NewPage(ctx, args.URL)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("Opened tab %d", page.Index), nil
			case "select":
				page, err := browser.SelectPage(ctx, int(args.Index))
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("Selected tab %d: %s", page.Index, page.URL), nil
			case "close":
				if err := browser.ClosePage(ctx, int(args.Index)); err != nil {
					return "", err
				}
				return fmt.Sprintf("Closed tab %d", int(args.Index)), nil
			default:
				return "", fmt.Errorf("the action %q is not supported", args.Action)
			}
		},
	},
	"browser_close": {
		description: "Closes the selected page.",
		schema:      schema(map[string]any{}),
		run: func(ctx context.Context, browser *Browser, _ json.RawMessage) (string, error) {
			pages, err := browser.Pages(ctx)
			if err != nil {
				return "", err
			}
			if len(pages) == 0 {
				return "No pages are open.", nil
			}
			index := 0
			for _, page := range pages {
				if page.Selected {
					index = page.Index
				}
			}
			if err := browser.ClosePage(ctx, index); err != nil {
				return "", err
			}
			return "Closed the page", nil
		},
	},
}
