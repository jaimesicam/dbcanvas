package core

import (
	"math"
	"math/bits"
	"sort"
)

// Hist is a latency histogram in microseconds with a fixed relative error: 32
// buckets per power of two above 64 µs (about 3%), exact below. It is the shape
// HdrHistogram uses, kept small: a second of a busy workload fills a few dozen
// buckets, so seconds can be kept, added together and asked for any percentile
// afterwards. Percentiles taken from one second's p99 and averaged are not a
// window's p99, and a window's p99 is what a reader means.
type Hist struct {
	c   map[int]uint64
	n   uint64
	max uint64
}

const (
	histSub  = 32
	histTop  = 2 * histSub // values below this have a bucket each
	histMaxV = uint64(3600) * 1e6
)

func NewHist() *Hist { return &Hist{c: map[int]uint64{}} }

func histIndex(v uint64) int {
	if v < histTop {
		return int(v)
	}
	shift := bits.Len64(v) - 6
	top := v >> uint(shift)
	return histTop + (shift-1)*histSub + int(top-histSub)
}

// histUpper is the largest value that falls in bucket i.
func histUpper(i int) uint64 {
	if i < histTop {
		return uint64(i)
	}
	shift := (i-histTop)/histSub + 1
	top := uint64((i-histTop)%histSub + histSub)
	return (top+1)<<uint(shift) - 1
}

// Record adds one value in microseconds.
func (h *Hist) Record(us uint64) {
	if us > histMaxV {
		us = histMaxV
	}
	h.c[histIndex(us)]++
	h.n++
	if us > h.max {
		h.max = us
	}
}

func (h *Hist) Count() uint64 { return h.n }

// Max is the largest value recorded, exactly.
func (h *Hist) Max() uint64 { return h.max }

// Merge adds o into h.
func (h *Hist) Merge(o *Hist) {
	if o == nil {
		return
	}
	for i, c := range o.c {
		h.c[i] += c
	}
	h.n += o.n
	if o.max > h.max {
		h.max = o.max
	}
}

// Quantile is the value at q (0–1), as the upper edge of its bucket and never
// above the largest value seen.
func (h *Hist) Quantile(q float64) uint64 {
	if h.n == 0 {
		return 0
	}
	if q >= 1 {
		return h.max
	}
	idx := make([]int, 0, len(h.c))
	for i := range h.c {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	// Nearest rank: the smallest value with at least q of the values at or
	// below it.
	want := uint64(math.Ceil(q * float64(h.n)))
	if want < 1 {
		want = 1
	}
	var seen uint64
	for _, i := range idx {
		seen += h.c[i]
		if seen >= want {
			return min(histUpper(i), h.max)
		}
	}
	return h.max
}

// QuantileMs is Quantile in milliseconds.
func (h *Hist) QuantileMs(q float64) float64 { return float64(h.Quantile(q)) / 1000 }

// HistJSON is a histogram's compact form: [bucket, count] pairs.
type HistJSON struct {
	B   [][2]uint64 `json:"b"`
	N   uint64      `json:"n"`
	Max uint64      `json:"max"`
}

func (h *Hist) JSON() HistJSON {
	out := HistJSON{N: h.n, Max: h.max, B: make([][2]uint64, 0, len(h.c))}
	for i, c := range h.c {
		out.B = append(out.B, [2]uint64{uint64(i), c})
	}
	sort.Slice(out.B, func(a, b int) bool { return out.B[a][0] < out.B[b][0] })
	return out
}

func HistFromJSON(j HistJSON) *Hist {
	h := NewHist()
	for _, b := range j.B {
		h.c[int(b[0])] += b[1]
	}
	h.n, h.max = j.N, j.Max
	return h
}

// Buckets returns the counts of values in each of the given ranges of
// milliseconds, for a heat map: edges [e0, e1, …] give len(edges)-1 cells; a value
// above the last edge counts in the last cell.
func (h *Hist) Buckets(edgesMs []float64) []uint64 {
	out := make([]uint64, len(edgesMs)-1)
	if len(out) == 0 {
		return out
	}
	for i, c := range h.c {
		v := float64(histUpper(i)) / 1000
		k := sort.SearchFloat64s(edgesMs[1:], v)
		if k >= len(out) {
			k = len(out) - 1
		}
		out[k] += c
	}
	return out
}
