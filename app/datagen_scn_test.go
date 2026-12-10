package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// memSink keeps every generated row, for checking the rules without a database.
type memSink struct{ rows map[string][]scnRow }

func (s *memSink) emit(t *scnTable, r scnRow) error {
	s.rows[t.Name] = append(s.rows[t.Name], r)
	return nil
}
func (s *memSink) endUnit() error { return nil }
func (s *memSink) flush() error   { return nil }

func genScenario(t *testing.T, name string, scale float64, seed int64) (*scnDef, *memSink, *scnGen) {
	t.Helper()
	d, err := scenarioByName(name)
	if err != nil {
		t.Fatal(err)
	}
	s := &memSink{rows: map[string][]scnRow{}}
	asOf := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	g := newScnGen(d, seed, asOf, scale, s, context.Background())
	if err := g.run(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d, s, g
}

func TestScenariosLoad(t *testing.T) {
	defs, err := scenarios()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, d := range defs {
		names[d.Name] = true
	}
	for _, want := range scnNames() {
		if !names[want] {
			t.Errorf("scenario %s is missing", want)
		}
	}
}

// The DDL only creates, and every table has a primary key (PXC refuses one without).
func TestScenarioDDLOnlyCreates(t *testing.T) {
	defs, _ := scenarios()
	for _, d := range defs {
		for _, eng := range []string{"mysql", "postgres"} {
			for _, stmt := range d.createTables(eng) {
				up := strings.ToUpper(stmt)
				if !strings.HasPrefix(up, "CREATE TABLE ") || !strings.Contains(up, "PRIMARY KEY") {
					t.Errorf("%s/%s: %s", d.Name, eng, stmt)
				}
				for _, bad := range []string{"DROP ", "TRUNCATE ", "DELETE "} {
					if strings.Contains(up, bad) {
						t.Errorf("%s/%s: contains %s", d.Name, eng, bad)
					}
				}
			}
		}
	}
}

// Every generated row fits its table: keys unique, NOT NULL filled, references resolve,
// enums and lengths respected. This is what the database would otherwise refuse.
func TestScenarioRowsFitTheSchema(t *testing.T) {
	for _, name := range scnNames() {
		d, s, _ := genScenario(t, name, 0.3, 42)
		ids := map[string]map[int64]bool{}
		for _, tb := range d.Tables {
			ids[tb.Name] = map[int64]bool{}
			for _, r := range s.rows[tb.Name] {
				if tb.hasID {
					ids[tb.Name][toInt64(r["id"])] = true
				}
			}
			if len(s.rows[tb.Name]) == 0 {
				t.Errorf("%s.%s: no rows", name, tb.Name)
			}
		}
		for _, tb := range d.Tables {
			keys := [][]string{}
			if tb.hasID {
				keys = append(keys, []string{"id"})
			} else {
				keys = append(keys, tb.PrimaryKey)
			}
			for _, c := range tb.Columns {
				if c.Unique {
					keys = append(keys, []string{c.Name})
				}
			}
			keys = append(keys, tb.Unique...)
			for _, k := range keys {
				seen := map[string]bool{}
				for _, r := range s.rows[tb.Name] {
					var parts []string
					null := false
					for _, col := range k {
						if r[col] == nil {
							null = true
						}
						parts = append(parts, fmt.Sprint(r[col]))
					}
					if null {
						continue
					}
					key := strings.Join(parts, "|")
					if seen[key] {
						t.Errorf("%s.%s: duplicate (%s) = %s", name, tb.Name, strings.Join(k, ","), key)
						break
					}
					seen[key] = true
				}
			}
			for _, r := range s.rows[tb.Name] {
				for _, c := range tb.Columns {
					v, present := r[c.Name]
					if c.Deferred {
						continue
					}
					if !present || v == nil {
						if !c.Nullable && c.base != "id" {
							t.Errorf("%s.%s.%s is NOT NULL but empty", name, tb.Name, c.Name)
							return
						}
						continue
					}
					switch c.base {
					case "ref":
						rt, _, _ := strings.Cut(c.Ref, ".")
						if !ids[rt][toInt64(v)] {
							t.Errorf("%s.%s.%s = %v references no %s", name, tb.Name, c.Name, v, rt)
							return
						}
					case "enum":
						if !hasStr(c.Values, fmt.Sprint(v)) {
							t.Errorf("%s.%s.%s = %q is not one of %v", name, tb.Name, c.Name, v, c.Values)
							return
						}
					case "string", "char":
						if n := len([]rune(v.(string))); n > c.arg(0, 255) {
							t.Errorf("%s.%s.%s is %d characters, more than %d: %q", name, tb.Name, c.Name, n, c.arg(0, 255), v)
							return
						}
					case "decimal":
						p, sc := c.arg(0, 12), c.arg(1, 2)
						lim := 1.0
						for i := 0; i < p-sc; i++ {
							lim *= 10
						}
						var f float64
						switch x := v.(type) {
						case cents:
							f = float64(x) / 100
						case scnDec1:
							f = float64(x) / 10
						}
						if f >= lim || f <= -lim {
							t.Errorf("%s.%s.%s = %v does not fit decimal(%d,%d)", name, tb.Name, c.Name, v, p, sc)
							return
						}
					case "timestamp", "date":
						// An expiry date is in the future by nature (a card's).
						if strings.Contains(c.Name, "expires") {
							continue
						}
						if v.(time.Time).After(time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC).AddDate(0, 0, 130)) {
							t.Errorf("%s.%s.%s = %v is too far in the future", name, tb.Name, c.Name, v)
							return
						}
					}
				}
			}
		}
	}
}

// The same seed makes the same rows; another seed makes others.
func TestScenarioSeedReproduces(t *testing.T) {
	for _, name := range []string{"ecommerce", "hr"} {
		_, a, _ := genScenario(t, name, 0.1, 7)
		_, b, _ := genScenario(t, name, 0.1, 7)
		_, c, _ := genScenario(t, name, 0.1, 8)
		fa, fb, fc := fmt.Sprint(a.rows), fmt.Sprint(b.rows), fmt.Sprint(c.rows)
		if fa != fb {
			t.Errorf("%s: the same seed gave different rows", name)
		}
		if fa == fc {
			t.Errorf("%s: different seeds gave the same rows", name)
		}
	}
}

func TestEcommerceTotalsAddUp(t *testing.T) {
	_, s, _ := genScenario(t, "ecommerce", 0.3, 3)
	lines := map[int64]cents{}
	for _, l := range s.rows["order_items"] {
		lt := l["line_total"].(cents)
		if lt != cents(l["quantity"].(int))*l["unit_price"].(cents) {
			t.Fatalf("line %v: total is not quantity × price", l["id"])
		}
		lines[toInt64(l["order_id"])] += lt
	}
	captured := map[int64]cents{}
	for _, p := range s.rows["payments"] {
		if p["status"] == "captured" {
			captured[toInt64(p["order_id"])] = p["amount"].(cents)
		}
	}
	for _, o := range s.rows["orders"] {
		id := toInt64(o["id"])
		sub := o["subtotal"].(cents)
		if sub != lines[id] {
			t.Fatalf("order %d: subtotal %v, lines %v", id, sub, lines[id])
		}
		grand := o["grand_total"].(cents)
		if grand != sub-o["discount_total"].(cents)+o["shipping_total"].(cents)+o["tax_total"].(cents) {
			t.Fatalf("order %d: grand total does not add up", id)
		}
		if c, ok := captured[id]; ok && c != grand {
			t.Fatalf("order %d: captured %v, grand total %v", id, c, grand)
		}
		if o["status"] == "pending" && captured[id] != 0 {
			t.Fatalf("order %d is pending but paid", id)
		}
	}
	if n := len(s.rows["reviews"]); n == 0 {
		t.Error("no reviews")
	}
}

func TestHRPeriodsAndPay(t *testing.T) {
	_, s, _ := genScenario(t, "hr", 0.3, 5)
	type sal struct {
		from, to time.Time
		amt      cents
	}
	byEmp := map[int64][]sal{}
	for _, r := range s.rows["salaries"] {
		x := sal{from: r["effective_from"].(time.Time), amt: r["amount"].(cents)}
		if r["effective_to"] != nil {
			x.to = r["effective_to"].(time.Time)
		}
		byEmp[toInt64(r["employee_id"])] = append(byEmp[toInt64(r["employee_id"])], x)
	}
	status := map[int64]string{}
	roots := 0
	for _, e := range s.rows["employees"] {
		status[toInt64(e["id"])] = e["status"].(string)
		if e["manager_id"] == nil {
			roots++
		}
	}
	if roots != 1 {
		t.Errorf("%d employees without a manager, want 1", roots)
	}
	for id, ss := range byEmp {
		open := 0
		for i, x := range ss {
			if x.to.IsZero() {
				open++
			} else if i+1 < len(ss) && !x.to.AddDate(0, 0, 1).Equal(ss[i+1].from) {
				t.Fatalf("employee %d: salary periods are not contiguous", id)
			}
		}
		if (status[id] != "terminated") != (open == 1) {
			t.Fatalf("employee %d (%s): %d open salary periods", id, status[id], open)
		}
	}
	for _, p := range s.rows["payslips"] {
		if p["net"].(cents) != p["gross"].(cents)-p["tax"].(cents)-p["deductions"].(cents) {
			t.Fatalf("payslip %v does not add up", p["id"])
		}
	}
	used := map[string]int64{}
	for _, l := range s.rows["leave_requests"] {
		if l["status"] == "approved" {
			k := fmt.Sprint(l["employee_id"], l["leave_type_id"], l["start_date"].(time.Time).Year())
			used[k] += int64(l["days"].(scnDec1))
		}
	}
	for _, b := range s.rows["leave_balances"] {
		k := fmt.Sprint(b["employee_id"], b["leave_type_id"], b["year"])
		if int64(b["used"].(scnDec1)) != used[k] || b["used"].(scnDec1) > b["entitled"].(scnDec1) {
			t.Fatalf("leave balance %s: used %v, approved %v, entitled %v", k, b["used"], used[k], b["entitled"])
		}
	}
}

// scnNames is every scenario with a row generator, in a fixed order.
func scnNames() []string {
	var out []string
	for n := range scnGenerators {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// The library's own rules: a copy is lent to one member at a time, its status follows its
// open loan, only active members hold a copy now, every late return has the right fine, and
// a hold's dates follow its status.
func TestLibraryLoansAndFines(t *testing.T) {
	_, s, g := genScenario(t, "library", 0.5, 7)
	ts := func(v any) time.Time { return v.(time.Time) }
	joined := map[int64]time.Time{}
	active := map[int64]bool{}
	for _, m := range s.rows["members"] {
		joined[toInt64(m["id"])] = ts(m["joined_at"])
		active[toInt64(m["id"])] = m["status"] == "active"
	}
	type cp struct {
		acquired time.Time
		status   string
		branch   int64
	}
	copies := map[int64]cp{}
	for _, c := range s.rows["copies"] {
		copies[toInt64(c["id"])] = cp{ts(c["acquired_on"]), c["status"].(string), toInt64(c["branch_id"])}
	}
	byCopy := map[int64][]scnRow{}
	open := map[int64]int{}
	fineOf := map[int64]scnRow{}
	for _, f := range s.rows["fines"] {
		fineOf[toInt64(f["loan_id"])] = f
	}
	for _, l := range s.rows["loans"] {
		cid := toInt64(l["copy_id"])
		byCopy[cid] = append(byCopy[cid], l)
		mid := toInt64(l["member_id"])
		la := ts(l["loaned_at"])
		if la.Before(joined[mid]) || la.Before(copies[cid].acquired) || la.After(g.asOf) {
			t.Fatalf("loan %v at %v: member joined %v, copy bought %v", l["id"], la, joined[mid], copies[cid].acquired)
		}
		if toInt64(l["branch_id"]) != copies[cid].branch || !ts(l["due_at"]).After(la) {
			t.Fatalf("loan %v: wrong branch or due date", l["id"])
		}
		f, hasFine := fineOf[toInt64(l["id"])]
		if l["returned_at"] == nil {
			open[cid]++
			if !active[mid] {
				t.Fatalf("open loan %v held by an inactive member", l["id"])
			}
			if hasFine {
				t.Fatalf("open loan %v has a fine", l["id"])
			}
			continue
		}
		late := libDaysLate(ts(l["due_at"]), ts(l["returned_at"]))
		if late >= 1 != hasFine {
			t.Fatalf("loan %v: %d days late, fine %v", l["id"], late, hasFine)
		}
		if hasFine {
			want := cents(late * 25)
			if want > 1000 {
				want = 1000
			}
			if f["amount"].(cents) != want || toInt64(f["member_id"]) != mid {
				t.Fatalf("fine on loan %v: %v for %d days late", l["id"], f["amount"], late)
			}
			if (f["status"] == "paid") != (f["paid_at"] != nil) {
				t.Fatalf("fine %v: status %v, paid_at %v", f["id"], f["status"], f["paid_at"])
			}
		}
	}
	for cid, ls := range byCopy {
		sort.Slice(ls, func(i, j int) bool { return ts(ls[i]["loaned_at"]).Before(ts(ls[j]["loaned_at"])) })
		for i := 1; i < len(ls); i++ {
			prev := ls[i-1]["returned_at"]
			if prev == nil || !ts(prev).Before(ts(ls[i]["loaned_at"])) {
				t.Fatalf("copy %d: loans %v and %v overlap", cid, ls[i-1]["id"], ls[i]["id"])
			}
		}
	}
	for cid, c := range copies {
		if (c.status == "on_loan") != (open[cid] == 1) || open[cid] > 1 {
			t.Fatalf("copy %d: status %s with %d open loans", cid, c.status, open[cid])
		}
	}
	for _, h := range s.rows["holds"] {
		st := h["status"]
		ready, closed := h["ready_at"] != nil, h["closed_at"] != nil
		ok := map[any]bool{"waiting": !ready && !closed, "ready": ready && !closed, "fulfilled": ready && closed,
			"expired": ready && closed, "cancelled": closed}[st]
		if !ok || !active[toInt64(h["member_id"])] {
			t.Fatalf("hold %v: status %v, ready %v, closed %v", h["id"], st, h["ready_at"], h["closed_at"])
		}
	}
	if n := len(s.rows["loans"]); n < 20000 || n > 30000 {
		t.Errorf("%d loans at scale 0.5, want about 25,000", n)
	}
	if n := len(s.rows["copies"]); n < 11000 || n > 14000 {
		t.Errorf("%d copies at scale 0.5, want about 12,500", n)
	}
	t.Logf("scale 0.5: %d books, %d copies, %d members, %d loans, %d fines, %d holds",
		len(s.rows["books"]), len(s.rows["copies"]), len(s.rows["members"]), len(s.rows["loans"]), len(s.rows["fines"]), len(s.rows["holds"]))
}

// The blog's rules: replies stay on their parent's post and come after it, nobody acts
// before joining, comments and likes only on published posts, nobody follows themselves.
func TestBlogThreadsAndFollows(t *testing.T) {
	_, s, _ := genScenario(t, "blog", 1, 3)
	ts := func(v any) time.Time { return v.(time.Time) }
	joined := map[int64]time.Time{}
	for _, u := range s.rows["users"] {
		joined[toInt64(u["id"])] = ts(u["created_at"])
	}
	pub := map[int64]any{}
	for _, p := range s.rows["posts"] {
		pub[toInt64(p["id"])] = p["published_at"]
		if ts(p["created_at"]).Before(joined[toInt64(p["author_id"])]) {
			t.Fatalf("post %v before its author joined", p["id"])
		}
		if (p["status"] == "draft") != (p["published_at"] == nil) {
			t.Fatalf("post %v: %v, published %v", p["id"], p["status"], p["published_at"])
		}
	}
	byID := map[int64]scnRow{}
	for _, c := range s.rows["comments"] {
		byID[toInt64(c["id"])] = c
	}
	for _, c := range s.rows["comments"] {
		at := ts(c["created_at"])
		p := pub[toInt64(c["post_id"])]
		if p == nil || at.Before(ts(p)) || at.Before(joined[toInt64(c["author_id"])]) {
			t.Fatalf("comment %v at %v: post published %v", c["id"], at, p)
		}
		if c["parent_id"] != nil {
			par := byID[toInt64(c["parent_id"])]
			if toInt64(par["post_id"]) != toInt64(c["post_id"]) || at.Before(ts(par["created_at"])) {
				t.Fatalf("reply %v to %v", c["id"], c["parent_id"])
			}
		}
	}
	for _, l := range s.rows["likes"] {
		p := pub[toInt64(l["post_id"])]
		if p == nil || ts(l["created_at"]).Before(ts(p)) || ts(l["created_at"]).Before(joined[toInt64(l["user_id"])]) {
			t.Fatalf("like %v", l)
		}
	}
	for _, f := range s.rows["follows"] {
		a, b := toInt64(f["follower_id"]), toInt64(f["followee_id"])
		if a == b || ts(f["created_at"]).Before(joined[a]) || ts(f["created_at"]).Before(joined[b]) {
			t.Fatalf("follow %v", f)
		}
	}
	t.Logf("scale 1: %d users, %d posts, %d post_tags, %d comments, %d likes, %d follows",
		len(s.rows["users"]), len(s.rows["posts"]), len(s.rows["post_tags"]), len(s.rows["comments"]), len(s.rows["likes"]), len(s.rows["follows"]))
}

// The helpdesk's rules, as its checks state them: the organization is the requester's, the
// status matches the timestamps, the first response is the first agent comment, and the SLA
// flag follows the policy from the stored (whole-second) values.
func TestHelpdeskTicketsAndSLA(t *testing.T) {
	_, s, _ := genScenario(t, "helpdesk", 0.5, 9)
	ts := func(v any) time.Time { return v.(time.Time) }
	org := map[int64]any{}
	for _, u := range s.rows["users"] {
		org[toInt64(u["id"])] = u["organization_id"]
	}
	firstAgent := map[int64]time.Time{}
	for _, c := range s.rows["ticket_comments"] {
		tid := toInt64(c["ticket_id"])
		if c["author_type"] == "agent" {
			if c["agent_id"] == nil || c["user_id"] != nil {
				t.Fatalf("agent comment %v", c)
			}
			if f, ok := firstAgent[tid]; !ok || ts(c["created_at"]).Before(f) {
				firstAgent[tid] = ts(c["created_at"])
			}
		} else if c["user_id"] == nil || c["agent_id"] != nil {
			t.Fatalf("requester comment %v", c)
		}
	}
	hours := map[string][2]int{"low": {24, 120}, "normal": {8, 72}, "high": {4, 24}, "urgent": {1, 8}}
	breached := 0
	for _, tk := range s.rows["tickets"] {
		id := toInt64(tk["id"])
		if fmt.Sprint(org[toInt64(tk["requester_id"])]) != fmt.Sprint(tk["organization_id"]) {
			t.Fatalf("ticket %d: organization %v, requester's %v", id, tk["organization_id"], org[toInt64(tk["requester_id"])])
		}
		st := tk["status"].(string)
		fr, sv := tk["first_response_at"], tk["solved_at"]
		if (st == "new") != (fr == nil) || (st == "new") != (tk["assignee_id"] == nil) || (st == "solved" || st == "closed") != (sv != nil) {
			t.Fatalf("ticket %d: %s with first response %v, solved %v", id, st, fr, sv)
		}
		if f, ok := firstAgent[id]; (fr == nil) == ok || (ok && !f.Equal(ts(fr))) {
			t.Fatalf("ticket %d: first response %v, first agent comment %v", id, fr, f)
		}
		h := hours[tk["priority"].(string)]
		want := false
		if fr != nil && ts(fr).Sub(ts(tk["created_at"])) > time.Duration(h[0])*time.Hour {
			want = true
		}
		if sv != nil && ts(sv).Sub(ts(tk["created_at"])) > time.Duration(h[1])*time.Hour {
			want = true
		}
		if tk["sla_breached"] != want {
			t.Fatalf("ticket %d: sla_breached %v, want %v", id, tk["sla_breached"], want)
		}
		if want {
			breached++
		}
	}
	t.Logf("scale 0.5: %d tickets (%d breached), %d comments, %d tags on tickets",
		len(s.rows["tickets"]), breached, len(s.rows["ticket_comments"]), len(s.rows["ticket_tags"]))
}

// The restaurant's rules, as its checks state them.
func TestRestaurantTablesShiftsAndBills(t *testing.T) {
	_, s, _ := genScenario(t, "restaurant", 1, 4)
	ts := func(v any) time.Time { return v.(time.Time) }
	seats, tableLoc := map[int64]int{}, map[int64]int64{}
	for _, d := range s.rows["dining_tables"] {
		seats[toInt64(d["id"])] = d["seats"].(int)
		tableLoc[toInt64(d["id"])] = toInt64(d["location_id"])
	}
	taxBP := map[int64]int64{}
	for _, l := range s.rows["locations"] {
		taxBP[toInt64(l["id"])] = int64(l["tax_pct"].(cents))
	}
	type iv struct{ a, b time.Time }
	byTable := map[int64][]iv{}
	resTable := map[int64]int64{}
	for _, rv := range s.rows["reservations"] {
		tid := toInt64(rv["table_id"])
		resTable[toInt64(rv["id"])] = tid
		if rv["party_size"].(int) > seats[tid] || tableLoc[tid] != toInt64(rv["location_id"]) {
			t.Fatalf("reservation %v at table %d", rv, tid)
		}
		if rv["status"] == "cancelled" {
			continue
		}
		a := ts(rv["reserved_for"])
		byTable[tid] = append(byTable[tid], iv{a, a.Add(time.Duration(rv["duration_minutes"].(int)) * time.Minute)})
	}
	for tid, ivs := range byTable {
		for i := range ivs {
			for j := i + 1; j < len(ivs); j++ {
				if ivs[i].a.Before(ivs[j].b) && ivs[j].a.Before(ivs[i].b) {
					t.Fatalf("table %d booked twice: %v and %v", tid, ivs[i], ivs[j])
				}
			}
		}
	}
	shifts := map[int64][]iv{}
	for _, h := range s.rows["shifts"] {
		sid := toInt64(h["staff_id"])
		shifts[sid] = append(shifts[sid], iv{ts(h["starts_at"]), ts(h["ends_at"])})
	}
	for sid, ivs := range shifts {
		for i := range ivs {
			for j := i + 1; j < len(ivs); j++ {
				if ivs[i].a.Before(ivs[j].b) && ivs[j].a.Before(ivs[i].b) {
					t.Fatalf("staff %d on two shifts at once", sid)
				}
			}
		}
	}
	lines := map[int64]cents{}
	for _, li := range s.rows["order_items"] {
		if li["line_total"].(cents) != li["unit_price"].(cents)*cents(li["quantity"].(int)) {
			t.Fatalf("line %v", li)
		}
		lines[toInt64(li["order_id"])] += li["line_total"].(cents)
	}
	paid := map[int64]cents{}
	for _, p := range s.rows["payments"] {
		paid[toInt64(p["order_id"])] += p["amount"].(cents)
	}
	for _, o := range s.rows["orders"] {
		id := toInt64(o["id"])
		sub, tax, tip, total := o["subtotal"].(cents), o["tax"].(cents), o["tip"].(cents), o["total"].(cents)
		if lines[id] != sub || total != sub+tax+tip || int64(tax) != (int64(sub)*taxBP[toInt64(o["location_id"])]+5000)/10000 {
			t.Fatalf("order %d: lines %v sub %v tax %v tip %v total %v", id, lines[id], sub, tax, tip, total)
		}
		if (o["status"] == "paid") != (paid[id] != 0) || (o["status"] == "paid" && paid[id] != total) {
			t.Fatalf("order %d %v: paid %v of %v", id, o["status"], paid[id], total)
		}
		on := false
		for _, h := range shifts[toInt64(o["server_id"])] {
			on = on || (!ts(o["opened_at"]).Before(h.a) && ts(o["opened_at"]).Before(h.b))
		}
		if !on {
			t.Fatalf("order %d: server %v not on shift at %v", id, o["server_id"], o["opened_at"])
		}
		if o["reservation_id"] != nil && resTable[toInt64(o["reservation_id"])] != toInt64(o["table_id"]) {
			t.Fatalf("order %d: reservation at another table", id)
		}
	}
	t.Logf("scale 1: %d reservations, %d orders, %d lines, %d payments, %d shifts, %d menu items",
		len(s.rows["reservations"]), len(s.rows["orders"]), len(s.rows["order_items"]), len(s.rows["payments"]), len(s.rows["shifts"]), len(s.rows["menu_items"]))
}

// The bank's rules: every transaction sums to zero over two or more postings, each posting's
// balance_after is the running sum in id order, balances are the sums, nothing customer-owned
// goes below zero (or past a credit limit), and loans add up.
func TestBankDoubleEntry(t *testing.T) {
	_, s, _ := genScenario(t, "bank", 1, 11)
	type acct struct {
		kind  string
		limit cents
		bal   cents
	}
	accts := map[int64]*acct{}
	for _, a := range s.rows["accounts"] {
		ac := &acct{kind: a["type"].(string), bal: a["balance"].(cents)}
		if a["credit_limit"] != nil {
			ac.limit = a["credit_limit"].(cents)
		}
		accts[toInt64(a["id"])] = ac
	}
	sum, n := map[int64]cents{}, map[int64]int{}
	running := map[int64]cents{}
	for _, p := range s.rows["postings"] {
		tid, aid, amt := toInt64(p["transaction_id"]), toInt64(p["account_id"]), p["amount"].(cents)
		sum[tid] += amt
		n[tid]++
		running[aid] += amt
		if p["balance_after"].(cents) != running[aid] {
			t.Fatalf("posting %v: balance_after %v, running %v", p["id"], p["balance_after"], running[aid])
		}
		a := accts[aid]
		if (a.kind == "checking" || a.kind == "savings") && running[aid] < 0 || a.kind == "credit" && running[aid] < -a.limit {
			t.Fatalf("account %d (%s) at %v", aid, a.kind, running[aid])
		}
	}
	for _, tx := range s.rows["transactions"] {
		id := toInt64(tx["id"])
		if n[id] < 2 || sum[id] != 0 {
			t.Fatalf("transaction %d: %d postings summing to %v", id, n[id], sum[id])
		}
	}
	for id, a := range accts {
		if a.bal != running[id] {
			t.Fatalf("account %d: balance %v, postings %v", id, a.bal, running[id])
		}
	}
	paid := map[int64]cents{}
	for _, lp := range s.rows["loan_payments"] {
		paid[toInt64(lp["loan_id"])] += lp["principal_part"].(cents)
	}
	for _, l := range s.rows["loans"] {
		out := l["outstanding"].(cents)
		if out != l["principal"].(cents)-paid[toInt64(l["id"])] || (l["status"] == "paid_off") != (out == 0) || out < 0 {
			t.Fatalf("loan %v", l)
		}
	}
	t.Logf("scale 1: %d accounts, %d transactions, %d postings, %d loans, %d loan payments",
		len(s.rows["accounts"]), len(s.rows["transactions"]), len(s.rows["postings"]), len(s.rows["loans"]), len(s.rows["loan_payments"]))
}

// The hotel's rules: no room has two live bookings on one night, a party fits its room, the
// total is nights × rate, a stay that has ended is paid in full, and it has its cleaning.
func TestHotelCalendars(t *testing.T) {
	_, s, g := genScenario(t, "hotel", 1, 5)
	ts := func(v any) time.Time { return v.(time.Time) }
	today := dateOnly(g.asOf)
	capOf, roomType := map[int64]int{}, map[int64]int64{}
	for _, rt := range s.rows["room_types"] {
		capOf[toInt64(rt["id"])] = rt["capacity"].(int)
	}
	for _, rm := range s.rows["rooms"] {
		roomType[toInt64(rm["id"])] = toInt64(rm["room_type_id"])
	}
	paid := map[int64]cents{}
	for _, p := range s.rows["payments"] {
		paid[toInt64(p["booking_id"])] += p["amount"].(cents)
	}
	cleaned := map[string]bool{}
	for _, h := range s.rows["housekeeping"] {
		if h["kind"] == "clean" {
			cleaned[fmt.Sprint(h["room_id"], ts(h["task_date"]).Format("2006-01-02"))] = true
		}
	}
	type stay struct{ in, out time.Time }
	live := map[int64][]stay{}
	for _, b := range s.rows["bookings"] {
		id, room := toInt64(b["id"]), toInt64(b["room_id"])
		in, out := ts(b["check_in"]), ts(b["check_out"])
		nights := int64(out.Sub(in).Hours() / 24)
		if nights < 1 || b["total"].(cents) != b["nightly_rate"].(cents)*cents(nights) {
			t.Fatalf("booking %d: %d nights, total %v", id, nights, b["total"])
		}
		if b["adults"].(int)+b["children"].(int) > capOf[roomType[room]] || ts(b["created_at"]).After(in) {
			t.Fatalf("booking %d: party or created_at", id)
		}
		st := b["status"]
		switch {
		case st == "cancelled":
			if paid[id] != 0 {
				t.Fatalf("cancelled booking %d paid %v", id, paid[id])
			}
			continue
		case st == "checked_out":
			if out.After(today) || paid[id] != b["total"].(cents) || !cleaned[fmt.Sprint(room, out.Format("2006-01-02"))] {
				t.Fatalf("booking %d checked out on %v: paid %v of %v, cleaned %v", id, out, paid[id], b["total"], cleaned[fmt.Sprint(room, out.Format("2006-01-02"))])
			}
		case st == "checked_in":
			if in.After(today) || !out.After(today) {
				t.Fatalf("booking %d in house from %v to %v", id, in, out)
			}
		case st == "confirmed":
			if !in.After(today) {
				t.Fatalf("booking %d confirmed for %v", id, in)
			}
		}
		for _, o := range live[room] {
			if in.Before(o.out) && o.in.Before(out) {
				t.Fatalf("room %d: %v–%v overlaps %v–%v", room, in, out, o.in, o.out)
			}
		}
		live[room] = append(live[room], stay{in, out})
	}
	t.Logf("scale 1: %d rooms, %d bookings, %d payments, %d housekeeping tasks", len(s.rows["rooms"]), len(s.rows["bookings"]), len(s.rows["payments"]), len(s.rows["housekeeping"]))
}

// The iot rules: readings stay inside their device's reporting window and their sensor's
// range, last_seen_at is the latest reading, and each alert opens above its threshold and
// keeps the highest reading until it clears.
func TestIoTSeriesAndAlerts(t *testing.T) {
	_, s, g := genScenario(t, "iot", 1, 8)
	ts := func(v any) time.Time { return v.(time.Time) }
	type dev struct {
		installed, seen time.Time
		status          string
	}
	devs := map[int64]dev{}
	for _, d := range s.rows["devices"] {
		devs[toInt64(d["id"])] = dev{ts(d["installed_at"]), ts(d["last_seen_at"]), d["status"].(string)}
	}
	type sen struct {
		dev           int64
		lo, hi, alert cents
	}
	sens := map[int64]sen{}
	for _, x := range s.rows["sensors"] {
		sens[toInt64(x["id"])] = sen{toInt64(x["device_id"]), x["min_valid"].(cents), x["max_valid"].(cents), x["alert_above"].(cents)}
	}
	latest := map[int64]time.Time{}
	series := map[int64][]scnRow{}
	for _, rd := range s.rows["readings"] {
		sid := toInt64(rd["sensor_id"])
		sn, at, v := sens[sid], ts(rd["recorded_at"]), rd["value"].(cents)
		d := devs[sn.dev]
		if at.Before(d.installed) || at.After(d.seen) || v < sn.lo || v > sn.hi {
			t.Fatalf("reading %v of sensor %d: device %+v, range %v–%v", rd, sid, d, sn.lo, sn.hi)
		}
		if at.After(latest[sn.dev]) {
			latest[sn.dev] = at
		}
		series[sid] = append(series[sid], rd)
	}
	for id, d := range devs {
		if l, ok := latest[id]; ok && !l.Equal(d.seen) {
			t.Fatalf("device %d: last_seen %v, latest reading %v", id, d.seen, l)
		}
		if (d.status == "online") != !d.seen.Before(g.asOf.Add(-time.Hour)) {
			t.Fatalf("device %d is %s, last seen %v", id, d.status, d.seen)
		}
	}
	for _, a := range s.rows["alerts"] {
		sid := toInt64(a["sensor_id"])
		opened := ts(a["opened_at"])
		var peak cents
		found := false
		for _, rd := range series[sid] {
			at := ts(rd["recorded_at"])
			if at.Equal(opened) {
				found = rd["value"].(cents) > a["threshold"].(cents)
			}
			if !at.Before(opened) && (a["closed_at"] == nil || at.Before(ts(a["closed_at"]))) && rd["value"].(cents) > peak {
				peak = rd["value"].(cents)
			}
		}
		if !found || peak != a["peak_value"].(cents) || (a["status"] == "resolved") != (a["closed_at"] != nil) {
			t.Fatalf("alert %v: opened above %v, peak %v", a, found, peak)
		}
	}
	t.Logf("scale 1: %d devices, %d sensors, %d readings, %d alerts", len(s.rows["devices"]), len(s.rows["sensors"]), len(s.rows["readings"]), len(s.rows["alerts"]))
}

func TestAirlineRotationsSeatsAndTickets(t *testing.T) {
	_, s, g := genScenario(t, "airline", 1, 9)
	ts := func(v any) time.Time { return v.(time.Time) }
	type route struct{ from, to int64 }
	routes := map[int64]route{}
	for _, r := range s.rows["routes"] {
		routes[toInt64(r["id"])] = route{toInt64(r["origin_id"]), toInt64(r["destination_id"])}
	}
	caps := map[int64][2]int{}
	for _, ty := range s.rows["aircraft_types"] {
		caps[toInt64(ty["id"])] = [2]int{ty["seats_business"].(int), ty["seats_economy"].(int)}
	}
	acType := map[int64]int64{}
	for _, a := range s.rows["aircraft"] {
		acType[toInt64(a["id"])] = toInt64(a["type_id"])
	}
	type fl struct {
		dep, arr time.Time
		ac       int64
		status   string
		route    int64
	}
	fls := map[int64]fl{}
	byAc := map[int64][]fl{}
	for _, f := range s.rows["flights"] {
		x := fl{ts(f["scheduled_departure"]), ts(f["scheduled_arrival"]), toInt64(f["aircraft_id"]), f["status"].(string), toInt64(f["route_id"])}
		if !x.arr.After(x.dep) {
			t.Fatalf("flight %v arrives before it leaves", f)
		}
		if ad, ok := f["actual_departure"].(time.Time); ok && ad.After(g.asOf) {
			t.Fatalf("flight %v departed in the future", f)
		}
		if aa, ok := f["actual_arrival"].(time.Time); ok && aa.After(g.asOf) {
			t.Fatalf("flight %v arrived in the future", f)
		}
		fls[toInt64(f["id"])] = x
		if x.status != "cancelled" {
			byAc[x.ac] = append(byAc[x.ac], x)
		}
	}
	for ac, list := range byAc {
		sort.Slice(list, func(i, j int) bool { return list[i].dep.Before(list[j].dep) })
		for i := 1; i < len(list); i++ {
			p, c := list[i-1], list[i]
			if routes[p.route].to != routes[c.route].from || p.arr.After(c.dep) {
				t.Fatalf("aircraft %d: %+v then %+v", ac, p, c)
			}
		}
	}
	books := map[int64]scnRow{}
	for _, b := range s.rows["bookings"] {
		books[toInt64(b["id"])] = b
	}
	seats := map[[2]any]bool{}
	sold := map[int64][2]int{}
	sums := map[int64]cents{}
	busy := map[int64][]fl{}
	for _, tk := range s.rows["tickets"] {
		f, b := fls[toInt64(tk["flight_id"])], books[toInt64(tk["booking_id"])]
		st := tk["status"].(string)
		sums[toInt64(tk["booking_id"])] += tk["fare"].(cents)
		if ts(b["created_at"]).After(f.dep) {
			t.Fatalf("ticket %v booked after its flight left", tk)
		}
		if (st == "refunded") != (f.status == "cancelled" || b["status"] == "cancelled") || (st == "refunded") != (tk["seat"] == nil) {
			t.Fatalf("ticket %v: flight %s, booking %s", tk, f.status, b["status"])
		}
		if (st == "used" || st == "no_show") != (f.status == "arrived") && st != "refunded" {
			t.Fatalf("ticket %v on a %s flight", tk, f.status)
		}
		if st == "refunded" {
			continue
		}
		k := [2]any{toInt64(tk["flight_id"]), tk["seat"]}
		if seats[k] {
			t.Fatalf("seat sold twice: %v", k)
		}
		seats[k] = true
		c := 1
		if tk["cabin"] == "business" {
			c = 0
		}
		n := sold[toInt64(tk["flight_id"])]
		n[c]++
		sold[toInt64(tk["flight_id"])] = n
		p := toInt64(tk["passenger_id"])
		for _, o := range busy[p] {
			if f.dep.Before(o.arr) && o.dep.Before(f.arr) {
				t.Fatalf("passenger %d on two flights at once", p)
			}
		}
		busy[p] = append(busy[p], f)
	}
	for id, n := range sold {
		cp := caps[acType[fls[id].ac]]
		if n[0] > cp[0] || n[1] > cp[1] {
			t.Fatalf("flight %d oversold: %v of %v", id, n, cp)
		}
	}
	for id, b := range books {
		if sums[id] != b["total"].(cents) {
			t.Fatalf("booking %d total %v, fares %v", id, b["total"], sums[id])
		}
	}
	if len(s.rows["tickets"]) < 20000 || len(s.rows["baggage"]) == 0 {
		t.Fatalf("only %d tickets, %d bags", len(s.rows["tickets"]), len(s.rows["baggage"]))
	}
	t.Logf("airports %d routes %d aircraft %d flights %d passengers %d bookings %d tickets %d bags %d",
		len(s.rows["airports"]), len(routes), len(acType), len(fls), len(s.rows["passengers"]), len(books), len(s.rows["tickets"]), len(s.rows["baggage"]))
}

func TestSchoolTimetableAndGrades(t *testing.T) {
	_, s, g := genScenario(t, "school", 1, 10)
	ts := func(v any) time.Time { return v.(time.Time) }
	type sec struct {
		course, term, teacher int64
		room, slot            string
		cap                   int
	}
	secs := map[int64]sec{}
	taken := map[string]bool{}
	for _, x := range s.rows["sections"] {
		v := sec{toInt64(x["course_id"]), toInt64(x["term_id"]), toInt64(x["teacher_id"]), x["room"].(string), x["days"].(string) + x["starts_at"].(string), x["capacity"].(int)}
		for _, k := range []string{fmt.Sprint("t", v.term, v.slot, "T", v.teacher), fmt.Sprint("t", v.term, v.slot, "R", v.room)} {
			if taken[k] {
				t.Fatalf("double booked: %s", k)
			}
			taken[k] = true
		}
		secs[toInt64(x["id"])] = v
	}
	type asg struct {
		sec      int64
		due      time.Time
		max, wgt int
	}
	asgs := map[int64]asg{}
	for _, a := range s.rows["assignments"] {
		asgs[toInt64(a["id"])] = asg{toInt64(a["section_id"]), ts(a["due_at"]), a["max_points"].(int), a["weight"].(int)}
	}
	seated := map[int64]int{}
	stuSlot := map[string]bool{}
	ens := map[int64]scnRow{}
	current := map[int64]bool{}
	for _, e := range s.rows["enrollments"] {
		ens[toInt64(e["id"])] = e
		if e["status"] == "dropped" {
			continue
		}
		sc := secs[toInt64(e["section_id"])]
		seated[toInt64(e["section_id"])]++
		for _, k := range []string{fmt.Sprint(e["student_id"], "t", sc.term, sc.slot), fmt.Sprint(e["student_id"], "t", sc.term, "c", sc.course)} {
			if stuSlot[k] {
				t.Fatalf("student clash %s", k)
			}
			stuSlot[k] = true
		}
		if sc.term == 3 {
			current[toInt64(e["student_id"])] = true
		}
	}
	for id, n := range seated {
		if n > secs[id].cap {
			t.Fatalf("section %d: %d seated, %d seats", id, n, secs[id].cap)
		}
	}
	score := map[int64]int64{}
	for _, gr := range s.rows["grades"] {
		a := asgs[toInt64(gr["assignment_id"])]
		e := ens[toInt64(gr["enrollment_id"])]
		p := int64(gr["points"].(scnDec1))
		if a.due.After(g.asOf) || p > int64(a.max)*10 || e["status"] == "dropped" || toInt64(e["section_id"]) != a.sec {
			t.Fatalf("grade %v on %+v for %v", gr, a, e)
		}
		sub, ok := gr["submitted_at"].(time.Time)
		if (!ok && (p != 0 || gr["late"] == true)) || (ok && gr["late"] != sub.After(a.due)) {
			t.Fatalf("grade %v due %v", gr, a.due)
		}
		score[toInt64(gr["enrollment_id"])] += p * int64(a.wgt) * 100 / int64(a.max)
	}
	for id, e := range ens {
		if e["status"] != "completed" {
			if e["final_score"] != nil {
				t.Fatalf("enrollment %v has a score", e)
			}
			continue
		}
		if d := int64(e["final_score"].(cents))*10 - score[id]; d > 5 || d < -5 {
			t.Fatalf("enrollment %d: score %v, grades %d", id, e["final_score"], score[id])
		}
	}
	for _, st := range s.rows["students"] {
		if (st["status"] == "active") != current[toInt64(st["id"])] {
			t.Fatalf("student %v, enrolled now: %v", st, current[toInt64(st["id"])])
		}
	}
	t.Logf("sections %d enrollments %d grades %d attendance %d", len(secs), len(ens), len(s.rows["grades"]), len(s.rows["attendance"]))
}

func TestHospitalBookingsBedsAndInvoices(t *testing.T) {
	_, s, g := genScenario(t, "hospital", 1, 11)
	ts := func(v any) time.Time { return v.(time.Time) }
	docDept := map[int64]int64{}
	for _, d := range s.rows["doctors"] {
		docDept[toInt64(d["id"])] = toInt64(d["department_id"])
	}
	fee, rate := map[int64]cents{}, map[int64]cents{}
	for _, d := range s.rows["departments"] {
		fee[toInt64(d["id"])] = d["consult_fee"].(cents)
		if v, ok := d["daily_rate"].(cents); ok {
			rate[toInt64(d["id"])] = v
		}
	}
	cover := map[int64]int64{}
	for _, p := range s.rows["patients"] {
		cover[toInt64(p["id"])] = map[string]int64{"none": 0, "public": 80, "private": 90}[p["insurance"].(string)]
	}
	booked := map[string]bool{}
	appts := map[int64]scnRow{}
	for _, a := range s.rows["appointments"] {
		appts[toInt64(a["id"])] = a
		at := ts(a["scheduled_at"])
		if (a["status"] == "scheduled") != at.After(g.asOf) && a["status"] != "cancelled" || (a["status"] == "completed") != (a["diagnosis_id"] != nil) {
			t.Fatalf("appointment %v", a)
		}
		if a["status"] == "cancelled" {
			continue
		}
		for _, k := range []string{fmt.Sprint("d", a["doctor_id"], at.Unix()), fmt.Sprint("p", a["patient_id"], at.Unix())} {
			if booked[k] {
				t.Fatalf("booked twice: %s", k)
			}
			booked[k] = true
		}
	}
	type stay struct {
		in, out time.Time
		row     scnRow
	}
	far := g.asOf.AddDate(10, 0, 0)
	adms := map[int64]stay{}
	byBed, byPat := map[string][]stay{}, map[int64][]stay{}
	for _, a := range s.rows["admissions"] {
		st := stay{ts(a["admitted_at"]), far, a}
		if o, ok := a["discharged_at"].(time.Time); ok {
			st.out = o
		}
		if st.in.After(g.asOf) || (st.out != far && (st.out.After(g.asOf) || !st.out.After(st.in))) || docDept[toInt64(a["doctor_id"])] != toInt64(a["department_id"]) {
			t.Fatalf("admission %v", a)
		}
		k := fmt.Sprint(a["room_id"], "/", a["bed"])
		for _, o := range append(byBed[k], byPat[toInt64(a["patient_id"])]...) {
			if st.in.Before(o.out) && o.in.Before(st.out) {
				t.Fatalf("overlap: %v and %v", a, o.row)
			}
		}
		byBed[k] = append(byBed[k], st)
		byPat[toInt64(a["patient_id"])] = append(byPat[toInt64(a["patient_id"])], st)
		adms[toInt64(a["id"])] = st
	}
	labsOf := map[string]int{}
	for _, l := range s.rows["lab_results"] {
		if (l["appointment_id"] == nil) == (l["admission_id"] == nil) {
			t.Fatalf("lab %v", l)
		}
		labsOf[fmt.Sprint(l["appointment_id"], "/", l["admission_id"])]++
		if v, ok := l["value"].(cents); ok {
			var test scnRow
			for _, x := range s.rows["lab_tests"] {
				if toInt64(x["id"]) == toInt64(l["test_id"]) {
					test = x
				}
			}
			want := "N"
			if v < test["ref_low"].(cents) {
				want = "L"
			} else if v > test["ref_high"].(cents) {
				want = "H"
			}
			if l["flag"] != want || ts(l["resulted_at"]).After(g.asOf) {
				t.Fatalf("lab %v, test %v", l, test)
			}
		} else if l["flag"] != nil || l["resulted_at"] != nil {
			t.Fatalf("pending lab %v", l)
		}
	}
	for _, p := range s.rows["prescriptions"] {
		var from time.Time
		var doc any
		if id, ok := p["appointment_id"].(int64); ok {
			a := appts[id]
			from, doc = ts(a["scheduled_at"]), a["doctor_id"]
		} else {
			m := adms[toInt64(p["admission_id"])]
			from, doc = m.in, m.row["doctor_id"]
		}
		if ts(p["prescribed_at"]).Before(from) || ts(p["prescribed_at"]).After(g.asOf) || toInt64(doc) != toInt64(p["doctor_id"]) {
			t.Fatalf("prescription %v", p)
		}
	}
	invoiced := 0
	for _, i := range s.rows["invoices"] {
		var want cents
		key := fmt.Sprint(i["appointment_id"], "/", i["admission_id"])
		if id, ok := i["appointment_id"].(int64); ok {
			a := appts[id]
			want = fee[docDept[toInt64(a["doctor_id"])]]
		} else {
			m := adms[toInt64(i["admission_id"])]
			nights := int64(dateOnly(m.out).Sub(dateOnly(m.in)).Hours()/24 + 0.5)
			want = rate[toInt64(m.row["department_id"])] * cents(nights)
		}
		want += cents(4500 * labsOf[key])
		amt, cov := i["amount"].(cents), i["insurance_covered"].(cents)
		if amt != want || int64(cov) != (int64(amt)*cover[toInt64(i["patient_id"])]+50)/100 || cov+i["patient_due"].(cents) != amt {
			t.Fatalf("invoice %v: want %v", i, want)
		}
		invoiced++
	}
	completed := 0
	for _, a := range appts {
		if a["status"] == "completed" {
			completed++
		}
	}
	for _, m := range adms {
		if m.out != far {
			completed++
		}
	}
	if invoiced != completed {
		t.Fatalf("%d invoices for %d visits and stays", invoiced, completed)
	}
	t.Logf("appointments %d admissions %d prescriptions %d labs %d invoices %d", len(appts), len(adms), len(s.rows["prescriptions"]), len(s.rows["lab_results"]), invoiced)
}

func TestLogisticsStockAndTracking(t *testing.T) {
	_, s, g := genScenario(t, "logistics", 1, 12)
	ts := func(v any) time.Time { return v.(time.Time) }
	type key struct{ p, w int64 }
	poWh := map[int64]int64{}
	for _, p := range s.rows["purchase_orders"] {
		poWh[toInt64(p["id"])] = toInt64(p["warehouse_id"])
	}
	in := map[key]int{}
	for _, l := range s.rows["po_lines"] {
		if l["received_at"] != nil {
			in[key{toInt64(l["product_id"]), poWh[toInt64(l["po_id"])]}] += l["qty_received"].(int)
		}
	}
	shipped := map[int64]bool{}
	shWh := map[int64]int64{}
	for _, h := range s.rows["shipments"] {
		shWh[toInt64(h["id"])] = toInt64(h["warehouse_id"])
		shipped[toInt64(h["id"])] = h["shipped_at"] != nil
	}
	out, res := map[key]int{}, map[key]int{}
	for _, l := range s.rows["shipment_lines"] {
		k := key{toInt64(l["product_id"]), shWh[toInt64(l["shipment_id"])]}
		if shipped[toInt64(l["shipment_id"])] {
			out[k] += l["qty"].(int)
		} else {
			res[k] += l["qty"].(int)
		}
	}
	for _, st := range s.rows["stock_levels"] {
		k := key{toInt64(st["product_id"]), toInt64(st["warehouse_id"])}
		oh := st["on_hand"].(int)
		if oh != st["counted_qty"].(int)+in[k]-out[k] || oh < 0 || st["reserved"].(int) != res[k] || res[k] > oh {
			t.Fatalf("stock %v: in %d out %d reserved %d", st, in[k], out[k], res[k])
		}
	}
	evs := map[int64][]scnRow{}
	for _, e := range s.rows["shipment_events"] {
		evs[toInt64(e["shipment_id"])] = append(evs[toInt64(e["shipment_id"])], e)
	}
	for _, h := range s.rows["shipments"] {
		es := evs[toInt64(h["id"])]
		if len(es) == 0 || es[0]["status"] != "label_created" || !ts(es[0]["event_at"]).Equal(ts(h["created_at"])) || es[len(es)-1]["status"] != h["status"] {
			t.Fatalf("shipment %v: events %v", h, es)
		}
		for i := 1; i < len(es); i++ {
			if !ts(es[i]["event_at"]).After(ts(es[i-1]["event_at"])) || ts(es[i]["event_at"]).After(g.asOf) {
				t.Fatalf("shipment %v: events out of order %v", h, es)
			}
		}
	}
	t.Logf("stock %d POs %d lines %d shipments %d lines %d events %d", len(s.rows["stock_levels"]), len(s.rows["purchase_orders"]), len(s.rows["po_lines"]),
		len(s.rows["shipments"]), len(s.rows["shipment_lines"]), len(s.rows["shipment_events"]))
}

// iot's readings become a TimescaleDB hypertable on PostgreSQL; a hypertable whose keys leave
// out the time column is refused when the scenario is read.
func TestScenarioHypertables(t *testing.T) {
	d, err := scenarioByName("iot")
	if err != nil {
		t.Fatal(err)
	}
	hs := d.hypertables()
	if len(hs) != 1 || !strings.Contains(hs[0], "create_hypertable('readings', 'recorded_at', chunk_time_interval => INTERVAL '1 day'") {
		t.Fatalf("hypertables: %v", hs)
	}
	if !strings.Contains(d.ddlText("postgres", true, true), "create_hypertable") || strings.Contains(d.ddlText("mysql", true, true), "create_hypertable") {
		t.Fatal("the hypertable belongs in the PostgreSQL DDL only")
	}
	// JSON, which is also YAML.
	base := `{"apiVersion": "dbcanvas/v1", "kind": "DataScenario", "name": "series",
  "tables": [{"name": "points", %s, "columns": [{"name": "id", "type": "id"}, {"name": "at", "type": "timestamp"}]}],
  "mongodb": {"collections": [{"name": "points", "from": "points"}]}}`
	scnGenerators["series"] = func(*scnGen) {}
	defer delete(scnGenerators, "series")
	for spec, want := range map[string]string{
		`"hypertable": {"time": "at"}`:                     "must include the hypertable time column",
		`"hypertable": {"time": "id"}`:                     "is not a timestamp column",
		`"hypertable": {"time": "at", "chunk": "forever"}`: "is not an interval",
	} {
		_, err := parseScenario([]byte(fmt.Sprintf(base, spec)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", spec, err, want)
		}
	}
}

// Adding rows to an existing data set: every table's ids continue from its maximum (fixed
// tables are not written again and keep theirs), so every id must be above the base and every
// reference must reach a row of this run or of a fixed table. This catches generator code
// that computes an id from a row's position.
func TestScenarioIDsContinueFromBase(t *testing.T) {
	const base = 1_000_000
	for _, name := range scnNames() {
		d, err := scenarioByName(name)
		if err != nil {
			t.Fatal(err)
		}
		s := &memSink{rows: map[string][]scnRow{}}
		g := newScnGen(d, 7, time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC), 0.3, s, context.Background())
		for _, tb := range d.Tables {
			if tb.hasID && !tb.Fixed {
				g.base[tb.Name] = base
			}
		}
		if err := g.run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ids := map[string]map[int64]bool{}
		for _, tb := range d.Tables {
			ids[tb.Name] = map[int64]bool{}
			for _, r := range s.rows[tb.Name] {
				if !tb.hasID {
					continue
				}
				id := toInt64(r["id"])
				if !tb.Fixed && id <= base {
					t.Fatalf("%s.%s: id %d is not past the base", name, tb.Name, id)
				}
				ids[tb.Name][id] = true
			}
		}
		for _, df := range g.defers {
			if !ids[df.table][df.id] {
				t.Fatalf("%s: deferred %s.%s on missing id %d", name, df.table, df.col, df.id)
			}
		}
		for _, tb := range d.Tables {
			for _, c := range tb.Columns {
				if c.base != "ref" {
					continue
				}
				rt, _, _ := strings.Cut(c.Ref, ".")
				for _, r := range s.rows[tb.Name] {
					if v := r[c.Name]; v != nil && !ids[rt][toInt64(v)] {
						t.Fatalf("%s.%s.%s = %v: no such %s row in this run", name, tb.Name, c.Name, v, rt)
					}
				}
			}
		}
		for _, df := range g.defers {
			col := d.byName[df.table].Columns[d.byName[df.table].colIdx[df.col]]
			if rt, _, _ := strings.Cut(col.Ref, "."); col.base == "ref" && df.val != nil && !ids[rt][toInt64(df.val)] {
				t.Fatalf("%s: deferred %s.%s = %v: no such %s row", name, df.table, df.col, df.val, rt)
			}
		}
	}
}

// Open decision 2: enum columns as PostgreSQL types on request, a CHECK by default.
func TestScenarioEnumTypes(t *testing.T) {
	d, err := scenarioByName("hr")
	if err != nil {
		t.Fatal(err)
	}
	plain := strings.Join(d.createTables("postgres"), "\n")
	typed := strings.Join(d.createTables("postgres", true), "\n")
	my := strings.Join(d.createTables("mysql", true), "\n")
	if strings.Contains(plain, "CREATE TYPE") || !strings.Contains(plain, "CHECK (") {
		t.Fatal("default should be a CHECK and no types")
	}
	if !strings.Contains(typed, `CREATE TYPE "en_employees_status" AS ENUM (`) || !strings.Contains(typed, `"status" "en_employees_status" NOT NULL`) {
		t.Fatalf("typed DDL:\n%s", typed)
	}
	if strings.Contains(typed, `CHECK ("status" IN`) {
		t.Fatal("typed DDL still has the CHECK")
	}
	if strings.Contains(my, "CREATE TYPE") || !strings.Contains(my, "ENUM(") {
		t.Fatal("MySQL keeps its ENUM columns")
	}
	if !strings.Contains(d.ddlText("postgres", true, true, true), "CREATE TYPE") {
		t.Fatal("preview DDL without the types")
	}
	// Columns with the same values share a type, so they compare: one en_priority in helpdesk;
	// shipments and their events share a status type named after the first, as purchase
	// orders have a status of other values.
	for name, want := range map[string][]string{
		"helpdesk":  {`"priority" "en_priority"`, `CREATE TYPE "en_priority"`},
		"logistics": {`CREATE TYPE "en_shipments_status"`, `CREATE TYPE "en_purchase_orders_status"`},
	} {
		d, _ := scenarioByName(name)
		ddl := strings.Join(d.createTables("postgres", true), "\n")
		for _, w := range want {
			if !strings.Contains(ddl, w) {
				t.Errorf("%s: no %s in\n%s", name, w, ddl)
			}
		}
		if strings.Count(ddl, "CREATE TYPE \"en_priority\"") > 1 || strings.Contains(ddl, "en_shipment_events_status") {
			t.Errorf("%s: a type made twice", name)
		}
	}
}
