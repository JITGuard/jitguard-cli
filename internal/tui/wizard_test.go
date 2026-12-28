package tui_test

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/tui"
)

const (
	prodAdminARN  = "arn:aws:sso:::permissionSet/ssoins-test/ps-admin"
	prodViewerARN = "arn:aws:sso:::permissionSet/ssoins-test/ps-viewer"
	stagingViewer = "arn:aws:sso:::permissionSet/ssoins-test/ps-staging-viewer"
)

func testOptions() []api.RequestOption {
	return []api.RequestOption{
		{AccountID: "111111111111", AccountName: "Production", PermissionSetARN: prodAdminARN, PermissionSetName: "Admin", MaxDurationSeconds: 172800},
		{AccountID: "111111111111", AccountName: "Production", PermissionSetARN: prodViewerARN, PermissionSetName: "Viewer", MaxDurationSeconds: 7200},
		{AccountID: "222222222222", AccountName: "Staging", PermissionSetARN: stagingViewer, PermissionSetName: "Viewer", MaxDurationSeconds: 28800},
	}
}

func press(m *tui.Model, msg tea.Msg) *tui.Model {
	updated, _ := m.Update(msg)
	return updated.(*tui.Model)
}

func typeText(m *tui.Model, text string) *tui.Model {
	for _, r := range text {
		m = press(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

func TestWizardHappyPathFiltersAccountsAndLocksCompletedSteps(t *testing.T) {
	m := tui.New(testOptions(), api.CreateRequestInput{})

	step1 := m.View()
	for _, want := range []string{"Step 1 of 4", "Account", "Production", "Staging"} {
		if !strings.Contains(step1, want) {
			t.Fatalf("step 1 view = %q, want %q", step1, want)
		}
	}
	if strings.Contains(step1, "Admin") || strings.Contains(step1, "Viewer") {
		t.Fatalf("step 1 view leaked permission sets: %q", step1)
	}

	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	step2 := m.View()
	for _, want := range []string{"Step 2 of 4", "Permission set", "Production (111111111111)", "Admin", "Viewer"} {
		if !strings.Contains(step2, want) {
			t.Fatalf("step 2 view = %q, want %q", step2, want)
		}
	}
	if strings.Contains(step2, "Staging") || strings.Contains(step2, prodAdminARN) {
		t.Fatalf("step 2 view = %q, want only this account's permission sets and no ARNs", step2)
	}

	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	step3 := m.View()
	for _, want := range []string{"Step 3 of 4", "Duration", "Production (111111111111)", "Admin", "48 hours"} {
		if !strings.Contains(step3, want) {
			t.Fatalf("step 3 view = %q, want %q", step3, want)
		}
	}
	if strings.Contains(step3, "Reason") {
		t.Fatalf("step 3 view exposed reason before final step: %q", step3)
	}

	m = typeText(m, "1.5h")
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	step4 := m.View()
	for _, want := range []string{"Step 4 of 4", "Reason", "Production (111111111111)", "Admin", "1 hour 30 minutes"} {
		if !strings.Contains(step4, want) {
			t.Fatalf("step 4 view = %q, want %q", step4, want)
		}
	}
	if strings.Contains(step4, prodAdminARN) {
		t.Fatalf("step 4 view leaked ARN: %q", step4)
	}

	m = typeText(m, "incident response")
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	selection, ok := m.Done()
	if !ok {
		t.Fatalf("wizard not done; view = %q", m.View())
	}
	want := api.CreateRequestInput{
		AccountID:        "111111111111",
		PermissionSetARN: prodAdminARN,
		DurationSeconds:  5400,
		Reason:           "incident response",
	}
	if selection != want {
		t.Fatalf("selection = %+v, want %+v", selection, want)
	}
}

func TestWizardPermissionSetListFollowsSelectedAccount(t *testing.T) {
	m := tui.New(testOptions(), api.CreateRequestInput{})
	m = press(m, tea.KeyMsg{Type: tea.KeyDown})
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	view := m.View()
	for _, want := range []string{"Step 2 of 4", "Staging (222222222222)", "Viewer"} {
		if !strings.Contains(view, want) {
			t.Fatalf("step 2 view = %q, want %q", view, want)
		}
	}
	if strings.Contains(view, "Admin") || strings.Contains(view, "Production") {
		t.Fatalf("permission sets leaked another account's pairs: %q", view)
	}
}

func TestWizardPrefilledValuesStartAtRemainingStep(t *testing.T) {
	t.Run("account prefilled starts at permission set", func(t *testing.T) {
		m := tui.New(testOptions(), api.CreateRequestInput{AccountID: "111111111111"})
		if m.Step() != 2 {
			t.Fatalf("step = %d, want 2", m.Step())
		}
		view := m.View()
		if !strings.Contains(view, "Production (111111111111)") || !strings.Contains(view, "Select a permission set") {
			t.Fatalf("view = %q", view)
		}
	})

	t.Run("account and permission set prefilled starts at duration", func(t *testing.T) {
		m := tui.New(testOptions(), api.CreateRequestInput{
			AccountID:        "111111111111",
			PermissionSetARN: prodAdminARN,
		})
		if m.Step() != 3 {
			t.Fatalf("step = %d, want 3", m.Step())
		}
		view := m.View()
		for _, want := range []string{"Production (111111111111)", "Admin", "Duration"} {
			if !strings.Contains(view, want) {
				t.Fatalf("view = %q, want %q", view, want)
			}
		}
		if strings.Contains(view, prodAdminARN) {
			t.Fatalf("view leaked ARN: %q", view)
		}
	})

	t.Run("reason prefill appears at reason step and submits", func(t *testing.T) {
		m := tui.New(testOptions(), api.CreateRequestInput{
			AccountID:        "111111111111",
			PermissionSetARN: prodAdminARN,
			Reason:           "planned maintenance",
		})
		if m.Step() != 3 {
			t.Fatalf("step = %d, want 3", m.Step())
		}
		m = typeText(m, "2h")
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.Step() != 4 {
			t.Fatalf("step = %d, want 4", m.Step())
		}
		view := m.View()
		for _, want := range []string{"Step 4 of 4", "2 hours", "planned maintenance"} {
			if !strings.Contains(view, want) {
				t.Fatalf("view = %q, want %q", view, want)
			}
		}
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		selection, ok := m.Done()
		if !ok {
			t.Fatalf("prefilled wizard did not submit; view = %q", m.View())
		}
		if selection.DurationSeconds != 7200 || selection.Reason != "planned maintenance" {
			t.Fatalf("selection = %+v", selection)
		}
	})
}

func TestWizardEditClearsDependentSelectionsAndPreservesReason(t *testing.T) {
	m := tui.New(testOptions(), api.CreateRequestInput{
		AccountID:        "111111111111",
		PermissionSetARN: prodAdminARN,
		Reason:           "saved reason",
	})
	if m.Step() != 3 {
		t.Fatalf("step = %d, want 3", m.Step())
	}
	m = typeText(m, "2h")
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.Step() != 4 || !strings.Contains(m.View(), "saved reason") {
		t.Fatalf("step=%d view = %q, want reason step with saved reason", m.Step(), m.View())
	}
	m = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.Step() != 3 {
		t.Fatalf("step after esc from reason = %d, want 3", m.Step())
	}
	if strings.Contains(m.View(), "Duration: 2 hours") {
		t.Fatalf("editing duration kept the old locked duration: %q", m.View())
	}
	m = typeText(m, "1h")
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.Step() != 4 {
		t.Fatalf("step after new duration = %d, want 4", m.Step())
	}
	if !strings.Contains(m.View(), "saved reason") || !strings.Contains(m.View(), "1 hour") {
		t.Fatalf("view = %q, want preserved reason and new duration", m.View())
	}
	m = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	m = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.Step() != 2 {
		t.Fatalf("step after editing permission set = %d, want 2", m.Step())
	}
	m = press(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.Step() != 1 {
		t.Fatalf("step after editing account = %d, want 1", m.Step())
	}
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.Step() != 3 {
		t.Fatalf("step after reselecting pair = %d, want 3", m.Step())
	}
	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.Step() != 3 {
		t.Fatalf("empty duration advanced to step %d, want 3", m.Step())
	}
	if !strings.Contains(m.View(), "invalid duration") {
		t.Fatalf("view = %q, want invalid duration notice", m.View())
	}
}

func TestWizardValidatesDurationAndRequiredReason(t *testing.T) {
	t.Run("duration above pair maximum", func(t *testing.T) {
		m := tui.New(testOptions(), api.CreateRequestInput{
			AccountID:        "111111111111",
			PermissionSetARN: prodViewerARN,
		})
		if m.Step() != 3 {
			t.Fatalf("step = %d, want 3", m.Step())
		}
		if !strings.Contains(m.View(), "max 2 hours") {
			t.Fatalf("view = %q, want pair maximum hint", m.View())
		}
		m = typeText(m, "3")
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.Step() != 3 {
			t.Fatalf("over-limit duration advanced to step %d, want 3", m.Step())
		}
		view := m.View()
		if !strings.Contains(view, "exceeds") || !strings.Contains(view, "2 hours") {
			t.Fatalf("view = %q, want exceeds maximum notice", view)
		}
		m = press(m, tea.KeyMsg{Type: tea.KeyCtrlU})
		m = typeText(m, "90m")
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.Step() != 4 || !strings.Contains(m.View(), "1 hour 30 minutes") {
			t.Fatalf("step=%d view = %q, want 90m accepted", m.Step(), m.View())
		}
	})

	t.Run("invalid duration syntax", func(t *testing.T) {
		m := tui.New(testOptions(), api.CreateRequestInput{
			AccountID:        "111111111111",
			PermissionSetARN: prodAdminARN,
		})
		m = typeText(m, "soon")
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.Step() != 3 || !strings.Contains(m.View(), "invalid duration") {
			t.Fatalf("step=%d view=%q, want invalid duration notice", m.Step(), m.View())
		}
	})

	t.Run("required reason cannot be empty", func(t *testing.T) {
		options := []api.RequestOption{{
			AccountID:          "111111111111",
			AccountName:        "Production",
			PermissionSetARN:   prodAdminARN,
			PermissionSetName:  "Admin",
			MaxDurationSeconds: 7200,
			ReasonRequired:     true,
		}}
		m := tui.New(options, api.CreateRequestInput{
			AccountID:        "111111111111",
			PermissionSetARN: prodAdminARN,
		})
		m = typeText(m, "1")
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.Step() != 4 {
			t.Fatalf("step = %d, want 4", m.Step())
		}
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.Step() != 4 || !strings.Contains(m.View(), "reason is required") {
			t.Fatalf("step=%d view=%q, want required reason notice", m.Step(), m.View())
		}
		m = typeText(m, "need production access")
		m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
		selection, ok := m.Done()
		if !ok || selection.Reason != "need production access" {
			t.Fatalf("done=%v selection=%+v", ok, selection)
		}
	})
}

func TestWizardCancellation(t *testing.T) {
	t.Run("ctrl+c", func(t *testing.T) {
		m := tui.New(testOptions(), api.CreateRequestInput{})
		m = press(m, tea.KeyMsg{Type: tea.KeyCtrlC})
		_, done := m.Done()
		if !m.Cancelled() || done {
			t.Fatalf("cancelled=%v done=%v", m.Cancelled(), done)
		}
	})
	t.Run("esc on first step", func(t *testing.T) {
		m := tui.New(testOptions(), api.CreateRequestInput{})
		m = press(m, tea.KeyMsg{Type: tea.KeyEsc})
		if !m.Cancelled() {
			t.Fatalf("esc at step 1 should cancel")
		}
	})
}

func TestWizardListsAccountsAndPermissionSetsAlphabetically(t *testing.T) {
	options := []api.RequestOption{
		{AccountID: "333333333333", AccountName: "zeta", PermissionSetARN: "arn:zeta-viewer", PermissionSetName: "Viewer"},
		{AccountID: "222222222222", AccountName: "Beta", PermissionSetARN: "arn:beta-admin", PermissionSetName: "Admin"},
		{AccountID: "111111111111", AccountName: "alpha", PermissionSetARN: "arn:alpha-viewer", PermissionSetName: "Viewer"},
		{AccountID: "111111111111", AccountName: "alpha", PermissionSetARN: "arn:alpha-audit", PermissionSetName: "audit"},
		{AccountID: "111111111111", AccountName: "alpha", PermissionSetARN: "arn:alpha-admin", PermissionSetName: "Admin"},
	}
	m := tui.New(options, api.CreateRequestInput{})

	step1 := m.View()
	alpha := strings.Index(step1, "alpha (111111111111)")
	beta := strings.Index(step1, "Beta (222222222222)")
	zeta := strings.Index(step1, "zeta (333333333333)")
	if alpha < 0 || beta < 0 || zeta < 0 || !(alpha < beta && beta < zeta) {
		t.Fatalf("step 1 view = %q, want accounts sorted alpha, Beta, zeta", step1)
	}

	m = press(m, tea.KeyMsg{Type: tea.KeyEnter})
	step2 := m.View()
	admin := strings.Index(step2, "Admin")
	audit := strings.Index(step2, "audit")
	viewer := strings.Index(step2, "Viewer")
	if admin < 0 || audit < 0 || viewer < 0 || !(admin < audit && audit < viewer) {
		t.Fatalf("step 2 view = %q, want permission sets sorted Admin, audit, Viewer", step2)
	}
}
