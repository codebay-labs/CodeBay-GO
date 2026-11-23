package gitgraph

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
)

// commit is a commit under test; the layout only reads hashes, parents and refs.
func commit(hash string, parents ...string) gitlog.Commit {
	return gitlog.Commit{Hash: hash, Parents: parents}
}

func hasEdge(row Row, want Edge) bool {
	for _, edge := range row.Edges {
		if edge == want {
			return true
		}
	}
	return false
}

func containsLane(lanes []int, lane int) bool {
	for _, have := range lanes {
		if have == lane {
			return true
		}
	}
	return false
}

func TestLanesEmpty(t *testing.T) {
	if rows := Lanes(nil); len(rows) != 0 {
		t.Errorf("rows = %d, want none", len(rows))
	}
}

func TestLanesLinearHistory(t *testing.T) {
	rows := Lanes([]gitlog.Commit{
		commit("a", "b"),
		commit("b", "c"),
		commit("c"),
	})
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	for index, row := range rows {
		if row.NodeLane != 0 || row.LaneCount != 1 || row.Overflow != 0 {
			t.Errorf("row %d = %+v, want one lane", index, row)
		}
		if len(row.Through) != 0 {
			t.Errorf("row %d through = %v, want none", index, row.Through)
		}
		if row.ColorKey != "a" {
			t.Errorf("row %d color = %q, want %q", index, row.ColorKey, "a")
		}
	}
	if len(rows[0].Edges) != 1 || rows[0].Edges[0] != (Edge{FromLane: 0, ToLane: 0, Kind: Line}) {
		t.Errorf("row 0 edges = %+v, want a straight line", rows[0].Edges)
	}
	if len(rows[1].Edges) != 1 || rows[1].Edges[0] != (Edge{FromLane: 0, ToLane: 0, Kind: Line}) {
		t.Errorf("row 1 edges = %+v, want a straight line", rows[1].Edges)
	}
	if len(rows[2].Edges) != 0 {
		t.Errorf("root edges = %+v, want none", rows[2].Edges)
	}
}

func TestLanesTwoTipsShareParent(t *testing.T) {
	rows := Lanes([]gitlog.Commit{
		commit("tipA", "base"),
		commit("tipB", "base"),
		commit("base"),
	})
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if rows[0].NodeLane != 0 || rows[0].LaneCount != 1 || rows[0].ColorKey != "tipA" {
		t.Errorf("tipA row = %+v", rows[0])
	}
	if rows[1].NodeLane != 0 || rows[1].LaneCount != 2 || rows[1].ColorKey != "tipB" {
		t.Errorf("tipB row = %+v", rows[1])
	}
	if !containsLane(rows[1].Through, 1) {
		t.Errorf("tipB through = %v, want lane 1", rows[1].Through)
	}
	if !hasEdge(rows[1], Edge{FromLane: 0, ToLane: 0, Kind: Line}) {
		t.Errorf("tipB edges = %+v, want its own first-parent line", rows[1].Edges)
	}
	// Both lanes wait for base; the left one keeps it and the right bends in.
	if rows[2].NodeLane != 0 || rows[2].LaneCount != 2 {
		t.Errorf("base row = %+v", rows[2])
	}
	if !containsLane(rows[2].Through, 1) {
		t.Errorf("base through = %v, want lane 1", rows[2].Through)
	}
	if !hasEdge(rows[2], Edge{FromLane: 1, ToLane: 0, Kind: Merge}) {
		t.Errorf("base edges = %+v, want the right lane to converge", rows[2].Edges)
	}
}

func TestLanesMerge(t *testing.T) {
	rows := Lanes([]gitlog.Commit{
		commit("merge", "x", "y"),
		commit("x", "root"),
		commit("y", "root"),
		commit("root"),
	})
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}
	merge := rows[0]
	if merge.NodeLane != 0 || merge.LaneCount != 2 {
		t.Errorf("merge row = %+v", merge)
	}
	if !hasEdge(merge, Edge{FromLane: 0, ToLane: 0, Kind: Line}) ||
		!hasEdge(merge, Edge{FromLane: 0, ToLane: 1, Kind: Merge}) {
		t.Errorf("merge edges = %+v", merge.Edges)
	}
	if rows[1].NodeLane != 0 || !containsLane(rows[1].Through, 1) {
		t.Errorf("first parent row = %+v", rows[1])
	}
	second := rows[2]
	if second.NodeLane != 1 || second.ColorKey != "y" || !containsLane(second.Through, 0) {
		t.Errorf("second parent row = %+v", second)
	}
	if !hasEdge(second, Edge{FromLane: 1, ToLane: 1, Kind: Line}) {
		t.Errorf("second parent edges = %+v, want its own first-parent line", second.Edges)
	}
	root := rows[3]
	if root.NodeLane != 0 || root.ColorKey != "merge" {
		t.Errorf("root row = %+v", root)
	}
	if !hasEdge(root, Edge{FromLane: 1, ToLane: 0, Kind: Merge}) {
		t.Errorf("root edges = %+v, want the second lane to converge", root.Edges)
	}
}

func TestLanesOctopus(t *testing.T) {
	rows := Lanes([]gitlog.Commit{
		commit("octopus", "one", "two", "three"),
		commit("one"),
		commit("two"),
		commit("three"),
	})
	if len(rows) != 4 {
		t.Fatalf("rows = %d, want 4", len(rows))
	}
	octopus := rows[0]
	if octopus.NodeLane != 0 || octopus.LaneCount != 3 {
		t.Errorf("octopus row = %+v", octopus)
	}
	if len(octopus.Edges) != 3 {
		t.Fatalf("octopus edges = %+v, want a line and two merges", octopus.Edges)
	}
	if !hasEdge(octopus, Edge{FromLane: 0, ToLane: 1, Kind: Merge}) ||
		!hasEdge(octopus, Edge{FromLane: 0, ToLane: 2, Kind: Merge}) {
		t.Errorf("octopus edges = %+v", octopus.Edges)
	}
	// Each root closes its lane; the lanes to the right shift left and the next
	// parent is the leftmost lane again.
	laneCounts := []int{rows[1].LaneCount, rows[2].LaneCount, rows[3].LaneCount}
	if laneCounts[0] != 3 || laneCounts[1] != 2 || laneCounts[2] != 1 {
		t.Errorf("lane counts = %v, want 3, 2, 1", laneCounts)
	}
	for index, row := range rows[1:] {
		if row.NodeLane != 0 {
			t.Errorf("row %d node lane = %d, want 0", index+1, row.NodeLane)
		}
	}
}

func TestLanesRootOnly(t *testing.T) {
	rows := Lanes([]gitlog.Commit{commit("only")})
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.NodeLane != 0 || row.LaneCount != 1 || row.ColorKey != "only" || row.Overflow != 0 {
		t.Errorf("row = %+v", row)
	}
	if len(row.Through) != 0 || len(row.Edges) != 0 {
		t.Errorf("row = %+v, want no lines", row)
	}
}

func TestLanesBrokenChain(t *testing.T) {
	// The page was cut: neither parent is in it, so both lanes stay open.
	rows := Lanes([]gitlog.Commit{
		commit("a", "missing-a"),
		commit("c", "missing-c"),
	})
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].NodeLane != 0 || rows[0].LaneCount != 1 {
		t.Errorf("row 0 = %+v", rows[0])
	}
	if rows[1].NodeLane != 0 || rows[1].LaneCount != 2 {
		t.Errorf("row 1 = %+v", rows[1])
	}
	if !containsLane(rows[1].Through, 1) {
		t.Errorf("row 1 through = %v, want the dangling lane", rows[1].Through)
	}
	if !hasEdge(rows[1], Edge{FromLane: 0, ToLane: 0, Kind: Line}) {
		t.Errorf("row 1 edges = %+v", rows[1].Edges)
	}
}

func TestLanesReusesLaneAfterBranchEnds(t *testing.T) {
	rows := Lanes([]gitlog.Commit{
		commit("merge", "a", "b"),
		commit("a"),
		commit("b"),
	})
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if rows[0].LaneCount != 2 {
		t.Errorf("merge lane count = %d, want 2", rows[0].LaneCount)
	}
	// a is a root, so its lane ends; b moves into the freed leftmost column.
	if rows[2].NodeLane != 0 || rows[2].LaneCount != 1 {
		t.Errorf("b row = %+v, want the reused first lane", rows[2])
	}
}

func TestLanesKeepsColorAlongParentChain(t *testing.T) {
	rows := Lanes([]gitlog.Commit{
		{Hash: "a", Parents: []string{"b"}, Refs: []string{"main"}},
		commit("b", "c"),
		commit("c"),
	})
	for index, row := range rows {
		if row.ColorKey != "main" {
			t.Errorf("row %d color = %q, want %q", index, row.ColorKey, "main")
		}
	}
}

func TestLanesUpgradesColorToRef(t *testing.T) {
	rows := Lanes([]gitlog.Commit{
		commit("merge", "x", "y"),
		commit("x"),
		{Hash: "y", Refs: []string{"feature"}},
	})
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	// The lane for y opened as a bare parent hash; once y is drawn and its ref is
	// known, the ref becomes the color that follows the branch further down.
	if rows[2].NodeLane != 0 || rows[2].ColorKey != "feature" {
		t.Errorf("y row = %+v, want the feature color", rows[2])
	}
}

func TestLanesOverflowFoldsToLastColumn(t *testing.T) {
	parents := make([]string, 20)
	commits := make([]gitlog.Commit, 0, 21)
	for index := range parents {
		parents[index] = "parent-" + string(rune('a'+index))
	}
	commits = append(commits, commit("wide", parents...))
	// Every parent keeps its lane open, so the later ones are still deep in the
	// fan when their row comes.
	for index, parent := range parents {
		commits = append(commits, commit(parent, "tail-"+string(rune('a'+index))))
	}

	rows := Lanes(commits)
	if len(rows) != len(commits) {
		t.Fatalf("rows = %d, want %d", len(rows), len(commits))
	}
	wide := rows[0]
	if wide.NodeLane != 0 || wide.LaneCount != MaxLanes || wide.Overflow != len(parents)-MaxLanes {
		t.Errorf("wide row = %+v, want %d lanes and %d folded", wide, MaxLanes, len(parents)-MaxLanes)
	}
	for _, edge := range wide.Edges {
		if edge.FromLane >= MaxLanes || edge.ToLane >= MaxLanes {
			t.Errorf("edge %+v is outside the folded width", edge)
		}
	}
	// The second row crosses every lane the wide commit opened.
	for _, lane := range rows[1].Through {
		if lane < 0 || lane >= MaxLanes {
			t.Errorf("through lane %d is outside the folded width", lane)
		}
	}
	if len(rows[1].Through) != MaxLanes-1 {
		t.Errorf("through = %v, want %d distinct lanes", rows[1].Through, MaxLanes-1)
	}
	// A commit that sits past the fold is drawn in the last column.
	for index := 1; index <= len(parents); index++ {
		row := rows[index]
		if row.NodeLane >= MaxLanes {
			t.Errorf("row %d node lane = %d, want it folded", index, row.NodeLane)
		}
	}
	if rows[len(parents)].NodeLane != MaxLanes-1 {
		t.Errorf("last row node lane = %d, want %d", rows[len(parents)].NodeLane, MaxLanes-1)
	}
}
