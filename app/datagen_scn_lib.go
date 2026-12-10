package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// ------------------------------------------------------------- library
//
// The library scenario (catalog/scenarios/library.yaml). Loans are generated per copy, one
// after another along the copy's own timeline, so a copy is never lent twice at once; the
// copy's status is then whatever its last loan left it in. Members join in id order, which
// makes "a member who had joined by then" a prefix of the member list.

var libGenres = []struct {
	root     string
	children []string
}{
	{"Fiction", []string{"Literary Fiction", "Mystery", "Science Fiction", "Fantasy"}},
	{"Nonfiction", []string{"History", "Biography", "Popular Science", "Travel"}},
	{"Children", []string{"Picture Books", "Early Readers", "Middle Grade", "Young Adult"}},
	{"Arts", []string{"Music", "Photography", "Film", "Design"}},
	{"Reference", []string{"Dictionaries", "Encyclopedias", "Atlases", "Language Learning"}},
	{"Lifestyle", []string{"Cooking", "Gardening", "Health", "Sports"}},
}

var libBranches = []struct{ code, name string }{
	{"CEN", "Central Library"}, {"RIV", "Riverside Branch"}, {"NGT", "Northgate Branch"},
	{"EWD", "Eastwood Branch"}, {"HIL", "Hillcrest Branch"},
}

var libTitleWords = splitList(`
night garden river silent house winter summer shadow light stone city road letters sea
memory island daughter son king queen secret year storm fire glass paper bird wolf forest
mountain empire heart dream journey last first lost hidden broken golden silver small long
morning evening harbor bridge station library map key door window clock song war peace
kingdom stranger promise return orchard lantern compass tide valley meadow ember frost
`)

type libBook struct {
	id     int64
	weight float64
	print  bool
	year   int
	copies []int64
}

type libCopy struct {
	id       int64
	book     int
	branch   int64
	acquired time.Time
	status   string
	loans    []libLoan
}

type libLoan struct {
	member      int
	loaned, due time.Time
	returned    *time.Time
	renewals    int
}

type libMember struct {
	id     int64
	joined time.Time
	active bool
	home   int64
}

func scnLibrary(g *scnGen) {
	r := g.r
	asOf := g.asOf

	// Branches: one city, the central library first.
	loc := locations[r.Intn(len(locations))]
	var branchIDs []int64
	for i, b := range libBranches {
		id := g.id("branches")
		branchIDs = append(branchIDs, id)
		g.emit("branches", scnRow{"id": id, "code": b.code, "name": b.name, "city": loc.City,
			"line1": fmt.Sprintf("%d %s", r.rangeI(1, 2400), pick(r.Rand, streets)), "is_main": i == 0,
			"opened_on": dateOnly(r.between(asOf.AddDate(-90, 0, 0), asOf.AddDate(-5, 0, 0)))})
		g.unit()
	}
	branchW := []float64{35, 16.25, 16.25, 16.25, 16.25}

	// Publishers.
	suffixes := []string{"Press", "Books", "House", "Publishing", "& Sons", "Editions"}
	nPub := 200
	for i := 0; i < nPub; i++ {
		var name string
		for name == "" || !g.uniq("publisher", name) {
			name = pick(r.Rand, lastNames) + " " + pick(r.Rand, suffixes)
		}
		g.emit("publishers", scnRow{"id": g.id("publishers"), "name": name, "country_code": libCountry(r)})
		g.unit()
	}

	// Genres: six roots with four children each; books go to the children.
	type leaf struct {
		id       int64
		children bool
	}
	var leaves []leaf
	for _, gr := range libGenres {
		rid := g.id("genres")
		g.emit("genres", scnRow{"id": rid, "parent_id": nil, "name": gr.root})
		g.unit()
		for _, ch := range gr.children {
			id := g.id("genres")
			g.emit("genres", scnRow{"id": id, "parent_id": rid, "name": ch})
			g.unit()
			leaves = append(leaves, leaf{id, gr.root == "Children"})
		}
	}

	// Authors.
	na := g.n(2000)
	for i := 0; i < na; i++ {
		p := r.person()
		var by, cc any
		if !r.pct(10) {
			by = r.rangeI(1890, 2000)
		}
		if !r.pct(5) {
			cc = libCountry(r)
		}
		g.emit("authors", scnRow{"id": g.id("authors"), "first_name": p.First, "last_name": p.Last, "birth_year": by, "country_code": cc})
		g.unit()
	}
	authorZ := newZipf(r, na, 0.9)

	// Books and their authors. Popularity is a random rank's zipf weight.
	nb := g.n(10000)
	books := make([]libBook, nb)
	rank := r.Perm(nb)
	yearNow := asOf.Year()
	for i := range books {
		id := g.id("books")
		lf := leaves[r.Intn(len(leaves))]
		format := r.pickW("hardcover", 30, "paperback", 55, "ebook", 10, "audiobook", 5)
		// Published years lean recent: the square of a uniform draw, back to 1900.
		year := yearNow - int(math.Pow(r.Float64(), 2.2)*float64(yearNow-1900))
		pages := int(math.Round(math.Exp(math.Log(320) + 0.45*r.NormFloat64())))
		if lf.children {
			pages = pages / 4
		}
		pages = max(24, min(pages, 1800))
		var isbn string
		for isbn == "" || !g.uniq("isbn", isbn) {
			isbn = isbn13(r.Rand)
		}
		words := 1 + r.weighted(30, 35, 20, 10, 5)
		title := ""
		if r.pct(35) {
			title = "The "
		}
		for w := 0; w < words; w++ {
			if w > 0 {
				title += " "
			}
			title += pick(r.Rand, libTitleWords)
		}
		title = titleCase(title)
		var series any
		if r.pct(18) {
			series = titleCase(pick(r.Rand, libTitleWords) + " " + pick(r.Rand, libTitleWords))
		}
		kw := []any{pick(r.Rand, libTitleWords), pick(r.Rand, libTitleWords)}
		books[i] = libBook{id: id, weight: 1 / math.Pow(float64(rank[i]+1), 0.85),
			print: format == "hardcover" || format == "paperback", year: year}
		g.emit("books", scnRow{"id": id, "isbn": isbn, "title": title,
			"publisher_id": int64(1 + r.Intn(nPub)), "genre_id": lf.id,
			"language":       r.pickW("en", 80, "es", 6, "fr", 5, "de", 4, "it", 3, "ja", 2),
			"published_year": year, "pages": pages, "format": format,
			"details": map[string]any{"edition": 1 + r.weighted(70, 18, 8, 4), "series": series, "keywords": kw}})
		nAuth := 1 + r.weighted(75, 18, 7)
		used := map[int]bool{}
		for pos := 1; pos <= nAuth; pos++ {
			a := authorZ.sample(r)
			for tries := 0; used[a] && tries < 20; tries++ {
				a = r.Intn(na)
			}
			if used[a] {
				break
			}
			used[a] = true
			g.emit("book_authors", scnRow{"book_id": id, "author_id": g.ref("authors", a), "position": pos})
		}
		g.unit()
	}

	// Members, joined in id order over ten years.
	nm := g.n(5000)
	joins := make([]time.Time, nm)
	for i := range joins {
		joins[i] = r.recent(asOf.AddDate(-10, 0, 0), asOf.AddDate(0, 0, -1))
	}
	sort.Slice(joins, func(i, j int) bool { return joins[i].Before(joins[j]) })
	members := make([]libMember, nm)
	for i := range members {
		id := g.id("members")
		p := r.person()
		status := r.pickW("active", 85, "suspended", 5, "expired", 10)
		var card string
		for card == "" || !g.uniq("card", card) {
			card = patternString(r.Rand, "LB-[0-9]{9}")
		}
		var phone any
		if !r.pct(20) {
			phone = phoneFor(r.Rand, loc.Country)
		}
		age := r.rangeI(18, 90)
		if r.pct(15) {
			age = r.rangeI(6, 17)
		}
		birth := dateOnly(joins[i].AddDate(-age, 0, -r.Intn(365)))
		home := branchIDs[r.weighted(branchW...)]
		members[i] = libMember{id: id, joined: joins[i], active: status == "active", home: home}
		g.emit("members", scnRow{"id": id, "card_no": card, "first_name": p.First, "last_name": p.Last,
			"email": emailAt(p, id, sampleDomain(r.Rand)), "phone": phone, "birth_date": birth,
			"home_branch_id": home, "joined_at": joins[i], "status": status})
		g.unit()
	}
	memberZ := newZipf(r, nm, 1.0)
	memberRank := r.Perm(nm)
	// pickMember finds a member who had joined by t (and is active when that is required).
	pickMember := func(t time.Time, active bool) int {
		prefix := sort.Search(nm, func(i int) bool { return joins[i].After(t) })
		if prefix == 0 {
			return -1
		}
		for tries := 0; tries < 12; tries++ {
			m := memberRank[memberZ.sample(r)]
			if m < prefix && (!active || members[m].active) {
				return m
			}
		}
		for tries := 0; tries < 40; tries++ {
			m := r.Intn(prefix)
			if !active || members[m].active {
				return m
			}
		}
		return -1
	}

	// Copies of the print books: one each, plus extra copies by popularity.
	var printIdx []int
	var sumW float64
	for i := range books {
		if books[i].print {
			printIdx = append(printIdx, i)
			sumW += books[i].weight
		}
	}
	extra := float64(max(0, g.n(25000)-len(printIdx)))
	var copies []libCopy
	for _, bi := range printIdx {
		b := &books[bi]
		e := extra * b.weight / sumW
		n := 1 + int(e)
		if r.Float64() < e-math.Floor(e) {
			n++
		}
		from := maxT(time.Date(b.year, 1, 1, 0, 0, 0, 0, time.UTC), asOf.AddDate(-15, 0, 0))
		for k := 0; k < n; k++ {
			acq := dateOnly(r.between(from, asOf.AddDate(0, 0, -7)))
			copies = append(copies, libCopy{book: bi, branch: branchIDs[r.weighted(branchW...)], acquired: acq, status: "available"})
		}
	}

	// Loans along each copy's timeline. A copy's share of the loans is its book's popularity
	// divided among the book's copies.
	nCopiesOf := map[int]int{}
	for _, c := range copies {
		nCopiesOf[c.book]++
	}
	var sumCW float64
	for _, c := range copies {
		sumCW += books[c.book].weight / float64(nCopiesOf[c.book])
	}
	targetLoans := float64(g.n(50000))
	start3y := asOf.AddDate(-3, 0, 0)
	day := 24 * time.Hour
	for ci := range copies {
		c := &copies[ci]
		switch x := r.Float64() * 100; {
		case x < 1:
			c.status = "missing"
		case x < 3:
			c.status = "withdrawn"
		}
		e := targetLoans * books[c.book].weight / float64(nCopiesOf[c.book]) / sumCW
		k := int(e)
		if r.Float64() < e-math.Floor(e) {
			k++
		}
		t := maxT(c.acquired, start3y)
		if kmax := int(asOf.Sub(t) / (16 * day)); k > kmax {
			k = kmax
		}
		for i := 0; i < k; i++ {
			slot := asOf.Sub(t) / time.Duration(k-i)
			if slot < 2*day {
				break
			}
			ren := r.weighted(80, 15, 5)
			days := 12 + 7*float64(ren) + 8*r.NormFloat64()
			dur := time.Duration(math.Max(0.2, days) * float64(day))
			if dur > slot-time.Hour {
				dur = slot / 2
			}
			loaned := t.Add(time.Duration(r.Float64() * float64(slot-dur)))
			ln := libLoan{loaned: loaned, renewals: ren, due: loaned.AddDate(0, 0, 21*(1+ren))}
			open := i == k-1 && c.status == "available" && r.pct(35)
			if open {
				// The copy is out now: lent within the last five weeks.
				back := asOf.Add(-time.Duration(r.Float64() * float64(35*day)))
				if back.After(t) {
					ln.loaned = back
					ln.due = back.AddDate(0, 0, 21*(1+ren))
				} else {
					open = false
				}
			}
			ln.member = pickMember(ln.loaned, open)
			if ln.member < 0 && open {
				open = false
				ln.loaned = loaned
				ln.due = loaned.AddDate(0, 0, 21*(1+ren))
				ln.member = pickMember(ln.loaned, false)
			}
			if ln.member < 0 {
				continue
			}
			if open {
				c.status = "on_loan"
			} else {
				ret := ln.loaned.Add(dur)
				if ret.After(asOf) {
					ret = asOf
				}
				ln.returned = &ret
				t = ret.Add(time.Duration(1+r.Intn(48)) * time.Hour)
			}
			c.loans = append(c.loans, ln)
			if open {
				break
			}
		}
	}

	// Write the copies, then each copy's loans with their fines.
	for ci := range copies {
		c := &copies[ci]
		c.id = g.id("copies")
		age := asOf.Sub(c.acquired).Hours() / 24 / 365
		cond := "new"
		switch {
		case age > 8 || len(c.loans) > 40:
			cond = "worn"
		case age > 4 || len(c.loans) > 20:
			cond = "fair"
		case age > 1:
			cond = "good"
		}
		g.emit("copies", scnRow{"id": c.id, "book_id": books[c.book].id, "branch_id": c.branch,
			"barcode": fmt.Sprintf("3%04d%09d", c.branch, c.id), "acquired_on": c.acquired,
			"shelf_condition": cond, "status": c.status})
		g.unit()
	}
	for ci := range copies {
		c := &copies[ci]
		for _, ln := range c.loans {
			m := members[ln.member]
			lid := g.id("loans")
			var ret any
			if ln.returned != nil {
				ret = *ln.returned
			}
			g.emit("loans", scnRow{"id": lid, "copy_id": c.id, "member_id": m.id, "branch_id": c.branch,
				"loaned_at": ln.loaned, "due_at": ln.due, "returned_at": ret, "renewals": ln.renewals})
			if ln.returned != nil {
				if late := libDaysLate(ln.due, *ln.returned); late >= 1 {
					amt := cents(late * 25)
					if amt > 1000 {
						amt = 1000
					}
					status := r.pickW("paid", 70, "waived", 10, "open", 20)
					var paid any
					if status == "paid" {
						pt := ln.returned.Add(time.Duration(r.Float64() * float64(45*day)))
						if pt.After(asOf) {
							status = "open"
						} else {
							paid = pt
						}
					}
					g.emit("fines", scnRow{"id": g.id("fines"), "loan_id": lid, "member_id": m.id, "amount": amt,
						"issued_at": *ln.returned, "status": status, "paid_at": paid})
				}
			}
			g.unit()
		}
	}

	// Holds on print books by active members.
	bookZ := newZipf(r, len(printIdx), 0.9)
	for i, nh := 0, g.n(5000); i < nh; i++ {
		placed := r.recent(asOf.AddDate(-1, 0, 0), asOf.Add(-time.Hour))
		mi := pickMember(placed, true)
		if mi < 0 {
			continue
		}
		bk := books[printIdx[bookZ.sample(r)]]
		status := r.pickW("waiting", 20, "ready", 8, "fulfilled", 55, "cancelled", 12, "expired", 5)
		if status == "waiting" || status == "ready" {
			// One open hold per member and book.
			if !g.uniq("hold", fmt.Sprint(mi, "/", bk.id)) {
				status = "cancelled"
			}
		}
		var ready, closed any
		span := asOf.Sub(placed)
		readyAt := placed.Add(time.Duration(r.Float64() * float64(minDur(span, 30*day))))
		switch status {
		case "ready":
			ready = readyAt
		case "fulfilled":
			ready = readyAt
			closed = readyAt.Add(time.Duration(r.Float64() * float64(minDur(asOf.Sub(readyAt), 7*day))))
		case "expired":
			ready = readyAt
			closed = readyAt.Add(minDur(asOf.Sub(readyAt), 7*day))
		case "cancelled":
			closed = placed.Add(time.Duration(r.Float64() * float64(minDur(span, 20*day))))
		}
		pickup := members[mi].home
		if r.pct(30) {
			pickup = branchIDs[r.Intn(len(branchIDs))]
		}
		g.emit("holds", scnRow{"id": g.id("holds"), "book_id": bk.id, "member_id": members[mi].id,
			"pickup_branch_id": pickup, "placed_at": placed, "status": status, "ready_at": ready, "closed_at": closed})
		g.unit()
	}
}

// libDaysLate is the number of calendar days (UTC) between the due date and the return.
func libDaysLate(due, returned time.Time) int64 {
	return int64(dateOnly(returned).Sub(dateOnly(due)).Hours() / 24)
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// libCountry is a publisher's or author's country, mostly English-language markets.
func libCountry(r *randSrc) string {
	return r.pickW("US", 40, "GB", 20, "CA", 6, "AU", 5, "IE", 3, "FR", 6, "DE", 6, "ES", 4, "IT", 3, "JP", 3, "MX", 2, "BR", 2)
}
