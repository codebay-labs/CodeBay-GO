package protocol

import "time"

// GitCommit is one commit in a log or history list.
type GitCommit struct {
	Hash           string
	Parents        []string
	AuthorName     string
	AuthorEmail    string
	AuthoredAt     time.Time
	CommitterName  string
	CommitterEmail string
	CommittedAt    time.Time
	Subject        string
	Body           string
	// Refs are the decoration names git printed for this commit (branches, tags,
	// HEAD) with the "refs/heads/" and similar prefixes already stripped.
	Refs []string
}

// GitLogOptions narrows a log read. The zero value reads the default page of
// HEAD's history.
type GitLogOptions struct {
	// Revision is a git revision, range or option like "--all"; empty reads HEAD.
	Revision string
	// Limit caps the number of commits returned; zero uses the package default.
	Limit int
	// Skip is how many commits to skip before collecting results.
	Skip int
	// Paths restricts history to commits touching these paths.
	Paths []string
	// Author filters by author name or email.
	Author string
	// Grep filters by commit message text.
	Grep string
	// Since and Until bound the commit date.
	Since time.Time
	Until time.Time
	// NoMerges hides merge commits.
	NoMerges bool
	// Regex treats Grep as an extended regular expression.
	Regex bool
	// IgnoreCase makes Author and Grep case-insensitive.
	IgnoreCase bool
	// Topo orders commits topologically instead of by date.
	Topo bool
}

// GitLogPage is one page of log commits.
type GitLogPage struct {
	Commits []GitCommit
	// HasMore reports that at least one older commit exists beyond this page.
	HasMore bool
	// Truncated reports that the command output hit the read limit.
	Truncated bool
}

// GitGraphMaxLanes is how many columns a graph may draw. Past it the remaining
// lanes share the last column and are counted in GitGraphRow.Overflow: a
// history wide enough to need more reads better with "+N" than as a squeezed
// graph.
const GitGraphMaxLanes = 16

// GitGraphEdgeKind is what a graph edge means.
type GitGraphEdgeKind int

const (
	// GitGraphEdgeLine is the first parent: a straight line down the node's own
	// lane.
	GitGraphEdgeLine GitGraphEdgeKind = iota
	// GitGraphEdgeMerge is every other parent, and every lane converging into
	// the node: a curve between two columns.
	GitGraphEdgeMerge
)

// GitGraphEdge is one bend in a row.
//
// A parent edge leaves the node: FromLane is NodeLane and ToLane is the parent's
// lane. A converging edge comes the other way — another lane was also waiting
// for this commit — so FromLane is that lane and ToLane is NodeLane. A renderer
// draws both as a curve between the two columns; the difference is where the
// line starts, which NodeLane answers.
type GitGraphEdge struct {
	FromLane int
	ToLane   int
	Kind     GitGraphEdgeKind
}

// GitGraphRow is one commit's place in the graph.
type GitGraphRow struct {
	// NodeLane is the column the commit's dot sits in.
	NodeLane int
	// LaneCount is how many columns the row uses, at most GitGraphMaxLanes.
	LaneCount int
	// Through are the columns of lanes that cross this row without a commit on
	// them: the vertical lines. A converging lane is also listed here, so its
	// line reaches the node even when the renderer ignores edges.
	Through []int
	// Edges are the bends: parents below the node, and lanes converging on it.
	Edges []GitGraphEdge
	// ColorKey is the lane's stable color key: the ref that opened the lane,
	// then inherited down the parent chain, so one branch keeps one color.
	ColorKey string
	// Overflow is how many lanes past GitGraphMaxLanes share the last column;
	// zero when the row fits.
	Overflow int
}

// lane is one column's state: the commit it expects next and the color it keeps.
type lane struct {
	hash  string
	color string
}

// GitLanes lays out commits given newest first. Each row is drawn in its own
// columns: the lanes that enter the row, plus the lanes opened for this commit's
// merge parents. A lane with no commit left to point at is dropped at the end of
// the row, so the next row starts compact again.
func GitLanes(commits []GitCommit) []GitGraphRow {
	rows := make([]GitGraphRow, 0, len(commits))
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
			lanes[node].color = graphColorKey(commit)
		} else if lanes[node].color == commit.Hash && len(commit.Refs) > 0 {
			// The lane was opened for this commit as a bare hash (a merge parent);
			// now its decorations are known, the ref is the better key.
			lanes[node].color = commit.Refs[0]
		}

		row := GitGraphRow{NodeLane: node, ColorKey: lanes[node].color}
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
				row.Edges = append(row.Edges, GitGraphEdge{FromLane: index, ToLane: node, Kind: GitGraphEdgeMerge})
				dropped = append(dropped, index)
			}
		}

		if len(commit.Parents) == 0 {
			// A root commit has no history below it in the page: its lane ends here.
			dropped = append(dropped, node)
		} else {
			// The first parent stays in the node's lane: a straight line.
			lanes[node].hash = commit.Parents[0]
			row.Edges = append(row.Edges, GitGraphEdge{FromLane: node, ToLane: node, Kind: GitGraphEdgeLine})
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
				row.Edges = append(row.Edges, GitGraphEdge{FromLane: node, ToLane: target, Kind: GitGraphEdgeMerge})
			}
		}

		row.LaneCount = min(len(lanes), GitGraphMaxLanes)
		row.Overflow = len(lanes) - row.LaneCount
		foldGraphRow(&row)
		rows = append(rows, row)

		lanes = compactLanes(lanes, dropped)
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

// foldGraphRow squeezes the columns behind GitGraphMaxLanes onto the last one.
// The lane state keeps its full width, so the bookkeeping stays correct; only
// what the row reports is folded.
func foldGraphRow(row *GitGraphRow) {
	row.NodeLane = clampLane(row.NodeLane)
	for index := range row.Through {
		row.Through[index] = clampLane(row.Through[index])
	}
	row.Through = uniqueLanes(row.Through)
	for index := range row.Edges {
		row.Edges[index].FromLane = clampLane(row.Edges[index].FromLane)
		row.Edges[index].ToLane = clampLane(row.Edges[index].ToLane)
	}
}

func clampLane(lane int) int {
	if lane >= GitGraphMaxLanes {
		return GitGraphMaxLanes - 1
	}
	return lane
}

// uniqueLanes drops the duplicates a folded run leaves behind, keeping the
// order.
func uniqueLanes(lanes []int) []int {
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

// compactLanes drops the lanes that ended at this row. Indices right of a
// dropped lane shift left, which is why each row reports its own coordinates.
func compactLanes(lanes []lane, dropped []int) []lane {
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

// graphColorKey is what a new lane is keyed by: its ref when the commit has one,
// so HEAD's branch and every branch tip get their own color, else the hash,
// which is just as stable and just as distinct.
func graphColorKey(commit GitCommit) string {
	if len(commit.Refs) > 0 {
		return commit.Refs[0]
	}
	return commit.Hash
}
