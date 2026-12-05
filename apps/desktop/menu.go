// Port of DSH apps/desktop/src/main.ts (`refreshApplicationMenu`,
// `applicationItems`, `platformMenus`) and src/keyboard.ts (the File menu and
// the Settings entry).
//
// The reference shell builds one native menu per platform from a fixed
// template: on Windows the menu is only the hidden developer-tools shortcuts
// (the tray and the system menu are the real entries), on macOS the standard
// application/File/Edit/Window menus are declared explicitly because a custom
// menu replaces Electron's default, and elsewhere the application menu plus an
// Edit menu. This file keeps that template as data so it is testable without a
// window server.

package main

// MenuRole names a platform-provided menu behavior. The shell maps a role to
// the host toolkit's equivalent; an empty role means the item is a plain action.
type MenuRole string

// Menu roles used by the shell.
const (
	RoleAbout              MenuRole = "about"
	RoleQuit               MenuRole = "quit"
	RoleEditMenu           MenuRole = "editMenu"
	RoleWindowMenu         MenuRole = "windowMenu"
	RoleToggleDevTools     MenuRole = "toggleDevTools"
	RoleReload             MenuRole = "reload"
	RoleHide               MenuRole = "hide"
	RoleHideOthers         MenuRole = "hideOthers"
	RoleUnhide             MenuRole = "unhide"
	RoleCut                MenuRole = "cut"
	RoleCopy               MenuRole = "copy"
	RolePaste              MenuRole = "paste"
	RoleSelectAll          MenuRole = "selectAll"
	RoleUndo               MenuRole = "undo"
	RoleRedo               MenuRole = "redo"
	RoleDelete             MenuRole = "delete"
	RolePasteAndMatchStyle MenuRole = "pasteAndMatchStyle"
	RoleStartSpeaking      MenuRole = "startSpeaking"
	RoleStopSpeaking       MenuRole = "stopSpeaking"
	RoleMinimize           MenuRole = "minimize"
	RoleZoom               MenuRole = "zoom"
	RoleFront              MenuRole = "front"
)

// ShellAction names an action the shell itself performs when a menu item is
// chosen.
type ShellAction string

// Shell actions.
const (
	ActionAbout        ShellAction = "about"
	ActionSettings     ShellAction = "settings"
	ActionCheckUpdates ShellAction = "check-updates"
	ActionCliCommand   ShellAction = "cli-command"
	ActionRestartHost  ShellAction = "restart-host"
	ActionClosePage    ShellAction = "close-page"
)

// MenuItem is one native menu entry: a separator, a role, or a shell action,
// optionally with a submenu.
type MenuItem struct {
	// Label is the visible text; empty for role items the platform labels.
	Label string
	// Role is a platform behavior, or "".
	Role MenuRole
	// Action is the shell action, or "".
	Action ShellAction
	// Accelerator is a platform accelerator string, or "".
	Accelerator string
	// Hidden items exist only for their accelerator.
	Hidden bool
	// Disabled greys the item out (DSH's `enabled: false`).
	Disabled bool
	// Separator marks a divider.
	Separator bool
	// Submenu is the child list, nil for a leaf.
	Submenu []MenuItem
}

// MenuState is everything the template reads about the running shell.
type MenuState struct {
	// Development is true for an unpackaged build (DSH `!app.isPackaged`):
	// reload and restart entries exist only there.
	Development bool
	// EnteredWorkspace reports whether the workspace is showing, which is the
	// DSH precondition for the Settings entry.
	EnteredWorkspace bool
	// UpdateBlocked is true while a mandatory update blocks ordinary
	// interaction.
	UpdateBlocked bool
}

// BuildMenu renders the platform's application menu template.
//
// platform is a Go platform name ("darwin", "windows", "linux", …).
func BuildMenu(platform string, messages Messages, state MenuState) []MenuItem {
	if platform == "windows" {
		// Windows has no application menu; the two silent entries keep the
		// developer-tools accelerators (Ctrl+Shift+I and F12) working.
		return []MenuItem{
			{Role: RoleToggleDevTools, Hidden: true},
			{Role: RoleToggleDevTools, Accelerator: "F12", Hidden: true},
		}
	}
	application := append(applicationItems(platform, messages, state), MenuItem{Role: RoleToggleDevTools, Accelerator: "F12", Hidden: true})
	if platform == "darwin" {
		return []MenuItem{
			{Label: ProductName, Submenu: application},
			{Label: messages.FileMenu, Submenu: []MenuItem{{Label: messages.ClosePage, Action: ActionClosePage}}},
			{Label: messages.Edit, Role: RoleEditMenu, Submenu: darwinEditMenu(messages)},
			{Role: RoleWindowMenu},
		}
	}
	return []MenuItem{
		{Label: messages.Application, Submenu: application},
		{Label: messages.Edit, Role: RoleEditMenu, Submenu: editMenu(messages)},
	}
}

// shellMenuState is the menu state a running shell builds with.
//
// DSH enables Settings… only after the renderer reported that the user entered
// the workspace (`shortcuts.enteredWorkspace`); before that the native welcome
// and sign-in windows are the only surfaces. This shell boots straight into the
// workspace document and has no native welcome window (PARITY 偏差 3), so the
// post-workspace state holds from the first render — leaving the flag unset
// greyed the entry out for the whole run.
func shellMenuState(development bool) MenuState {
	return MenuState{Development: development, EnteredWorkspace: true}
}

// applicationItems is the application menu body shared by macOS and Linux.
func applicationItems(platform string, messages Messages, state MenuState) []MenuItem {
	about := MenuItem{Label: messages.AboutMenu, Action: ActionAbout}
	if platform == "darwin" {
		about = MenuItem{Label: messages.AboutMenu, Role: RoleAbout}
	}
	items := []MenuItem{
		about,
		{Separator: true},
		// Windows has no system About panel either, but keeps the action so the
		// shell can show its own.
		{Label: messages.SettingsMenu, Action: ActionSettings, Disabled: state.UpdateBlocked || !state.EnteredWorkspace},
		{Separator: true},
		{Label: messages.CheckUpdatesMenu, Action: ActionCheckUpdates},
	}
	if platform == "darwin" || platform == "windows" {
		items = append(items, MenuItem{Label: messages.CliCommandMenu, Action: ActionCliCommand})
	}
	items = append(items, MenuItem{Separator: true})
	if state.Development {
		items = append(items,
			MenuItem{Label: messages.ReloadPageMenu, Role: RoleReload},
			MenuItem{Label: messages.RestartAppHostMenu, Action: ActionRestartHost})
	}
	items = append(items, MenuItem{Label: messages.ToggleDevToolsMenu, Role: RoleToggleDevTools})
	items = append(items, MenuItem{Separator: true})
	if platform == "darwin" {
		items = append(items,
			MenuItem{Label: messages.HideApplication, Role: RoleHide},
			MenuItem{Label: messages.HideOtherApplications, Role: RoleHideOthers},
			MenuItem{Label: messages.ShowAllApplications, Role: RoleUnhide},
			MenuItem{Separator: true},
			MenuItem{Label: messages.QuitApplication, Role: RoleQuit})
		return items
	}
	return append(items, MenuItem{Label: messages.Quit, Role: RoleQuit})
}

// darwinEditMenu is DSH's macOS Edit menu.
//
// DSH copies Electron's macOS Edit menu and binds Paste and Match Style to
// Shift+Command+V, keeping Electron's Option+Shift+Command+V as a hidden alias,
// then adds the Substitutions and Speech submenus. The toolkit's role table has
// no Show Substitutions / smart-quote / smart-dash / text-replacement roles and
// no "accelerator works while hidden" switch, so the speech submenu is ported
// and the substitutions submenu and the hidden alias are not (PARITY 偏差 10).
func darwinEditMenu(messages Messages) []MenuItem {
	return []MenuItem{
		{Role: RoleUndo},
		{Role: RoleRedo},
		{Separator: true},
		{Role: RoleCut},
		{Role: RoleCopy},
		{Role: RolePaste},
		{Label: "Paste and Match Style", Role: RolePasteAndMatchStyle, Accelerator: "Shift+Command+V"},
		{Role: RoleDelete},
		{Role: RoleSelectAll},
		{Separator: true},
		{Label: messages.SpeechMenu, Submenu: []MenuItem{
			{Role: RoleStartSpeaking},
			{Role: RoleStopSpeaking},
		}},
	}
}

// editMenu is the explicit Edit menu the other platforms get from the toolkit.
func editMenu(messages Messages) []MenuItem {
	return []MenuItem{
		{Role: RoleUndo},
		{Role: RoleRedo},
		{Separator: true},
		{Role: RoleCut},
		{Role: RoleCopy},
		{Role: RolePaste},
		{Role: RoleDelete},
		{Separator: true},
		{Role: RoleSelectAll},
	}
}

// TrayMenu is the system-tray context menu (DSH DesktopTray.relabel): open the
// application, then quit through the same confirmation as every other quit
// entry.
func TrayMenu(messages Messages) []MenuItem {
	return []MenuItem{
		{Label: messages.OpenApplication, Action: ActionFocusWindow},
		{Separator: true},
		{Label: messages.QuitApplicationTray, Role: RoleQuit},
	}
}

// ActionFocusWindow is the tray's "bring the window back" action.
const ActionFocusWindow ShellAction = "focus-window"

// ContextMenuItems is the in-page context menu template for one click:
// a full editing menu on editable content, copy-only for a selection, and
// nothing otherwise (DSH's `context-menu` handler).
func ContextMenuItems(editable bool, hasSelection bool) []MenuItem {
	if editable {
		return []MenuItem{
			{Role: RoleUndo},
			{Role: RoleRedo},
			{Separator: true},
			{Role: RoleCut},
			{Role: RoleCopy},
			{Role: RolePaste},
			{Separator: true},
			{Role: RoleSelectAll},
		}
	}
	if hasSelection {
		return []MenuItem{{Role: RoleCopy}}
	}
	return nil
}

// HiddenAccelerator is one invisible template entry's shortcut: the entry has
// no visible row, but its accelerator still has a job (DSH's
// `visible: false` / `acceleratorWorksWhenHidden` pairs).
type HiddenAccelerator struct {
	// Accelerator is the shortcut the invisible entry was declared with.
	Accelerator string
	// Role is the behavior the entry carried, or "".
	Role MenuRole
	// Action is the shell action the entry carried, or "".
	Action ShellAction
}

// HiddenAccelerators collects every invisible entry that has an accelerator, in
// template order. The menu renderer skips those entries (a toolkit without
// hidden menu items would draw them) and binds the shortcut to the window.
func HiddenAccelerators(items []MenuItem) []HiddenAccelerator {
	var out []HiddenAccelerator
	for _, item := range items {
		if item.Hidden && item.Accelerator != "" && (item.Role != "" || item.Action != "") {
			out = append(out, HiddenAccelerator{Accelerator: item.Accelerator, Role: item.Role, Action: item.Action})
		}
		out = append(out, HiddenAccelerators(item.Submenu)...)
	}
	return out
}
