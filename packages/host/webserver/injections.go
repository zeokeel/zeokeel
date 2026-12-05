// Port of DSH packages/host/webserver/src/injections.ts.
//
// Structured index injections: the typed rows plugins contribute to the boot
// HTML instead of raw TapIndex string transforms. Rows are pure
// JSON-serializable data because one table feeds two renderers: the served
// form renders rows into the index.html text (RenderIndexInjections), and a
// static worker deployment ships the same rows over its boot payload for a
// page-side interpreter. Anything not expressible as a row stays on TapIndex,
// which runs after row rendering.

package webserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// IndexInjectionPlacement is the document region a rendered row lands in:
// after the opening head or body tag.
type IndexInjectionPlacement string

// Placements.
const (
	PlacementHead IndexInjectionPlacement = "head"
	PlacementBody IndexInjectionPlacement = "body"
)

// IndexInjection row kinds.
const (
	// KindGlobal assigns a JSON-serializable value to a globalThis property,
	// ahead of later script rows.
	KindGlobal = "global"
	// KindScript is an inline classic script. Text must not contain
	// `</script`, which would close the element early.
	KindScript = "script"
	// KindScriptSrc is an external classic script, executed in table order.
	KindScriptSrc = "script-src"
	// KindScriptPreload is an advisory preload for an external classic script.
	KindScriptPreload = "script-preload"
	// KindStyle is a <style> element in the head. Text must not contain
	// `</style`.
	KindStyle = "style"
	// KindHTML is a raw markup fragment.
	KindHTML = "html"
)

// IndexInjection is one structured index injection row. Which fields apply
// depends on Kind (see the Kind* constants and the constructors below); its
// JSON form carries exactly DSH's fields for that kind.
type IndexInjection struct {
	Kind      string
	Name      string                  // global
	Value     any                     // global; Undefined renders `undefined`
	Placement IndexInjectionPlacement // script, script-src, html
	Text      string                  // script, style
	Src       string                  // script-src, script-preload
	HTML      string                  // html
	// Order moves this row after every row with a lower order, keeping the
	// listener order within one value (Go-only: DSH has no such field, its row
	// order is the listener order). It exists to reproduce DSH's observed row
	// order for one plugin whose Go activation order differs from DSH's import
	// arrival order (D26), instead of reordering the entries themselves.
	Order int
}

// undefinedValue marks a global row whose value is JavaScript `undefined`.
type undefinedValue struct{}

// Undefined is the Go spelling of a global row's `value: undefined`.
var Undefined any = undefinedValue{}

// GlobalRow assigns value to globalThis[name].
func GlobalRow(name string, value any) IndexInjection {
	return IndexInjection{Kind: KindGlobal, Name: name, Value: value}
}

// OrderedGlobalRow is a `globalThis` assignment row that lands after every
// row with a lower Order; see IndexInjection.Order.
func OrderedGlobalRow(name string, value any, order int) IndexInjection {
	row := GlobalRow(name, value)
	row.Order = order
	return row
}

// ScriptRow is an inline classic script.
func ScriptRow(placement IndexInjectionPlacement, text string) IndexInjection {
	return IndexInjection{Kind: KindScript, Placement: placement, Text: text}
}

// ScriptSrcRow is an external classic script.
func ScriptSrcRow(placement IndexInjectionPlacement, src string) IndexInjection {
	return IndexInjection{Kind: KindScriptSrc, Placement: placement, Src: src}
}

// ScriptPreloadRow is an advisory classic-script preload.
func ScriptPreloadRow(src string) IndexInjection {
	return IndexInjection{Kind: KindScriptPreload, Src: src}
}

// StyleRow is a <style> element in the head.
func StyleRow(text string) IndexInjection {
	return IndexInjection{Kind: KindStyle, Text: text}
}

// HTMLRow is a raw markup fragment.
func HTMLRow(placement IndexInjectionPlacement, html string) IndexInjection {
	return IndexInjection{Kind: KindHTML, Placement: placement, HTML: html}
}

// marshalRow is json.Marshal without HTML escaping (JSON.stringify's output).
func marshalRow(value map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// MarshalJSON writes DSH's row shape for the row's kind.
func (row IndexInjection) MarshalJSON() ([]byte, error) {
	switch row.Kind {
	case KindGlobal:
		out := map[string]any{"kind": row.Kind, "name": row.Name}
		if _, undefined := row.Value.(undefinedValue); !undefined {
			out["value"] = row.Value
		}
		return marshalRow(out)
	case KindScript:
		return marshalRow(map[string]any{"kind": row.Kind, "placement": row.Placement, "text": row.Text})
	case KindScriptSrc:
		return marshalRow(map[string]any{"kind": row.Kind, "placement": row.Placement, "src": row.Src})
	case KindScriptPreload:
		return marshalRow(map[string]any{"kind": row.Kind, "src": row.Src})
	case KindStyle:
		return marshalRow(map[string]any{"kind": row.Kind, "text": row.Text})
	case KindHTML:
		return marshalRow(map[string]any{"kind": row.Kind, "placement": row.Placement, "html": row.HTML})
	}
	return nil, unknownRowError(row)
}

// UnmarshalJSON reads DSH's row shape; an absent global value is Undefined.
func (row *IndexInjection) UnmarshalJSON(data []byte) error {
	var raw struct {
		Kind      string                  `json:"kind"`
		Name      string                  `json:"name"`
		Value     json.RawMessage         `json:"value"`
		Placement IndexInjectionPlacement `json:"placement"`
		Text      string                  `json:"text"`
		Src       string                  `json:"src"`
		HTML      string                  `json:"html"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*row = IndexInjection{Kind: raw.Kind, Name: raw.Name, Placement: raw.Placement, Text: raw.Text, Src: raw.Src, HTML: raw.HTML}
	if raw.Kind == KindGlobal {
		if raw.Value == nil {
			row.Value = Undefined
		} else if err := json.Unmarshal(raw.Value, &row.Value); err != nil {
			return err
		}
	}
	return nil
}

// escapeHTMLAttribute escapes a row value before placing it in a quoted HTML
// attribute.
func escapeHTMLAttribute(value string) string {
	return strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(value)
}

func unknownRowError(row IndexInjection) error {
	encoded, _ := json.Marshal(map[string]any{"kind": row.Kind})
	return fmt.Errorf("webserver: unknown index injection row %s", encoded)
}

// jsonForScript is JSON.stringify(value).replaceAll('<', '\\u003c').
func jsonForScript(value any) (string, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.ReplaceAll(strings.TrimSuffix(buf.String(), "\n"), "<", `<`), nil
}

// renderRow renders one row to markup with its placement.
func renderRow(row IndexInjection) (IndexInjectionPlacement, string, error) {
	switch row.Kind {
	case KindGlobal:
		// `<` is escaped in JSON so a row-controlled string cannot break out
		// of the script element.
		name, err := jsonForScript(row.Name)
		if err != nil {
			return "", "", err
		}
		value := "undefined"
		if _, undefined := row.Value.(undefinedValue); !undefined {
			if value, err = jsonForScript(row.Value); err != nil {
				return "", "", err
			}
		}
		return PlacementHead, fmt.Sprintf("<script>globalThis[%s] = %s</script>", name, value), nil
	case KindScript:
		return row.Placement, "<script>" + row.Text + "</script>", nil
	case KindScriptSrc:
		return row.Placement, `<script src="` + escapeHTMLAttribute(row.Src) + `"></script>`, nil
	case KindScriptPreload:
		return PlacementHead, `<link rel="preload" as="script" href="` + escapeHTMLAttribute(row.Src) + `">`, nil
	case KindStyle:
		return PlacementHead, "<style>" + row.Text + "</style>", nil
	case KindHTML:
		return row.Placement, row.HTML, nil
	}
	return "", "", unknownRowError(row)
}

// readyMarkup is the tail script settling the boot-readiness deferred
// (`__DSH_BOOT_READY__`): the client entry awaits its `.promise` before
// reading any injected state.
const readyMarkup = "<script>(globalThis.__DSH_BOOT_READY__ ??= Promise.withResolvers()).resolve()</script>"

var (
	headOpen = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)
	bodyOpen = regexp.MustCompile(`(?i)<body(?:\s[^>]*)?>`)
)

// RenderIndexInjections renders rows into an index.html body: head rows
// immediately after the opening head tag, body rows immediately after the
// opening body tag, each group in table order, and the boot-readiness tail
// after the last body row.
func RenderIndexInjections(html string, rows []IndexInjection) (string, error) {
	var head, body strings.Builder
	for _, row := range rows {
		placement, markup, err := renderRow(row)
		if err != nil {
			return "", err
		}
		if placement == PlacementHead {
			head.WriteString(markup)
		} else {
			body.WriteString(markup)
		}
	}
	body.WriteString(readyMarkup)
	out := html
	if head.Len() > 0 {
		// Headless fixture pages may lack <head>; prepending keeps the rows
		// ahead of every document script.
		if at := headOpen.FindStringIndex(out); at == nil {
			out = head.String() + out
		} else {
			out = out[:at[1]] + head.String() + out[at[1]:]
		}
	}
	if body.Len() > 0 {
		// Body-less fragments receive the rows at the end, where the HTML
		// parser has already synthesized a body.
		if at := bodyOpen.FindStringIndex(out); at == nil {
			out += body.String()
		} else {
			out = out[:at[1]] + body.String() + out[at[1]:]
		}
	}
	return out, nil
}
