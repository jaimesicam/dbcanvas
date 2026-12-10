package main

import (
	"math/rand"
	"testing"
)

func TestTreeParents(t *testing.T) {
	check := func(n, roots, depth, fan int) (int, int, int) {
		p := treeParents(n, roots, depth, fan, rand.New(rand.NewSource(4)))
		lvl := make([]int, n)
		kids := make([]int, n)
		nroots, deepest, widest := 0, 0, 0
		for i, x := range p {
			if x == -1 {
				nroots++
				continue
			}
			if x >= i {
				t.Fatalf("row %d points at a later row %d", i, x)
			}
			lvl[i] = lvl[x] + 1
			kids[x]++
			deepest = max(deepest, lvl[i])
			widest = max(widest, kids[x])
		}
		return nroots, deepest + 1, widest
	}
	// Four levels, at most five children: holds, and more roots appear when the levels fill.
	roots, levels, widest := check(5000, 3, 4, 5)
	if levels > 4 || widest > 5 {
		t.Fatalf("levels %d, widest %d", levels, widest)
	}
	if roots <= 3 {
		t.Fatalf("3 roots × (1+5+25+125) is 468 rows: 5000 needs more roots, got %d", roots)
	}
	// No limits: one tree from the roots asked for, deep.
	roots, levels, _ = check(5000, 10, 0, 0)
	if roots != 10 || levels < 5 {
		t.Fatalf("unlimited: roots %d, levels %d", roots, levels)
	}
	// Two levels: every row is a root or a root's child.
	if _, levels, _ = check(1000, 50, 2, 0); levels != 2 {
		t.Fatalf("two levels gave %d", levels)
	}
}
