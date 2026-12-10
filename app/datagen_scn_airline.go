package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// ------------------------------------------------------------- airline
//
// The airline scenario (catalog/scenarios/airline.yaml). Each aircraft flies a rotation:
// from a hub out to an airport and back, leaving each time from where it landed after a
// turnaround, its delays carried into the next leg. Flights are then sold in time order,
// party by party, one-way or with a return, into free seats of the right cabin, never
// putting a passenger on two flights at once.

var airAirports = []struct {
	iata, name, city, cc string
	lat, lon             float64
	hub                  bool
}{
	{"JFK", "John F. Kennedy International", "New York", "US", 40.6413, -73.7781, true},
	{"ORD", "O'Hare International", "Chicago", "US", 41.9742, -87.9073, true},
	{"LAX", "Los Angeles International", "Los Angeles", "US", 33.9416, -118.4085, true},
	{"ATL", "Hartsfield-Jackson Atlanta International", "Atlanta", "US", 33.6407, -84.4277, true},
	{"DFW", "Dallas/Fort Worth International", "Dallas", "US", 32.8998, -97.0403, false},
	{"DEN", "Denver International", "Denver", "US", 39.8561, -104.6737, false},
	{"SFO", "San Francisco International", "San Francisco", "US", 37.6213, -122.3790, false},
	{"SEA", "Seattle-Tacoma International", "Seattle", "US", 47.4502, -122.3088, false},
	{"MIA", "Miami International", "Miami", "US", 25.7959, -80.2870, false},
	{"BOS", "Logan International", "Boston", "US", 42.3656, -71.0096, false},
	{"LAS", "Harry Reid International", "Las Vegas", "US", 36.0840, -115.1537, false},
	{"PHX", "Phoenix Sky Harbor International", "Phoenix", "US", 33.4352, -112.0101, false},
	{"IAH", "George Bush Intercontinental", "Houston", "US", 29.9902, -95.3368, false},
	{"MSP", "Minneapolis-Saint Paul International", "Minneapolis", "US", 44.8848, -93.2223, false},
	{"DTW", "Detroit Metropolitan", "Detroit", "US", 42.2162, -83.3554, false},
	{"PHL", "Philadelphia International", "Philadelphia", "US", 39.8744, -75.2424, false},
	{"LHR", "Heathrow", "London", "GB", 51.4700, -0.4543, false},
	{"CDG", "Charles de Gaulle", "Paris", "FR", 49.0097, 2.5479, false},
	{"FRA", "Frankfurt am Main", "Frankfurt", "DE", 50.0379, 8.5622, false},
	{"NRT", "Narita International", "Tokyo", "JP", 35.7720, 140.3929, false},
}

var airTypes = []struct {
	model          string
	biz, eco       int
	bizAbreast     int
	ecoAbreast     int
	rangeKm, share int
}{
	{"E190", 12, 88, 4, 4, 4000, 15}, {"A320", 12, 138, 4, 6, 6100, 30}, {"B737-800", 16, 144, 4, 6, 5400, 25},
	{"A321neo", 20, 176, 4, 6, 7400, 20}, {"B787-9", 30, 261, 6, 9, 14000, 10},
}

func greatCircleKm(lat1, lon1, lat2, lon2 float64) float64 {
	rad := math.Pi / 180
	dlat, dlon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Sin(dlat/2)*math.Sin(dlat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dlon/2)*math.Sin(dlon/2)
	return 6371 * 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

// airSeats lists a cabin's seats: rows from first, so many abreast.
func airSeats(first, n, abreast int) []string {
	letters := "ABCDEFGHJK"
	if abreast == 4 {
		letters = "ACDF"
	} else if abreast == 6 {
		letters = "ABCDEF"
	}
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("%d%c", first+i/abreast, letters[i%abreast]))
	}
	return out
}

type airFlight struct {
	id        int64
	route     int
	dep, arr  time.Time
	cancelled bool
	status    string
	free      [2][]string // business, economy
	typ       int
}

func scnAirline(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	start := dateOnly(asOf).AddDate(0, 0, -21)
	end := dateOnly(asOf).AddDate(0, 0, 14)

	for _, a := range airAirports {
		g.emit("airports", scnRow{"id": g.id("airports"), "iata": a.iata, "name": a.name, "city": a.city, "country_code": a.cc, "is_hub": a.hub})
		g.unit()
	}
	for _, t := range airTypes {
		g.emit("aircraft_types", scnRow{"id": g.id("aircraft_types"), "model": t.model, "seats_business": t.biz, "seats_economy": t.eco, "range_km": t.rangeKm})
		g.unit()
	}

	// Routes: hub to hub, each hub to six domestic airports, and a few long-haul ones; both ways.
	type route struct {
		id       int64
		from, to int
		km       int
	}
	var routes []route
	seen := map[[2]int]bool{}
	addPair := func(a, b int) {
		if a == b || seen[[2]int{a, b}] {
			return
		}
		km := int(math.Round(greatCircleKm(airAirports[a].lat, airAirports[a].lon, airAirports[b].lat, airAirports[b].lon)))
		for _, p := range [][2]int{{a, b}, {b, a}} {
			seen[p] = true
			id := g.id("routes")
			g.emit("routes", scnRow{"id": id, "origin_id": int64(p[0] + 1), "destination_id": int64(p[1] + 1),
				"flight_no": fmt.Sprintf("DB%d", 100+int(id)), "distance_km": km})
			g.unit()
			routes = append(routes, route{id, p[0], p[1], km})
		}
	}
	for h := 0; h < 4; h++ {
		for h2 := h + 1; h2 < 4; h2++ {
			addPair(h, h2)
		}
		for k := 0; k < 6; k++ {
			addPair(h, 4+(h*3+k)%12)
		}
	}
	for _, p := range [][2]int{{0, 16}, {0, 17}, {0, 18}, {1, 16}, {2, 19}} {
		addPair(p[0], p[1])
	}
	from := map[int][]int{}
	for i, rt := range routes {
		from[rt.from] = append(from[rt.from], i)
	}

	// Aircraft and their rotations.
	var flights []*airFlight
	byRoute := map[int][]*airFlight{}
	shares := make([]float64, len(airTypes))
	for i, t := range airTypes {
		shares[i] = float64(t.share)
	}
	for k, na := 0, g.n(4); k < na; k++ {
		ti := r.weighted(shares...)
		if k == 0 && na >= 4 {
			ti = len(airTypes) - 1 // one wide-body, for the long-haul routes
		}
		at := airTypes[ti]
		aid := g.id("aircraft")
		g.emit("aircraft", scnRow{"id": aid, "type_id": int64(ti + 1), "registration": fmt.Sprintf("N%d%c%c", 100+int(aid), 'A'+rune(r.Intn(26)), 'A'+rune(r.Intn(26))),
			"in_service_since": dateOnly(asOf.AddDate(-r.rangeI(1, 20), 0, -r.Intn(365)))})
		g.unit()
		at0 := r.Intn(4)
		t := start.Add(time.Duration(6*60+r.Intn(120)) * time.Minute)
		var prevActual time.Time
		for t.Before(end) {
			// Out from a hub, back to a hub from anywhere else.
			var opts []int
			for _, ri := range from[at0] {
				if routes[ri].km <= at.rangeKm {
					opts = append(opts, ri)
				}
			}
			if len(opts) == 0 {
				break
			}
			ri := opts[r.Intn(len(opts))]
			if !airAirports[at0].hub {
				for _, cand := range opts {
					if airAirports[routes[cand].to].hub {
						ri = cand
						break
					}
				}
			}
			rt := routes[ri]
			legs := []int{ri}
			cancel := airAirports[at0].hub && !airAirports[rt.to].hub && r.pct(2)
			if cancel {
				// Cancelled out and back: the aircraft stays where it is.
				for _, back := range from[rt.to] {
					if routes[back].to == at0 {
						legs = append(legs, back)
					}
				}
			}
			for _, li := range legs {
				lr := routes[li]
				// Night: nothing leaves between 23:00 and 06:00.
				if h := t.Hour(); h >= 23 || h < 6 {
					t = dateOnly(t.Add(6 * time.Hour)).Add(time.Duration(6*60+r.Intn(60)) * time.Minute)
				}
				t = t.Truncate(5 * time.Minute)
				dur := time.Duration(float64(lr.km)/800*60+30) * time.Minute
				dur = dur.Truncate(5 * time.Minute)
				f := &airFlight{id: g.id("flights"), route: li, dep: t, arr: t.Add(dur), cancelled: cancel, typ: ti}
				f.free[0] = airSeats(1, at.biz, at.bizAbreast)
				f.free[1] = airSeats(1+(at.biz+at.bizAbreast-1)/at.bizAbreast+2, at.eco, at.ecoAbreast)
				r.Shuffle(len(f.free[0]), func(i, j int) { f.free[0][i], f.free[0][j] = f.free[0][j], f.free[0][i] })
				r.Shuffle(len(f.free[1]), func(i, j int) { f.free[1][i], f.free[1][j] = f.free[1][j], f.free[1][i] })
				var actDep, actArr any
				switch {
				case cancel:
					f.status = "cancelled"
				default:
					delay := time.Duration([]int{r.Intn(10), 10 + r.Intn(50), 60 + r.Intn(180)}[r.weighted(70, 25, 5)]) * time.Minute
					ad := f.dep.Add(delay)
					if !prevActual.IsZero() && ad.Before(prevActual.Add(30*time.Minute)) {
						ad = prevActual.Add(30 * time.Minute)
					}
					aa := ad.Add(dur + time.Duration(r.Intn(21)-10)*time.Minute)
					prevActual = aa
					switch {
					case ad.After(asOf):
						f.status = "scheduled"
					case aa.After(asOf):
						f.status, actDep = "departed", ad
					default:
						f.status, actDep, actArr = "arrived", ad, aa
					}
				}
				g.emit("flights", scnRow{"id": f.id, "route_id": lr.id, "aircraft_id": aid, "scheduled_departure": f.dep, "scheduled_arrival": f.arr,
					"actual_departure": actDep, "actual_arrival": actArr, "status": f.status})
				g.unit()
				flights = append(flights, f)
				byRoute[li] = append(byRoute[li], f)
				if !cancel {
					at0 = lr.to
					t = f.arr.Add(time.Duration(45+r.Intn(31)) * time.Minute)
				} else {
					t = f.arr.Add(30 * time.Minute)
				}
			}
		}
	}
	sort.SliceStable(flights, func(i, j int) bool { return flights[i].dep.Before(flights[j].dep) })
	reverse := map[int]int{}
	for i, rt := range routes {
		for j, o := range routes {
			if o.from == rt.to && o.to == rt.from {
				reverse[i] = j
			}
		}
	}

	// Passengers.
	np := g.n(20000)
	busy := make([][][2]time.Time, np)
	for i := 0; i < np; i++ {
		p := r.person()
		id := g.id("passengers")
		var ff any
		if r.pct(35) {
			ff = fmt.Sprintf("FF%08d", id)
		}
		g.emit("passengers", scnRow{"id": id, "first_name": p.First, "last_name": p.Last, "email": emailAt(p, id, sampleDomain(r.Rand)),
			"date_of_birth": dateOnly(asOf.AddDate(-r.rangeI(2, 85), 0, -r.Intn(365))), "frequent_flyer_no": ff})
		g.unit()
	}
	paxZ := newZipf(r, np, 0.6)
	paxRank := r.Perm(np)
	freeAt := func(p int, fs []*airFlight) bool {
		if len(busy[p])+len(fs) > 12 { // a road warrior, not a crew member
			return false
		}
		for _, f := range fs {
			for _, iv := range busy[p] {
				if f.dep.Before(iv[1]) && iv[0].Before(f.arr) {
					return false
				}
			}
		}
		return true
	}

	// Sales, flight by flight in time order.
	for _, f := range flights {
		at := airTypes[f.typ]
		days := f.dep.Sub(asOf).Hours() / 24
		load := 0.7 + 0.28*r.Float64()
		if days > 0 {
			load = math.Max(0.15, 0.85-0.05*days)
		}
		target := int(load * float64(at.biz+at.eco))
		sold := at.biz + at.eco - len(f.free[0]) - len(f.free[1])
		for tries := 0; sold < target && tries < 400; tries++ {
			party := []int{1, 2, 3, 4}[r.weighted(55, 25, 10, 10)]
			cabin := 1
			if r.pct(8) {
				cabin = 0
			}
			if len(f.free[cabin]) < party {
				continue
			}
			legs := []*airFlight{f}
			if r.pct(35) {
				var opts []*airFlight
				for _, back := range byRoute[reverse[f.route]] {
					if back.dep.After(f.arr.Add(24*time.Hour)) && back.dep.Before(f.arr.Add(8*24*time.Hour)) && len(back.free[cabin]) >= party {
						opts = append(opts, back)
					}
				}
				if len(opts) > 0 {
					legs = append(legs, opts[r.Intn(len(opts))])
				}
			}
			var pax []int
			for len(pax) < party {
				ok := false
				for t := 0; t < 10 && !ok; t++ {
					p := paxRank[paxZ.sample(r)]
					if len(pax) > 0 {
						p = r.Intn(np)
					}
					if freeAt(p, legs) && !hasInt(pax, p) {
						pax = append(pax, p)
						ok = true
					}
				}
				if !ok {
					break
				}
			}
			if len(pax) < party {
				continue
			}
			lead := time.Hour + time.Duration(r.ExpFloat64()*float64(20*24*time.Hour))
			created := f.dep.Add(-lead)
			if created.After(asOf) {
				created = asOf.Add(-time.Duration(1+r.Intn(3600)) * time.Second)
			}
			created = created.Truncate(time.Second)
			cancelled := r.pct(4)
			bid := g.id("bookings")
			var total cents
			var rows []scnRow
			var bags []scnRow
			for _, leg := range legs {
				lr := routes[leg.route]
				econ := 4900 + float64(lr.km)*11*(0.8+0.6*r.Float64())
				for _, p := range pax {
					fare := r.priceEnding(cents(math.Round(econ)))
					if cabin == 0 {
						fare = r.priceEnding(cents(math.Round(econ * 3)))
					}
					total += fare
					status := "issued"
					var seat any
					switch {
					case cancelled || leg.cancelled:
						status = "refunded"
					default:
						n := len(leg.free[cabin]) - 1
						seat = leg.free[cabin][n]
						leg.free[cabin] = leg.free[cabin][:n]
						busy[p] = append(busy[p], [2]time.Time{leg.dep, leg.arr})
						if leg.status == "arrived" {
							status = r.pickW("used", 97, "no_show", 3)
						}
					}
					tid := g.id("tickets")
					rows = append(rows, scnRow{"id": tid, "booking_id": bid, "passenger_id": g.ref("passengers", p), "flight_id": leg.id,
						"cabin": []string{"business", "economy"}[cabin], "seat": seat, "fare": fare, "status": status})
					if status == "used" {
						for b, nb := 0, r.weighted(40, 45, 15); b < nb; b++ {
							bag := g.id("baggage")
							bags = append(bags, scnRow{"id": bag, "ticket_id": tid, "tag_no": fmt.Sprintf("DB%08d", bag),
								"weight_kg": scnDec1(r.rangeI(80, 320)), "status": r.pickW("delivered", 995, "lost", 5)})
						}
					}
				}
			}
			bstatus := "confirmed"
			if cancelled {
				bstatus = "cancelled"
			}
			g.emit("bookings", scnRow{"id": bid, "record_locator": airLocator(bid), "booker_id": g.ref("passengers", pax[0]), "status": bstatus,
				"total": total, "created_at": created})
			for _, row := range rows {
				g.emit("tickets", row)
			}
			for _, row := range bags {
				g.emit("baggage", row)
			}
			g.unit()
			sold = at.biz + at.eco - len(f.free[0]) - len(f.free[1])
		}
	}
}

// airLocator is a six-letter record locator, a bijection of the booking id.
func airLocator(id int64) string {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	n := uint64(permute(id, 1_073_741_824)) // 32^6
	b := make([]byte, 6)
	for i := range b {
		b[i] = letters[n%32]
		n /= 32
	}
	return string(b)
}

func hasInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
