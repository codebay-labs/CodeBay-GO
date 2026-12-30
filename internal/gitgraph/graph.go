// Package gitgraph lays out the lane columns of a commit log. Lanes is a pure
// function over hashes, parents and refs: no git, no window, so the layout can
// be checked on a table of commits.
//
// The data types and the layout algorithm live in internal/protocol so clients
// can consume graph rows without importing this package.
package gitgraph

import (
	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// MaxLanes is how many columns a graph may draw. Past it the remaining lanes
// share the last column and are counted in Row.Overflow: a history wide enough
// to need more reads better with "+N" than as a squeezed graph.
const MaxLanes = protocol.GitGraphMaxLanes

// EdgeKind is what an edge means.
type EdgeKind = protocol.GitGraphEdgeKind

const (
	// Line is the first parent: a straight line down the node's own lane.
	Line = protocol.GitGraphEdgeLine
	// Merge is every other parent, and every lane converging into the node: a
	// curve between two columns.
	Merge = protocol.GitGraphEdgeMerge
)

// Edge is one bend in a row.
type Edge = protocol.GitGraphEdge

// Row is one commit's place in the graph.
type Row = protocol.GitGraphRow

// Lanes lays out commits given newest first. Each row is drawn in its own
// columns: the lanes that enter the row, plus the lanes opened for this commit's
// merge parents. A lane with no commit left to point at is dropped at the end of
// the row, so the next row starts compact again.
func Lanes(commits []gitlog.Commit) []Row {
	return protocol.GitLanes(commits)
}
