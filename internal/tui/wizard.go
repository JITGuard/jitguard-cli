// Package tui implements the interactive terminal wizard for requesting access.
package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/JITGuard/jitguard-cli/internal/duration"
)

// Option is one eligible account and permission-set pair offered by the API.
type Option struct {
	AccountID          string
	AccountName        string
	PermissionSetARN   string
	PermissionSetName  string
	MaxDurationSeconds int
	ReasonRequired     bool
}

// Prefill carries values already supplied on the command line into the wizard.
type Prefill struct {
	AccountID        string
	PermissionSetARN string
	DurationSeconds  int
	Reason           string
}

// Selection is the completed wizard result submitted to the API.
type Selection struct {
	AccountID         string
	AccountName       string
	PermissionSetARN  string
	PermissionSetName string
	DurationSeconds   int
	Reason            string
}

type accountChoice struct {
	id   string
	name string
}

var stepLabels = [...]string{"", "Account", "Permission set", "Duration", "Reason"}

const stepCount = 4

// Model is the bubbletea model for the account -> permission set -> duration -> reason wizard.
type Model struct {
	options  []Option
	accounts []accountChoice

	step            int
	cursor          int
	account         *accountChoice
	permission      *Option
	permissionSets  []Option
	durationSeconds int
	durationInput   textinput.Model
	reasonInput     textinput.Model
	notice          string
	prefillReason   string
	done            bool
	cancelled       bool
	selection       Selection
}

// New builds the wizard model from eligible options and command-line prefills.
func New(options []Option, prefill Prefill) *Model {
	m := &Model{
		options:       append([]Option(nil), options...),
		step:          1,
		prefillReason: prefill.Reason,
	}
	m.accounts = uniqueAccounts(m.options)

	m.durationInput = textinput.New()
	m.durationInput.Prompt = "> "
	m.durationInput.Placeholder = "e.g. 2, 2h, 90m, 1.5"
	m.durationInput.CharLimit = 32
	m.durationInput.Width = 32

	m.reasonInput = textinput.New()
	m.reasonInput.Prompt = "> "
	m.reasonInput.Placeholder = "Why do you need access? (optional)"
	m.reasonInput.CharLimit = 500
	m.reasonInput.Width = 60
	m.reasonInput.SetValue(prefill.Reason)

	if prefill.AccountID != "" {
		if index := m.accountIndex(prefill.AccountID); index >= 0 {
			choice := m.accounts[index]
			m.account = &choice
			m.cursor = 0
			m.permissionSets = permissionSetsFor(m.options, choice.id)
			m.step = 2
			if prefill.PermissionSetARN != "" {
				if index := optionIndex(m.permissionSets, prefill.PermissionSetARN); index >= 0 {
					option := m.permissionSets[index]
					m.permission = &option
					m.step = 3
					if prefill.DurationSeconds > 0 {
						m.durationSeconds = prefill.DurationSeconds
						m.durationInput.SetValue(duration.Format(prefill.DurationSeconds))
						m.step = 4
					}
				}
			}
		}
	}
	m.focusCurrent()
	return m
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return nil }

// Done reports whether the wizard completed and returns the selection.
func (m *Model) Done() (Selection, bool) {
	if !m.done {
		return Selection{}, false
	}
	return m.selection, true
}

// Cancelled reports whether the user cancelled the wizard.
func (m *Model) Cancelled() bool { return m.cancelled }

// Step reports the current 1-based wizard step (useful for tests and prompts).
func (m *Model) Step() int { return m.step }

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if key.Type == tea.KeyCtrlC {
		m.cancelled = true
		return m, tea.Quit
	}
	if m.done || m.cancelled {
		return m, nil
	}
	if key.Type == tea.KeyEsc {
		return m.goBack()
	}
	switch m.step {
	case 1:
		m.updatePicker(key, len(m.accounts), m.chooseAccount)
	case 2:
		m.updatePicker(key, len(m.permissionSets), m.choosePermissionSet)
	case 3:
		return m.updateDuration(key)
	case 4:
		return m.updateReason(key)
	}
	return m, nil
}

func (m *Model) updatePicker(key tea.KeyMsg, count int, choose func(int)) {
	switch key.Type {
	case tea.KeyUp:
		if m.cursor > 0 {
			m.cursor--
		}
	case tea.KeyDown:
		if m.cursor < count-1 {
			m.cursor++
		}
	case tea.KeyRunes:
		if string(key.Runes) == "k" && m.cursor > 0 {
			m.cursor--
		} else if string(key.Runes) == "j" && m.cursor < count-1 {
			m.cursor++
		}
	case tea.KeyEnter:
		if count > 0 && m.cursor >= 0 && m.cursor < count {
			choose(m.cursor)
		}
	}
}

func (m *Model) chooseAccount(index int) {
	choice := m.accounts[index]
	m.account = &choice
	m.permissionSets = permissionSetsFor(m.options, choice.id)
	m.permission = nil
	m.durationSeconds = 0
	m.durationInput.SetValue("")
	m.cursor = 0
	m.notice = ""
	m.step = 2
	m.focusCurrent()
}

func (m *Model) choosePermissionSet(index int) {
	option := m.permissionSets[index]
	m.permission = &option
	m.durationSeconds = 0
	m.durationInput.SetValue("")
	m.notice = ""
	m.step = 3
	m.focusCurrent()
}

func (m *Model) updateDuration(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	if key.Type == tea.KeyEnter {
		input := strings.TrimSpace(m.durationInput.Value())
		seconds, err := duration.Parse(input)
		if err != nil {
			m.notice = err.Error()
			return m, nil
		}
		max := 0
		if m.permission != nil {
			max = m.permission.MaxDurationSeconds
		}
		if max > 0 && seconds > max {
			m.notice = fmt.Sprintf("Duration %s exceeds the %s maximum for this permission set.", duration.Format(seconds), duration.Format(max))
			return m, nil
		}
		m.durationSeconds = seconds
		m.notice = ""
		m.step = 4
		m.focusCurrent()
		return m, nil
	}
	var cmd tea.Cmd
	m.durationInput, cmd = m.durationInput.Update(key)
	return m, cmd
}

func (m *Model) updateReason(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	if key.Type == tea.KeyEnter {
		reason := strings.TrimSpace(m.reasonInput.Value())
		if m.permission != nil && m.permission.ReasonRequired && reason == "" {
			m.notice = "A reason is required for this request."
			return m, nil
		}
		if m.account == nil || m.permission == nil || m.durationSeconds <= 0 {
			m.notice = "Complete the earlier wizard steps first."
			return m, nil
		}
		m.selection = Selection{
			AccountID:         m.account.id,
			AccountName:       m.account.name,
			PermissionSetARN:  m.permission.PermissionSetARN,
			PermissionSetName: m.permission.PermissionSetName,
			DurationSeconds:   m.durationSeconds,
			Reason:            reason,
		}
		m.done = true
		return m, tea.Quit
	}
	var cmd tea.Cmd
	m.reasonInput, cmd = m.reasonInput.Update(key)
	return m, cmd
}

// goBack mirrors the Slack wizard's Edit affordance: editing a step drops that
// step and every dependent selection while preserving the typed reason.
func (m *Model) goBack() (tea.Model, tea.Cmd) {
	m.notice = ""
	switch m.step {
	case 1:
		m.cancelled = true
		return m, tea.Quit
	case 2:
		if m.account != nil {
			for i, choice := range m.accounts {
				if choice.id == m.account.id {
					m.cursor = i
					break
				}
			}
		}
		m.account = nil
		m.permission = nil
		m.permissionSets = nil
		m.durationSeconds = 0
		m.durationInput.SetValue("")
		m.step = 1
	case 3:
		if m.permission != nil {
			for i, option := range m.permissionSets {
				if option.PermissionSetARN == m.permission.PermissionSetARN {
					m.cursor = i
					break
				}
			}
		}
		m.permission = nil
		m.durationSeconds = 0
		m.durationInput.SetValue("")
		m.step = 2
	case 4:
		m.durationSeconds = 0
		m.durationInput.SetValue("")
		m.step = 3
	}
	m.focusCurrent()
	return m, nil
}

func (m *Model) focusCurrent() {
	m.durationInput.Blur()
	m.reasonInput.Blur()
	switch m.step {
	case 3:
		m.durationInput.Focus()
	case 4:
		m.reasonInput.Focus()
	}
}

// View implements tea.Model.
func (m *Model) View() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Step %d of %d · %s\n\n", m.step, stepCount, stepLabels[m.step])
	if m.notice != "" {
		fmt.Fprintf(&b, "! %s\n\n", m.notice)
	}
	if m.step >= 2 && m.account != nil {
		if m.step == 2 {
			fmt.Fprintf(&b, "  Account: %s (%s)  [esc to edit]\n\n", m.account.name, m.account.id)
		} else {
			fmt.Fprintf(&b, "  Account: %s (%s)\n", m.account.name, m.account.id)
		}
	}
	if m.step >= 3 && m.permission != nil {
		if m.step == 3 {
			fmt.Fprintf(&b, "  Permission set: %s  [esc to edit]\n\n", displayName(m.permission.PermissionSetName, m.permission.PermissionSetARN))
		} else {
			fmt.Fprintf(&b, "  Permission set: %s\n", displayName(m.permission.PermissionSetName, m.permission.PermissionSetARN))
		}
	}
	if m.step >= 4 && m.durationSeconds > 0 {
		if m.step == 4 {
			fmt.Fprintf(&b, "  Duration: %s  [esc to edit]\n\n", duration.Format(m.durationSeconds))
		} else {
			fmt.Fprintf(&b, "  Duration: %s\n", duration.Format(m.durationSeconds))
		}
	}

	switch m.step {
	case 1:
		b.WriteString("Select the account you need access to:\n")
		for i, choice := range m.accounts {
			prefix := "  "
			if i == m.cursor {
				prefix = "> "
			}
			fmt.Fprintf(&b, "%s%s (%s)\n", prefix, choice.name, choice.id)
		}
		b.WriteString("\n↑/↓ move · enter select · ctrl+c cancel\n")
	case 2:
		b.WriteString("Select a permission set available for this account:\n")
		for i, option := range m.permissionSets {
			prefix := "  "
			if i == m.cursor {
				prefix = "> "
			}
			fmt.Fprintf(&b, "%s%s\n", prefix, displayName(option.PermissionSetName, option.PermissionSetARN))
		}
		b.WriteString("\n↑/↓ move · enter select · esc back/edit · ctrl+c cancel\n")
	case 3:
		limit := ""
		if m.permission != nil && m.permission.MaxDurationSeconds > 0 {
			limit = fmt.Sprintf(" (max %s)", duration.Format(m.permission.MaxDurationSeconds))
		}
		fmt.Fprintf(&b, "How long do you need access%s?\n%s\n", limit, m.durationInput.View())
		b.WriteString("\nEnter a duration such as 2, 2h, 90m or 1.5 · enter next · esc back/edit · ctrl+c cancel\n")
	case 4:
		requirement := "optional"
		if m.permission != nil && m.permission.ReasonRequired {
			requirement = "required"
		}
		fmt.Fprintf(&b, "Reason (%s):\n%s\n", requirement, m.reasonInput.View())
		b.WriteString("\nenter submit · esc back/edit · ctrl+c cancel\n")
	}
	return b.String()
}

func displayName(name, fallback string) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	return fallback
}

func uniqueAccounts(options []Option) []accountChoice {
	seen := map[string]bool{}
	accounts := make([]accountChoice, 0)
	for _, option := range options {
		if seen[option.AccountID] {
			continue
		}
		seen[option.AccountID] = true
		accounts = append(accounts, accountChoice{id: option.AccountID, name: option.AccountName})
	}
	return accounts
}

func permissionSetsFor(options []Option, accountID string) []Option {
	seen := map[string]bool{}
	result := make([]Option, 0)
	for _, option := range options {
		if option.AccountID != accountID || seen[option.PermissionSetARN] {
			continue
		}
		seen[option.PermissionSetARN] = true
		result = append(result, option)
	}
	return result
}

func (m *Model) accountIndex(id string) int {
	for i, choice := range m.accounts {
		if choice.id == id {
			return i
		}
	}
	return -1
}

func optionIndex(options []Option, arn string) int {
	for i, option := range options {
		if option.PermissionSetARN == arn {
			return i
		}
	}
	return -1
}
