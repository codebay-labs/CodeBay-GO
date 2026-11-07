package app

import (
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestProjectSortOrdersTheRail covers the three orders the header offers.
func TestProjectSortOrdersTheRail(t *testing.T) {
	recent := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	build := func() *App {
		state := New()
		state.projectList = []projects.Project{
			{ID: "b", Name: "beta", LastOpenedAt: &recent},
			{ID: "a", Name: "Alpha", LastOpenedAt: &older},
			{ID: "c", Name: "gamma"},
		}
		return state
	}

	state := build()
	state.projectSort = "name"
	state.applyProjectSort()
	if state.projectList[0].ID != "a" || state.projectList[2].ID != "c" {
		t.Fatalf("by name = %v", names(state.projectList))
	}

	state = build()
	state.projectSort = "recent"
	state.applyProjectSort()
	if state.projectList[0].ID != "b" {
		t.Fatalf("by recency = %v", names(state.projectList))
	}

	state = build()
	state.projectSort = "active"
	state.applyProjectSort()
	// No live sessions, so activity falls back to the name.
	if state.projectList[0].ID != "a" {
		t.Fatalf("by activity = %v", names(state.projectList))
	}
}

func names(list []projects.Project) []string {
	out := make([]string, len(list))
	for i, project := range list {
		out[i] = project.ID
	}
	return out
}
