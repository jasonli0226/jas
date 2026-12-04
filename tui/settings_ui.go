package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
)

// cmdSettings opens a settings picker, or shows/sets/unsets layered settings.
// Default write scope is local (<project>/.jas/config.local.json). Scope flags:
// --global, --in-profile (the active profile's config.json), --project,
// --local. Refused while a reload or profile switch owns the backend. Bare /settings opens a filterable picker;
// closed-set keys open a second value picker; free-text keys prefill the input.
func (m *Model) cmdSettings(arg string) tea.Cmd {
	if m.reloading {
		return m.notice(waitNotice)
	}
	scope, rest := takeSettingsScope(arg)
	if len(rest) == 0 {
		m.openSettingsPicker()
		return nil
	}
	if rest[0] == "unset" {
		if len(rest) != 2 {
			return m.print(errStyle.Render("usage: /settings unset [--global|--in-profile|--project|--local] <key>"))
		}
		if err := m.b.UnsetSetting(scope, rest[1]); err != nil {
			return m.print(errStyle.Render(m.clean(err.Error())))
		}
		if scope == "" {
			scope = m.b.DefaultSettingsScope()
		}
		return m.notice(fmt.Sprintf("unset %s from %s config%s", rest[1], scope, m.b.SettingNote(scope, rest[1], true)))
	}
	if len(rest) == 1 {
		line, err := m.b.GetSetting(rest[0])
		if err != nil {
			return m.print(errStyle.Render(m.clean(err.Error())))
		}
		return m.notice(fmt.Sprintf("%s  %s  (%s)", line.Key, line.Value, line.Source))
	}
	if len(rest) != 2 {
		return m.print(errStyle.Render("usage: /settings [--global|--in-profile|--project|--local] <key> <value>"))
	}
	return m.applySetting(scope, rest[0], rest[1])
}

// openSettingsPicker shows every effective setting; choosing a closed-set key
// opens a value picker, choosing a free-text key prefills /settings <key>.
func (m *Model) openSettingsPicker() {
	lines := m.b.ListSettings()
	items := make([]pickItem, len(lines))
	for i, l := range lines {
		desc := fmt.Sprintf("%s (%s)", l.Value, l.Source)
		if len(l.Options) > 0 {
			desc += " · " + strings.Join(l.Options, "|")
		}
		items[i] = pickItem{label: l.Key, value: l.Key, desc: desc}
	}
	m.openPicker("settings", items, m.onSettingKey)
}

// onSettingKey handles a choice from the settings key picker.
func (m *Model) onSettingKey(key string) tea.Cmd {
	line := m.settingLine(key)
	if len(line.Options) == 0 {
		m.input.SetValue("/settings " + key + " ")
		return nil
	}
	items := make([]pickItem, len(line.Options))
	for i, o := range line.Options {
		desc := ""
		if o == line.Value {
			desc = "current"
		}
		items[i] = pickItem{label: o, value: o, desc: desc}
	}
	m.openPicker(key, items, func(value string) tea.Cmd {
		return m.applySetting("", key, value)
	})
	return nil
}

// settingLine looks up one setting for the picker (value + options).
func (m *Model) settingLine(key string) SettingLine {
	for _, l := range m.b.ListSettings() {
		if l.Key == key {
			return l
		}
	}
	if line, err := m.b.GetSetting(key); err == nil {
		return line
	}
	return SettingLine{Key: key}
}

// applySetting writes key=value, then applies the effective value to the
// running chat (see applyLive).
func (m *Model) applySetting(scope, key, value string) tea.Cmd {
	if err := m.b.SetSetting(scope, key, value); err != nil {
		return m.print(errStyle.Render(m.clean(err.Error())))
	}
	if scope == "" {
		scope = m.b.DefaultSettingsScope()
	}
	written := m.notice(fmt.Sprintf("%s=%s (%s config)%s", key, m.clean(value), scope, m.b.SettingNote(scope, key, false)))
	if line, err := m.b.GetSetting(key); err == nil {
		value = line.Value // a narrower scope or a flag may still win over the write
	}
	return tea.Batch(written, m.applyLive(key, value))
}

// applyLive applies a setting's effective value to the running chat. approve,
// model and hints change now, and scenario_check is read at each
// turn end; every other key is read when a session starts, so it waits for
// /new and the notice says so.
func (m *Model) applyLive(key, value string) tea.Cmd {
	switch key {
	case "approve":
		if level, err := core.ParseLevel(value); err == nil {
			m.gate.SetLevel(level)
		}
	case "model":
		if value == m.model {
			return nil
		}
		if cmd, refused := m.refuseCrossProvider(value); refused {
			m.model = value // the live session keeps its provider; /new opens on value
			return cmd
		}
		return m.setModel(value)
	case "hints":
		m.o.Hints = value == "true"
	case "scenario_check":
		// read at every turn end
	default:
		return m.notice(key + " takes effect on /new")
	}
	return nil
}

// takeSettingsScope pulls --global|--in-profile|--project|--local from the
// /settings arg; --in-profile is the "profile" scope.
func takeSettingsScope(arg string) (scope string, rest []string) {
	for _, tok := range strings.Fields(arg) {
		switch tok {
		case "--global", "--project", "--local":
			scope = strings.TrimPrefix(tok, "--")
		case "--in-profile":
			scope = "profile"
		default:
			rest = append(rest, tok)
		}
	}
	return scope, rest
}
