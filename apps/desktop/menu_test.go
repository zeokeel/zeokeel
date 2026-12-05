// Port of DSH apps/desktop/tests/main-startup.spec.ts (application menu and
// tray assertions) for the menu template data.

package main

import "testing"

// labels collects every visible label of a template.
func labels(items []MenuItem) []string {
	var out []string
	for _, item := range items {
		if item.Label != "" {
			out = append(out, item.Label)
		}
		out = append(out, labels(item.Submenu)...)
	}
	return out
}

// hasLabel reports whether one label appears.
func hasLabel(items []MenuItem, want string) bool {
	for _, label := range labels(items) {
		if label == want {
			return true
		}
	}
	return false
}

// findAction returns the item performing an action.
func findAction(items []MenuItem, action ShellAction) *MenuItem {
	for index := range items {
		if items[index].Action == action {
			return &items[index]
		}
		if found := findAction(items[index].Submenu, action); found != nil {
			return found
		}
	}
	return nil
}

func TestApplicationMenuFollowsThePlatformTemplate(t *testing.T) {
	messages := DefaultMessages

	windows := BuildMenu("windows", messages, MenuState{})
	if len(labels(windows)) != 0 {
		t.Fatalf("windows menu labels = %v; want only hidden developer-tools entries", labels(windows))
	}
	if windows[1].Accelerator != "F12" || !windows[1].Hidden {
		t.Fatalf("windows F12 entry = %+v; want a hidden F12 developer-tools entry", windows[1])
	}

	linux := BuildMenu("linux", messages, MenuState{EnteredWorkspace: true})
	for _, want := range []string{messages.Application, messages.AboutMenu, messages.SettingsMenu,
		messages.CheckUpdatesMenu, messages.ToggleDevToolsMenu, messages.Quit} {
		if !hasLabel(linux, want) {
			t.Fatalf("linux menu is missing %q: %v", want, labels(linux))
		}
	}
	if hasLabel(linux, messages.CliCommandMenu) {
		t.Fatal("the command-line entry is a macOS/Windows entry")
	}
	if hasLabel(linux, messages.ReloadPageMenu) {
		t.Fatal("the reload entry only exists in development builds")
	}
	if linux[1].Role != RoleEditMenu {
		t.Fatalf("second linux menu = %+v; want the Edit menu", linux[1])
	}

	mac := BuildMenu("darwin", messages, MenuState{EnteredWorkspace: true})
	for _, want := range []string{ProductName, messages.FileMenu, messages.ClosePage, messages.QuitApplication,
		messages.HideApplication, messages.CliCommandMenu} {
		if !hasLabel(mac, want) {
			t.Fatalf("darwin menu is missing %q: %v", want, labels(mac))
		}
	}
	if hasLabel(mac, messages.Quit) {
		t.Fatal("macOS uses the branded quit label")
	}
}

func TestApplicationMenuEnablesSettingsOnlyInsideTheWorkspace(t *testing.T) {
	settings := findAction(BuildMenu("linux", DefaultMessages, MenuState{EnteredWorkspace: true}), ActionSettings)
	if settings == nil || settings.Disabled {
		t.Fatalf("settings = %+v; want an enabled entry inside the workspace", settings)
	}
	blocked := findAction(BuildMenu("linux", DefaultMessages, MenuState{EnteredWorkspace: true, UpdateBlocked: true}), ActionSettings)
	if blocked == nil || !blocked.Disabled {
		t.Fatalf("settings = %+v; want a disabled entry while an update blocks", blocked)
	}
}

func TestDevelopmentMenuAddsReloadAndRestart(t *testing.T) {
	development := BuildMenu("linux", DefaultMessages, MenuState{Development: true})
	if !hasLabel(development, DefaultMessages.ReloadPageMenu) || !hasLabel(development, DefaultMessages.RestartAppHostMenu) {
		t.Fatalf("development menu = %v; want reload and restart", labels(development))
	}
	if findAction(development, ActionRestartHost) == nil {
		t.Fatal("the restart entry lost its shell action")
	}
}

func TestTrayMenuOffersOpenAndQuit(t *testing.T) {
	items := TrayMenu(DefaultMessages)
	if len(items) != 3 || items[0].Action != ActionFocusWindow || items[1].Separator != true || items[2].Role != RoleQuit {
		t.Fatalf("tray menu = %+v; want open, separator, quit", items)
	}
}

func TestContextMenuMatchesTheClickTarget(t *testing.T) {
	editable := ContextMenuItems(true, false)
	if len(editable) == 0 || editable[0].Role != RoleUndo {
		t.Fatalf("editable context menu = %+v; want the editing menu", editable)
	}
	selection := ContextMenuItems(false, true)
	if len(selection) != 1 || selection[0].Role != RoleCopy {
		t.Fatalf("selection context menu = %+v; want copy only", selection)
	}
	if empty := ContextMenuItems(false, false); empty != nil {
		t.Fatalf("empty context menu = %+v; want none", empty)
	}
}

func TestDarwinEditMenuBindsPasteAndMatchStyleAndSpeech(t *testing.T) {
	mac := BuildMenu("darwin", DefaultMessages, MenuState{})
	var edit []MenuItem
	for _, item := range mac {
		if item.Role == RoleEditMenu {
			edit = item.Submenu
		}
	}
	if edit == nil {
		t.Fatal("the macOS menu has no Edit menu")
	}
	var paste *MenuItem
	var speech *MenuItem
	for index := range edit {
		switch edit[index].Role {
		case RolePasteAndMatchStyle:
			paste = &edit[index]
		case RoleStartSpeaking:
			t.Fatal("speaking belongs in the Speech submenu")
		}
		if edit[index].Label == DefaultMessages.SpeechMenu {
			speech = &edit[index]
		}
	}
	if paste == nil {
		t.Fatalf("the macOS Edit menu lost Paste and Match Style: %+v", edit)
	}
	if paste.Accelerator != "Shift+Command+V" || paste.Label == "" {
		t.Fatalf("paste and match style = %+v; want DSH's Shift+Command+V binding with a label", paste)
	}
	if speech == nil || len(speech.Submenu) != 2 ||
		speech.Submenu[0].Role != RoleStartSpeaking || speech.Submenu[1].Role != RoleStopSpeaking {
		t.Fatalf("speech submenu = %+v; want start then stop speaking", speech)
	}

	linux := BuildMenu("linux", DefaultMessages, MenuState{})
	for _, item := range linux {
		if item.Role != RoleEditMenu {
			continue
		}
		for _, child := range item.Submenu {
			if child.Role == RolePasteAndMatchStyle || child.Role == RoleStartSpeaking {
				t.Fatalf("linux Edit menu = %+v; the extra entries are macOS-only", item.Submenu)
			}
		}
	}
}

// TestEveryMenuTitleIsVisible pins the menu-bar shape: a submenu is opened
// through its title, so an unlabelled submenu (DSH's `role: 'editMenu'` carries
// no `label`) would render as an invisible entry whose items cannot be reached.
func TestEveryMenuTitleIsVisible(t *testing.T) {
	for _, platform := range []string{"darwin", "linux"} {
		for _, state := range []MenuState{{}, {Development: true}, {UpdateBlocked: true}} {
			template := BuildMenu(platform, DefaultMessages, state)
			var walk func(items []MenuItem, path string)
			walk = func(items []MenuItem, path string) {
				for _, item := range items {
					if len(item.Submenu) == 0 {
						continue
					}
					if item.Label == "" {
						t.Fatalf("%s menu at %q has an unlabelled submenu: %+v", platform, path, item)
					}
					walk(item.Submenu, path+"/"+item.Label)
				}
			}
			walk(template, "")
		}
	}
}

// TestEditMenuIsReachableFromTheMenuBar checks the user-visible Edit entries:
// DSH labels that menu through Electron's localized `editMenu` role, so the Go
// template has to name it itself to keep Undo/Redo/Cut/Copy/Paste/Delete/Select
// All clickable.
func TestEditMenuIsReachableFromTheMenuBar(t *testing.T) {
	for _, platform := range []string{"darwin", "linux"} {
		var edit *MenuItem
		template := BuildMenu(platform, DefaultMessages, MenuState{})
		for index := range template {
			if template[index].Role == RoleEditMenu {
				edit = &template[index]
			}
		}
		if edit == nil {
			t.Fatalf("%s menu has no Edit menu", platform)
		}
		if edit.Label != DefaultMessages.Edit || edit.Label != "Edit" {
			t.Fatalf("%s Edit menu label = %q; want %q", platform, edit.Label, DefaultMessages.Edit)
		}
		wantRoles := []MenuRole{RoleUndo, RoleRedo, RoleCut, RoleCopy, RolePaste, RoleDelete, RoleSelectAll}
		have := map[MenuRole]bool{}
		for _, child := range edit.Submenu {
			have[child.Role] = true
		}
		for _, role := range wantRoles {
			if !have[role] {
				t.Fatalf("%s Edit menu is missing %q: %+v", platform, role, edit.Submenu)
			}
		}
	}
}

// TestShellMenuStateEntersTheWorkspace covers the state the shell builds with:
// the workspace document is the shell's only surface (no native welcome
// window), so Settings… must not stay greyed out for the whole run.
func TestShellMenuStateEntersTheWorkspace(t *testing.T) {
	for _, development := range []bool{false, true} {
		state := shellMenuState(development)
		if !state.EnteredWorkspace {
			t.Fatalf("shellMenuState(%v) = %+v; want EnteredWorkspace", development, state)
		}
		if state.Development != development {
			t.Fatalf("shellMenuState(%v).Development = %v", development, state.Development)
		}
		settings := findAction(BuildMenu("linux", DefaultMessages, state), ActionSettings)
		if settings == nil || settings.Disabled {
			t.Fatalf("settings = %+v; want an enabled entry", settings)
		}
	}
}

// TestHiddenAcceleratorsCarryTheInvisibleShortcuts covers DSH's invisible
// accelerator-only entries (the F12 developer-tools alias): they have no menu
// row, so the renderer skips them and binds the shortcut to the window instead.
func TestHiddenAcceleratorsCarryTheInvisibleShortcuts(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		template := BuildMenu(platform, DefaultMessages, MenuState{EnteredWorkspace: true})
		hidden := HiddenAccelerators(template)
		if len(hidden) != 1 {
			t.Fatalf("%s hidden accelerators = %+v; want the F12 developer-tools alias", platform, hidden)
		}
		if hidden[0].Accelerator != "F12" || hidden[0].Role != RoleToggleDevTools {
			t.Fatalf("%s hidden accelerator = %+v; want F12 → %q", platform, hidden[0], RoleToggleDevTools)
		}
		// The template still declares the entry as invisible, so the renderer
		// never draws a blank row for it.
		var found bool
		var walk func([]MenuItem)
		walk = func(items []MenuItem) {
			for _, item := range items {
				if item.Hidden && item.Accelerator == "F12" {
					found = true
				}
				walk(item.Submenu)
			}
		}
		walk(template)
		if !found {
			t.Fatalf("%s template lost its invisible F12 entry", platform)
		}
	}
	if got := HiddenAccelerators([]MenuItem{{Label: "x", Accelerator: "F9"}}); len(got) != 0 {
		t.Fatalf("visible entries must not become window bindings: %+v", got)
	}
}
