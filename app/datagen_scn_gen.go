package main

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"
)

// datagen_scn_gen.go — the row generators of the scenarios. Each one makes its rows in a
// fixed order from one random source, so a seed reproduces every value; it emits a parent
// and the rows that belong to it together, as one unit (see scnSink).

// ------------------------------------------------------------- helpers

type randSrc struct{ *rand.Rand }

func newRandSrc(seed int64) *randSrc { return &randSrc{rand.New(rand.NewSource(seed))} }

// rangeI is a whole number in [lo, hi].
func (r *randSrc) rangeI(lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return lo + r.Intn(hi-lo+1)
}

// pct is true p percent of the time.
func (r *randSrc) pct(p float64) bool { return r.Float64()*100 < p }

// weighted picks an index by weight.
func (r *randSrc) weighted(w ...float64) int { return weightedPick(r.Rand, w) }

// pickW picks a value by weight from "value:weight" pairs.
func (r *randSrc) pickW(pairs ...any) string {
	var vals []string
	var w []float64
	for i := 0; i+1 < len(pairs); i += 2 {
		vals = append(vals, pairs[i].(string))
		w = append(w, toF(pairs[i+1]))
	}
	return vals[r.weighted(w...)]
}

func toF(v any) float64 {
	switch x := v.(type) {
	case int:
		return float64(x)
	case float64:
		return x
	}
	return 0
}

// between is a time in [a, b].
func (r *randSrc) between(a, b time.Time) time.Time {
	if !b.After(a) {
		return a
	}
	return a.Add(time.Duration(r.Int63n(int64(b.Sub(a)) + 1))).Truncate(time.Second)
}

// recent is a time in [a, b], more likely near b.
func (r *randSrc) recent(a, b time.Time) time.Time {
	if !b.After(a) {
		return a
	}
	u := math.Pow(r.Float64(), 2)
	return b.Add(-time.Duration(u * float64(b.Sub(a)))).Truncate(time.Second)
}

func (r *randSrc) dur(lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return lo + time.Duration(r.Int63n(int64(hi-lo)))
}

// lognormCents is a log-normal amount around median, clamped to [lo, hi], in cents.
func (r *randSrc) lognormCents(median, sigma, lo, hi float64) cents {
	v := median * math.Exp(r.NormFloat64()*sigma)
	v = math.Min(math.Max(v, lo), hi)
	return cents(math.Round(v * 100))
}

// priceEnding makes a price end in .99, .49 or .00 most of the time.
func (r *randSrc) priceEnding(c cents) cents {
	whole := int64(c) / 100
	switch r.Intn(4) {
	case 0:
		return cents(whole*100 + 99)
	case 1:
		return cents(whole*100 + 49)
	case 2:
		return cents(whole * 100)
	}
	return c
}

// person is a name and gender.
func (r *randSrc) person() personRec {
	p := personRec{Last: pick(r.Rand, lastNames)}
	switch x := r.Intn(100); {
	case x < 48:
		p.First, p.Gender = pick(r.Rand, firstNamesF), "F"
	case x < 96:
		p.First, p.Gender = pick(r.Rand, firstNamesM), "M"
	default:
		p.First, p.Gender = pick(r.Rand, firstNames), "X"
	}
	return p
}

// emailAt is first.last + id at the domain: unique because the id is.
func emailAt(p personRec, id int64, domain string) string {
	return strings.ReplaceAll(slugify(p.First), "-", "") + "." + strings.ReplaceAll(slugify(p.Last), "-", "") + strconv.FormatInt(id, 10) + "@" + domain
}

// zipf samples ranks 0..n-1 with weight 1/(rank+1)^s, over a shuffled order so the heavy
// ones are not simply the first rows.
type zipf struct {
	cum   []float64
	order []int
}

func newZipf(r *randSrc, n int, s float64) *zipf {
	z := &zipf{cum: make([]float64, n), order: r.Perm(n)}
	sum := 0.0
	for i := 0; i < n; i++ {
		sum += 1 / math.Pow(float64(i+1), s)
		z.cum[i] = sum
	}
	return z
}

func (z *zipf) sample(r *randSrc) int {
	u := r.Float64() * z.cum[len(z.cum)-1]
	i := sort.SearchFloat64s(z.cum, u)
	if i >= len(z.cum) {
		i = len(z.cum) - 1
	}
	return z.order[i]
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func maxT(ts ...time.Time) time.Time {
	m := ts[0]
	for _, t := range ts[1:] {
		if t.After(m) {
			m = t
		}
	}
	return m
}

func minT(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// ------------------------------------------------------------- starter

func scnStarter(g *scnGen) {
	r := g.r
	nc := g.n(1000)
	created := make(map[int64]time.Time, nc)
	for i := 0; i < nc; i++ {
		id := g.id("customers")
		p := r.person()
		var city any = pick(r.Rand, cities)
		if r.pct(5) {
			city = nil
		}
		t := r.recent(g.asOf.AddDate(-3, 0, 0), g.asOf)
		created[id] = t
		g.emit("customers", scnRow{"id": id, "name": p.First + " " + p.Last, "email": emailAt(p, id, sampleDomain(r.Rand)), "city": city, "created_at": t})
		g.unit()
	}
	z := newZipf(r, nc, 1.1)
	for i, no := 0, g.n(5000); i < no; i++ {
		cid := g.ref("customers", z.sample(r))
		g.emit("orders", scnRow{"id": g.id("orders"), "customer_id": cid,
			"amount":     r.lognormCents(48, 0.9, 5, 2500),
			"status":     r.pickW("completed", 78, "pending", 8, "shipped", 6, "cancelled", 5, "refunded", 3),
			"ordered_at": r.between(created[cid], g.asOf)})
		g.unit()
	}
}

// ------------------------------------------------------------- ecommerce

var ecomCategories = []struct {
	root     string
	children []string
	nouns    []string
	option   string
}{
	{"Electronics", []string{"Phones", "Laptops", "Audio", "Cameras"}, splitList("Phone Laptop Headphones Speaker Camera Charger Tablet Earbuds Monitor Router"), "Color"},
	{"Home & Kitchen", []string{"Cookware", "Furniture", "Bedding", "Lighting"}, splitList("Skillet Kettle Chair Lamp Pillow Blanket Knife_Set Mug Shelf Duvet"), "Color"},
	{"Clothing", []string{"Men", "Women", "Kids", "Shoes"}, splitList("Jacket Shirt Sneakers Hoodie Jeans Dress Scarf Boots Sweater Cap"), "Size"},
	{"Sports & Outdoors", []string{"Fitness", "Camping", "Cycling", "Team Sports"}, splitList("Tent Yoga_Mat Helmet Dumbbell Backpack Water_Bottle Ball Racket Sleeping_Bag Jersey"), "Color"},
	{"Books", []string{"Fiction", "Non-fiction", "Children's Books", "Comics"}, splitList("Novel Guide Cookbook Atlas Memoir Anthology Workbook Picture_Book Graphic_Novel Handbook"), "Format"},
	{"Beauty", []string{"Skincare", "Makeup", "Haircare", "Fragrance"}, splitList("Serum Moisturizer Lipstick Shampoo Conditioner Perfume Cleanser Mascara Sunscreen Hair_Oil"), "Size"},
	{"Toys", []string{"Board Games", "Puzzles", "Building Sets", "Dolls"}, splitList("Board_Game Puzzle Building_Set Doll Robot Kite Plush_Bear Train_Set Card_Game Marble_Run"), "Color"},
	{"Grocery", []string{"Coffee & Tea", "Snacks", "Pantry", "Beverages"}, splitList("Coffee_Beans Green_Tea Granola Olive_Oil Pasta Crackers Honey Sparkling_Water Chocolate Rice"), "Pack"},
}

var ecomOptionValues = map[string][]string{
	"Size":   {"XS", "S", "M", "L", "XL", "XXL"},
	"Format": {"Paperback", "Hardcover", "E-book", "Audiobook"},
	"Pack":   {"1-pack", "3-pack", "6-pack", "12-pack"},
	"Color":  colorNames,
}

// ecomBrands are 60 invented brands.
var ecomBrands = func() []string {
	pre := splitList("Nor Vel Ark Lum Zen Kai Ori Sol Tera Vox")
	suf := splitList("dex ora ix wave line ware")
	var out []string
	for _, p := range pre {
		for _, s := range suf {
			out = append(out, p+s)
		}
	}
	return out
}()

var ecomCarriers = []struct{ name, pattern string }{
	{"Swiftline", "SWL[0-9]{12}"}, {"Parcelpoint", "PP[A-Z]{2}[0-9]{10}"}, {"Northpost", "NP[0-9]{9}[A-Z]{2}"},
	{"BlueArrow Freight", "BAF-[0-9]{10}"}, {"Cargo Cloud", "CC[0-9]{14}"}, {"Waypoint Express", "WPX[0-9]{11}"},
}

type ecomCustomer struct {
	created   time.Time
	country   *countryRec
	addresses []int64
	def       int64
	taxPct    float64
}

type ecomVariant struct {
	id, product int64
	price       cents
	sku, name   string
	active      bool
}

type ecomCoupon struct {
	id       int64
	percent  bool
	value    cents
	from, to time.Time
}

func scnEcommerce(g *scnGen) {
	r := g.r
	asOf := g.asOf

	// Categories: 8 roots, 4 children each; products go to the leaves.
	type leaf struct {
		id   int64
		root int
	}
	var leaves []leaf
	for ri, c := range ecomCategories {
		rid := g.id("categories")
		g.emit("categories", scnRow{"id": rid, "parent_id": nil, "name": c.root, "slug": slugify(c.root), "position": ri + 1})
		g.unit()
		for ci, ch := range c.children {
			id := g.id("categories")
			g.emit("categories", scnRow{"id": id, "parent_id": rid, "name": ch, "slug": slugify(ch), "position": ci + 1})
			g.unit()
			leaves = append(leaves, leaf{id, ri})
		}
	}

	// Warehouses.
	whs := []struct{ code, name, city, cc string }{
		{"AUS", "Austin Fulfillment Center", "Austin", "US"}, {"RTM", "Rotterdam Hub", "Rotterdam", "NL"}, {"SIN", "Singapore Distribution Center", "Singapore", "SG"},
	}
	for _, w := range whs {
		g.emit("warehouses", scnRow{"id": g.id("warehouses"), "code": w.code, "name": w.name, "city": w.city, "country_code": w.cc})
		g.unit()
	}

	// Coupons.
	var coupons []ecomCoupon
	for i := 0; i < 50; i++ {
		id := g.id("coupons")
		var code string
		for code == "" || !g.uniq("coupon", code) {
			code = patternString(r.Rand, "[A-Z]{4,8}[0-9]{2}")
		}
		cp := ecomCoupon{id: id, percent: r.pct(70)}
		if cp.percent {
			cp.value = cents([]int64{5, 10, 15, 20, 25}[r.Intn(5)] * 100)
		} else {
			cp.value = cents(r.rangeI(500, 5000))
		}
		cp.from = dateOnly(r.between(asOf.AddDate(-3, 0, 0), asOf.AddDate(0, 0, -7)))
		cp.to = cp.from.AddDate(0, 0, r.rangeI(7, 90))
		var maxUses any
		if !r.pct(40) {
			maxUses = r.rangeI(50, 5000)
		}
		kind := "fixed"
		if cp.percent {
			kind = "percent"
		}
		today := dateOnly(asOf)
		g.emit("coupons", scnRow{"id": id, "code": code, "kind": kind, "value": cp.value, "valid_from": cp.from, "valid_to": cp.to,
			"max_uses": maxUses, "is_active": !today.Before(cp.from) && !today.After(cp.to)})
		g.unit()
		coupons = append(coupons, cp)
	}

	// Customers and their addresses.
	nc := g.n(2000)
	customers := make(map[int64]ecomCustomer, nc)
	addrCountry := map[int64]*countryRec{}
	for i := 0; i < nc; i++ {
		id := g.id("customers")
		p := r.person()
		home := locations[r.Intn(len(locations))]
		cu := ecomCustomer{country: home.Country}
		cu.created = r.recent(asOf.AddDate(-4, 0, 0), asOf.AddDate(0, 0, -1))
		var phone, lastLogin any
		if !r.pct(20) {
			phone = phoneFor(r.Rand, home.Country)
		}
		updated := cu.created
		if !r.pct(15) {
			t := r.recent(cu.created, asOf)
			lastLogin, updated = t, t
		}
		g.emit("customers", scnRow{"id": id, "email": emailAt(p, id, sampleDomain(r.Rand)), "first_name": p.First, "last_name": p.Last,
			"phone": phone, "status": r.pickW("active", 90, "pending", 5, "disabled", 5), "marketing_opt_in": r.pct(40),
			"created_at": cu.created, "last_login_at": lastLogin, "updated_at": updated})
		locs := locationsIn(home.Country.ISO2)
		na := []int{1, 2, 3}[r.weighted(60, 30, 10)]
		labels := []string{"home", "work", "other"}
		for k := 0; k < na; k++ {
			aid := g.id("addresses")
			l := locs[r.Intn(len(locs))]
			recipient := p.First + " " + p.Last
			if k > 0 && r.pct(10) {
				q := r.person()
				recipient = q.First + " " + q.Last
			}
			var line2 any
			if !r.pct(80) {
				line2 = fmt.Sprintf("%s %d", []string{"Apt", "Suite", "Unit", "Floor"}[r.Intn(4)], r.rangeI(1, 40))
			}
			postal := l.Country.Postal
			if postal == "" {
				postal = "[0-9]{5}"
			}
			g.emit("addresses", scnRow{"id": aid, "customer_id": id, "label": labels[k], "recipient": recipient,
				"line1": fmt.Sprintf("%d %s", r.rangeI(1, 9999), pick(r.Rand, streets)), "line2": line2,
				"city": l.City, "region": l.Region, "postal_code": patternString(r.Rand, postal), "country_code": l.Country.ISO2,
				"is_default": k == 0, "created_at": r.between(cu.created, minT(cu.created.AddDate(0, 6, 0), asOf))})
			cu.addresses = append(cu.addresses, aid)
			addrCountry[aid] = l.Country
		}
		cu.def = cu.addresses[0]
		customers[id] = cu
		g.unit()
	}

	// Products, variants and stock.
	np := g.n(1000)
	var variants []ecomVariant
	var activeVariants []int
	leafZipf := newZipf(r, len(leaves), 0.8)
	for i := 0; i < np; i++ {
		id := g.id("products")
		lf := leaves[leafZipf.sample(r)]
		cat := ecomCategories[lf.root]
		var sku string
		for sku == "" || !g.uniq("sku", sku) {
			sku = patternString(r.Rand, "[A-Z]{3}-[0-9]{5}")
		}
		name := pick(r.Rand, productAdjectives) + " " + pick(r.Rand, cat.nouns)
		price := r.priceEnding(r.lognormCents(35, 1.0, 3, 1500))
		if price < 300 {
			price = 300
		}
		cost := cents(math.Round(float64(price) * (0.40 + r.Float64()*0.35)))
		created := r.recent(asOf.AddDate(-5, 0, 0), asOf.AddDate(0, 0, -1))
		active := r.pct(92)
		g.emit("products", scnRow{"id": id, "category_id": lf.id, "sku": sku, "name": name, "description": paragraph(r.Rand, 2, 4),
			"brand": pick(r.Rand, ecomBrands), "price": price, "cost": cost, "currency": "USD",
			"weight_grams": int(math.Min(25000, 20+math.Exp(r.Float64()*math.Log(25000)))),
			"attributes": map[string]any{"color": pick(r.Rand, colorNames), "material": pick(r.Rand, []string{"cotton", "steel", "plastic", "glass", "wood", "aluminium", "paper", "ceramic"}),
				"warranty_months": []int{0, 6, 12, 24}[r.Intn(4)]},
			"is_active": active, "created_at": created, "updated_at": r.between(created, asOf)})
		nv := []int{1, 2, 3, 4}[r.weighted(40, 30, 20, 10)]
		vals := append([]string(nil), ecomOptionValues[cat.option]...)
		r.Shuffle(len(vals), func(a, b int) { vals[a], vals[b] = vals[b], vals[a] })
		for k := 0; k < nv && k < len(vals); k++ {
			vid := g.id("product_variants")
			vprice := cents(math.Round(float64(price) * []float64{1, 1.05, 1.10, 1.20}[r.Intn(4)]))
			var bc string
			for bc == "" || !g.uniq("ean", bc) {
				bc = ean13(r.Rand)
			}
			vsku := fmt.Sprintf("%s-%02d", sku, k+1)
			g.emit("product_variants", scnRow{"id": vid, "product_id": id, "sku": vsku, "option_name": cat.option, "option_value": vals[k], "price": vprice, "barcode": bc})
			variants = append(variants, ecomVariant{id: vid, product: id, price: vprice, sku: vsku, name: name, active: active})
			if active {
				activeVariants = append(activeVariants, len(variants)-1)
			}
			for w := int64(1); w <= 3; w++ {
				qty := 0
				if !r.pct(6) {
					qty = int(math.Min(500, 1+math.Exp(r.Float64()*math.Log(500))))
				}
				g.emit("inventory", scnRow{"variant_id": vid, "warehouse_id": w, "quantity": qty, "reorder_level": r.rangeI(5, 50),
					"updated_at": r.between(asOf.AddDate(0, 0, -30), asOf)})
			}
		}
		g.unit()
	}
	if len(activeVariants) == 0 {
		activeVariants = []int{0}
	}
	variantZipf := newZipf(r, len(activeVariants), 1.1)
	qtyW := []float64{70, 20, 7, 3}

	// Carts.
	for i, n := 0, g.n(500); i < n; i++ {
		id := g.id("carts")
		var cust any
		if !r.pct(30) {
			cust = g.ref("customers", r.Intn(nc))
		}
		var tok string
		for tok == "" || !g.uniq("token", tok) {
			tok = randHexStr(r.Rand, 32)
		}
		created := r.between(asOf.AddDate(0, 0, -30), asOf)
		updated := r.between(created, asOf)
		g.emit("carts", scnRow{"id": id, "customer_id": cust, "session_token": tok, "created_at": created, "updated_at": updated})
		seen := map[int64]bool{}
		for k, ni := 0, r.rangeI(1, 5); k < ni; k++ {
			v := variants[activeVariants[variantZipf.sample(r)]]
			if seen[v.id] {
				continue
			}
			seen[v.id] = true
			g.emit("cart_items", scnRow{"id": g.id("cart_items"), "cart_id": id, "variant_id": v.id, "quantity": r.weighted(qtyW...) + 1,
				"added_at": r.between(created, updated)})
		}
		g.unit()
	}

	// Orders, with their lines, payments, shipment and reviews.
	no := g.n(10000)
	custZipf := newZipf(r, nc, 1.2)
	reviewP := float64(g.n(3000)) / (float64(no) * 1.15)
	reviewed := map[[2]int64]bool{}
	for i := 0; i < no; i++ {
		id := g.id("orders")
		cid := g.ref("customers", custZipf.sample(r))
		cu := customers[cid]
		// placed_at: after the customer joined, the last 3 years, November and December busier.
		from := maxT(cu.created, asOf.AddDate(-3, 0, 0))
		var placed time.Time
		for k := 0; k < 20; k++ {
			placed = r.between(from, asOf)
			if m := placed.Month(); m == time.November || m == time.December || r.Float64() < 1/1.6 {
				break
			}
		}
		age := asOf.Sub(placed)
		var status string
		switch {
		case age <= 7*24*time.Hour:
			status = r.pickW("pending", 20, "paid", 25, "shipped", 30, "delivered", 15, "cancelled", 10)
		case age <= 14*24*time.Hour:
			status = r.pickW("shipped", 40, "delivered", 50, "cancelled", 10)
		default:
			status = r.pickW("delivered", 88, "cancelled", 7, "refunded", 5)
		}
		ship := cu.def
		if !r.pct(80) {
			ship = cu.addresses[r.Intn(len(cu.addresses))]
		}
		bill := ship
		if !r.pct(85) {
			bill = cu.addresses[r.Intn(len(cu.addresses))]
		}
		var coupon *ecomCoupon
		if r.pct(15) {
			pd := dateOnly(placed)
			var valid []int
			for k, cp := range coupons {
				if !pd.Before(cp.from) && !pd.After(cp.to) {
					valid = append(valid, k)
				}
			}
			if len(valid) > 0 {
				coupon = &coupons[valid[r.Intn(len(valid))]]
			}
		}
		// Lines.
		type line struct {
			v   ecomVariant
			qty int
		}
		var lines []line
		seen := map[int64]bool{}
		for k, nl := 0, []int{1, 2, 3, 4, 5, 6}[r.weighted(34, 28, 18, 10, 6, 4)]; k < nl; k++ {
			v := variants[activeVariants[variantZipf.sample(r)]]
			if seen[v.id] {
				continue
			}
			seen[v.id] = true
			lines = append(lines, line{v, r.weighted(qtyW...) + 1})
		}
		var subtotal cents
		for _, l := range lines {
			subtotal += cents(l.qty) * l.v.price
		}
		var discount cents
		var couponID any
		if coupon != nil {
			couponID = coupon.id
			if coupon.percent {
				discount = cents(math.Round(float64(subtotal) * float64(coupon.value) / 10000))
			} else {
				discount = cents(minI(int64(coupon.value), int64(subtotal)))
			}
		}
		var shipping cents
		if subtotal < 7500 {
			shipping = cents(r.rangeI(499, 1499))
		}
		taxPct := addrCountry[ship].TaxPct
		tax := cents(math.Round(float64(subtotal-discount) * taxPct / 100))
		grand := subtotal - discount + shipping + tax

		// Timeline.
		updated := placed
		var paidAt, shippedAt, deliveredAt time.Time
		paid := status != "pending" && status != "cancelled"
		if paid {
			paidAt = minT(placed.Add(r.dur(0, 20*time.Minute)), asOf).Truncate(time.Second)
			updated = paidAt
		}
		hasShipment := status == "shipped" || status == "delivered" || status == "refunded"
		if hasShipment {
			shippedAt = paidAt.Add(r.dur(4*time.Hour, 72*time.Hour)).Truncate(time.Second)
			if shippedAt.After(asOf) {
				shippedAt = r.between(paidAt, asOf)
			}
			updated = shippedAt
			if status != "shipped" {
				deliveredAt = shippedAt.Add(r.dur(24*time.Hour, 7*24*time.Hour)).Truncate(time.Second)
				if deliveredAt.After(asOf) {
					deliveredAt = r.between(shippedAt, asOf)
				}
				updated = deliveredAt
			}
		}
		var refundAt time.Time
		if status == "refunded" {
			refundAt = deliveredAt.Add(r.dur(2*24*time.Hour, 30*24*time.Hour)).Truncate(time.Second)
			if refundAt.After(asOf) {
				refundAt = r.between(deliveredAt, asOf)
			}
			updated = refundAt
		}
		var voidAt time.Time
		voided := status == "cancelled" && r.pct(50)
		if voided {
			voidAt = minT(placed.Add(r.dur(0, 20*time.Minute)), asOf).Truncate(time.Second)
			updated = maxT(updated, voidAt)
		}
		g.emit("orders", scnRow{"id": id, "order_number": fmt.Sprintf("SO-%d%07d", placed.Year(), id), "customer_id": cid, "status": status,
			"shipping_address_id": ship, "billing_address_id": bill, "coupon_id": couponID,
			"subtotal": subtotal, "discount_total": discount, "shipping_total": shipping, "tax_total": tax, "grand_total": grand,
			"currency": "USD", "placed_at": placed, "updated_at": updated})
		for _, l := range lines {
			g.emit("order_items", scnRow{"id": g.id("order_items"), "order_id": id, "variant_id": l.v.id, "product_name": l.v.name, "sku": l.v.sku,
				"quantity": l.qty, "unit_price": l.v.price, "line_total": cents(l.qty) * l.v.price})
		}
		method := r.pickW("card", 70, "paypal", 15, "cash_on_delivery", 10, "bank_transfer", 5)
		payment := func(st string, amount cents, at time.Time) {
			pid := g.id("payments")
			var last4 any
			if method == "card" {
				last4 = fmt.Sprintf("%04d", r.Intn(10000))
			}
			g.emit("payments", scnRow{"id": pid, "order_id": id, "method": method, "status": st, "amount": amount,
				"provider_ref": fmt.Sprintf("pay_%s%s", randHexStr(r.Rand, 16), strconv.FormatInt(pid, 36)), "card_last4": last4, "paid_at": at})
		}
		if paid {
			payment("captured", grand, paidAt)
		}
		if status == "refunded" {
			payment("refunded", -grand, refundAt)
		}
		if voided {
			payment("voided", grand, voidAt)
		}
		if hasShipment {
			sid := g.id("shipments")
			car := ecomCarriers[r.Intn(len(ecomCarriers))]
			var tn string
			for tn == "" || !g.uniq("tracking", tn) {
				tn = patternString(r.Rand, car.pattern)
			}
			var del any
			st := "in_transit"
			if !deliveredAt.IsZero() {
				del, st = deliveredAt, "delivered"
			}
			g.emit("shipments", scnRow{"id": sid, "order_id": id, "warehouse_id": int64(r.weighted(50, 30, 20) + 1), "carrier": car.name,
				"tracking_number": tn, "status": st, "shipped_at": shippedAt, "delivered_at": del})
		}
		if !deliveredAt.IsZero() {
			for _, l := range lines {
				key := [2]int64{l.v.product, cid}
				if reviewed[key] || r.Float64() >= reviewP {
					continue
				}
				at := deliveredAt.Add(r.dur(24*time.Hour, 45*24*time.Hour)).Truncate(time.Second)
				if at.After(asOf) {
					continue
				}
				reviewed[key] = true
				var body any
				if !r.pct(25) {
					body = paragraph(r.Rand, 1, 3)
				}
				g.emit("reviews", scnRow{"id": g.id("reviews"), "product_id": l.v.product, "customer_id": cid, "order_id": id,
					"rating": []int{5, 4, 3, 2, 1}[r.weighted(45, 30, 12, 6, 7)],
					"title":  titleCase(strings.TrimSuffix(sentence(r.Rand, 2, 5), ".")), "body": body, "created_at": at})
			}
		}
		g.unit()
	}
}

// ------------------------------------------------------------- hr

var hrLocations = []struct {
	code, city, region, cc, tz, currency string
	weight, taxPct                       float64
}{
	{"AUS", "Austin", "Texas", "US", "America/Chicago", "USD", 30, 22},
	{"NYC", "New York", "New York", "US", "America/New_York", "USD", 20, 28},
	{"LON", "London", "England", "GB", "Europe/London", "GBP", 15, 25},
	{"BER", "Berlin", "Berlin", "DE", "Europe/Berlin", "EUR", 15, 30},
	{"SIN", "Singapore", "Singapore", "SG", "Asia/Singapore", "SGD", 10, 18},
	{"MNL", "Manila", "Metro Manila", "PH", "Asia/Manila", "PHP", 10, 20},
}

// hrDepartments: name, parent index (-1 for none), job family, headcount weight.
var hrDepartments = []struct {
	name, family string
	parent       int
	weight       float64
}{
	{"Executive", "Executive", -1, 1}, {"Engineering", "Engineering", 0, 22}, {"Platform", "Engineering", 1, 8},
	{"Applications", "Engineering", 1, 10}, {"Product", "Product", 0, 7}, {"Sales", "Sales", 0, 16},
	{"Marketing", "Marketing", 0, 8}, {"Customer Support", "Customer Support", 0, 12}, {"Finance", "Finance", 0, 5},
	{"People", "People", 0, 4}, {"Legal", "Legal", 0, 1}, {"Operations", "Operations", 0, 6},
}

var hrTitles = []struct {
	family, title string
	grade         int
}{
	{"Executive", "Chief Executive Officer", 10}, {"Executive", "Chief Technology Officer", 10}, {"Executive", "Chief Financial Officer", 10}, {"Executive", "Chief Operating Officer", 10},
	{"Engineering", "Software Engineer I", 3}, {"Engineering", "Software Engineer II", 4}, {"Engineering", "Senior Software Engineer", 5}, {"Engineering", "Site Reliability Engineer", 5},
	{"Engineering", "Staff Engineer", 6}, {"Engineering", "Engineering Manager", 6}, {"Engineering", "Principal Engineer", 7}, {"Engineering", "Director of Engineering", 8},
	{"Product", "Associate Product Manager", 3}, {"Product", "Product Designer", 4}, {"Product", "Product Manager", 5}, {"Product", "Senior Product Manager", 6},
	{"Sales", "Sales Development Representative", 2}, {"Sales", "Account Executive", 4}, {"Sales", "Senior Account Executive", 5}, {"Sales", "Sales Engineer", 5}, {"Sales", "Sales Manager", 6},
	{"Marketing", "Marketing Coordinator", 2}, {"Marketing", "Content Marketer", 3}, {"Marketing", "Marketing Manager", 5}, {"Marketing", "Director of Marketing", 8},
	{"Customer Support", "Support Specialist", 2}, {"Customer Support", "Senior Support Specialist", 3}, {"Customer Support", "Support Engineer", 4}, {"Customer Support", "Support Manager", 6},
	{"Finance", "Accountant", 3}, {"Finance", "Financial Analyst", 4}, {"Finance", "Senior Accountant", 4}, {"Finance", "Finance Manager", 6},
	{"People", "Recruiter", 3}, {"People", "HR Generalist", 3}, {"People", "HR Manager", 6},
	{"Legal", "Paralegal", 3}, {"Legal", "Legal Counsel", 7},
	{"Operations", "Operations Analyst", 3}, {"Operations", "Operations Manager", 6},
}

var hrSkills = []struct{ name, cat string }{}

func init() {
	for _, s := range splitList(`Go Python Java JavaScript TypeScript SQL PostgreSQL MySQL MongoDB Kubernetes Docker Terraform AWS
GCP Azure Linux Networking Security React Data_Analysis Machine_Learning Excel Tableau Salesforce CI/CD`) {
		hrSkills = append(hrSkills, struct{ name, cat string }{s, "technical"})
	}
	for _, s := range splitList(`English Spanish French German Mandarin Japanese Tagalog Portuguese Hindi Arabic`) {
		hrSkills = append(hrSkills, struct{ name, cat string }{s, "language"})
	}
	for _, s := range splitList(`Budgeting Forecasting Negotiation Contract_Law Recruiting Payroll Market_Research Copywriting
SEO Account_Management Product_Strategy Project_Management Vendor_Management`) {
		hrSkills = append(hrSkills, struct{ name, cat string }{s, "business"})
	}
	for _, s := range splitList(`Communication Leadership Mentoring Presentation Teamwork Problem_Solving Time_Management
Conflict_Resolution Coaching Facilitation Writing Customer_Empathy`) {
		hrSkills = append(hrSkills, struct{ name, cat string }{s, "soft"})
	}
}

var hrLeaveTypes = []struct {
	name   string
	days   int
	paid   bool
	weight float64
}{
	{"Annual", 20, true, 62}, {"Sick", 10, true, 25}, {"Parental", 60, true, 1}, {"Bereavement", 5, true, 3}, {"Study", 5, true, 4}, {"Unpaid", 0, false, 5},
}

// hrEmp is one employee's place in the management tree, kept for every employee while the
// tree is built and dated (a report's hire follows its manager's). It is small on purpose:
// at scale 1,000 there are a million of them; a person's name, job history and salaries are
// worked out when the employee's rows are written, and not kept.
type hrEmp struct {
	manager     int32 // index of the manager, -1 for none
	reports     int32
	birth, hire int32 // days since 1970
	dept, title int16
	head        int16 // the department it heads, or -1
	level, loc  int8
}

func hrDay(t time.Time) int32  { return int32(t.Unix() / 86400) }
func hrTime(d int32) time.Time { return time.Unix(int64(d)*86400, 0).UTC() }

type hrPeriod struct {
	title    int
	from, to time.Time // to is zero for the open period
}

type hrSalary struct {
	from, to time.Time
	amount   cents
	reason   string
}

func hrBand(grade int) (cents, cents) {
	minS := math.Round(30000*math.Pow(1.25, float64(grade-1))/1000) * 1000
	return cents(minS * 100), cents(minS * 1.5 * 100)
}

// hrTitleFor is a title of the family whose grade is nearest the wanted one.
func hrTitleFor(r *randSrc, family string, grade int) int {
	best, bestD := -1, 99
	var ties []int
	for i, t := range hrTitles {
		if t.family != family {
			continue
		}
		d := t.grade - grade
		if d < 0 {
			d = -d
		}
		if d < bestD {
			best, bestD, ties = i, d, []int{i}
		} else if d == bestD {
			ties = append(ties, i)
		}
	}
	if len(ties) > 1 {
		return ties[r.Intn(len(ties))]
	}
	return best
}

func weekday(t time.Time) bool { return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday }

func workdays(a, b time.Time) int {
	n := 0
	for d := a; !d.After(b); d = d.AddDate(0, 0, 1) {
		if weekday(d) {
			n++
		}
	}
	return n
}

func scnHR(g *scnGen) {
	r := g.r
	asOf := g.asOf
	today := dateOnly(asOf)

	for _, l := range hrLocations {
		g.emit("locations", scnRow{"id": g.id("locations"), "code": l.code, "city": l.city, "region": l.region, "country_code": l.cc, "timezone": l.tz})
		g.unit()
	}
	deptID := make([]int64, len(hrDepartments))
	for i, d := range hrDepartments {
		deptID[i] = g.id("departments")
		var parent any
		if d.parent >= 0 {
			parent = deptID[d.parent]
		}
		g.emit("departments", scnRow{"id": deptID[i], "parent_id": parent, "name": d.name, "cost_center": fmt.Sprintf("CC%04d", 1000+i*10), "manager_id": nil})
		g.unit()
	}
	titleID := make([]int64, len(hrTitles))
	for i, t := range hrTitles {
		titleID[i] = g.id("job_titles")
		lo, hi := hrBand(t.grade)
		g.emit("job_titles", scnRow{"id": titleID[i], "title": t.title, "job_family": t.family, "grade": t.grade, "min_salary": lo, "max_salary": hi})
		g.unit()
	}
	skillID := make([]int64, len(hrSkills))
	for i, s := range hrSkills {
		skillID[i] = g.id("skills")
		g.emit("skills", scnRow{"id": skillID[i], "name": s.name, "category": s.cat})
		g.unit()
	}
	leaveID := make([]int64, len(hrLeaveTypes))
	for i, t := range hrLeaveTypes {
		leaveID[i] = g.id("leave_types")
		g.emit("leave_types", scnRow{"id": leaveID[i], "name": t.name, "days_per_year": t.days, "is_paid": t.paid})
		g.unit()
	}
	type run struct {
		id              int64
		start, end, pay time.Time
	}
	var runs []run
	first := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, time.UTC)
	for k := 12; k >= 1; k-- {
		ms := first.AddDate(0, -k, 0)
		me := ms.AddDate(0, 1, -1)
		pay := me
		for !weekday(pay) {
			pay = pay.AddDate(0, 0, -1)
		}
		id := g.id("payroll_runs")
		g.emit("payroll_runs", scnRow{"id": id, "period_start": ms, "period_end": me, "pay_date": pay, "status": "paid"})
		g.unit()
		runs = append(runs, run{id, ms, me, pay})
	}

	// The management tree: shape first, then dates, then rows.
	n := g.n(1000)
	quota := make([]int, len(hrDepartments))
	sum := 0
	for i, d := range hrDepartments {
		quota[i] = max(1, int(math.Round(float64(n)*d.weight/100)))
		sum += quota[i]
	}
	// The executive team is the chief executive and up to three chiefs; the rest go to the
	// largest department.
	if quota[0] > 4 {
		quota[1] += quota[0] - 4
		quota[0] = 4
	}
	for sum > n && sum > len(quota) { // trim the largest departments to the total
		big := 1
		for i := range quota {
			if quota[i] > quota[big] {
				big = i
			}
		}
		quota[big]--
		sum--
	}
	emps := make([]hrEmp, 0, sum+len(hrDepartments))
	empID := func(i int) int64 { return g.ref("employees", i) }
	add := func(dept, level, mgr int) int {
		e := hrEmp{manager: int32(mgr), dept: int16(dept), level: int8(level), loc: int8(r.weighted(30, 20, 15, 15, 10, 10)), head: -1}
		if mgr >= 0 {
			emps[mgr].reports++
		}
		grade := 10
		switch {
		case level == 1:
			grade = r.rangeI(8, 10)
		case level == 2:
			grade = r.rangeI(6, 8)
		case level == 3:
			grade = r.rangeI(5, 7)
		case level >= 4:
			grade = r.rangeI(2, 5)
		}
		e.title = int16(hrTitleFor(r, hrDepartments[dept].family, grade))
		emps = append(emps, e)
		return len(emps) - 1
	}
	ceo := add(0, 0, -1)
	emps[ceo].title, emps[ceo].head = 0, 0
	for k := 1; k < quota[0]; k++ {
		e := add(0, 1, ceo)
		emps[e].title = int16(1 + (k-1)%3)
	}
	heads := make([]int, len(hrDepartments))
	heads[0] = ceo
	for i, d := range hrDepartments {
		if i == 0 || d.parent != 0 {
			continue
		}
		heads[i] = add(i, 1, ceo)
		emps[heads[i]].head = int16(i)
	}
	for i, d := range hrDepartments {
		if d.parent > 0 {
			heads[i] = add(i, 2, heads[d.parent])
			emps[heads[i]].head = int16(i)
		}
	}
	for i := range hrDepartments {
		if i == 0 {
			continue
		}
		left := quota[i] - 1
		queue := []int{heads[i]}
		for left > 0 && len(queue) > 0 {
			m := queue[0]
			queue = queue[1:]
			if emps[m].level >= 8 {
				continue
			}
			k := min(r.rangeI(5, 9), left)
			for j := 0; j < k; j++ {
				queue = append(queue, add(i, int(emps[m].level)+1, m))
				left--
			}
		}
	}

	// Birth and hire dates, managers before their reports (emps is in that order).
	for i := range emps {
		e := &emps[i]
		age := math.Min(64, math.Max(21, 36+r.NormFloat64()*9))
		birth := dateOnly(asOf.AddDate(-int(age), 0, -r.Intn(365)))
		earliest := maxT(asOf.AddDate(-15, 0, 0), birth.AddDate(18, 0, 0))
		latest := asOf.AddDate(0, 0, -30)
		// Hires over the last 15 years, recent ones somewhat more likely; nine in ten people
		// were hired after their manager.
		draw := func() time.Time {
			u := math.Pow(r.Float64(), 1.4)
			return latest.Add(-time.Duration(u * float64(latest.Sub(earliest))))
		}
		var hire time.Time
		switch {
		case e.manager < 0:
			hire = r.between(asOf.AddDate(-15, 0, 0), asOf.AddDate(-12, 0, 0))
		case r.pct(90):
			mh := hrTime(emps[e.manager].hire)
			hire = draw()
			for k := 0; k < 6 && hire.Before(mh); k++ {
				hire = draw()
			}
			if hire.Before(mh) {
				hire = r.between(mh, latest)
			}
		default:
			hire = draw()
		}
		if hire.Before(earliest) {
			hire = earliest
		}
		e.birth, e.hire = hrDay(birth), hrDay(dateOnly(hire))
	}
	for i, h := range heads {
		g.later("departments", "manager_id", deptID[i], empID(h))
	}

	// Rows, one unit per employee: the person, status, job history and salaries are worked
	// out here and dropped once written.
	for i := range emps {
		ee := &emps[i]
		var mgrID int64 // 0: none
		if ee.manager >= 0 {
			mgrID = empID(int(ee.manager))
		}
		e := hrEmployee(r, today, empID(i), mgrID, ee)
		loc := hrLocations[ee.loc]
		currency := func(*hrFull) string { return loc.currency }
		var phone, term, mgr any
		if !r.pct(10) {
			phone = phoneFor(r.Rand, countryByISO2[loc.cc])
		}
		if !e.term.IsZero() {
			term = e.term
		}
		if e.manager != 0 {
			mgr = e.manager
		}
		g.id("employees")
		g.emit("employees", scnRow{"id": e.id, "employee_no": fmt.Sprintf("E%07d", e.id), "first_name": e.person.First, "last_name": e.person.Last,
			"gender": e.person.Gender, "work_email": emailAt(e.person, e.id, "corp.example.com"), "phone": phone, "birth_date": e.birth,
			"national_id": fmt.Sprintf("NID-%09d", e.id), "hire_date": e.hire, "termination_date": term, "status": e.status,
			"employment_type": e.employmentType, "department_id": deptID[e.dept], "job_title_id": titleID[e.title], "location_id": int64(e.loc + 1),
			"manager_id": mgr, "created_at": e.hire.Add(-r.dur(24*time.Hour, 30*24*time.Hour)).Truncate(time.Second)})

		for k, nc := 0, r.weighted(20, 60, 20); k < nc; k++ {
			p := r.person()
			g.emit("emergency_contacts", scnRow{"id": g.id("emergency_contacts"), "employee_id": e.id, "name": p.First + " " + p.Last,
				"relationship": r.pickW("spouse", 35, "parent", 30, "sibling", 20, "friend", 10, "other", 5), "phone": phoneFor(r.Rand, countryByISO2[loc.cc]), "is_primary": k == 0})
		}
		for _, s := range e.salaries {
			var to any
			if !s.to.IsZero() {
				to = s.to
			}
			g.emit("salaries", scnRow{"employee_id": e.id, "effective_from": s.from, "effective_to": to, "amount": s.amount, "currency": currency(e), "reason": s.reason})
		}
		for _, p := range e.periods {
			var to any
			if !p.to.IsZero() {
				to = p.to
			}
			g.emit("job_history", scnRow{"id": g.id("job_history"), "employee_id": e.id, "job_title_id": titleID[p.title], "department_id": deptID[e.dept], "start_date": p.from, "end_date": to})
		}
		end := today
		if !e.term.IsZero() {
			end = e.term
		}
		fam := hrDepartments[e.dept].family
		skillW := make([]float64, len(hrSkills))
		for i, s := range hrSkills {
			skillW[i] = 1
			switch {
			case fam == "Engineering" && s.cat == "technical", fam != "Engineering" && s.cat == "business":
				skillW[i] = 4
			case s.cat == "soft":
				skillW[i] = 2
			}
		}
		taken := map[int]bool{}
		for k, ns := 0, r.rangeI(2, 6); k < ns; k++ {
			i := r.weighted(skillW...)
			if taken[i] {
				continue
			}
			taken[i] = true
			g.emit("employee_skills", scnRow{"employee_id": e.id, "skill_id": skillID[i], "level": r.rangeI(1, 5), "acquired_on": dateOnly(r.between(e.hire, end))})
		}

		// Leave: never overlapping, inside employment, approved paid days within the year's allowance.
		type span struct{ a, b time.Time }
		var spans []span
		used := map[[2]int]int{} // (leave type, year) → approved tenths of a day
		for k, nl := 0, r.rangeI(0, 8); k < nl; k++ {
			lt := r.weighted(62, 25, 1, 3, 4, 5)
			st := r.pickW("approved", 80, "pending", 8, "rejected", 7, "cancelled", 5)
			var start time.Time
			if st == "pending" {
				if !e.term.IsZero() {
					st = "approved"
				} else {
					start = r.between(today.AddDate(0, 0, 1), today.AddDate(0, 0, 60))
				}
			}
			if start.IsZero() {
				lo := maxT(e.hire, today.AddDate(-2, 0, 0))
				if !end.After(lo) {
					continue
				}
				start = r.between(lo, end)
			}
			start = dateOnly(start)
			for !weekday(start) {
				start = start.AddDate(0, 0, 1)
			}
			length := r.rangeI(0, 9)
			if hrLeaveTypes[lt].name == "Parental" {
				length = r.rangeI(20, 59)
			}
			stop := start.AddDate(0, 0, length)
			tenths := workdays(start, stop) * 10
			if r.pct(5) {
				stop, tenths = start, 5
			}
			if st != "pending" && (stop.After(end) || start.After(end)) {
				continue
			}
			clash := false
			for _, s := range spans {
				if !start.After(s.b) && !stop.Before(s.a) {
					clash = true
				}
			}
			if clash || tenths == 0 {
				continue
			}
			key := [2]int{lt, start.Year()}
			if st == "approved" && hrLeaveTypes[lt].paid && used[key]+tenths > hrLeaveTypes[lt].days*10 {
				st = "rejected"
			}
			if st == "approved" {
				used[key] += tenths
			}
			spans = append(spans, span{start, stop})
			var approver any
			if st != "pending" && e.manager != 0 {
				approver = e.manager
			}
			var req time.Time
			if hrLeaveTypes[lt].name == "Sick" {
				req = start.Add(r.dur(8*time.Hour, 56*time.Hour))
			} else {
				req = start.Add(-r.dur(24*time.Hour, 60*24*time.Hour))
			}
			req = minT(req, asOf).Truncate(time.Second)
			g.emit("leave_requests", scnRow{"id": g.id("leave_requests"), "employee_id": e.id, "leave_type_id": leaveID[lt], "start_date": start, "end_date": stop,
				"days": scnDec1(tenths), "status": st, "approver_id": approver, "requested_at": req})
		}
		for _, y := range []int{today.Year() - 1, today.Year()} {
			jan1 := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
			dec31 := time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC)
			if e.hire.After(dec31) || (!e.term.IsZero() && e.term.Before(jan1)) {
				continue
			}
			for lt, t := range hrLeaveTypes {
				if !t.paid {
					continue
				}
				u := used[[2]int{lt, y}]
				g.emit("leave_balances", scnRow{"employee_id": e.id, "leave_type_id": leaveID[lt], "year": y,
					"entitled": scnDec1(t.days * 10), "used": scnDec1(u), "remaining": scnDec1(t.days*10 - u)})
			}
		}

		// Reviews for each full calendar year worked, by the manager.
		if e.manager != 0 {
			for y := today.Year() - 3; y <= today.Year()-1; y++ {
				jan1 := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
				dec31 := time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC)
				if e.hire.After(jan1) || (!e.term.IsZero() && e.term.Before(dec31)) {
					continue
				}
				subFrom := time.Date(y+1, 1, 2, 9, 0, 0, 0, time.UTC)
				subTo := minT(time.Date(y+1, 2, 28, 18, 0, 0, 0, time.UTC), asOf)
				if !subTo.After(subFrom) {
					continue
				}
				rating := int(math.Round(math.Min(5, math.Max(1, 3.4+r.NormFloat64()*0.8))))
				goals := int(math.Min(120, math.Max(40, 50+float64(rating-1)*15+r.NormFloat64()*8)))
				var comments any
				if !r.pct(30) {
					comments = paragraph(r.Rand, 1, 2)
				}
				g.emit("performance_reviews", scnRow{"id": g.id("performance_reviews"), "employee_id": e.id, "reviewer_id": e.manager, "period_year": y,
					"rating": rating, "goals_met_pct": goals, "comments": comments, "submitted_at": r.between(subFrom, subTo)})
			}
		}

		// Payslips for the months the employee was employed at the end of.
		for _, rn := range runs {
			if e.hire.After(rn.end) || (!e.term.IsZero() && e.term.Before(rn.end)) {
				continue
			}
			var amt cents
			for _, s := range e.salaries {
				if !s.from.After(rn.end) && (s.to.IsZero() || !s.to.Before(rn.end)) {
					amt = s.amount
				}
			}
			gross := (amt + 6) / 12
			tax := cents(math.Round(float64(gross) * loc.taxPct / 100))
			ded := cents(math.Round(float64(gross) * (3 + r.Float64()*5) / 100))
			g.emit("payslips", scnRow{"id": g.id("payslips"), "payroll_run_id": rn.id, "employee_id": e.id, "gross": gross, "tax": tax, "deductions": ded,
				"net": gross - tax - ded, "currency": currency(e)})
		}
		g.unit()
	}
}

// hrFull is one employee as their rows are written: hrEmp's place in the tree with the
// person, status, job history and salaries, which exist only for that while.
type hrFull struct {
	id, manager       int64
	dept, title, loc  int
	reports           int
	person            personRec
	birth, hire, term time.Time
	status            string
	employmentType    string
	periods           []hrPeriod
	salaries          []hrSalary
	headOfDepartment  int
}

// hrEmployee works out the rest of an employee: who they are, whether they still work here,
// their titles over time and what they were paid.
func hrEmployee(r *randSrc, today time.Time, id, manager int64, ee *hrEmp) *hrFull {
	e := &hrFull{id: id, manager: manager, dept: int(ee.dept), title: int(ee.title), loc: int(ee.loc), reports: int(ee.reports),
		birth: hrTime(ee.birth), hire: hrTime(ee.hire), headOfDepartment: int(ee.head)}
	e.person = r.person()
	e.employmentType = r.pickW("full_time", 86, "part_time", 8, "contractor", 6)
	e.status = "active"
	if e.reports == 0 && e.headOfDepartment < 0 && r.pct(16) && today.Sub(e.hire) > 60*24*time.Hour {
		e.term = dateOnly(r.between(e.hire.AddDate(0, 0, 30), today))
		e.status = "terminated"
	} else if r.pct(2) {
		e.status = "on_leave"
	}
	end := today
	if !e.term.IsZero() {
		end = e.term
	}
	// Job history: 1 to 3 periods, the last the current title; earlier ones of the same
	// family at a grade no higher.
	np := r.rangeI(1, 3)
	span := end.Sub(e.hire)
	if span < time.Duration(np)*180*24*time.Hour {
		np = 1
	}
	cuts := []time.Time{e.hire}
	for k := 1; k < np; k++ {
		cuts = append(cuts, dateOnly(e.hire.Add(time.Duration(float64(span)*float64(k)/float64(np)+float64(r.dur(-20*24*time.Hour, 20*24*time.Hour))))))
	}
	titles := make([]int, np)
	titles[np-1] = e.title
	for k := np - 2; k >= 0; k-- {
		fam := hrTitles[titles[k+1]].family
		var lower []int
		for ti, t := range hrTitles {
			if t.family == fam && t.grade <= hrTitles[titles[k+1]].grade && t.grade >= hrTitles[titles[k+1]].grade-2 {
				lower = append(lower, ti)
			}
		}
		titles[k] = lower[r.Intn(len(lower))]
	}
	for k := 0; k < np; k++ {
		p := hrPeriod{title: titles[k], from: cuts[k]}
		if k+1 < np {
			p.to = cuts[k+1].AddDate(0, 0, -1)
		} else if !e.term.IsZero() {
			p.to = e.term
		}
		e.periods = append(e.periods, p)
	}
	// Salaries: one per period at its start, and merit raises inside it, at most 5 in all.
	var prev cents
	for k, p := range e.periods {
		lo, hi := hrBand(hrTitles[p.title].grade)
		var amt cents
		reason := "hire"
		switch {
		case k == 0:
			amt = lo + cents(r.Float64()*0.5*float64(hi-lo))
		case hrTitles[p.title].grade > hrTitles[e.periods[k-1].title].grade:
			reason = "promotion"
			amt = cents(maxI(int64(float64(prev)*1.05), int64(lo+cents(r.Float64()*0.3*float64(hi-lo)))))
		default:
			reason = "adjustment"
			amt = cents(maxI(int64(prev), int64(lo)))
		}
		amt = cents(minI(int64(amt)/100*100, int64(hi)))
		e.salaries = append(e.salaries, hrSalary{from: p.from, amount: amt, reason: reason})
		prev = amt
		pEnd := p.to
		if pEnd.IsZero() {
			pEnd = today
		}
		for m := 0; m < 2 && len(e.salaries) < 5; m++ {
			last := e.salaries[len(e.salaries)-1].from
			if pEnd.Sub(last) < 240*24*time.Hour || !r.pct(70) {
				break
			}
			at := dateOnly(r.between(last.AddDate(0, 0, 120), pEnd.AddDate(0, 0, -60)))
			amt = cents(minI(int64(math.Round(float64(prev)*(1.02+r.Float64()*0.06)/100)*100), int64(hi)))
			e.salaries = append(e.salaries, hrSalary{from: at, amount: amt, reason: "merit"})
			prev = amt
		}
	}
	for k := range e.salaries {
		if k+1 < len(e.salaries) {
			e.salaries[k].to = e.salaries[k+1].from.AddDate(0, 0, -1)
		} else if !e.term.IsZero() {
			e.salaries[k].to = e.term
		}
	}
	return e
}
