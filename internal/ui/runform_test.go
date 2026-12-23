package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func baseForm() ado.RunForm {
	return ado.RunForm{DefaultBranch: "master", RepoID: "repo",
		Params: []ado.Param{
			{Name: "skipTrivy", Label: "Skip Trivy?", Type: "boolean", Default: "false"},
			{Name: "env", Label: "Environment", Type: "string", Default: "dev", Values: []string{"dev", "int", "prod"}},
			{Name: "count", Label: "Count", Type: "number", Default: "3"},
			{Name: "note", Label: "Note", Type: "string", Default: "hi"},
			{Name: "cfg", Label: "Config", Type: "object", Default: "map[a:1]"},
		},
		Stages: []ado.Stage{{Name: "Build", Label: "Build stage"}, {Name: "Dev", Label: "Dev"}, {Name: "Prod", Label: "Prod"}}}
}

// Row indexes of baseForm: 0 branch, 1 skipTrivy, 2 env, 3 count, 4 note, 5 cfg, 6-8 stages, 9 Run.
const (
	rowSkip  = 1
	rowEnv   = 2
	rowCount = 3
	rowNote  = 4
	rowCfg   = 5
	rowBuild = 6
	rowDev   = 7
	rowProd  = 8
	rowGo    = 9
)

func formBackend() *fakeBackend {
	b := pipelineBackend()
	b.branchNames = []string{"master", "feature/a", "feature/b", "bugfix/x", "hotfix/feature-z", "feature/c", "feature/d", "feature/e"}
	b.queuedRun = ado.Run{ID: 7, Number: "20261221.5", Status: "inProgress"}
	b.formFn = func(branch string, params map[string]string) (ado.RunForm, error) {
		f := baseForm()
		if branch == "release" { // another branch, another pipeline shape
			f.Params = append(f.Params[:3], ado.Param{Name: "extra", Label: "Extra", Type: "string", Default: "e"})
			f.Stages = f.Stages[:2]
		}
		return f, nil
	}
	return b
}

// onForm opens the run form of the first pipeline (beta-web, id 2) and waits for the first preview.
func onForm(t *testing.T, b *fakeBackend) *Model {
	t.Helper()
	m := onPipelines(t, b)
	press(m, "n")
	if m.screen != screenRunForm || m.rf.form == nil || len(m.rf.branches) == 0 {
		t.Fatalf("screen %v form %v", m.screen, m.rf.form)
	}
	return m
}

// toRow moves the cursor to a row (focusing its input).
func toRow(m *Model, row int) {
	for m.rf.cursor < row {
		press(m, "tab")
	}
	for m.rf.cursor > row {
		press(m, "shift+tab")
	}
}

// preview runs the preview that the typing pause would start.
func preview(m *Model) {
	_, c := m.Update(formTickMsg{seq: m.rf.seq})
	run(m, c)
}

func TestRunFormShowsBranchParametersAndStagesFromThePreview(t *testing.T) {
	b := formBackend()
	m := onForm(t, b)
	v := plain(m)
	mustContain(t, v, "Run beta-web", "Branch", "master", "Parameters", "Skip Trivy?", "◂ false ▸", "Environment", "◂ dev ▸", "Count", "Note",
		"Config", "map[a:1]", "object — edit in the browser", "Stages", "[x] Build stage", "[x] Dev", "[x] Prod", "[ Run ]")
	assertFramed(t, m, "form")
	if m.rf.branch.Value() != "master" || len(b.forms()) != 1 || b.forms()[0] != "|" {
		t.Fatalf("branch %q previews %v", m.rf.branch.Value(), b.forms())
	}
	press(m, "esc")
	if m.screen != screenPipelines {
		t.Fatal("esc returns to where the form was opened")
	}
}

func TestRunFormRowNavigation(t *testing.T) {
	m := onForm(t, formBackend())
	press(m, "up", "shift+tab")
	if m.rf.cursor != 0 {
		t.Fatal("clamped at the top")
	}
	press(m, "tab", "down", "tab")
	if m.rf.cursor != 3 {
		t.Fatalf("cursor %d", m.rf.cursor)
	}
	toRow(m, rowGo)
	press(m, "down", "tab")
	if m.rf.cursor != rowGo {
		t.Fatal("clamped at the Run row")
	}
	mustContain(t, plain(m), "ctrl+s anywhere")
}

func TestBooleanAndChoiceParametersCycle(t *testing.T) {
	m := onForm(t, formBackend())
	toRow(m, rowSkip)
	for _, k := range []string{" ", "enter", "left", "right", "l", "h"} {
		press(m, k)
	}
	if m.rf.vals["skipTrivy"] != "false" {
		t.Fatalf("six steps over two choices: %q", m.rf.vals["skipTrivy"])
	}
	press(m, " ")
	press(m, "x") // other keys do nothing
	if m.rf.vals["skipTrivy"] != "true" {
		t.Fatal("space toggles")
	}
	mustContain(t, plain(m), "◂ true ▸", "(default: false)")

	toRow(m, rowEnv)
	press(m, "right", "right")
	if m.rf.vals["env"] != "prod" {
		t.Fatalf("%q", m.rf.vals["env"])
	}
	press(m, "right")
	if m.rf.vals["env"] != "dev" {
		t.Fatal("wraps around")
	}
	press(m, "left")
	if m.rf.vals["env"] != "prod" {
		t.Fatal("wraps backwards")
	}
	m.rf.vals["env"] = "unknown" // a value that is not a choice starts from the first one
	press(m, "right")
	if m.rf.vals["env"] != "int" {
		t.Fatalf("%q", m.rf.vals["env"])
	}
}

func TestTextParametersAreEditedInPlaceAndOnlyChangesAreSent(t *testing.T) {
	b := formBackend()
	m := onForm(t, b)
	toRow(m, rowCount)
	press(m, "backspace", "5")
	if m.rf.vals["count"] != "5" {
		t.Fatalf("%q", m.rf.vals["count"])
	}
	m.Update(tea.KeyMsg{Type: tea.KeyLeft}) // moving the text cursor changes nothing
	if got := m.rf.changed(); len(got) != 1 || got["count"] != "5" {
		t.Fatalf("%v", got)
	}
	mustContain(t, plain(m), "(default: 3)")
	toRow(m, rowNote)
	press(m, "!")
	preview(m)
	calls := b.forms()
	if last := calls[len(calls)-1]; last != "master|count=5,note=hi!" {
		t.Fatalf("the preview gets the branch and the changed parameters: %q", last)
	}
	mustContain(t, plain(m), "hi!", "(default: hi)")
}

func TestReadOnlyParametersAreLeftAlone(t *testing.T) {
	m := onForm(t, formBackend())
	toRow(m, rowCfg)
	before := m.rf.seq
	press(m, " ", "x", "enter")
	if m.rf.seq != before {
		t.Fatal("object parameters cannot be edited here")
	}
	if len(m.rf.changed()) != 0 {
		t.Fatal("and are never sent")
	}
}

func TestStagesCanBeSkippedButOneMustRun(t *testing.T) {
	m := onForm(t, formBackend())
	toRow(m, rowProd)
	press(m, " ")
	mustContain(t, plain(m), "[ ] Prod")
	toRow(m, rowDev)
	press(m, "enter")
	if len(m.rf.skipped()) != 2 {
		t.Fatalf("%v", m.rf.skipped())
	}
	toRow(m, rowBuild)
	press(m, " ")
	mustContain(t, m.notice, "at least one stage has to run")
	if got := strings.Join(m.rf.skipped(), ","); got != "Dev,Prod" {
		t.Fatalf("%s", got)
	}
	press(m, "x") // other keys do nothing
	toRow(m, rowProd)
	press(m, " ")
	if got := strings.Join(m.rf.skipped(), ","); got != "Dev" {
		t.Fatalf("re-checking a stage: %s", got)
	}
}

func TestChangingTheBranchPreviewsAgainAndKeepsWhatStillExists(t *testing.T) {
	b := formBackend()
	m := onForm(t, b)
	toRow(m, rowEnv)
	press(m, "right") // env = int
	toRow(m, rowNote)
	press(m, "!") // note = hi!
	toRow(m, rowProd)
	press(m, " ") // skip Prod
	toRow(m, rowDev)
	press(m, " ") // skip Dev
	toRow(m, 0)
	for range "master" {
		press(m, "backspace")
	}
	for _, r := range "release" {
		m.Update(keyMsg(string(r)))
	}
	preview(m)
	if last := b.forms()[len(b.forms())-1]; last != "release|env=int,note=hi!" {
		t.Fatalf("%q", last)
	}
	f := m.rf
	if len(f.form.Params) != 4 || f.form.Params[3].Name != "extra" {
		t.Fatalf("%+v", f.form.Params)
	}
	if f.vals["env"] != "int" || f.vals["extra"] != "e" {
		t.Fatalf("kept values: %v", f.vals)
	}
	if _, ok := f.vals["note"]; ok {
		t.Fatal("a parameter that is gone is dropped")
	}
	if got := strings.Join(f.skipped(), ","); got != "Dev" {
		t.Fatalf("a skipped stage that is gone is dropped; the others stay: %s", got)
	}
	if len(f.inputs) != 4 {
		t.Fatalf("%d inputs", len(f.inputs))
	}
}

func TestOnlyTheNewestPreviewCounts(t *testing.T) {
	b := formBackend()
	m := onForm(t, b)
	toRow(m, rowSkip)
	m.Update(keyMsg(" ")) // the timers are not run here: the previews stay due
	old := m.rf.seq
	m.Update(keyMsg(" "))
	if _, c := m.Update(formTickMsg{seq: old}); c != nil {
		t.Fatal("an old timer is ignored")
	}
	if !m.rf.loading {
		t.Fatal("a preview is due")
	}
	m.Update(formMsg{seq: old, pipeID: 2, form: ado.RunForm{Params: nil}})
	if len(m.rf.form.Params) != 5 || !m.rf.loading {
		t.Fatal("an old answer is ignored and the spinner stays")
	}
	m.Update(formMsg{seq: m.rf.seq, pipeID: 99, form: ado.RunForm{}})
	if len(m.rf.form.Params) != 5 {
		t.Fatal("another pipeline's answer is ignored")
	}
	mustContain(t, plain(m), "loading")
}

func TestPreviewFailures(t *testing.T) {
	b := formBackend()
	good := b.formFn
	b.formFn = func(string, map[string]string) (ado.RunForm, error) {
		return ado.RunForm{}, errors.New("YAML broken\nline 2")
	}
	m := onPipelines(t, b)
	press(m, "n")
	if m.rf.form != nil || m.rf.err == nil {
		t.Fatal("the first preview failed")
	}
	v := plain(m)
	mustContain(t, v, "preview failed: YAML broken", "could not load the parameters and stages · ctrl+r retries")
	if strings.Contains(v, "loading") {
		t.Fatal("a failed first preview is not loading any more")
	}
	if strings.Contains(v, "line 2") {
		t.Fatal("one line only")
	}
	press(m, "ctrl+s")
	mustContain(t, m.notice, "still loading")
	if m.confirm != nil {
		t.Fatal("cannot run without a preview")
	}
	b.formFn = good
	press(m, "ctrl+r")
	if m.rf.form == nil || m.rf.err != nil {
		t.Fatal("ctrl+r tries again")
	}

	// a failure after a good preview keeps the form
	b.formFn = func(string, map[string]string) (ado.RunForm, error) { return ado.RunForm{}, errors.New("later") }
	toRow(m, rowSkip)
	press(m, " ")
	preview(m)
	if m.rf.form == nil || m.rf.err == nil {
		t.Fatal("the old form stays")
	}
	mustContain(t, plain(m), "preview failed")
	assertFramed(t, m, "failed")
}

func TestBranchSuggestions(t *testing.T) {
	b := formBackend()
	m := onForm(t, b)
	for range "master" {
		press(m, "backspace")
	}
	for _, r := range "feat" {
		m.Update(keyMsg(string(r)))
	}
	if got := strings.Join(m.rf.hints(), ","); got != "feature/a,feature/b,feature/c,feature/d,feature/e" {
		t.Fatalf("prefix matches first, at most five: %s", got)
	}
	mustContain(t, plain(m), "feature/a", "feature/e")
	m.rf.branch.SetValue("feature")
	m.rf.branches = append(m.rf.branches, "Feature/zzz")
	if got := m.rf.hints(); got[len(got)-1] == "" || len(got) != 5 {
		t.Fatalf("%v", got)
	}
	m.rf.branches = m.rf.branches[:len(m.rf.branches)-1]
	m.rf.branch.SetValue("feature-")
	if got := strings.Join(m.rf.hints(), ","); got != "hotfix/feature-z" {
		t.Fatalf("substring matches follow: %s", got)
	}
	m.rf.branch.SetValue("master")
	if len(m.rf.hints()) != 0 {
		t.Fatal("an exact match needs no hint")
	}
	m.rf.branch.SetValue("feat")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	if m.rf.hint != 2 {
		t.Fatalf("hint %d", m.rf.hint)
	}
	for i := 0; i < 10; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	}
	if m.rf.hint != 4 {
		t.Fatal("clamped at the last hint")
	}
	for i := 0; i < 10; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	}
	if m.rf.hint != 0 {
		t.Fatal("clamped at the first hint")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	press(m, "enter")
	if m.rf.branch.Value() != "feature/b" || m.rf.cursor != 1 {
		t.Fatalf("enter takes the highlighted branch and moves on: %q row %d", m.rf.branch.Value(), m.rf.cursor)
	}
	if last := b.forms()[len(b.forms())-1]; !strings.HasPrefix(last, "feature/b|") {
		t.Fatalf("the new branch is previewed: %q", last)
	}
}

func TestEnterOnTheBranchWithoutSuggestionsJustMovesOn(t *testing.T) {
	m := onForm(t, formBackend())
	seq := m.rf.seq
	press(m, "enter")
	if m.rf.cursor != 1 || m.rf.seq != seq {
		t.Fatal("no change, no preview")
	}
	b := formBackend()
	b.branchErr = errors.New("no refs")
	m = onForm2(t, b)
	if len(m.rf.branches) != 0 {
		t.Fatal("suggestions are optional: the error is swallowed")
	}
}

func onForm2(t *testing.T, b *fakeBackend) *Model {
	t.Helper()
	m := onPipelines(t, b)
	press(m, "n")
	return m
}

func TestBranchesOfAnotherFormAreIgnored(t *testing.T) {
	m := onForm(t, formBackend())
	m.Update(branchesMsg{pipeID: 99, names: []string{"zzz"}})
	if len(m.rf.branches) == 1 {
		t.Fatal("ignored")
	}
	m.rf = nil
	m.Update(branchesMsg{pipeID: 2, names: []string{"x"}})
	m.Update(formTickMsg{seq: 1})
	m.Update(formMsg{seq: 1, pipeID: 2})
}

func TestStartingARunAsksFirstAndThenOpensTheBuild(t *testing.T) {
	b := formBackend()
	b.runsOf[2] = []ado.Run{runAt(20, "r", "inProgress", "", "refs/heads/master", time.Minute)}
	m := onForm(t, b)
	press(m, "ctrl+s")
	mustContain(t, m.confirmText(), "Run beta-web on master?  y confirm")
	press(m, "n")
	if len(b.queuedRuns()) != 0 || m.notice != "cancelled" {
		t.Fatal("nothing is started before y")
	}

	toRow(m, rowEnv)
	press(m, "right", "right") // prod
	toRow(m, rowCount)
	press(m, "backspace", "9")
	toRow(m, rowProd)
	press(m, " ")
	toRow(m, rowGo)
	press(m, "x") // ignored on the Run row
	press(m, "enter")
	mustContain(t, m.confirmText(), "Run beta-web on master (2 parameter(s) changed, skipping Prod)?")
	mustContain(t, plain(m), "y confirm")
	press(m, "y")
	if got := b.queuedRuns(); len(got) != 1 || got[0] != "2|master|count=9,env=prod|Prod" {
		t.Fatalf("%v", got)
	}
	if m.screen != screenBuild || m.bs.id != 7 || m.bs.back != screenRuns || m.runs == nil || m.runs.pipe.ID != 2 {
		t.Fatalf("screen %v", m.screen)
	}
	mustContain(t, m.notice, "started run 20261221.5 of beta-web")
	press(m, "esc")
	if m.screen != screenRuns {
		t.Fatal("back to the runs of the pipeline")
	}
}

func TestStartingARunUsesTheDefaultBranchWhenTheInputIsEmptyAndSkipsNothing(t *testing.T) {
	b := formBackend()
	m := onForm(t, b)
	for range "master" {
		press(m, "backspace")
	}
	press(m, "ctrl+s", "y")
	if got := b.queuedRuns(); len(got) != 1 || got[0] != "2|master||" {
		t.Fatalf("%v", got)
	}
}

func TestStartingARunFailureKeepsTheForm(t *testing.T) {
	b := formBackend()
	b.queueErr = errors.New("denied\nmore")
	m := onForm(t, b)
	toRow(m, rowNote)
	press(m, "!")
	press(m, "ctrl+s", "y")
	mustContain(t, m.notice, "starting beta-web failed: denied")
	if m.screen != screenRunForm || m.rf.vals["note"] != "hi!" {
		t.Fatalf("screen %v", m.screen)
	}
}

func TestNumbersAreCheckedBeforeAsking(t *testing.T) {
	m := onForm(t, formBackend())
	toRow(m, rowCount)
	press(m, "backspace", "x")
	press(m, "ctrl+s")
	mustContain(t, m.notice, "parameter count has to be a number")
	if m.confirm != nil {
		t.Fatal("no confirmation for an invalid value")
	}
	press(m, "backspace", "2", ".", "5")
	press(m, "ctrl+s")
	if m.confirm == nil {
		t.Fatal("2.5 is a number")
	}
}

func TestAskingIsIgnoredWhileAnotherActionRuns(t *testing.T) {
	m := onForm(t, formBackend())
	m.working = "busy…"
	press(m, "ctrl+s")
	if m.confirm != nil {
		t.Fatal("busy")
	}
}

func TestRunFormFromTheRunsScreenGoesBackThere(t *testing.T) {
	m := onPipelines(t, formBackend())
	press(m, "enter", "n")
	if m.screen != screenRunForm || m.rf.back != screenRuns {
		t.Fatalf("screen %v", m.screen)
	}
	press(m, "esc")
	if m.screen != screenRuns {
		t.Fatal("esc returns to the runs")
	}
}

func TestRunFormWithoutAPipelineSelectedDoesNothing(t *testing.T) {
	m := onPipelines(t, formBackend())
	press(m, "/", "z", "z", "z", "enter", "n")
	if m.screen != screenPipelines || m.rf != nil {
		t.Fatal("no pipeline, no form")
	}
}

func TestRunFormPlaceholdersAndQuit(t *testing.T) {
	b := formBackend()
	b.formFn = func(string, map[string]string) (ado.RunForm, error) { return ado.RunForm{DefaultBranch: "main"}, nil }
	m := onForm(t, b)
	mustContain(t, plain(m), "(the pipeline declares none)", "(no stages: the pipeline runs as a whole)")
	if _, c := m.Update(keyMsg("ctrl+c")); c == nil {
		t.Fatal("ctrl+c quits")
	}
	press(m, "tab", "tab")
	if m.rf.cursor != 1 {
		t.Fatalf("branch and Run only: %d", m.rf.cursor)
	}
	mustContain(t, plain(m), "▸ [ Run ]")
	press(m, "shift+tab")
	m.rf.branch.SetValue("")
	mustContain(t, plain(m), "default branch")
	press(m, "tab")
	mustContain(t, plain(m), "default branch")
}

func TestRunFormFitsAtSeveralSizes(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 12}, {60, 8}, {30, 6}} {
		m := onForm(t, formBackend())
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for i := 0; i <= rowGo; i++ {
			assertFramed(t, m, "form row")
			if !strings.Contains(plain(m), "▸") {
				t.Fatalf("the cursor row must stay visible at %v, row %d", size, i)
			}
			press(m, "tab")
		}
		press(m, "shift+tab", "shift+tab", "shift+tab", "shift+tab", "shift+tab", "shift+tab", "shift+tab", "shift+tab", "shift+tab")
		m.rf.branch.SetValue("fea")
		assertFramed(t, m, "hints")
		m.rf.err = errors.New(strings.Repeat("x", 300))
		assertFramed(t, m, "error")
	}
}

func TestCornerSaysLoadingUntilPreviewAndBranchesAreIn(t *testing.T) {
	m := onPipelines(t, formBackend())
	m.openRunForm()
	mustContain(t, plain(m), "loading the pipeline's parameters")
	_, c := m.Update(formMsg{seq: m.rf.seq, pipeID: m.rf.pipe.ID, form: baseForm()})
	if c == nil || !m.rf.branchesLoading || m.rf.loading {
		t.Fatal("the branch list is loading after the first preview")
	}
	top := strings.Split(plain(m), "\n")[0]
	mustContain(t, top, "loading")
	m.Update(branchesMsg{pipeID: m.rf.pipe.ID, names: []string{"master"}})
	if top := strings.Split(plain(m), "\n")[0]; strings.Contains(top, "loading") {
		t.Fatalf("nothing is loading any more: %s", top)
	}
}
