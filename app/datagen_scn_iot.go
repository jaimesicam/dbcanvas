package main

import (
	"fmt"
	"math"
	"time"
)

// ------------------------------------------------------------- iot
//
// The iot scenario (catalog/scenarios/iot.yaml). Each sensor's series is a daily cycle with
// noise on a 15-minute grid, from its device's installation (or the start of the window) to
// the last time the device reported, with the odd missing reading and, now and then, an
// excursion above the alert threshold. Alerts are derived from the series itself: one opens
// on the first reading above the threshold and clears on the first one back below it.

var iotKinds = map[string]struct {
	unit                    string
	base, amp, noise, alert float64
	min, max                float64
}{
	"temperature": {"°C", 22, 2.5, 0.4, 30, -20, 80},
	"humidity":    {"%", 45, 8, 2, 70, 0, 100},
	"pressure":    {"hPa", 1013, 3, 1, 1030, 900, 1100},
	"power":       {"kW", 4, 2, 0.5, 9, 0, 50},
	"vibration":   {"mm/s", 0.4, 0.1, 0.08, 2, 0, 20},
}

var iotModels = []struct {
	name  string
	kinds []string
}{
	{"env-100", []string{"temperature", "humidity"}},
	{"env-200", []string{"temperature", "humidity", "pressure"}},
	{"pwr-10", []string{"power"}},
	{"vib-3", []string{"vibration", "temperature"}},
}

func scnIoT(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	step := 15 * time.Minute
	last := asOf.Truncate(step)
	if last.Equal(asOf) {
		last = last.Add(-step)
	}
	first := last.Add(-72 * time.Hour)

	// Sites.
	siteKinds := make([]string, 12)
	for i := range siteKinds {
		siteKinds[i] = r.pickW("factory", 35, "warehouse", 30, "office", 25, "datacenter", 10)
		g.emit("sites", scnRow{"id": g.id("sites"), "name": fmt.Sprintf("%s %s %d", pick(r.Rand, cities), titleCase(siteKinds[i]), i+1),
			"city": pick(r.Rand, cities), "kind": siteKinds[i]})
		g.unit()
	}

	for i, nd := 0, g.n(200); i < nd; i++ {
		site := r.Intn(len(siteKinds))
		mi := r.weighted(35, 30, 20, 15)
		model := iotModels[mi]
		did := g.id("devices")
		status := r.pickW("online", 88, "offline", 9, "retired", 3)
		installed := r.between(asOf.AddDate(-3, 0, 0), first.Add(-24*time.Hour)).Truncate(time.Second)
		if status != "retired" && r.pct(10) {
			installed = r.between(first, last.Add(-6*time.Hour)).Truncate(time.Second)
		}
		stop := last // the last grid point it reports
		if status == "offline" {
			stop = maxT(installed.Add(time.Hour), first).Add(time.Duration(r.Float64() * float64(last.Add(-2*time.Hour).Sub(maxT(installed.Add(time.Hour), first))))).Truncate(step)
		}
		var lastSeen time.Time
		var sensors []scnRow
		for _, kind := range model.kinds {
			k := iotKinds[kind]
			base := k.base
			if kind == "temperature" && siteKinds[site] == "datacenter" {
				base = 24
			}
			if kind == "power" && siteKinds[site] == "factory" {
				base = 7
			}
			sid := g.id("sensors")
			threshold := cents(math.Round(k.alert * 100))
			sensors = append(sensors, scnRow{"id": sid, "device_id": did, "kind": kind, "unit": k.unit,
				"min_valid": cents(math.Round(k.min * 100)), "max_valid": cents(math.Round(k.max * 100)), "alert_above": threshold})
			if status == "retired" {
				continue
			}
			// The series.
			phase := r.Float64() * 2 * math.Pi
			excursion, exLeft := 0.0, 0
			type alert struct {
				opened time.Time
				peak   cents
			}
			var open *alert
			closeAlert := func(at any, status string) {
				sev := "warning"
				if float64(open.peak) >= float64(threshold)*1.2 {
					sev = "critical"
				}
				g.emit("alerts", scnRow{"id": g.id("alerts"), "sensor_id": sid, "severity": sev, "status": status, "threshold": threshold,
					"peak_value": open.peak, "opened_at": open.opened, "closed_at": at})
				open = nil
			}
			for t := first; !t.After(stop); t = t.Add(step) {
				if t.Before(installed) || r.pct(1) {
					continue
				}
				hours := float64(t.Unix()%86400) / 3600
				v := base + k.amp*math.Sin(2*math.Pi*hours/24+phase) + k.noise*r.NormFloat64()
				if exLeft == 0 && r.pct(0.4) {
					exLeft = 2 + r.Intn(7)
					excursion = (k.alert - base) + k.alert*(0.02+r.Float64()*0.33)
				}
				if exLeft > 0 {
					v += excursion
					exLeft--
				}
				v = math.Max(k.min, math.Min(k.max, v))
				val := cents(math.Round(v * 100))
				g.emit("readings", scnRow{"sensor_id": sid, "recorded_at": t, "value": val})
				if t.After(lastSeen) {
					lastSeen = t
				}
				switch {
				case open == nil && val > threshold:
					open = &alert{opened: t, peak: val}
				case open != nil && val > threshold:
					if val > open.peak {
						open.peak = val
					}
				case open != nil:
					closeAlert(t, "resolved")
				}
			}
			if open != nil {
				closeAlert(nil, r.pickW("open", 50, "acknowledged", 50))
			}
			g.unit()
		}
		if lastSeen.IsZero() {
			lastSeen = minT(installed.Add(time.Duration(r.Intn(400*24))*time.Hour), first.Add(-24*time.Hour))
			if lastSeen.Before(installed) {
				lastSeen = installed
			}
			if status == "online" {
				status = "offline"
			}
		}
		g.emit("devices", scnRow{"id": did, "site_id": int64(site + 1), "serial": fmt.Sprintf("SN%d-%08d", mi+1, did), "model": model.name,
			"firmware": fmt.Sprintf("%d.%d.%d", 1+r.Intn(3), r.Intn(10), r.Intn(20)), "status": status,
			"installed_at": installed, "last_seen_at": lastSeen})
		for _, s := range sensors {
			g.emit("sensors", s)
		}
		g.unit()
	}
}
