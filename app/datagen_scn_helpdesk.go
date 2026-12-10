package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// ------------------------------------------------------------- helpdesk
//
// The helpdesk scenario (catalog/scenarios/helpdesk.yaml). Each ticket is a unit with its
// conversation and tags. Every ticket timestamp is whole seconds, as the databases store it,
// so the SLA flag computed here is the one the check recomputes from the stored values.

var hdPolicies = []struct {
	priority             string
	firstHours, resHours int
}{{"low", 24, 120}, {"normal", 8, 72}, {"high", 4, 24}, {"urgent", 1, 8}}

var hdTags = splitList(`
billing refund invoice login password sso api integration webhook export import performance
outage bug feature-request onboarding upgrade downgrade cancellation security data-loss
mobile email notifications permissions reporting dashboard search sync migration other
`)

var hdSubjects = []string{
	"Cannot log in after the update", "Refund for a double charge", "Invoice shows the wrong company name",
	"API returns 500 on large exports", "Webhook deliveries are delayed", "How do I add a teammate?",
	"Dashboard is slow to load", "Password reset email never arrives", "Request: dark mode", "SSO setup with our identity provider",
	"Data missing after import", "Upgrade to the business plan", "Cancel our subscription", "Mobile app crashes on start",
	"Report totals do not match", "Search does not find recent items", "Sync stopped working", "Permissions for read-only users",
	"Notifications sent twice", "Question about data retention",
}

type hdUser struct {
	id     int64
	org    any
	joined time.Time
}

func scnHelpdesk(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	sec := func(t time.Time) time.Time { return t.Truncate(time.Second) }
	hour := time.Hour

	for _, p := range hdPolicies {
		g.emit("sla_policies", scnRow{"id": g.id("sla_policies"), "priority": p.priority,
			"first_response_hours": p.firstHours, "resolution_hours": p.resHours})
		g.unit()
	}

	// Organizations.
	no := g.n(300)
	orgCreated := make(map[int64]time.Time, no)
	orgDomain := make(map[int64]string, no)
	suffixes := []string{"Inc", "LLC", "Group", "Labs", "Systems", "Partners", "Co"}
	for i := 0; i < no; i++ {
		id := g.id("organizations")
		var name string
		for tries := 0; name == "" || !g.uniq("org", name); tries++ {
			name = pick(r.Rand, lastNames) + " " + pick(r.Rand, suffixes)
			if tries > 3 {
				name = pick(r.Rand, lastNames) + "-" + pick(r.Rand, lastNames) + " " + pick(r.Rand, suffixes)
			}
		}
		domain := strings.ReplaceAll(slugify(name), "-", "") + ".example.com"
		for !g.uniq("domain", domain) {
			domain = fmt.Sprintf("%s%d.example.com", strings.ReplaceAll(slugify(name), "-", ""), id)
		}
		orgDomain[id] = domain
		orgCreated[id] = sec(r.recent(asOf.AddDate(-6, 0, 0), asOf.AddDate(0, -3, 0)))
		g.emit("organizations", scnRow{"id": id, "name": name, "domain": domain,
			"plan": r.pickW("free", 35, "team", 35, "business", 22, "enterprise", 8), "created_at": orgCreated[id]})
		g.unit()
	}

	// Users, joined in id order; most belong to an organization, a few to the big ones.
	nu := g.n(5000)
	orgZ := newZipf(r, no, 1.0)
	type pending struct {
		org    any
		joined time.Time
	}
	var ps []pending
	for i := 0; i < nu; i++ {
		var org any
		from := asOf.AddDate(-6, 0, 0)
		if !r.pct(10) {
			oid := g.ref("organizations", orgZ.sample(r))
			org, from = oid, orgCreated[oid]
		}
		ps = append(ps, pending{org, sec(r.recent(from, asOf.AddDate(0, 0, -1)))})
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].joined.Before(ps[j].joined) })
	users := make([]hdUser, nu)
	joins := make([]time.Time, nu)
	for i, p := range ps {
		id := g.id("users")
		pr := r.person()
		domain := sampleDomain(r.Rand)
		if p.org != nil {
			domain = orgDomain[p.org.(int64)]
		}
		users[i] = hdUser{id: id, org: p.org, joined: p.joined}
		joins[i] = p.joined
		g.emit("users", scnRow{"id": id, "organization_id": p.org, "name": pr.First + " " + pr.Last,
			"email": emailAt(pr, id, domain), "created_at": p.joined})
		g.unit()
	}

	// Agents.
	var active []int64
	for i := 0; i < 50; i++ {
		id := g.id("agents")
		pr := r.person()
		isActive := r.pct(90)
		if isActive {
			active = append(active, id)
		}
		g.emit("agents", scnRow{"id": id, "name": pr.First + " " + pr.Last, "email": fmt.Sprintf("%s.%s%d@support.example.com",
			strings.ToLower(strings.ReplaceAll(slugify(pr.First), "-", "")), strings.ToLower(strings.ReplaceAll(slugify(pr.Last), "-", "")), id),
			"team": r.pickW("tier1", 60, "tier2", 30, "billing", 10), "is_active": isActive,
			"created_at": sec(r.recent(asOf.AddDate(-6, 0, 0), asOf.AddDate(0, -1, 0)))})
		g.unit()
	}
	if len(active) == 0 {
		active = []int64{1}
	}
	agentZ := newZipf(r, len(active), 0.7)

	// Tags.
	for _, t := range hdTags {
		g.emit("tags", scnRow{"id": g.id("tags"), "name": t})
		g.unit()
	}
	tagZ := newZipf(r, len(hdTags), 0.9)

	// Tickets with their conversation.
	userZ := newZipf(r, nu, 1.0)
	userRank := r.Perm(nu)
	expDur := func(mean time.Duration) time.Duration { return time.Duration(r.ExpFloat64() * float64(mean)) }
	for i, nt := 0, g.n(20000); i < nt; i++ {
		created := sec(r.recent(asOf.AddDate(-2, 0, 0), asOf.Add(-time.Minute)))
		prefix := sort.Search(nu, func(k int) bool { return joins[k].After(created) })
		if prefix == 0 {
			continue
		}
		u := userRank[userZ.sample(r)]
		if u >= prefix {
			u = r.Intn(prefix)
		}
		req := users[u]
		pi := r.weighted(25, 50, 20, 5)
		pol := hdPolicies[pi]
		age := asOf.Sub(created)
		var status string
		if age > 30*24*hour {
			status = r.pickW("open", 3, "pending", 2, "solved", 15, "closed", 80)
		} else {
			status = r.pickW("new", 15, "open", 30, "pending", 15, "solved", 35, "closed", 5)
		}
		id := g.id("tickets")
		var assignee, firstResp, solved, rating any
		var fr, sv time.Time
		breached := false
		if status != "new" {
			assignee = active[agentZ.sample(r)]
			fr = sec(created.Add(minDur(expDur(time.Duration(pol.firstHours)*hour*6/10), age)))
			firstResp = fr
			if fr.Sub(created) > time.Duration(pol.firstHours)*hour {
				breached = true
			}
		}
		if status == "solved" || status == "closed" {
			sv = sec(fr.Add(minDur(expDur(time.Duration(pol.resHours)*hour*4/10), asOf.Sub(fr))))
			solved = sv
			if sv.Sub(created) > time.Duration(pol.resHours)*hour {
				breached = true
			}
			if r.pct(30) {
				rating = 5 - r.weighted(50, 25, 10, 7, 8)
			}
		}
		// The conversation: the request, the first reply, then back and forth.
		type cmt struct {
			agent  bool
			at     time.Time
			public bool
		}
		convo := []cmt{{false, created, true}}
		last := created
		if status != "new" {
			convo = append(convo, cmt{true, fr, true})
			end := asOf
			if !sv.IsZero() {
				end = sv
			}
			var times []time.Time
			for k, n := 0, r.weighted(25, 25, 20, 12, 8, 6, 4); k < n; k++ {
				times = append(times, sec(fr.Add(time.Duration(r.Float64()*float64(end.Sub(fr))))))
			}
			sort.Slice(times, func(a, b int) bool { return times[a].Before(times[b]) })
			for k, t := range times {
				agent := k%2 == 1
				convo = append(convo, cmt{agent, t, !agent || !r.pct(15)})
			}
			if len(times) > 0 {
				last = times[len(times)-1]
			} else {
				last = fr
			}
			if !sv.IsZero() && sv.After(last) {
				last = sv
			}
		}
		g.emit("tickets", scnRow{"id": id, "requester_id": req.id, "organization_id": req.org, "assignee_id": assignee,
			"sla_policy_id": int64(pi + 1), "subject": pick(r.Rand, hdSubjects), "priority": pol.priority, "status": status,
			"channel": r.pickW("email", 45, "web", 30, "chat", 18, "phone", 7), "created_at": created,
			"first_response_at": firstResp, "solved_at": solved, "updated_at": last, "sla_breached": breached, "satisfaction": rating})
		for _, c := range convo {
			row := scnRow{"id": g.id("ticket_comments"), "ticket_id": id, "body": sentence(r.Rand, 6, 40), "is_public": c.public, "created_at": c.at}
			if c.agent {
				ag := assignee
				if r.pct(10) {
					ag = active[r.Intn(len(active))] // a colleague steps in
				}
				row["author_type"], row["agent_id"], row["user_id"] = "agent", ag, nil
			} else {
				row["author_type"], row["user_id"], row["agent_id"] = "requester", req.id, nil
			}
			g.emit("ticket_comments", row)
		}
		used := map[int]bool{}
		for k, n := 0, r.weighted(30, 40, 20, 10); k < n; k++ {
			t := tagZ.sample(r)
			if !used[t] {
				used[t] = true
				g.emit("ticket_tags", scnRow{"ticket_id": id, "tag_id": int64(t + 1)})
			}
		}
		g.unit()
	}
}
