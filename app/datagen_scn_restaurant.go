package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// ------------------------------------------------------------- restaurant
//
// The restaurant scenario (catalog/scenarios/restaurant.yaml). It walks the calendar day by
// day: each location has a lunch and a dinner service, each with servers on shift; each
// table keeps a timeline of who sits at it, so a reservation or a walk-in only gets a table
// that is free; every order is taken by a server of that service and adds up to the cent.

var rstLocations = []struct {
	code, city string
	taxBP      int64 // tax in hundredths of a percent: 1025 = 10.25%
}{{"CHI", "Chicago", 1025}, {"AUS", "Austin", 825}, {"SEA", "Seattle", 1010}, {"DEN", "Denver", 881}, {"BOS", "Boston", 700}}

var rstRoles = []struct {
	role       string
	n          int
	rateLo, hi int64 // cents an hour
}{{"manager", 1, 3200, 4200}, {"chef", 2, 2800, 3800}, {"cook", 5, 1800, 2600}, {"server", 10, 1200, 1800}, {"host", 2, 1400, 1900}, {"bartender", 4, 1500, 2200}}

var rstMenu = []struct {
	category string
	dishes   []string
	lo, hi   int64 // price range in cents
	veg      int   // % vegetarian
}{
	{"Starters", splitList(`bruschetta calamari arancini crostini meatballs dumplings spring-rolls nachos tempura croquettes empanadas edamame`), 700, 1600, 45},
	{"Soups", splitList(`minestrone tomato-basil french-onion lentil chowder ramen pho gazpacho miso chili`), 600, 1400, 40},
	{"Salads", splitList(`caesar greek caprese nicoise cobb waldorf panzanella kale quinoa burrata beet`), 900, 1800, 70},
	{"Pasta", splitList(`carbonara bolognese pesto arrabbiata lasagna gnocchi ravioli cacio-e-pepe alfredo puttanesca vongole`), 1500, 2800, 40},
	{"Pizza", splitList(`margherita pepperoni quattro-formaggi diavola capricciosa marinara funghi prosciutto hawaiian veggie`), 1400, 2400, 40},
	{"Mains", splitList(`chicken-parmesan risotto shepherds-pie curry stir-fry paella tagine schnitzel burger tacos enchiladas`), 1800, 3400, 25},
	{"Grill", splitList(`ribeye sirloin lamb-chops pork-belly half-chicken brisket ribs skewers sausage veal-chop`), 2600, 5200, 0},
	{"Seafood", splitList(`salmon cod sea-bass tuna-steak shrimp scallops mussels lobster-roll fish-and-chips octopus`), 2200, 4800, 0},
	{"Sides", splitList(`fries mash greens rice roasted-vegetables garlic-bread coleslaw mac-and-cheese polenta onion-rings`), 400, 900, 90},
	{"Desserts", splitList(`tiramisu cheesecake panna-cotta brownie creme-brulee gelato apple-pie affogato cannoli sorbet`), 700, 1300, 95},
	{"Drinks", splitList(`espresso cappuccino iced-tea lemonade soda sparkling-water juice milkshake hot-chocolate latte`), 300, 800, 100},
	{"Cocktails", splitList(`negroni margarita old-fashioned mojito spritz martini daiquiri manhattan paloma mule`), 1100, 1700, 100},
}

var rstDishAdj = []string{"Classic", "House", "Rustic", "Smoked", "Spicy", "Chef's", "Garden", "Wood-fired", "Slow-cooked", "Crispy", "Grandma's", "Truffle"}

var rstIngredients = splitList(`
tomato onion garlic basil oregano parsley olive-oil butter cream milk egg flour rice pasta
mozzarella parmesan ricotta feta cheddar gorgonzola chicken beef pork lamb veal salmon cod
shrimp scallop mussel tuna octopus bacon prosciutto sausage potato carrot celery bell-pepper
chili mushroom spinach kale lettuce cucumber zucchini eggplant lemon lime orange apple
strawberry chocolate sugar honey vanilla coffee tea mint ginger soy-sauce miso coconut-milk
beans lentils chickpeas corn avocado cilantro thyme rosemary black-pepper salt vinegar
mustard mayonnaise breadcrumbs bread tortilla noodles stock wine beer rum gin vodka tequila
whiskey vermouth campari soda-water ice-cream mascarpone pistachio almond walnut pine-nut
`)

var rstNotes = []string{"no onions", "extra spicy", "gluten free please", "allergy: nuts", "sauce on the side", "well done",
	"medium rare", "allergy: shellfish", "no cheese", "extra napkins", "birthday candle", "dairy allergy"}

type rstDish struct {
	id    int64
	price cents
}

type rstTable struct {
	id    int64
	seats int
	busy  [][2]time.Time // occupied intervals, today only
}

func (t *rstTable) free(a, b time.Time) bool {
	for _, iv := range t.busy {
		if a.Before(iv[1]) && iv[0].Before(b) {
			return false
		}
	}
	return true
}

func scnRestaurant(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	day := 24 * time.Hour
	today := dateOnly(asOf)

	// Locations and their tables.
	type loc struct {
		id     int64
		taxBP  int64
		tables []*rstTable
	}
	var locs []loc
	brand := []string{"Saffron Table", "Olive & Ember", "The Copper Pot"}[r.Intn(3)]
	for _, l := range rstLocations {
		id := g.id("locations")
		g.emit("locations", scnRow{"id": id, "code": l.code, "name": brand + " " + l.city, "city": l.city,
			"tax_pct": cents(l.taxBP), "opened_on": dateOnly(r.between(asOf.AddDate(-12, 0, 0), asOf.AddDate(-1, 0, 0)))})
		lc := loc{id: id, taxBP: l.taxBP}
		for no := 1; no <= 30; no++ {
			seats := []int{2, 4, 6, 8}[r.weighted(35, 40, 15, 10)]
			tid := g.id("dining_tables")
			g.emit("dining_tables", scnRow{"id": tid, "location_id": id, "table_no": no, "seats": seats,
				"area": r.pickW("indoor", 60, "patio", 25, "bar", 15)})
			lc.tables = append(lc.tables, &rstTable{id: tid, seats: seats})
		}
		g.unit()
		locs = append(locs, lc)
	}

	// Staff: the same team shape at every location.
	servers := make([][]int64, len(locs))
	for li, l := range locs {
		for _, ro := range rstRoles {
			for k := 0; k < ro.n; k++ {
				p := r.person()
				id := g.id("staff")
				g.emit("staff", scnRow{"id": id, "location_id": l.id, "first_name": p.First, "last_name": p.Last, "role": ro.role,
					"hourly_rate": cents(r.rangeI(int(ro.rateLo), int(ro.hi))), "hired_on": dateOnly(r.between(asOf.AddDate(-8, 0, 0), asOf.AddDate(0, -7, 0)))})
				g.unit()
				if ro.role == "server" {
					servers[li] = append(servers[li], id)
				}
			}
		}
	}

	// Suppliers, ingredients and each location's stock of them.
	for i := 0; i < 40; i++ {
		var name string
		for name == "" || !g.uniq("supplier", name) {
			name = pick(r.Rand, lastNames) + " " + pick(r.Rand, []string{"Foods", "Produce", "Meats", "Dairy", "Seafood", "Beverages", "Bakery", "Provisions"})
		}
		id := g.id("suppliers")
		g.emit("suppliers", scnRow{"id": id, "name": name, "email": fmt.Sprintf("orders@%s.example.com", strings.ReplaceAll(slugify(name), "-", "")),
			"phone": phoneFor(r.Rand, countryByISO2["US"])})
		g.unit()
	}
	type ingr struct {
		id   int64
		unit string
		cost float64 // cents a unit
	}
	var ingrs []ingr
	for _, name := range rstIngredients {
		unit := r.pickW("g", 60, "ml", 25, "piece", 15)
		cost := map[string]float64{"g": 0.5 + r.Float64()*4, "ml": 0.2 + r.Float64()*3, "piece": 10 + r.Float64()*150}[unit]
		id := g.id("ingredients")
		g.emit("ingredients", scnRow{"id": id, "supplier_id": int64(1 + r.Intn(40)), "name": strings.ReplaceAll(name, "-", " "), "unit": unit,
			"cost_per_unit": scnDec4(math.Round(cost * 100))})
		g.unit()
		ingrs = append(ingrs, ingr{id, unit, cost})
	}
	for _, l := range locs {
		for _, in := range ingrs {
			reorder := map[string]float64{"g": 2000, "ml": 3000, "piece": 40}[in.unit] * (0.5 + r.Float64())
			onHand := reorder * (0.3 + 3*r.Float64())
			if r.pct(10) {
				onHand = reorder * r.Float64() * 0.9
			}
			g.emit("inventory", scnRow{"location_id": l.id, "ingredient_id": in.id, "on_hand": cents(math.Round(onHand * 100)), "reorder_level": cents(math.Round(reorder * 100))})
			g.unit()
		}
	}

	// The menu, with each dish's recipe.
	var dishes []rstDish
	for ci, c := range rstMenu {
		cid := g.id("menu_categories")
		g.emit("menu_categories", scnRow{"id": cid, "name": c.category, "position": ci + 1})
		g.unit()
		for _, d := range c.dishes {
			name := titleCase(strings.ReplaceAll(d, "-", " "))
			if !g.uniq("dish", name) {
				name = pick(r.Rand, rstDishAdj) + " " + name
				if !g.uniq("dish", name) {
					continue
				}
			}
			id := g.id("menu_items")
			price := r.priceEnding(cents(r.rangeI(int(c.lo), int(c.hi))))
			g.emit("menu_items", scnRow{"id": id, "category_id": cid, "name": name, "price": price,
				"is_vegetarian": r.pct(float64(c.veg)), "is_available": r.pct(95)})
			used := map[int]bool{}
			for k, n := 0, r.rangeI(3, 7); k < n; k++ {
				ii := r.Intn(len(ingrs))
				if used[ii] {
					continue
				}
				used[ii] = true
				q := map[string]float64{"g": 20 + r.Float64()*250, "ml": 10 + r.Float64()*150, "piece": float64(1 + r.Intn(3))}[ingrs[ii].unit]
				g.emit("recipe_items", scnRow{"menu_item_id": id, "ingredient_id": ingrs[ii].id, "quantity": cents(math.Round(q * 100))})
			}
			g.unit()
			dishes = append(dishes, rstDish{id, price})
		}
	}
	dishZ := newZipf(r, len(dishes), 0.9)
	dishRank := r.Perm(len(dishes))

	// Shifts: lunch 10:00–16:00 and dinner 16:00–23:00 every day of the last six months.
	perService := min(10, max(2, int(math.Round(2*g.scale))))
	type service struct {
		start, end time.Time
		servers    []int64
	}
	shiftsOf := func(li int, d time.Time) [2]service {
		var out [2]service
		for si, h := range [][2]int{{10, 16}, {16, 23}} {
			sv := service{start: d.Add(time.Duration(h[0]) * time.Hour), end: d.Add(time.Duration(h[1]) * time.Hour)}
			for _, k := range r.Perm(len(servers[li]))[:perService] {
				sv.servers = append(sv.servers, servers[li][k])
			}
			out[si] = sv
		}
		return out
	}
	first := today.AddDate(0, 0, -180)

	// Reservations reach two weeks ahead; orders stop at the data set's date.
	resPerDay := float64(g.n(10000)) / float64(len(locs)*194)
	walkPerDay := math.Max(0, float64(g.n(30000))/float64(len(locs)*181)-resPerDay*0.82)
	for d := first; !d.After(today.AddDate(0, 0, 14)); d = d.Add(day) {
		past := !d.After(today)
		for li := range locs {
			l := &locs[li]
			for _, t := range l.tables {
				t.busy = t.busy[:0]
			}
			var svc [2]service
			if past {
				svc = shiftsOf(li, d)
				for _, sv := range svc {
					if !sv.start.Before(asOf) {
						continue
					}
					for _, sid := range sv.servers {
						g.emit("shifts", scnRow{"id": g.id("shifts"), "staff_id": sid, "location_id": l.id, "starts_at": sv.start, "ends_at": sv.end})
						g.unit()
					}
				}
			}
			// seat finds a free table with enough seats, the smallest first.
			seat := func(party int, a, b time.Time) *rstTable {
				var fit []*rstTable
				for _, t := range l.tables {
					if t.seats >= party && t.free(a, b) {
						fit = append(fit, t)
					}
				}
				if len(fit) == 0 {
					return nil
				}
				sort.SliceStable(fit, func(i, j int) bool { return fit[i].seats < fit[j].seats })
				t := fit[r.Intn(min(3, len(fit)))]
				t.busy = append(t.busy, [2]time.Time{a, b})
				return t
			}
			type sitting struct {
				table   *rstTable
				resID   any
				at      time.Time
				party   int
				minutes int
			}
			var sittings []sitting
			// Reservations.
			for k, n := 0, poisson(r, resPerDay); k < n; k++ {
				party := []int{2, 3, 4, 5, 6, 7, 8}[r.weighted(40, 20, 20, 8, 7, 3, 2)]
				lunch := r.pct(30)
				var at time.Time
				if lunch {
					at = d.Add(11*time.Hour + 30*time.Minute + time.Duration(r.Intn(11))*15*time.Minute)
				} else {
					at = d.Add(17*time.Hour + 30*time.Minute + time.Duration(r.Intn(15))*15*time.Minute)
				}
				minutes := 90
				if party > 4 {
					minutes = 120
				}
				status := "booked"
				if at.Before(asOf) {
					status = r.pickW("completed", 82, "cancelled", 10, "no_show", 8)
				}
				var t *rstTable
				if status == "cancelled" {
					// A cancelled booking had a table, which is free again.
					for _, cand := range l.tables {
						if cand.seats >= party {
							t = cand
							break
						}
					}
				} else {
					t = seat(party, at, at.Add(time.Duration(minutes)*time.Minute))
				}
				if t == nil {
					continue
				}
				p := r.person()
				created := at.Add(-time.Duration(30*time.Minute) - time.Duration(r.Float64()*float64(30*day)))
				if created.After(asOf) {
					created = asOf.Add(-time.Minute)
				}
				id := g.id("reservations")
				g.emit("reservations", scnRow{"id": id, "location_id": l.id, "table_id": t.id, "customer_name": p.First + " " + p.Last,
					"phone": phoneFor(r.Rand, countryByISO2["US"]), "party_size": party, "reserved_for": at, "duration_minutes": minutes,
					"status": status, "created_at": created.Truncate(time.Second)})
				g.unit()
				if status == "completed" {
					sittings = append(sittings, sitting{t, id, at.Add(time.Duration(r.Intn(15)) * time.Minute), party, minutes})
				}
			}
			if !past {
				continue
			}
			// Walk-ins and takeaway.
			for k, n := 0, poisson(r, walkPerDay); k < n; k++ {
				lunch := r.pct(35)
				var at time.Time
				if lunch {
					at = d.Add(11*time.Hour + time.Duration(r.Float64()*float64(4*time.Hour)))
				} else {
					at = d.Add(17*time.Hour + time.Duration(r.Float64()*float64(5*time.Hour)))
				}
				at = at.Truncate(time.Second)
				if r.pct(25) {
					sittings = append(sittings, sitting{nil, nil, at, 1 + r.Intn(3), 0})
					continue
				}
				party := []int{1, 2, 3, 4, 5, 6}[r.weighted(15, 45, 15, 15, 6, 4)]
				minutes := 45 + r.Intn(46)
				if t := seat(party, at, at.Add(time.Duration(minutes)*time.Minute)); t != nil {
					sittings = append(sittings, sitting{t, nil, at, party, minutes})
				}
			}
			sort.SliceStable(sittings, func(i, j int) bool { return sittings[i].at.Before(sittings[j].at) })
			for _, s := range sittings {
				if !s.at.Before(asOf) {
					continue
				}
				sv := svc[0]
				if !s.at.Before(svc[0].end) {
					sv = svc[1]
				}
				if len(sv.servers) == 0 || s.at.Before(sv.start) || !s.at.Before(sv.end) {
					continue
				}
				rstOrder(g, l.id, l.taxBP, s.table, s.resID, sv.servers[r.Intn(len(sv.servers))], s.at, s.party, s.minutes, dishes, dishZ, dishRank, asOf)
			}
		}
	}
}

// rstOrder writes one order with its lines and payments.
func rstOrder(g *scnGen, locID, taxBP int64, table *rstTable, resID any, server int64, opened time.Time, party, minutes int,
	dishes []rstDish, dishZ *zipf, dishRank []int, asOf time.Time) {
	r := g.r
	id := g.id("orders")
	var tableID any
	if table != nil {
		tableID = table.id
	}
	// Lines.
	var sub cents
	type line struct {
		dish  int
		qty   int
		notes any
	}
	var lines []line
	n := max(1, min(8, int(math.Round(float64(party)*1.4))+r.Intn(2)-1))
	for k := 0; k < n; k++ {
		var notes any
		if r.pct(8) {
			notes = pick(r.Rand, rstNotes)
		}
		lines = append(lines, line{dishRank[dishZ.sample(r)], 1 + r.weighted(80, 15, 5), notes})
	}
	for _, ln := range lines {
		sub += dishes[ln.dish].price * cents(ln.qty)
	}
	tax := cents((int64(sub)*taxBP + 5000) / 10000)
	status := r.pickW("paid", 98, "voided", 2)
	closed := opened.Add(time.Duration(max(10, minutes-r.Intn(15))) * time.Minute)
	if table == nil {
		closed = opened.Add(time.Duration(5+r.Intn(16)) * time.Minute)
	}
	if !closed.Before(asOf) {
		status = "open"
	}
	method := r.pickW("card", 70, "cash", 18, "mobile", 12)
	var tip cents
	if status == "paid" && method != "cash" {
		pct := 10 + r.Float64()*12
		if table == nil {
			pct = r.Float64() * 10
		}
		tip = cents(math.Round(float64(sub) * pct / 100))
	}
	total := sub + tax + tip
	var closedAt any
	if status != "open" {
		closedAt = closed
	}
	g.emit("orders", scnRow{"id": id, "location_id": locID, "table_id": tableID, "reservation_id": resID, "server_id": server,
		"status": status, "opened_at": opened, "closed_at": closedAt, "subtotal": sub, "tax": tax, "tip": tip, "total": total})
	for _, ln := range lines {
		d := dishes[ln.dish]
		g.emit("order_items", scnRow{"id": g.id("order_items"), "order_id": id, "menu_item_id": d.id, "quantity": ln.qty,
			"unit_price": d.price, "line_total": d.price * cents(ln.qty), "notes": ln.notes})
	}
	if status == "paid" {
		if r.pct(10) && total > 200 {
			part := cents(int64(total) * int64(30+r.Intn(41)) / 100)
			g.emit("payments", scnRow{"id": g.id("payments"), "order_id": id, "method": method, "amount": part, "paid_at": closed})
			g.emit("payments", scnRow{"id": g.id("payments"), "order_id": id, "method": r.pickW("card", 80, "cash", 20), "amount": total - part, "paid_at": closed})
		} else {
			g.emit("payments", scnRow{"id": g.id("payments"), "order_id": id, "method": method, "amount": total, "paid_at": closed})
		}
	}
	g.unit()
}

// poisson draws a count with mean m.
func poisson(r *randSrc, m float64) int {
	if m <= 0 {
		return 0
	}
	if m > 30 {
		return max(0, int(math.Round(m+math.Sqrt(m)*r.NormFloat64())))
	}
	l, k, p := math.Exp(-m), 0, 1.0
	for {
		p *= r.Float64()
		if p <= l {
			return k
		}
		k++
	}
}

// scnDec4 is a decimal with four places, held as ten-thousandths.
type scnDec4 int64

func (d scnDec4) String() string {
	v, neg := int64(d), ""
	if v < 0 {
		neg, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%04d", neg, v/10000, v%10000)
}
