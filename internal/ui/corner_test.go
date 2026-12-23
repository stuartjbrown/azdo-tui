package ui

import (
	"strings"
	"testing"
)

func topLine(m *Model) string { return strings.Split(plain(m), "\n")[0] }

// Every framed view shows the "loading" spinner in its corner whenever something on it loads, and not otherwise.
func TestEveryViewShowsLoadingInItsCorner(t *testing.T) {
	views := map[string]func() (m *Model, set func(bool)){
		"pr list": func() (*Model, func(bool)) {
			m := loaded(t, newBackend(), nil)
			return m, func(on bool) { m.loading = on }
		},
		"detail": func() (*Model, func(bool)) {
			m := toDetail(t, newBackend(), 0)
			return m, func(on bool) { m.detailsBusy[m.detailID] = on }
		},
		"build first load": func() (*Model, func(bool)) {
			m := toBuild(t, newBackend())
			return m, func(on bool) { m.bs.loading = on; m.bs.info = nil }
		},
		"build reload": func() (*Model, func(bool)) {
			m := toBuild(t, newBackend())
			return m, func(on bool) { m.bs.loading = on }
		},
		"log": func() (*Model, func(bool)) {
			m := toBuild(t, newBackend())
			press(m, "enter")
			return m, func(on bool) { m.bs.logLoading = on }
		},
		"pipelines first load": func() (*Model, func(bool)) {
			m := onPipelines(t, pipelineBackend())
			return m, func(on bool) { m.pl.loading = on; m.pl.loaded = !on }
		},
		"pipelines reload": func() (*Model, func(bool)) {
			m := onPipelines(t, pipelineBackend())
			return m, func(on bool) { m.pl.loading = on }
		},
		"runs": func() (*Model, func(bool)) {
			m := onPipelines(t, pipelineBackend())
			press(m, "down", "enter")
			return m, func(on bool) { m.runs.busy = on }
		},
		"reviewers loading": func() (*Model, func(bool)) {
			m := onReviewers(t, reviewerBackend())
			return m, func(on bool) { m.rv.loading = on }
		},
		"reviewers searching": func() (*Model, func(bool)) {
			m := onReviewers(t, reviewerBackend())
			return m, func(on bool) { m.rv.searching = on }
		},
		"run form preview": func() (*Model, func(bool)) {
			m := onForm(t, formBackend())
			return m, func(on bool) { m.rf.loading = on }
		},
		"run form branches": func() (*Model, func(bool)) {
			m := onForm(t, formBackend())
			return m, func(on bool) { m.rf.branchesLoading = on }
		},
	}
	for name, build := range views {
		t.Run(name, func(t *testing.T) {
			m, set := build()
			set(false)
			if top := topLine(m); strings.Contains(top, "loading") {
				t.Fatalf("idle view must not say loading: %s", top)
			}
			set(true)
			if top := topLine(m); !strings.Contains(top, "loading") {
				t.Fatalf("loading view must say so in its corner: %s", top)
			}
		})
	}
}
