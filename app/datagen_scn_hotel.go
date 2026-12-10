package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// ------------------------------------------------------------- hotel
//
// The hotel scenario (catalog/scenarios/hotel.yaml). Each room's calendar is walked from a
// year ago to two months ahead, stay after stay with a gap between, so two live bookings of
// a room never share a night; a cancelled booking does not hold the room, so the next stay
// may take its nights. Status, payments and the departure cleaning follow from the dates.

var hotelTypes = []struct {
	name     string
	capacity int
	factor   float64 // of the hotel's base rate
	share    int     // of the rooms
}{{"Standard", 2, 1, 50}, {"Deluxe", 3, 1.4, 25}, {"Family", 5, 1.7, 15}, {"Suite", 4, 2.6, 10}}

func scnHotel(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	today := dateOnly(asOf)
	day := 24 * time.Hour

	type rtype struct {
		id       int64
		capacity int
		rate     cents
	}
	type room struct {
		id    int64
		hotel int64
		t     rtype
	}
	var rooms []room
	cities := []struct{ code, city string }{{"NYC", "New York"}, {"LAX", "Los Angeles"}, {"MIA", "Miami"}, {"CHI", "Chicago"}, {"SFO", "San Francisco"}, {"BOS", "Boston"}}
	perHotel := max(10, int(math.Round(60*g.scale)))
	for _, c := range cities {
		hid := g.id("hotels")
		stars := 3 + r.Intn(3)
		g.emit("hotels", scnRow{"id": hid, "code": c.code, "name": "Harborview " + c.city, "city": c.city, "stars": stars})
		var types []rtype
		var weights []float64
		for _, ht := range hotelTypes {
			id := g.id("room_types")
			rate := r.priceEnding(cents(math.Round(float64(6000+stars*2500) * ht.factor * (0.9 + 0.2*r.Float64()))))
			g.emit("room_types", scnRow{"id": id, "hotel_id": hid, "name": ht.name, "capacity": ht.capacity, "base_rate": rate})
			types = append(types, rtype{id, ht.capacity, rate})
			weights = append(weights, float64(ht.share))
		}
		g.unit()
		perFloor := 20
		for k := 0; k < perHotel; k++ {
			floor := 1 + k/perFloor
			t := types[r.weighted(weights...)]
			id := g.id("rooms")
			g.emit("rooms", scnRow{"id": id, "hotel_id": hid, "room_type_id": t.id, "number": fmt.Sprintf("%d%02d", floor, k%perFloor+1),
				"floor": floor, "out_of_service": r.pct(2)})
			g.unit()
			rooms = append(rooms, room{id, hid, t})
		}
	}

	// Guests, all of them registered before the window opens.
	ng := g.n(8000)
	for i := 0; i < ng; i++ {
		p := r.person()
		id := g.id("guests")
		var phone any
		if !r.pct(15) {
			phone = phoneFor(r.Rand, countryByISO2["US"])
		}
		g.emit("guests", scnRow{"id": id, "first_name": p.First, "last_name": p.Last, "email": emailAt(p, id, sampleDomain(r.Rand)),
			"phone": phone, "country_code": r.pickW("US", 60, "CA", 8, "GB", 8, "DE", 5, "FR", 5, "MX", 5, "JP", 4, "BR", 3, "AU", 2),
			"loyalty_tier": r.pickW("none", 70, "silver", 18, "gold", 9, "platinum", 3),
			"created_at":   r.between(asOf.AddDate(-6, 0, 0), asOf.AddDate(-1, 0, -1)).Truncate(time.Second)})
		g.unit()
	}
	guestZ := newZipf(r, ng, 0.8)
	guestRank := r.Perm(ng)

	type departure struct {
		room int64
		on   time.Time
	}
	var departures []departure
	staff := make([]string, 12)
	for i := range staff {
		p := r.person()
		staff[i] = p.First + " " + p.Last
	}
	start, end := today.AddDate(-1, 0, 0), today.AddDate(0, 2, 0)
	for _, rm := range rooms {
		d := start.Add(time.Duration(r.Intn(5)) * day)
		for d.Before(end) {
			nights := []int{1, 2, 3, 4, 5, 7, 10}[r.weighted(25, 25, 18, 10, 8, 8, 6)]
			in, out := d, d.AddDate(0, 0, nights)
			adults := 1 + r.Intn(min(2, rm.t.capacity))
			children := 0
			if room := rm.t.capacity - adults; room > 0 && r.pct(30) {
				children = 1 + r.Intn(room)
			}
			// The rate: the type's, more in summer and December, more with a weekend in it.
			f := 1.0
			if m := in.Month(); m >= time.June && m <= time.August {
				f = 1.3
			} else if m == time.December {
				f = 1.2
			}
			for k := 0; k < nights; k++ {
				if wd := in.AddDate(0, 0, k).Weekday(); wd == time.Friday || wd == time.Saturday {
					f += 0.04
				}
			}
			rate := r.priceEnding(cents(math.Round(float64(rm.t.rate) * f)))
			total := rate * cents(nights)
			lead := time.Hour + time.Duration(r.ExpFloat64()*float64(25*day))
			created := in.Add(-lead).Truncate(time.Second)
			if created.After(asOf) {
				created = asOf.Add(-time.Duration(1+r.Intn(3600)) * time.Second)
			}
			var status string
			switch {
			case r.pct(8):
				status = "cancelled"
			case !out.After(today):
				status = r.pickW("checked_out", 98, "no_show", 2)
			case !in.After(today):
				status = "checked_in"
			default:
				status = "confirmed"
			}
			id := g.id("bookings")
			g.emit("bookings", scnRow{"id": id, "guest_id": g.ref("guests", guestRank[guestZ.sample(r)]), "hotel_id": rm.hotel, "room_id": rm.id,
				"check_in": in, "check_out": out, "adults": adults, "children": children, "status": status,
				"channel": r.pickW("direct", 35, "ota", 45, "phone", 8, "corporate", 12), "nightly_rate": rate, "total": total, "created_at": created})
			pay := func(amount cents, at time.Time) {
				if at.After(asOf) {
					at = asOf.Add(-time.Minute)
				}
				g.emit("payments", scnRow{"id": g.id("payments"), "booking_id": id, "amount": amount,
					"method": r.pickW("card", 80, "cash", 6, "transfer", 9, "voucher", 5), "paid_at": at.Truncate(time.Second)})
			}
			switch status {
			case "checked_out":
				if r.pct(30) {
					dep := total / 5
					pay(dep, created.Add(time.Hour))
					pay(total-dep, out.Add(10*time.Hour))
				} else {
					pay(total, out.Add(10*time.Hour))
				}
				departures = append(departures, departure{rm.id, out})
			case "checked_in":
				pay(total/2, in.Add(15*time.Hour))
			case "confirmed":
				if r.pct(40) {
					pay(total/5, created.Add(time.Hour))
				}
			case "no_show":
				pay(rate, in.Add(day+10*time.Hour))
			}
			g.unit()
			if status == "cancelled" {
				continue // the room stays free for those nights
			}
			d = out.Add(time.Duration(math.Round(r.ExpFloat64()*2)) * day)
		}
	}

	// Housekeeping: a cleaning on every departure, and a deep clean now and then.
	sort.SliceStable(departures, func(i, j int) bool { return departures[i].on.Before(departures[j].on) })
	task := func(roomID int64, on time.Time, kind string) {
		status, by := "done", any(staff[r.Intn(len(staff))])
		if !on.Before(today) && r.pct(50) {
			status, by = "pending", nil
		}
		g.emit("housekeeping", scnRow{"id": g.id("housekeeping"), "room_id": roomID, "task_date": on, "kind": kind, "status": status, "done_by": by})
		g.unit()
	}
	for _, dp := range departures {
		task(dp.room, dp.on, "clean")
	}
	for _, rm := range rooms {
		for m := start; m.Before(today); m = m.AddDate(0, 1, 0) {
			if r.pct(60) {
				task(rm.id, m.AddDate(0, 0, r.Intn(28)), r.pickW("deep_clean", 70, "inspection", 30))
			}
		}
	}
}
