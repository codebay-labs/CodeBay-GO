// Package gitgraph lays out the lane columns of a commit log. Lanes is a pure
// function over hashes, parents and refs: no git, no window, so the layout can
// be checked on a table of commits.
package gitgraph

import "github.com/codebay-labs/codebay-go/internal/gitlog"

// MaxLanes is how many columns a graph may draw. Past it the remaining lanes
// share the last column and are counted in Row.Overflow: a history wide enough
// to need more reads better with "+N" than as a squeezed graph.
const MaxLanes = 16

// EdgeKind is what an edge means.
type EdgeKind int

const (
	// Line is the first parent: a straight line down the node's own lane.
	Line EdgeKind = iota
	// Merge is every other parent, and every lane converging into the node: a
	// curve between two columns.
	Merge
)

// Edge is one bend in a row.
//
// A parent edge leaves the node: FromLane is NodeLane and ToLane is the parent's
// lane. A converging edge comes the other way — another lane was also waiting
// for this commit — so FromLane is that lane and ToLane is NodeLane. A renderer
// draws both as a curve between the two columns; the difference is where the
// line starts, which NodeLane answers.
type Edge struct {
	FromLane int
	ToLane   int
	Kind     EdgeKind
}

// Row is one commit's place in the graph.
type Row struct {
	// NodeLane is the column the commit's dot sits in.
	NodeLane int
	// LaneCount is how many columns the row uses, at most MaxLanes.
	LaneCount int
	// Through are the columns of lanes that cross this row without a commit on
	// them: the vertical lines. A converging lane is also listed here, so its
	// line reaches the node even when the renderer ignores edges.
	Through []int
	// Edges are the bends: parents below the node, and lanes converging on it.
	Edges []Edge
	// ColorKey is the lane's stable color key: the ref that opened the lane,
	// then inherited down the parent chain, so one branch keeps one color.
	ColorKey string
	// Overflow is how many lanes past MaxLanes share the last column; zero when
	// the row fits.
	Overflow int
}

// lane is one column's state: the commit it expects next and the color it keeps.
type lane struct {
	hash  string
	color string
}

// Lanes lays out commits given newest first. Each row is drawn in its own
// columns: the lanes that enter the row, plus the lanes opened for this commit's
// merge parents. A lane with no commit left to point at is dropped at the end of
// the row, so the next row starts compact again.
func Lanes(commits []gitlog.Commit) []Row {
	rows := make([]Row, 0, len(commits))
	var lanes []lane
	for _, commit := range commits {
		node := -1
		for index := range lanes {
			if lanes[index].hash == commit.Hash {
				node = index
				break
			}
		}
		if node < 0 {
			// No lane was waiting for this commit: it is a branch tip the page had
			// not reached yet. It takes the leftmost column, which keeps the
			// branches a reader came for on the left.
			lanes = append([]lane{{}}, lanes...)
			node = 0
		}
		if lanes[node].color == "" {
			lanes[node].color = colorKey(commit)
		} else if lanes[node].color == commit.Hash && len(commit.Refs) > 0 {
			// The lane was opened for this commit as a bare hash (a merge parent);
			// now its decorations are known, the ref is the better key.
			lanes[node].color = commit.Refs[0]
		}

		row := Row{NodeLane: node, ColorKey: lanes[node].color}
		for index := range lanes {
			if index != node {
				row.Through = append(row.Through, index)
			}
		}

		// Lanes that were also waiting for this commit converge here: they bend
		// into the node and are dropped when the row is done.
		var dropped []int
		for index := range lanes {
			if index != node && lanes[index].hash == commit.Hash {
				row.Edges = append(row.Edges, Edge{FromLane: index, ToLane: node, Kind: Merge})
				dropped = append(dropped, index)
			}
		}

		if len(commit.Parents) == 0 {
			// A root commit has no history below it in the page: its lane ends here.
			dropped = append(dropped, node)
		} else {
			// The first parent stays in the node's lane: a straight line.
			lanes[node].hash = commit.Parents[0]
			row.Edges = append(row.Edges, Edge{FromLane: node, ToLane: node, Kind: Line})
			seen := map[string]bool{commit.Parents[0]: true}
			for _, parent := range commit.Parents[1:] {
				if seen[parent] {
					continue
				}
				seen[parent] = true
				target := laneFor(lanes, parent, node)
				if target < 0 {
					lanes = append(lanes, lane{hash: parent, color: parent})
					target = len(lanes) - 1
				}
				row.Edges = append(row.Edges, Edge{FromLane: node, ToLane: target, Kind: Merge})
			}
		}

		row.LaneCount = min(len(lanes), MaxLanes)
		row.Overflow = len(lanes) - row.LaneCount
		fold(&row)
		rows = append(rows, row)

		lanes = compact(lanes, dropped)
	}
	return rows
}

// laneFor is the index of the lane waiting for hash, skipping the node's own
// lane: the first parent just moved in there.
func laneFor(lanes []lane, hash string, node int) int {
	for index := range lanes {
		if index != node && lanes[index].hash == hash {
			return index
		}
	}
	return -1
}

// fold squeezes the columns behind MaxLanes onto the last one. The lane state
// keeps its full width, so the bookkeeping stays correct; only what the row
// reports is folded.
func fold(row *Row) {
	row.NodeLane = clampLane(row.NodeLane)
	for index := range row.Through {
		row.Through[index] = clampLane(row.Through[index])
	}
	row.Through = unique(row.Through)
	for index := range row.Edges {
		row.Edges[index].FromLane = clampLane(row.Edges[index].FromLane)
		row.Edges[index].ToLane = clampLane(row.Edges[index].ToLane)
	}
}

func clampLane(lane int) int {
	if lane >= MaxLanes {
		return MaxLanes - 1
	}
	return lane
}

// unique drops the duplicates a folded run leaves behind, keeping the order.
func unique(lanes []int) []int {
	if len(lanes) == 0 {
		return lanes
	}
	out := lanes[:1]
	for _, lane := range lanes[1:] {
		if lane != out[len(out)-1] {
			out = append(out, lane)
		}
	}
	return out
}

// compact drops the lanes that ended at this row. Indices right of a dropped
// lane shift left, which is why each row reports its own coordinates.
func compact(lanes []lane, dropped []int) []lane {
	if len(dropped) == 0 {
		return lanes
	}
	gone := make(map[int]bool, len(dropped))
	for _, index := range dropped {
		gone[index] = true
	}
	out := lanes[:0]
	for index, lane := range lanes {
		if gone[index] {
			continue
		}
		out = append(out, lane)
	}
	return out
}

// colorKey is what a new lane is keyed by: its ref when the commit has one, so
// HEAD's branch and every branch tip get their own color, else the hash, which
// is just as stable and just as distinct.
func colorKey(commit gitlog.Commit) string {
	if len(commit.Refs) > 0 {
		return commit.Refs[0]
	}
	return commit.Hash
}
