package app

import (
	"fmt"
	"slices"
	"strings"
)

const (
	weaveColumn = 180
	weaveRow    = 124
	weaveLeft   = 96
	weaveTop    = 121
)

type weaveNode struct {
	stop     *weaveStop
	row      int
	column   int
	incoming int
	next     []*weaveNode
}

func (n *weaveNode) reaches(target *weaveNode, seen map[*weaveNode]bool) bool {
	if n == target {
		return true
	}
	if seen[n] {
		return false
	}
	seen[n] = true
	for _, next := range n.next {
		if next.reaches(target, seen) {
			return true
		}
	}
	return false
}

func layoutWeave(series []weaveSeries, current int, admin bool, state seriesReader) *weaveMap {
	view := &weaveMap{Height: len(series)*weaveRow + 26}
	byBook := make(map[int]*weaveNode)
	var nodes []*weaveNode
	var transfers [][2]*weaveStop
	for row, entry := range series {
		line := weaveLine{Name: entry.name, URL: weaveURL(seriesPath(entry.id), true), Branch: entry.branch, Color: row}
		var previous *weaveNode
		for _, member := range entry.members {
			id := member.Book.ID
			shared := byBook[id]
			node := shared
			// When two Reading orders reverse the same Books, keep both orders
			// and connect the two visits instead of pinning them to one column.
			if node == nil || previous != nil && node.reaches(previous, make(map[*weaveNode]bool)) {
				node = &weaveNode{row: row, stop: weaveStopView(state, entry.id, current, member, admin)}
				nodes = append(nodes, node)
				if shared == nil {
					byBook[id] = node
				} else {
					node.stop.Interchange = true
					transfers = append(transfers, [2]*weaveStop{shared.stop, node.stop})
				}
			}
			if shared != nil {
				shared.stop.Interchange = true
			}
			if previous != nil {
				previous.next = append(previous.next, node)
				node.incoming++
			}
			line.Stops = append(line.Stops, weaveVisit{node.stop, weavePosition(member)})
			previous = node
		}
		view.Lines = append(view.Lines, line)
	}

	// Solve the left-to-right ordering constraints and reuse empty columns on
	// different rows. Each edge advances at least one column.
	var ready []*weaveNode
	for _, node := range nodes {
		if node.incoming == 0 {
			ready = append(ready, node)
		}
	}
	order := make([]*weaveNode, 0, len(nodes))
	for len(ready) > 0 {
		node := ready[0]
		ready = ready[1:]
		order = append(order, node)
		for _, next := range node.next {
			next.column = max(next.column, node.column+1)
			next.incoming--
			if next.incoming == 0 {
				ready = append(ready, next)
			}
		}
	}
	// Bring the preceding stops on other lines closer to their interchange.
	for _, node := range slices.Backward(order) {
		if node.row != 0 && !node.stop.Interchange && len(node.next) == 1 {
			node.column = node.next[0].column - 1
		}
	}
	for _, node := range nodes {
		node.stop.X = weaveLeft + node.column*weaveColumn
		node.stop.Y = weaveTop + node.row*weaveRow
		view.Width = max(view.Width, node.stop.X+weaveLeft)
		view.Stops = append(view.Stops, node.stop)
	}
	for _, pair := range transfers {
		view.Transfers = append(view.Transfers, fmt.Sprintf("M%d %d L%d %d", pair[0].X, pair[0].Y, pair[1].X, pair[1].Y))
	}
	for row, line := range view.Lines {
		view.Lines[row].Path = weaveLinePath(weaveTop+row*weaveRow, line.Stops)
	}
	return view
}

func weaveLinePath(rail int, stops []weaveVisit) string {
	var path strings.Builder
	fmt.Fprintf(&path, "M%d %d", stops[0].X-68, rail)
	for _, stop := range stops {
		fmt.Fprintf(&path, " H%d C%d %d %d %d %d %d C%d %d %d %d %d %d",
			stop.X-60, stop.X-31, rail, stop.X-28, stop.Y, stop.X, stop.Y,
			stop.X+28, stop.Y, stop.X+31, rail, stop.X+60, rail)
	}
	fmt.Fprintf(&path, " H%d", stops[len(stops)-1].X+68)
	return path.String()
}
