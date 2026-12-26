package tui

import (
	"fmt"
	"math"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Match the automatic slots of the graphical editor. Only explicitly moved
// nodes get coordinates in the declaration, never a side effect of rendering.
func graphPositions(w workflow.WorkflowV1) []workflow.Layout {
	points := make([]workflow.Layout, len(w.Nodes))
	var placed []workflow.Layout
	var order []int
	for i, n := range w.Nodes {
		if n.Layout != nil {
			points[i] = *n.Layout
			placed = append(placed, *n.Layout)
		} else if n.Kind == workflow.Star {
			order = append(order, i)
		}
	}
	for i, n := range w.Nodes {
		if n.Layout == nil && n.Kind != workflow.Star {
			order = append(order, i)
		}
	}
	columns := max(2, int(math.Ceil(math.Sqrt(float64(len(w.Nodes))))))
	slot := 0
	for _, i := range order {
	candidate:
		for {
			row, col := slot/columns, slot%columns
			slot++
			if row%2 == 1 {
				col = columns - 1 - col
			}
			point := workflow.Layout{X: col * 256, Y: row * 164}
			for _, v := range placed {
				dx, dy := v.X-point.X, v.Y-point.Y
				if dx > -148 && dx < 148 && dy > -88 && dy < 88 {
					continue candidate
				}
			}
			points[i] = point
			placed = append(placed, point)
			break
		}
	}
	return points
}

func (p *starGraph) moveNode(key string) {
	if !p.nodeSelected() {
		return
	}
	pos := graphPositions(p.graph)[p.cursor]
	switch key {
	case "alt+left":
		pos.X -= 8
	case "alt+right":
		pos.X += 8
	case "alt+up":
		pos.Y -= 8
	case "alt+down":
		pos.Y += 8
	}
	w := cloneStarGraph(p.graph)
	w.Nodes[p.cursor].Layout = &pos
	p.apply(w, p.cursor)
}

// Only draw incident connections. The complete set, including overlapping
// parallel edges, remains selectable in the adjacent text list.
func (p *starGraph) diagram(width, height int) []string {
	if len(p.graph.Nodes) < 2 || width < 46 || height < 7 {
		return nil
	}
	points := graphPositions(p.graph)
	left, right, top, bottom := points[0].X, points[0].X, points[0].Y, points[0].Y
	for _, pt := range points {
		left, right = min(left, pt.X), max(right, pt.X)
		top, bottom = min(top, pt.Y), max(bottom, pt.Y)
	}
	grid := make([][]byte, height-2)
	for i := range grid {
		grid[i] = []byte(strings.Repeat(" ", width))
	}
	for i, pt := range points {
		x := 3 + (pt.X-left)*(width-7)/max(1, right-left)
		y := (pt.Y - top) * (len(grid) - 1) / max(1, bottom-top)
		for _, prev := range points[:i] {
			if prev.Y == y && prev.X-x < 7 && x-prev.X < 7 {
				return nil
			}
		}
		points[i] = workflow.Layout{X: x, Y: y}
	}
	for i, e := range p.graph.Edges {
		from, to := graphNodeIndex(p.graph, e.From), graphNodeIndex(p.graph, e.To)
		if from < 0 || to < 0 || from == to || p.cursor != from && p.cursor != to && p.cursor != len(points)+i {
			continue
		}
		a, b := points[from], points[to]
		for x := min(a.X, b.X); x <= max(a.X, b.X); x++ {
			grid[a.Y][x] = '-'
		}
		for y := min(a.Y, b.Y); y <= max(a.Y, b.Y); y++ {
			grid[y][b.X] = '|'
		}
		grid[a.Y][b.X] = '+'
		switch {
		case b.Y > a.Y:
			grid[b.Y-1][b.X] = 'v'
		case b.Y < a.Y:
			grid[b.Y+1][b.X] = '^'
		case b.X > a.X:
			grid[b.Y][b.X-3] = '>'
		default:
			grid[b.Y][b.X+3] = '<'
		}
	}
	for i, pt := range points {
		symbol := map[workflow.Kind]string{workflow.Star: "S", workflow.Planet: "P", workflow.HumanGate: "G"}[p.graph.Nodes[i].Kind]
		label := fmt.Sprintf("[%s%02d]", symbol, i+1)
		if i == p.cursor {
			label = "{" + label[1:4] + "}"
		}
		copy(grid[pt.Y][pt.X-2:], label)
	}
	out := []string{"布局 · S 恒星  P 行星  G 人工门"}
	for _, line := range grid {
		out = append(out, string(line))
	}
	return append(out, "Alt + 方向键移动 · E 修改坐标")
}
