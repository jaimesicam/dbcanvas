package engine

import (
	"math"
	"time"
)

// Review is an item's place in the spaced-repetition queue, scheduled with FSRS
// (version 4.5, default weights) at a 90% target retention.
type Review struct {
	Stability  float64 `json:"stability"`
	Difficulty float64 `json:"difficulty"`
	Due        string  `json:"due"`  // YYYY-MM-DD
	Last       string  `json:"last"` // YYYY-MM-DD
	Reps       int     `json:"reps"`
	Lapses     int     `json:"lapses"`
}

// Grades.
const (
	Again = 1
	Hard  = 2
	Good  = 3
	Easy  = 4
)

const (
	fsrsDecay     = -0.5
	fsrsFactor    = 19.0 / 81.0
	targetRetain  = 0.9
	maxIntervalDy = 365
)

var fsrsW = [17]float64{0.4872, 1.4003, 3.7145, 13.8206, 5.1618, 1.2298, 0.8975, 0.031, 1.6474, 0.1367, 1.0461, 2.1072, 0.0793, 0.3246, 1.587, 0.2272, 2.8755}

func retrievability(elapsedDays, stability float64) float64 {
	if stability <= 0 {
		return 0
	}
	return math.Pow(1+fsrsFactor*elapsedDays/stability, fsrsDecay)
}

func intervalDays(stability float64) int {
	d := stability / fsrsFactor * (math.Pow(targetRetain, 1/fsrsDecay) - 1)
	n := int(math.Round(d))
	if n < 1 {
		n = 1
	}
	if n > maxIntervalDy {
		n = maxIntervalDy
	}
	return n
}

func clampD(d float64) float64 { return math.Min(10, math.Max(1, d)) }

func initDifficulty(g int) float64 { return clampD(fsrsW[4] - float64(g-3)*fsrsW[5]) }

// schedule grades an item reviewed on day and returns its new state. A nil r is a new item.
func schedule(r *Review, g int, day time.Time) *Review {
	today := day.Format("2006-01-02")
	if r == nil || r.Stability <= 0 {
		s := fsrsW[g-1]
		nr := &Review{Stability: s, Difficulty: initDifficulty(g), Last: today, Reps: 1}
		if g == Again {
			nr.Lapses = 1
		}
		nr.Due = day.AddDate(0, 0, intervalDays(s)).Format("2006-01-02")
		if g == Again {
			nr.Due = today
		}
		return nr
	}
	last, err := time.Parse("2006-01-02", r.Last)
	elapsed := 0.0
	if err == nil {
		elapsed = math.Max(0, day.Sub(last).Hours()/24)
	}
	R := retrievability(elapsed, r.Stability)
	D, S := r.Difficulty, r.Stability
	nd := D - fsrsW[6]*float64(g-3)
	nd = clampD(fsrsW[7]*initDifficulty(Easy) + (1-fsrsW[7])*nd)
	var ns float64
	out := *r
	if g == Again {
		ns = fsrsW[11] * math.Pow(D, -fsrsW[12]) * (math.Pow(S+1, fsrsW[13]) - 1) * math.Exp(fsrsW[14]*(1-R))
		ns = math.Min(ns, S)
		out.Lapses++
	} else {
		hard, easy := 1.0, 1.0
		if g == Hard {
			hard = fsrsW[15]
		}
		if g == Easy {
			easy = fsrsW[16]
		}
		ns = S * (math.Exp(fsrsW[8])*(11-D)*math.Pow(S, -fsrsW[9])*(math.Exp(fsrsW[10]*(1-R))-1)*hard*easy + 1)
	}
	if ns < 0.1 {
		ns = 0.1
	}
	out.Stability, out.Difficulty, out.Last = ns, nd, today
	out.Reps++
	if g == Again {
		out.Due = today
	} else {
		out.Due = day.AddDate(0, 0, intervalDays(ns)).Format("2006-01-02")
	}
	return &out
}

func due(r *Review, today string) bool { return r != nil && r.Due != "" && r.Due <= today }
