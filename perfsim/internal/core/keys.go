package core

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sync/atomic"
)

// WorkloadKeys is the size of the workload's own table, collection or key
// space on every engine: keys run from 1 to WorkloadKeys.
const WorkloadKeys = 100000

// KeySpec says how the workload picks the row each operation touches. The
// distribution changes what is measured as much as the rate does: uniform keys
// over a table that fits in memory touch no page twice in a row, while a
// zipfian workload piles onto a few rows and their pages, which is what lock
// waits, hot pages and replication conflicts need.
type KeySpec struct {
	// Dist is uniform (the default), zipfian, hotset, latest or sequential.
	Dist string `json:"dist,omitempty"`
	// Theta is the zipfian skew (0 < theta < 1 is milder, 0.99 is YCSB's
	// default, above 1 is extreme). Default 0.99.
	Theta float64 `json:"theta,omitempty"`
	// HotKeysPct of the keys receive HotOpsPct of the operations (hotset).
	// Defaults 1% and 90%.
	HotKeysPct float64 `json:"hotKeysPct,omitempty"`
	HotOpsPct  float64 `json:"hotOpsPct,omitempty"`
}

// KeyGen picks keys in [1, n]. It is safe for concurrent use as long as each
// goroutine passes its own *rand.Rand.
type KeyGen interface {
	Next(r *rand.Rand) int
	Describe() string
}

func NewKeyGen(s KeySpec, n int) (KeyGen, error) {
	switch s.Dist {
	case "", "uniform":
		return uniformKeys{n}, nil
	case "zipfian":
		th := s.Theta
		if th == 0 {
			th = 0.99
		}
		if th <= 0 || th >= 3 {
			return nil, fmt.Errorf("zipfian theta must be between 0 and 3, not %v", th)
		}
		return newZipf(n, th, true), nil
	case "hotset":
		k, o := s.HotKeysPct, s.HotOpsPct
		if k == 0 {
			k = 1
		}
		if o == 0 {
			o = 90
		}
		if k <= 0 || k >= 100 || o <= 0 || o > 100 {
			return nil, fmt.Errorf("hotset needs 0 < hotKeysPct < 100 and 0 < hotOpsPct ≤ 100")
		}
		hot := max(1, int(float64(n)*k/100))
		return hotKeys{n: n, hot: hot, ops: o / 100}, nil
	case "latest":
		th := s.Theta
		if th == 0 {
			th = 0.99
		}
		return &latestKeys{z: newZipf(n, th, false), n: n}, nil
	case "sequential":
		return &seqKeys{n: n}, nil
	}
	return nil, fmt.Errorf("unknown key distribution %q (uniform, zipfian, hotset, latest, sequential)", s.Dist)
}

type uniformKeys struct{ n int }

func (u uniformKeys) Next(r *rand.Rand) int { return 1 + r.IntN(u.n) }
func (u uniformKeys) Describe() string      { return "uniform" }

// zipf is YCSB's zipfian generator (Gray et al., "Quickly generating
// billion-record synthetic databases"). Scrambled, the popular keys are spread
// over the key space rather than being the first ones, as YCSB's
// ScrambledZipfian does; unscrambled, key 1 is the most popular.
type zipf struct {
	n                        int
	theta, alpha, zetan, eta float64
	zeta2                    float64
	scramble                 bool
}

func zeta(n int, theta float64) float64 {
	s := 0.0
	for i := 1; i <= n; i++ {
		s += 1 / math.Pow(float64(i), theta)
	}
	return s
}

func newZipf(n int, theta float64, scramble bool) *zipf {
	z := &zipf{n: n, theta: theta, scramble: scramble}
	z.zeta2 = zeta(2, theta)
	z.zetan = zeta(n, theta)
	z.alpha = 1 / (1 - theta)
	z.eta = (1 - math.Pow(2/float64(n), 1-theta)) / (1 - z.zeta2/z.zetan)
	return z
}

// rank returns 0..n-1, 0 being the most popular.
func (z *zipf) rank(r *rand.Rand) int {
	u := r.Float64()
	uz := u * z.zetan
	if uz < 1 {
		return 0
	}
	if uz < 1+math.Pow(0.5, z.theta) {
		return 1
	}
	v := int(float64(z.n) * math.Pow(z.eta*u-z.eta+1, z.alpha))
	if v >= z.n {
		v = z.n - 1
	}
	if v < 0 {
		v = 0
	}
	return v
}

func (z *zipf) Next(r *rand.Rand) int {
	k := z.rank(r)
	if z.scramble {
		k = int(fnv64(uint64(k)) % uint64(z.n))
	}
	return k + 1
}

func (z *zipf) Describe() string { return fmt.Sprintf("zipfian θ=%.2f", z.theta) }

func fnv64(v uint64) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < 8; i++ {
		h ^= v & 0xff
		h *= 1099511628211
		v >>= 8
	}
	return h
}

type hotKeys struct {
	n, hot int
	ops    float64
}

func (h hotKeys) Next(r *rand.Rand) int {
	if r.Float64() < h.ops {
		return 1 + r.IntN(h.hot)
	}
	return h.hot + 1 + r.IntN(max(1, h.n-h.hot))
}

func (h hotKeys) Describe() string {
	return fmt.Sprintf("hot set: %.0f%% of operations on %d keys", h.ops*100, h.hot)
}

// latestKeys favours the most recently written keys: a zipfian rank counted
// back from a pointer that every write moves forward, as YCSB's "latest" does
// for read-your-recent-inserts workloads.
type latestKeys struct {
	z    *zipf
	n    int
	head atomic.Int64
}

func (l *latestKeys) Next(r *rand.Rand) int {
	h := int(l.head.Load())
	k := (h - l.z.rank(r)) % l.n
	if k < 0 {
		k += l.n
	}
	return k + 1
}

// Advance is called for every write so the hot spot follows it.
func (l *latestKeys) Advance() { l.head.Add(1) }

func (l *latestKeys) Describe() string { return "latest (recent writes are hot)" }

type seqKeys struct {
	n   int
	pos atomic.Int64
}

func (s *seqKeys) Next(*rand.Rand) int { return int(s.pos.Add(1)-1)%s.n + 1 }
func (s *seqKeys) Describe() string    { return "sequential" }
