package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// ------------------------------------------------------------- bank
//
// The bank scenario (catalog/scenarios/bank.yaml). Two years of events are generated, sorted
// by time and applied one by one to balances kept in memory, so every posting knows the
// balance it leaves behind and an account is never debited past zero (or past its credit
// limit). Each transaction is written with its postings as it happens; accounts, cards and
// loans, whose final state is known only at the end, are written last.

var bankMerchantKinds = []struct {
	mcc, category string
	words         []string
	median        float64 // dollars
}{
	{"5411", "Groceries", []string{"Market", "Grocers", "Fresh Foods", "Supermarket"}, 55},
	{"5812", "Restaurants", []string{"Bistro", "Kitchen", "Grill", "Trattoria"}, 45},
	{"5814", "Coffee and fast food", []string{"Coffee", "Coffee House", "Burgers", "Bagels"}, 9},
	{"5541", "Fuel", []string{"Fuel", "Gas", "Petroleum"}, 48},
	{"5732", "Electronics", []string{"Electronics", "Digital", "Tech Store"}, 180},
	{"5651", "Clothing", []string{"Outfitters", "Apparel", "Boutique"}, 75},
	{"4121", "Transport", []string{"Cabs", "Rides", "Transit"}, 22},
	{"7832", "Entertainment", []string{"Cinema", "Theater", "Arcade"}, 28},
	{"5912", "Pharmacy", []string{"Pharmacy", "Drugstore"}, 24},
	{"4900", "Utilities", []string{"Power", "Water", "Telecom"}, 95},
}

type bankAcct struct {
	id       int64
	no       string
	kind     string
	cust     int // -1 for the bank's own
	opened   time.Time
	balance  cents
	limit    cents
	card     int64 // its card's id, 0 when none
	cardBlk  bool
	internal string
}

type bankLoan struct {
	id, account   int64
	cust          int
	acct          *bankAcct
	principal     cents
	rateBP        int64 // yearly rate in hundredths of a percent
	term          int
	start         time.Time
	outstanding   cents
	payment       cents
	payments      []scnRow
	paidInstalmts int
}

func scnBank(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	from := asOf.AddDate(-2, 0, 0)

	// Branches.
	cities := []string{"Chicago", "Austin", "Seattle", "Denver", "Boston", "Atlanta", "Phoenix", "Portland"}
	for i, c := range cities {
		g.emit("branches", scnRow{"id": g.id("branches"), "code": strings.ToUpper(c[:3]) + fmt.Sprint(i+1), "name": c + " Main Street", "city": c})
		g.unit()
	}

	// The bank's own ledger accounts.
	internal := map[string]*bankAcct{}
	var accts []*bankAcct
	for _, name := range []string{"CASH-VAULT", "CARD-CLEAR", "FEE-INCOME", "INT-EXPENSE", "INT-INCOME", "LOAN-BOOK", "INCOMING"} {
		a := &bankAcct{id: g.id("accounts"), no: fmt.Sprintf("%-12s", name)[:12], kind: "internal", cust: -1, opened: asOf.AddDate(-10, 0, 0), internal: name}
		a.no = strings.ReplaceAll(a.no, " ", "0")
		internal[name] = a
		accts = append(accts, a)
	}

	// Customers and their accounts (written at the end, with their balances).
	nc := g.n(3000)
	type cust struct {
		id      int64
		joined  time.Time
		accts   []*bankAcct
		salary  cents
		payDay  int
		branch  int
		checkin *bankAcct
	}
	custs := make([]*cust, nc)
	for i := range custs {
		p := r.person()
		id := g.id("customers")
		joined := r.recent(asOf.AddDate(-6, 0, 0), asOf.AddDate(0, 0, -30)).Truncate(time.Second)
		c := &cust{id: id, joined: joined, branch: r.Intn(len(cities)), payDay: 1 + r.Intn(28),
			salary: r.lognormCents(3800, 0.45, 1200, 25000)}
		custs[i] = c
		g.emit("customers", scnRow{"id": id, "branch_id": int64(c.branch + 1), "first_name": p.First, "last_name": p.Last,
			"email": emailAt(p, id, sampleDomain(r.Rand)), "date_of_birth": dateOnly(joined.AddDate(-r.rangeI(18, 85), 0, -r.Intn(365))),
			"kyc_status": r.pickW("verified", 95, "pending", 4, "rejected", 1), "created_at": joined})
		g.unit()
		open := func(kind string) *bankAcct {
			a := &bankAcct{id: g.id("accounts"), kind: kind, cust: i,
				opened: joined.Add(time.Duration(r.Float64() * float64(minDur(60*24*time.Hour, asOf.Sub(joined)/2)))).Truncate(time.Second)}
			a.no = fmt.Sprintf("%02d%010d", c.branch+10, a.id)
			if kind == "credit" {
				a.limit = cents(int64(r.rangeI(10, 200)) * 10000)
			}
			c.accts = append(c.accts, a)
			accts = append(accts, a)
			return a
		}
		c.checkin = open("checking")
		if r.pct(55) {
			open("savings")
		}
		if r.pct(30) {
			open("credit")
		}
	}
	// Cards: on checking and credit accounts.
	type card struct {
		id   int64
		acct *bankAcct
	}
	var cards []card
	for _, a := range accts {
		if (a.kind == "checking" || a.kind == "credit") && r.pct(92) {
			a.card = g.id("cards")
			a.cardBlk = r.pct(2)
			cards = append(cards, card{a.card, a})
		}
	}

	// Merchants.
	type merchant struct {
		id     int64
		kind   int
		name   string
		median float64
	}
	var merchants []merchant
	for i := 0; i < 400; i++ {
		k := r.Intn(len(bankMerchantKinds))
		mk := bankMerchantKinds[k]
		name := pick(r.Rand, lastNames) + " " + pick(r.Rand, mk.words)
		id := g.id("merchants")
		g.emit("merchants", scnRow{"id": id, "name": name, "mcc": mk.mcc, "category": mk.category, "city": pick(r.Rand, cities)})
		g.unit()
		merchants = append(merchants, merchant{id, k, name, mk.median})
	}
	merchZ := newZipf(r, len(merchants), 0.8)

	// Loans: some customers borrow, at a time in the window.
	var loans []*bankLoan
	for i, c := range custs {
		if c.checkin == nil || !r.pct(15) {
			continue
		}
		start := r.between(maxT(from, c.checkin.opened.Add(24*time.Hour)), asOf.AddDate(0, 0, -20)).Truncate(time.Second)
		ln := &bankLoan{id: g.id("loans"), cust: i, acct: c.checkin, account: c.checkin.id,
			principal: cents(int64(r.rangeI(20, 400)) * 10000), rateBP: int64(r.rangeI(350, 1400)), term: []int{12, 24, 36, 48, 60}[r.Intn(5)], start: start}
		ln.outstanding = ln.principal
		mr := float64(ln.rateBP) / 10000 / 12
		ln.payment = cents(math.Round(float64(ln.principal) * mr / (1 - math.Pow(1+mr, -float64(ln.term)))))
		loans = append(loans, ln)
	}

	// The events, in time order.
	type event struct {
		at   time.Time
		kind string
		loan *bankLoan
		k    int
	}
	var evs []event
	for k, n := 0, g.n(50000); k < n; k++ {
		evs = append(evs, event{at: r.between(from, asOf.Add(-time.Minute)).Truncate(time.Second),
			kind: r.pickW("card_payment", 52, "transfer", 14, "withdrawal", 12, "deposit", 8, "repay_credit", 5, "fee", 5, "interest", 4)})
	}
	// Pay days: every customer is paid monthly.
	for m := from; m.Before(asOf); m = m.AddDate(0, 1, 0) {
		for ci, c := range custs {
			d := time.Date(m.Year(), m.Month(), c.payDay, 6, 0, 0, 0, time.UTC).Add(time.Duration(r.Intn(3600)) * time.Second)
			if d.After(from) && d.Before(asOf) && r.pct(35) {
				evs = append(evs, event{at: d, kind: "salary", k: ci})
			}
		}
	}
	for _, ln := range loans {
		evs = append(evs, event{at: ln.start, kind: "loan_disbursement", loan: ln})
		for k := 1; k <= ln.term; k++ {
			due := ln.start.AddDate(0, k, 0)
			if !due.Before(asOf) {
				break
			}
			evs = append(evs, event{at: due, kind: "loan_payment", loan: ln, k: k})
		}
	}
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].at.Before(evs[j].at) })

	custZ := newZipf(r, nc, 0.7)
	custRank := r.Perm(nc)
	pickAcct := func(t time.Time, kinds ...string) *bankAcct {
		for tries := 0; tries < 12; tries++ {
			c := custs[custRank[custZ.sample(r)]]
			var opts []*bankAcct
			for _, a := range c.accts {
				if !a.opened.After(t) && hasStr(kinds, a.kind) {
					opts = append(opts, a)
				}
			}
			if len(opts) > 0 {
				return opts[r.Intn(len(opts))]
			}
		}
		return nil
	}
	// post writes a transaction and its postings: legs of (account, amount) summing to zero.
	type leg struct {
		a   *bankAcct
		amt cents
	}
	post := func(t time.Time, kind, desc string, merch, cardID any, legs ...leg) {
		tid := g.id("transactions")
		g.emit("transactions", scnRow{"id": tid, "kind": kind, "description": desc, "merchant_id": merch, "card_id": cardID, "created_at": t})
		for _, l := range legs {
			l.a.balance += l.amt
			g.emit("postings", scnRow{"id": g.id("postings"), "transaction_id": tid, "account_id": l.a.id, "amount": l.amt, "balance_after": l.a.balance})
		}
		g.unit()
	}
	// room is how much an account can be debited.
	room := func(a *bankAcct) cents {
		if a.kind == "credit" {
			return a.balance + a.limit
		}
		return a.balance
	}
	dollars := func(median, sigma float64) cents {
		return cents(math.Max(100, math.Round(math.Exp(math.Log(median*100)+sigma*r.NormFloat64()))))
	}
	for _, e := range evs {
		t := e.at
		switch e.kind {
		case "salary":
			c := custs[e.k]
			if c.checkin == nil || c.checkin.opened.After(t) {
				continue
			}
			post(t, "deposit", "Salary", nil, nil, leg{c.checkin, c.salary}, leg{internal["INCOMING"], -c.salary})
		case "deposit":
			a := pickAcct(t, "checking", "savings")
			if a == nil {
				continue
			}
			amt := dollars(250, 0.9)
			post(t, "deposit", pick(r.Rand, []string{"Cash deposit", "Mobile check deposit", "Incoming wire"}), nil, nil, leg{a, amt}, leg{internal["INCOMING"], -amt})
		case "withdrawal":
			a := pickAcct(t, "checking")
			if a == nil {
				continue
			}
			amt := cents(int64(r.rangeI(1, 25)) * 2000)
			if amt > room(a) {
				continue
			}
			post(t, "withdrawal", "ATM withdrawal", nil, nil, leg{a, -amt}, leg{internal["CASH-VAULT"], amt})
		case "card_payment":
			a := pickAcct(t, "checking", "credit")
			if a == nil || a.card == 0 || a.cardBlk {
				continue
			}
			m := merchants[merchZ.sample(r)]
			amt := dollars(m.median, 0.7)
			if amt > room(a) {
				continue
			}
			post(t, "card_payment", m.name, m.id, a.card, leg{a, -amt}, leg{internal["CARD-CLEAR"], amt})
		case "transfer":
			a := pickAcct(t, "checking", "savings")
			if a == nil || room(a) < 1000 {
				continue
			}
			var to *bankAcct
			c := custs[a.cust]
			for _, b := range c.accts {
				if b != a && b.kind != "credit" && !b.opened.After(t) && r.pct(60) {
					to = b
				}
			}
			desc := "Transfer between own accounts"
			if to == nil {
				to = pickAcct(t, "checking")
				desc = "Transfer to another customer"
			}
			if to == nil || to == a {
				continue
			}
			amt := minC(dollars(300, 1), room(a))
			post(t, "transfer", desc, nil, nil, leg{a, -amt}, leg{to, amt})
		case "repay_credit":
			a := pickAcct(t, "credit")
			if a == nil || a.balance >= 0 {
				continue
			}
			var from *bankAcct
			for _, b := range custs[a.cust].accts {
				if b.kind == "checking" && !b.opened.After(t) {
					from = b
				}
			}
			if from == nil || room(from) <= 0 {
				continue
			}
			amt := minC(-a.balance, room(from))
			post(t, "transfer", "Credit card repayment", nil, nil, leg{from, -amt}, leg{a, amt})
		case "fee":
			a := pickAcct(t, "checking")
			if a == nil {
				continue
			}
			amt := cents(int64(r.rangeI(5, 15)) * 100)
			if amt > room(a) {
				continue
			}
			post(t, "fee", "Monthly account fee", nil, nil, leg{a, -amt}, leg{internal["FEE-INCOME"], amt})
		case "interest":
			a := pickAcct(t, "savings")
			if a == nil || a.balance <= 0 {
				continue
			}
			amt := cents(math.Max(1, math.Round(float64(a.balance)*(0.0005+r.Float64()*0.003))))
			post(t, "interest", "Interest", nil, nil, leg{a, amt}, leg{internal["INT-EXPENSE"], -amt})
		case "loan_disbursement":
			ln := e.loan
			post(t, "loan_disbursement", fmt.Sprintf("Loan %d paid out", ln.id), nil, nil, leg{ln.acct, ln.principal}, leg{internal["LOAN-BOOK"], -ln.principal})
		case "loan_payment":
			ln := e.loan
			if ln.outstanding <= 0 {
				continue
			}
			mr := float64(ln.rateBP) / 10000 / 12
			interest := cents(math.Round(float64(ln.outstanding) * mr))
			principal := ln.payment - interest
			if e.k == ln.term || principal > ln.outstanding {
				principal = ln.outstanding
			}
			due := principal + interest
			if room(ln.acct) < due {
				// The customer tops the account up first.
				top := due - room(ln.acct)
				post(t.Add(-time.Minute), "deposit", "Transfer in for a loan payment", nil, nil, leg{ln.acct, top}, leg{internal["INCOMING"], -top})
			}
			tid := g.nextID("transactions")
			post(t, "loan_payment", fmt.Sprintf("Loan %d instalment %d", ln.id, e.k), nil, nil,
				leg{ln.acct, -due}, leg{internal["LOAN-BOOK"], principal}, leg{internal["INT-INCOME"], interest})
			ln.outstanding -= principal
			ln.payments = append(ln.payments, scnRow{"id": g.id("loan_payments"), "loan_id": ln.id, "transaction_id": tid,
				"due_on": dateOnly(t), "principal_part": principal, "interest_part": interest})
		}
	}

	// Accounts, cards and loans, as they stand.
	for _, a := range accts {
		var cust, limit any
		if a.cust >= 0 {
			cust = custs[a.cust].id
		}
		if a.kind == "credit" {
			limit = a.limit
		}
		status := "open"
		if a.cust >= 0 {
			switch {
			case a.balance == 0 && r.pct(40):
				status = "closed"
			case r.pct(2):
				status = "frozen"
			}
		}
		g.emit("accounts", scnRow{"id": a.id, "customer_id": cust, "account_no": a.no, "type": a.kind, "currency": "USD", "status": status,
			"credit_limit": limit, "balance": a.balance, "opened_at": a.opened})
		g.unit()
	}
	for _, c := range cards {
		status := "active"
		if c.acct.cardBlk {
			status = "blocked"
		}
		g.emit("cards", scnRow{"id": c.id, "account_id": c.acct.id, "token": "tok_" + randHexFrom(r, 20), "last4": luhnLast4(r),
			"brand": r.pickW("visa", 55, "mastercard", 35, "amex", 10), "status": status,
			"expires_on": dateOnly(asOf.AddDate(0, 1+r.Intn(48), 0))})
		g.unit()
	}
	for _, ln := range loans {
		status := "active"
		if ln.outstanding == 0 {
			status = "paid_off"
		}
		g.emit("loans", scnRow{"id": ln.id, "customer_id": custs[ln.cust].id, "account_id": ln.account, "principal": ln.principal,
			"rate_pct": cents(ln.rateBP), "term_months": ln.term, "started_on": dateOnly(ln.start), "outstanding": ln.outstanding, "status": status})
		for _, p := range ln.payments {
			g.emit("loan_payments", p)
		}
		g.unit()
	}
}

func minC(a, b cents) cents {
	if a < b {
		return a
	}
	return b
}

// randHexFrom is n hex digits from the scenario's random source.
func randHexFrom(r *randSrc, n int) string {
	const hexd = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = hexd[r.Intn(16)]
	}
	return string(b)
}

// luhnLast4 is the last four digits of a random 16-digit number that passes the Luhn check.
func luhnLast4(r *randSrc) string {
	d := make([]int, 16)
	d[0] = 4
	for i := 1; i < 15; i++ {
		d[i] = r.Intn(10)
	}
	sum := 0
	for i := 0; i < 15; i++ {
		x := d[14-i]
		if i%2 == 0 {
			x *= 2
			if x > 9 {
				x -= 9
			}
		}
		sum += x
	}
	d[15] = (10 - sum%10) % 10
	return fmt.Sprintf("%d%d%d%d", d[12], d[13], d[14], d[15])
}
