// Port of DSH packages/client/product-analytics/src/events.ts.
//
// Desktop analytics fields selected by product event owners. TypeScript
// types become a validation table equal to the strict wire codec of the
// published `lib/typert.remote-client.js` (`z.strictObject` per event).

package productanalytics

import (
	"encoding/json"
	"fmt"
	"slices"
)

// attributeKind is the scalar type of one event attribute.
type attributeKind int

const (
	kindString attributeKind = iota
	kindBoolean
	kindNumber
	kindEnum
)

// attributeSpec is one attribute of an event.
type attributeSpec struct {
	name     string
	kind     attributeKind
	values   []string
	optional bool
}

func str(name string) attributeSpec     { return attributeSpec{name: name, kind: kindString} }
func boolean(name string) attributeSpec { return attributeSpec{name: name, kind: kindBoolean} }
func number(name string) attributeSpec  { return attributeSpec{name: name, kind: kindNumber} }
func enum(name string, values ...string) attributeSpec {
	return attributeSpec{name: name, kind: kindEnum, values: values}
}
func optional(spec attributeSpec) attributeSpec { spec.optional = true; return spec }

var (
	onboardingPages = []string{"onboarding_welcome", "onboarding_recharge", "onboarding_use_case", "onboarding_process"}
	popupNames      = []string{"skip_charge", "skip_setting"}
	analyticsPreset = []string{"creator", "ptc", "minimal", "standard"}
)

// ProductEventMap lists event names and their selected product attributes
// (DSH `ProductEventMap`); a nil list is `Record<string, never>`.
var ProductEventMap = map[string][]attributeSpec{
	"desktop_app_launch":   nil,
	"auth_page_view":       nil,
	"auth_page_click":      {enum("button_name", "sign_in", "api-key")},
	"api_key_save_click":   nil,
	"onboarding_page_view": {enum("page_name", onboardingPages...)},
	"onboarding_page_click": {
		enum("page_name", onboardingPages...),
		enum("button_name", "next", "back", "skip", "charge", "later", "continue"),
		optional(enum("selected_content", "office", "code", "code_office", "focus_result", "key_detail", "full_process")),
	},
	"onboarding_popup_view":                 {enum("popup_name", popupNames...)},
	"onboarding_popup_click":                {enum("popup_name", popupNames...), enum("button_name", "charge", "know", "enter", "setting", "close")},
	"desktop_upgrade_click":                 nil,
	"desktop_upgrade_download_result":       {boolean("is_success"), optional(str("error_reason"))},
	"desktop_upgrade_install_restart_click": nil,
	"send_button_click": {
		optional(str("session_id")), optional(str("model_name")), optional(str("thinking_effort")),
		enum("run_mode", "goal", "plan", "default"),
		enum("msg_type", "default", "queue", "steer"),
		boolean("is_new_session"),
		optional(enum("agent_preset", append([]string{"other"}, analyticsPreset...)...)),
	},
	"model_switch":          {optional(str("session_id")), str("switch_from"), str("switch_to")},
	"thinking_level_switch": {optional(str("session_id")), str("switch_from"), str("switch_to"), str("model_name")},
	"context_compression":   {str("session_id"), enum("trigger_type", "auto", "manual")},
	"branch_session_click": {
		str("session_id"), str("parent_session_id"), optional(str("parent_message_id")),
		enum("click_position", "footer", "sidebar"),
	},
	"sidebar_menu_click": {
		enum("menu_name", "new_session", "plugin", "cron", "more"),
		optional(enum("position", "sidebar", "sidebar_more", "titlebar")),
	},
	"more_menu_item_click": {enum("region", "sidebar", "conversation", "rightbar"), enum("action", "browse_plugins", "create_plugin")},
	"agent_preset_switch": {
		enum("switch_from", append([]string{"other"}, analyticsPreset...)...),
		enum("switch_to", analyticsPreset...),
		boolean("code_work_view_enabled"),
	},
	"code_work_view_toggle":   {boolean("is_enabled")},
	"plugin_toggle":           {str("plugin_name"), enum("plugin_type", "plugin", "bundle"), boolean("is_enabled"), boolean("is_builtin")},
	"plugin_add_button_click": nil,
	"plugin_install_click":    {str("input_value")},
	"install_plugin_result": {
		str("input_value"), boolean("is_success"), optional(str("error_reason")), number("duration"), optional(str("plugin_name")),
	},
	"confirm_uninstall_plugin": {str("plugin_name")},
}

// ProductEvent is a correlated event name and attributes for the
// authenticated analytics RPC.
type ProductEvent struct {
	EventName  string
	Attributes map[string]any
	Timestamp  float64
}

// UnmarshalJSON decodes and validates one event against its strict wire schema.
func (e *ProductEvent) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("product event: expected object: %w", err)
	}
	for key := range raw {
		if key != "eventName" && key != "attributes" && key != "timestamp" {
			return fmt.Errorf("product event: unrecognized key %q", key)
		}
	}
	var name string
	if err := json.Unmarshal(raw["eventName"], &name); err != nil {
		return fmt.Errorf("product event: eventName: expected string")
	}
	specs, known := ProductEventMap[name]
	if !known {
		return fmt.Errorf("product event: unknown eventName %q", name)
	}
	var timestamp float64
	if err := json.Unmarshal(raw["timestamp"], &timestamp); err != nil || raw["timestamp"] == nil {
		return fmt.Errorf("product event: timestamp: expected number")
	}
	var attributes map[string]any
	if err := json.Unmarshal(raw["attributes"], &attributes); err != nil || attributes == nil {
		return fmt.Errorf("product event: attributes: expected object")
	}
	if err := validateAttributes(specs, attributes); err != nil {
		return fmt.Errorf("product event %s: %w", name, err)
	}
	*e = ProductEvent{EventName: name, Attributes: attributes, Timestamp: timestamp}
	return nil
}

// MarshalJSON emits `{eventName, attributes, timestamp}`.
func (e ProductEvent) MarshalJSON() ([]byte, error) {
	attributes := e.Attributes
	if attributes == nil {
		attributes = map[string]any{}
	}
	return json.Marshal(struct {
		EventName  string         `json:"eventName"`
		Attributes map[string]any `json:"attributes"`
		Timestamp  float64        `json:"timestamp"`
	}{e.EventName, attributes, e.Timestamp})
}

func validateAttributes(specs []attributeSpec, attributes map[string]any) error {
	for key := range attributes {
		if !slices.ContainsFunc(specs, func(spec attributeSpec) bool { return spec.name == key }) {
			return fmt.Errorf("unrecognized attribute %q", key)
		}
	}
	for _, spec := range specs {
		value, present := attributes[spec.name]
		if !present {
			if spec.optional {
				continue
			}
			return fmt.Errorf("attribute %q is required", spec.name)
		}
		valid := false
		switch spec.kind {
		case kindString:
			_, valid = value.(string)
		case kindBoolean:
			_, valid = value.(bool)
		case kindNumber:
			_, valid = value.(float64)
		case kindEnum:
			s, isString := value.(string)
			valid = isString && slices.Contains(spec.values, s)
		}
		if !valid {
			return fmt.Errorf("attribute %q is invalid", spec.name)
		}
	}
	return nil
}
