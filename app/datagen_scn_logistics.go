package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// ------------------------------------------------------------- logistics
//
// The logistics scenario (catalog/scenarios/logistics.yaml). Stock is counted in every
// warehouse at the start of a four-month window; purchase orders then arrive into it and
// shipments leave from it. Everything is simulated in time order before anything is written,
// so a shipment only takes what is on the shelf when the carrier picks it up, and the stock
// written at the end is exactly the count plus what came in minus what went out.

var lgsWarehouses = []struct{ code, city, cc string }{
	{"MEM", "Memphis", "US"}, {"RNO", "Reno", "US"}, {"ROT", "Rotterdam", "NL"}, {"LEJ", "Leipzig", "DE"}, {"SIN", "Singapore", "SG"},
}

var lgsCarriers = []struct {
	code, name, mode string
	days             int
}{
	{"NLP", "Northline Parcel", "parcel", 4}, {"BWF", "Bluewave Freight", "freight", 8}, {"SWX", "Swift Express", "express", 2},
	{"ATF", "Atlas Freight", "freight", 7}, {"MTP", "Metro Parcel", "parcel", 5}, {"PXA", "Polar Express Air", "express", 3},
}

var lgsHubs = []string{"Memphis, US", "Louisville, US", "Indianapolis, US", "Chicago, US", "Leipzig, DE", "Cologne, DE", "Liège, BE", "Paris, FR", "Dubai, AE", "Hong Kong, HK", "Singapore, SG"}

var lgsDest = []struct{ city, cc string }{
	{"New York", "US"}, {"Los Angeles", "US"}, {"Houston", "US"}, {"Seattle", "US"}, {"Miami", "US"}, {"Denver", "US"}, {"Boston", "US"},
	{"Toronto", "CA"}, {"Mexico City", "MX"}, {"London", "GB"}, {"Manchester", "GB"}, {"Berlin", "DE"}, {"Munich", "DE"}, {"Paris", "FR"},
	{"Lyon", "FR"}, {"Madrid", "ES"}, {"Milan", "IT"}, {"Amsterdam", "NL"}, {"Stockholm", "SE"}, {"Warsaw", "PL"}, {"Tokyo", "JP"},
	{"Seoul", "KR"}, {"Sydney", "AU"}, {"Kuala Lumpur", "MY"}, {"Jakarta", "ID"}, {"Bangkok", "TH"}, {"Dubai", "AE"}, {"Mumbai", "IN"},
}

var lgsCategories = map[string][]string{
	"Electronics": {"USB-C Cable", "Wireless Charger", "Bluetooth Speaker", "Power Bank", "HDMI Adapter", "Webcam"},
	"Home":        {"Storage Box", "Table Lamp", "Picture Frame", "Throw Blanket", "Wall Clock", "Door Mat"},
	"Garden":      {"Garden Hose", "Pruning Shears", "Plant Pot", "Watering Can", "Bird Feeder", "Solar Light"},
	"Tools":       {"Cordless Drill", "Screwdriver Set", "Tape Measure", "Spirit Level", "Socket Set", "Utility Knife"},
	"Toys":        {"Building Blocks", "Puzzle", "Plush Bear", "Toy Car", "Board Game", "Kite"},
	"Sports":      {"Yoga Mat", "Dumbbell", "Water Bottle", "Jump Rope", "Tennis Balls", "Bike Light"},
	"Office":      {"Desk Organizer", "Stapler", "Notebook", "Monitor Stand", "Gel Pens", "Paper Shredder"},
	"Kitchen":     {"Chef's Knife", "Cutting Board", "Frying Pan", "Mixing Bowl", "Kettle", "Spice Rack"},
	"Automotive":  {"Tire Inflator", "Car Charger", "Jump Starter", "Seat Cover", "Wiper Blades", "Floor Mats"},
}

func scnLogistics(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	today := dateOnly(asOf)
	start := today.AddDate(0, 0, -120)
	counted := start.Add(6 * time.Hour)

	for _, w := range lgsWarehouses {
		g.emit("warehouses", scnRow{"id": g.id("warehouses"), "code": w.code, "city": w.city, "country_code": w.cc})
		g.unit()
	}
	for _, c := range lgsCarriers {
		g.emit("carriers", scnRow{"id": g.id("carriers"), "code": c.code, "name": c.name, "mode": c.mode, "promised_days": c.days})
		g.unit()
	}
	nsup := 60
	lead := make([]int, nsup)
	words := []string{"Apex", "Bright", "Cedar", "Delta", "Evergreen", "Falcon", "Granite", "Harbor", "Iris", "Juniper", "Keystone", "Lumen", "Meridian", "Nova", "Orchid"}
	kinds := []string{"Manufacturing", "Industries", "Trading Co.", "Supply"}
	ccs := []string{"CN", "CN", "CN", "VN", "IN", "DE", "US", "MX", "TR", "PL", "TW", "KR"}
	for i := 0; i < nsup; i++ {
		lead[i] = r.rangeI(5, 30)
		g.emit("suppliers", scnRow{"id": g.id("suppliers"), "name": words[i%len(words)] + " " + kinds[i/len(words)], "country_code": ccs[r.Intn(len(ccs))], "lead_days": lead[i]})
		g.unit()
	}

	cats := make([]string, 0, len(lgsCategories))
	for c := range lgsCategories {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	type product struct {
		sup  int
		cost cents
	}
	np := g.n(2000)
	prods := make([]product, np)
	type key struct{ p, w int }
	stock := map[key]int{}
	countedQty := map[key]int{}
	var stockKeys []key
	supAt := map[[2]int][]int{} // supplier, warehouse → products
	atW := make([][]int, len(lgsWarehouses))
	pop := make([]float64, np)
	adj := []string{"Classic", "Compact", "Pro", "Deluxe", "Eco", "Mini", "Max", "Smart", "Heavy-Duty", "Travel"}
	for i := range prods {
		cat := cats[r.Intn(len(cats))]
		sup := r.Intn(nsup)
		cost := r.lognormCents(12, 0.9, 0.8, 900)
		prods[i] = product{sup, cost}
		pop[i] = 1 / math.Pow(float64(1+r.Intn(np)), 0.8)
		id := g.id("products")
		g.emit("products", scnRow{"id": id, "sku": fmt.Sprintf("SKU-%07d", id), "name": adj[r.Intn(len(adj))] + " " + lgsCategories[cat][r.Intn(6)],
			"category": cat, "supplier_id": int64(sup + 1), "unit_cost": cost, "weight_kg": cents(math.Max(5, math.Min(6000, math.Round(math.Exp(math.Log(150)+1.2*r.NormFloat64())))))})
		g.unit()
		for _, w := range r.Perm(len(lgsWarehouses))[:r.rangeI(2, 4)] {
			k := key{i, w}
			q := int(math.Round(math.Exp(math.Log(80) + r.NormFloat64())))
			stock[k], countedQty[k] = q, q
			stockKeys = append(stockKeys, k)
			supAt[[2]int{sup, w}] = append(supAt[[2]int{sup, w}], i)
			atW[w] = append(atW[w], i)
		}
	}

	// Purchase orders: a receipt event per line that has arrived.
	type poLine struct {
		prod, ordered, received int
		cost                    cents
		at                      time.Time
	}
	type po struct {
		sup, w   int
		ordered  time.Time
		expected time.Time
		status   string
		lines    []*poLine
	}
	type event struct {
		at   time.Time
		line *poLine
		w    int
		ship int
	}
	var pos []*po
	var events []event
	for k, n := 0, g.n(2500); k < n; k++ {
		sup, w := r.Intn(nsup), r.Intn(len(lgsWarehouses))
		cands := supAt[[2]int{sup, w}]
		if len(cands) == 0 {
			continue
		}
		o := &po{sup: sup, w: w, ordered: r.between(start, asOf).Truncate(time.Second), status: "open"}
		o.expected = dateOnly(o.ordered).AddDate(0, 0, lead[sup])
		arrive := dateOnly(o.ordered).AddDate(0, 0, lead[sup]+int(math.Round(2*r.NormFloat64()))).Add(time.Duration(8*60+r.Intn(480)) * time.Minute)
		if !arrive.After(o.ordered) {
			arrive = o.ordered.Add(24 * time.Hour)
		}
		cancelled := r.pct(3)
		backorder := r.pct(10)
		nl := min(r.rangeI(3, 12), len(cands))
		got := 0
		for j, pi := range r.Perm(len(cands))[:nl] {
			l := &poLine{prod: cands[pi], ordered: r.rangeI(2, 50) * 10, cost: prods[cands[pi]].cost * cents(r.rangeI(95, 105)) / 100}
			if !cancelled && !arrive.After(asOf) && !(backorder && j > 0 && r.pct(40)) {
				l.at = arrive
				l.received = l.ordered
				if r.pct(12) {
					l.received = l.ordered * r.rangeI(80, 99) / 100
				}
				got++
				events = append(events, event{at: arrive, line: l, w: w})
			}
			o.lines = append(o.lines, l)
		}
		switch {
		case got == len(o.lines):
			o.status = "received"
		case got > 0:
			o.status = "partial"
		case cancelled:
			o.status = "cancelled"
		}
		pos = append(pos, o)
	}

	// Shipments: picked up (if before the as-of time) and tracked.
	type shLine struct{ prod, qty int }
	type ship struct {
		w, carrier int
		created    time.Time
		pickup     time.Time // zero: not yet
		lines      []*shLine
		dest       int
	}
	popAt := make([][]float64, len(atW))
	for w, ps := range atW {
		for _, p := range ps {
			popAt[w] = append(popAt[w], pop[p])
		}
	}
	var ships []*ship
	for k, n := 0, g.n(15000); k < n; k++ {
		w := r.weighted(30, 20, 20, 18, 12)
		if len(atW[w]) == 0 {
			continue
		}
		s := &ship{w: w, carrier: r.weighted(25, 15, 15, 10, 25, 10), dest: r.Intn(len(lgsDest))}
		s.created = r.between(start.Add(24*time.Hour), asOf).Truncate(time.Second)
		if pu := s.created.Add(time.Duration(r.rangeI(120, 30*60)) * time.Minute).Truncate(time.Minute); !pu.After(asOf) {
			s.pickup = pu
		}
		seen := map[int]bool{}
		for j, nl := 0, r.weighted(0, 60, 28, 12); j < nl; j++ {
			p := atW[w][r.weighted(popAt[w]...)]
			if !seen[p] {
				seen[p] = true
				s.lines = append(s.lines, &shLine{p, []int{1, 2, 3, 5, 10, 20}[r.weighted(40, 20, 12, 12, 10, 6)]})
			}
		}
		ships = append(ships, s)
		if !s.pickup.IsZero() {
			events = append(events, event{at: s.pickup, w: w, ship: len(ships)})
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })
	// take trims a shipment's lines to what is free, and books them out of free.
	take := func(s *ship, free func(k key) int, book func(k key, q int)) {
		var keep []*shLine
		for _, l := range s.lines {
			k := key{l.prod, s.w}
			if a := free(k); l.qty > a {
				l.qty = a
			}
			if l.qty > 0 {
				keep = append(keep, l)
				book(k, l.qty)
			}
		}
		s.lines = keep
	}
	for _, e := range events {
		if e.line != nil {
			stock[key{e.line.prod, e.w}] += e.line.received
		} else {
			take(ships[e.ship-1], func(k key) int { return stock[k] }, func(k key, q int) { stock[k] -= q })
		}
	}
	// Not yet picked up: still on the shelf, held for the shipment.
	reserved := map[key]int{}
	for _, s := range ships {
		if s.pickup.IsZero() {
			take(s, func(k key) int { return stock[k] - reserved[k] }, func(k key, q int) { reserved[k] += q })
		}
	}

	for _, k := range stockKeys {
		g.emit("stock_levels", scnRow{"id": g.id("stock_levels"), "product_id": g.ref("products", k.p), "warehouse_id": int64(k.w + 1), "counted_qty": countedQty[k],
			"counted_at": counted, "on_hand": stock[k], "reserved": reserved[k], "reorder_point": r.rangeI(1, 6) * 10})
		g.unit()
	}
	for _, o := range pos {
		id := g.id("purchase_orders")
		var total cents
		for _, l := range o.lines {
			total += l.cost * cents(l.ordered)
		}
		g.emit("purchase_orders", scnRow{"id": id, "po_number": fmt.Sprintf("PO-%08d", id), "supplier_id": int64(o.sup + 1), "warehouse_id": int64(o.w + 1),
			"ordered_at": o.ordered, "expected_on": o.expected, "status": o.status, "total": total})
		for _, l := range o.lines {
			var at any
			if !l.at.IsZero() {
				at = l.at
			}
			g.emit("po_lines", scnRow{"id": g.id("po_lines"), "po_id": id, "product_id": g.ref("products", l.prod), "qty_ordered": l.ordered, "qty_received": l.received,
				"unit_cost": l.cost, "received_at": at})
		}
		g.unit()
	}
	for _, s := range ships {
		if len(s.lines) == 0 {
			continue
		}
		c := lgsCarriers[s.carrier]
		wh := lgsWarehouses[s.w]
		dest := lgsDest[s.dest]
		id := g.id("shipments")
		type ev struct {
			at      time.Time
			st, loc string
		}
		evs := []ev{{s.created, "label_created", wh.city + ", " + wh.cc}}
		var shipped, delivered any
		if !s.pickup.IsZero() {
			evs = append(evs, ev{s.pickup, "picked_up", wh.city + ", " + wh.cc})
			shipped = s.pickup
			t := s.pickup
			days := float64(c.days) * (0.5 + 0.7*r.Float64())
			hops := r.rangeI(1, 3)
			step := time.Duration(days * 24 / float64(hops+1) * float64(time.Hour))
			returned := false
			for h := 0; h < hops; h++ {
				t = t.Add(step + time.Duration(r.Intn(60))*time.Minute).Truncate(time.Minute)
				evs = append(evs, ev{t, "in_transit", lgsHubs[r.Intn(len(lgsHubs))]})
				if h == 0 && r.pct(3) {
					t = t.Add(time.Duration(r.rangeI(6, 30)) * time.Hour).Truncate(time.Minute)
					evs = append(evs, ev{t, "exception", lgsHubs[r.Intn(len(lgsHubs))]})
					if r.pct(30) {
						t = t.Add(time.Duration(r.rangeI(24, 72)) * time.Hour).Truncate(time.Minute)
						evs = append(evs, ev{t, "returned", wh.city + ", " + wh.cc})
						returned = true
						break
					}
					t = t.Add(time.Duration(r.rangeI(24, 72)) * time.Hour)
				}
			}
			if !returned {
				day := dateOnly(t.Add(step))
				ofd := day.Add(time.Duration(7*60+r.Intn(180)) * time.Minute)
				if !ofd.After(t) {
					ofd = t.Add(time.Hour).Truncate(time.Minute)
				}
				evs = append(evs, ev{ofd, "out_for_delivery", dest.city + ", " + dest.cc})
				evs = append(evs, ev{ofd.Add(time.Duration(r.rangeI(30, 480)) * time.Minute), "delivered", dest.city + ", " + dest.cc})
			}
		}
		for len(evs) > 1 && evs[len(evs)-1].at.After(asOf) {
			evs = evs[:len(evs)-1]
		}
		last := evs[len(evs)-1]
		if last.st == "delivered" {
			delivered = last.at
		}
		g.emit("shipments", scnRow{"id": id, "tracking_no": fmt.Sprintf("%s%012d", c.code, permute(id, 1_000_000_000_000)), "warehouse_id": int64(s.w + 1),
			"carrier_id": int64(s.carrier + 1), "destination_city": dest.city, "destination_country": dest.cc, "created_at": s.created,
			"promised_on": dateOnly(s.created).AddDate(0, 0, c.days), "shipped_at": shipped, "delivered_at": delivered, "status": last.st})
		for _, l := range s.lines {
			g.emit("shipment_lines", scnRow{"id": g.id("shipment_lines"), "shipment_id": id, "product_id": g.ref("products", l.prod), "qty": l.qty})
		}
		for _, e := range evs {
			g.emit("shipment_events", scnRow{"id": g.id("shipment_events"), "shipment_id": id, "event_at": e.at, "status": e.st, "location": e.loc})
		}
		g.unit()
	}
}
