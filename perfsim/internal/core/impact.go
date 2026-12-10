package core

import (
	"fmt"
	"math"
	"time"
)

// Baseline is the reference every delta is measured against: the workload and
// the cluster over a quiet stretch, with how much they varied. A baseline whose
// rate wanders by more than baselineMaxCV is reported unstable — on a noisy
// host every "impact" would be partly noise, and a scenario refuses to go on.
type Baseline struct {
	T      int64   `json:"t"`
	Secs   int     `json:"secs"`
	WQ     float64 `json:"wq"`
	RQ     float64 `json:"rq"`
	P50    float64 `json:"p50"`
	P99    float64 `json:"p99"`
	Max    float64 `json:"max"`
	Lag    float64 `json:"lag"`
	RecvQ  float64 `json:"recvq"`
	OpsSD  float64 `json:"opsSd"`
	OpsCV  float64 `json:"opsCv"` // standard deviation / mean of reads + writes a second
	Stable bool    `json:"stable"`
	Why    string  `json:"why,omitempty"`
}

const (
	baselineSecs  = 20
	baselineMaxCV = 0.10
)

// Objectives are what the application needs: the steady state a run must keep.
// A zero field is not checked.
type Objectives struct {
	P99Ms  float64 `json:"p99Ms,omitempty"`
	ErrPct float64 `json:"errPct,omitempty"`
	LagS   float64 `json:"lagS,omitempty"`
}

func (o Objectives) any() bool { return o.P99Ms > 0 || o.ErrPct > 0 || o.LagS > 0 }

// violated reports whether a second missed an objective, and which.
func (o Objectives) violated(p Point, galera bool) string {
	if o.P99Ms > 0 && p.P99 > o.P99Ms {
		return fmt.Sprintf("p99 %.0f ms > %.0f ms", p.P99, o.P99Ms)
	}
	if o.ErrPct > 0 {
		if ops := p.WQ + p.RQ + p.Errs; ops > 0 && p.Errs/ops*100 > o.ErrPct {
			return fmt.Sprintf("errors %.1f%% > %.1f%%", p.Errs/ops*100, o.ErrPct)
		}
	}
	if o.LagS > 0 && !galera && maxOf(p.Lag) > o.LagS {
		return fmt.Sprintf("lag %.1f s > %.1f s", maxOf(p.Lag), o.LagS)
	}
	return ""
}

// baselineOf measures the last baselineSecs points, leaving out the ones before
// since (the last workload change, plus a moment to settle): a baseline that
// straddles a change of workload measures neither.
func baselineOf(points []Point, since int64) *Baseline {
	w := points
	if len(w) > baselineSecs {
		w = w[len(w)-baselineSecs:]
	}
	cut := 0
	for cut < len(w) && w[cut].T <= since {
		cut++
	}
	short := cut > 0
	w = w[cut:]
	if len(w) == 0 {
		return nil
	}
	b := &Baseline{T: time.Now().Unix(), Secs: len(w)}
	var ops, off []float64
	open := true
	for _, p := range w {
		off = append(off, p.Off)
		if p.Off <= 0 {
			open = false
		}
		b.WQ += p.WQ
		b.RQ += p.RQ
		b.P50 += p.P50
		b.P99 += p.P99
		b.Max = math.Max(b.Max, p.Max)
		b.Lag += maxOf(p.Lag)
		b.RecvQ += maxOf(p.RecvQ)
		ops = append(ops, p.WQ+p.RQ)
	}
	n := float64(len(w))
	b.WQ, b.RQ, b.P50, b.P99, b.Lag, b.RecvQ = b.WQ/n, b.RQ/n, b.P50/n, b.P99/n, b.Lag/n, b.RecvQ/n
	mean := b.WQ + b.RQ
	for i, v := range ops {
		if open {
			// An open model's completions follow its arrivals, which vary
			// by design (Poisson, or a shape): what has to be steady is how
			// far behind them the server falls.
			v = mean + v - off[i]
		}
		b.OpsSD += (v - mean) * (v - mean)
	}
	b.OpsSD = math.Sqrt(b.OpsSD / n)
	if mean > 0 {
		b.OpsCV = b.OpsSD / mean
	}
	switch {
	case len(w) < 10 && short:
		b.Why = fmt.Sprintf("only %d seconds measured since the workload changed", len(w))
	case len(w) < 10:
		b.Why = fmt.Sprintf("only %d seconds measured", len(w))
	case mean == 0:
		b.Why = "the workload completed nothing"
	case b.OpsCV > baselineMaxCV:
		b.Why = fmt.Sprintf("the rate varied by %.0f%% (more than %.0f%%): the host or the server is not quiet", b.OpsCV*100, baselineMaxCV*100)
	default:
		b.Stable = true
	}
	return b
}

// SetBaseline measures the last 20 seconds as the reference.
func (h *Hub) SetBaseline() *Baseline { return h.setBaseline(false) }

// setBaseline measures the baseline; quiet leaves out the event, for a
// scenario that measures again until the baseline is steady and reports once.
func (h *Hub) setBaseline(quiet bool) *Baseline {
	h.mu.Lock()
	h.baseline = baselineOf(h.points, h.workSince)
	b := h.baseline
	h.mu.Unlock()
	if quiet {
		return b
	}
	if b == nil {
		h.event("warn", "Baseline: nothing measured yet")
		return nil
	}
	if b.Stable {
		h.event("neutral", fmt.Sprintf("Baseline set from the last %d seconds: %.0f ops/s ±%.0f%%, p99 %.1f ms", b.Secs, b.WQ+b.RQ, b.OpsCV*100, b.P99))
	} else {
		h.event("warn", "Baseline set, but unstable: "+b.Why)
	}
	return b
}

func (h *Hub) baselineLocked() *Baseline { return baselineOf(h.points, h.workSince) }

// Impact is what one stressor did, measured against the baseline: computed by
// the sim, so a run driven by a script gets the same numbers as the dashboard.
type Impact struct {
	Seq   int    `json:"seq"`
	ID    string `json:"id"`
	Label string `json:"label"`
	Start int64  `json:"start"`
	End   *int64 `json:"end"`
	On    bool   `json:"on"`
	// LagName is what Lag measures: seconds behind, or Galera's receive queue.
	LagName  string             `json:"lagName"`
	BaseLag  float64            `json:"baseLag"`
	PeakLag  float64            `json:"peakLag"`
	BaseWQ   float64            `json:"baseWq"`
	LowWQ    float64            `json:"lowWq"`
	BaseOps  float64            `json:"baseOps"`
	LowOps   float64            `json:"lowOps"`
	BaseP99  float64            `json:"baseP99"`
	PeakP99  float64            `json:"peakP99"`
	PeakMax  float64            `json:"peakMax"`
	Errors   float64            `json:"errors"`
	ErrKinds map[string]float64 `json:"errKinds,omitempty"`
	// ViolSecs is how many seconds missed an objective while it was on and
	// while the cluster recovered.
	ViolSecs int `json:"violSecs"`
	// RecoveredAfter is the seconds from release to the first second back near
	// the baseline; -1 while not yet. Recovered is false once
	// recoveryGiveUp passes without it: the system stayed degraded after the
	// fault was gone, the shape of a metastable failure.
	RecoveredAfter int  `json:"recoveredAfter"`
	Recovered      bool `json:"recovered"`
	GaveUp         bool `json:"gaveUp,omitempty"`
}

const recoveryGiveUp = 300

func galeraTopo(info TargetInfo) bool { return info.Topology == "galera" }

func lagOfPoint(p Point, galera bool) float64 {
	if galera {
		return maxOf(p.RecvQ)
	}
	return maxOf(p.Lag)
}

// recoveredPoint is near enough to the baseline to call the cluster recovered:
// lag back near where it was, p99 within 2.2× and the rate at least half.
func recoveredPoint(p Point, b *Baseline, galera bool) bool {
	lag := lagOfPoint(p, galera)
	if galera {
		if lag > math.Max(8, b.RecvQ*2) {
			return false
		}
	} else if lag > math.Max(2, b.Lag+1.5) {
		return false
	}
	if b.P99 > 0 && p.P99 >= math.Max(b.P99*2.2, b.P99+5) {
		return false
	}
	if base := b.WQ + b.RQ; base > 0 && p.WQ+p.RQ < base*0.5 {
		return false
	}
	return true
}

// impactOf measures one band against the baseline over the points.
func impactOf(band Band, points []Point, b *Baseline, galera bool, now int64) Impact {
	im := Impact{Seq: band.Seq, ID: band.ID, Label: band.Label, Start: band.Start, End: band.End, On: band.End == nil,
		LagName: "Lag", RecoveredAfter: -1, ErrKinds: map[string]float64{}}
	if galera {
		im.LagName = "Receive queue"
	}
	if b != nil {
		im.BaseLag, im.BaseWQ, im.BaseOps, im.BaseP99 = b.Lag, b.WQ, b.WQ+b.RQ, b.P99
		if galera {
			im.BaseLag = b.RecvQ
		}
	}
	im.LowWQ, im.LowOps = -1, -1
	end := now
	if band.End != nil {
		end = *band.End
	}
	recovering := band.End != nil
	recEnd := end + recoveryGiveUp
	for _, p := range points {
		if p.T < band.Start {
			continue
		}
		in := p.T <= end+2
		after := !in && recovering && p.T <= recEnd
		if !in && !after {
			continue
		}
		if after && im.RecoveredAfter < 0 && b != nil && recoveredPoint(p, b, galera) {
			im.RecoveredAfter = int(p.T - end)
			im.Recovered = true
		}
		if after && im.Recovered {
			continue // the recovery is over: what follows is not this stressor's
		}
		im.PeakLag = math.Max(im.PeakLag, lagOfPoint(p, galera))
		im.PeakP99 = math.Max(im.PeakP99, p.P99)
		im.PeakMax = math.Max(im.PeakMax, p.Max)
		if im.LowWQ < 0 || p.WQ < im.LowWQ {
			im.LowWQ = p.WQ
		}
		if ops := p.WQ + p.RQ; im.LowOps < 0 || ops < im.LowOps {
			im.LowOps = ops
		}
		im.Errors += p.Errs
		for k, v := range p.ErrK {
			im.ErrKinds[k] += v
		}
		if p.Viol {
			im.ViolSecs++
		}
	}
	if im.LowWQ < 0 {
		im.LowWQ = 0
	}
	if im.LowOps < 0 {
		im.LowOps = 0
	}
	if recovering && !im.Recovered && now > recEnd {
		im.GaveUp = true
	}
	if b == nil && recovering {
		// Without a baseline there is nothing to recover to; say so by never
		// reporting recovery.
		im.RecoveredAfter = -1
	}
	return im
}

// impactsLocked measures every band still on the timeline.
func (h *Hub) impactsLocked() []Impact {
	galera := galeraTopo(h.info)
	now := time.Now().Unix()
	out := make([]Impact, 0, len(h.bands))
	for _, b := range h.bands {
		out = append(out, impactOf(b, h.points, h.baseline, galera, now))
	}
	return out
}
