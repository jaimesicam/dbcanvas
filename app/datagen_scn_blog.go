package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// ------------------------------------------------------------- blog
//
// The blog scenario (catalog/scenarios/blog.yaml). Users join in id order, so "a user who
// had joined by then" is a prefix of the user list. Each published post is a unit with its
// tags, its comment thread and its likes, which is also how MongoDB stores it (tags and
// comments inside the post).

var blogTags = splitList(`
databases postgresql mysql mongodb kubernetes docker linux devops performance security
backup replication sharding indexing sql nosql cloud aws gcp azure monitoring observability
golang python rust javascript typescript react testing ci-cd terraform ansible networking
architecture microservices caching redis kafka streaming analytics machine-learning ai
career leadership remote-work productivity open-source tutorial opinion news release
startup hiring design ux mobile web api graphql grpc
`)

var blogTitleStarts = []string{
	"How we", "Why you should", "A practical guide to", "Lessons learned from", "The case against",
	"Getting started with", "What I wish I knew about", "Ten things about", "Debugging", "Scaling",
	"Notes on", "Rethinking", "A year of", "Understanding", "Migrating to",
}

var blogTitleEnds = []string{
	"connection pooling", "zero-downtime deploys", "slow queries", "our on-call rotation", "schema migrations",
	"read replicas", "the cache layer", "flaky tests", "backups nobody tested", "a monolith", "the query planner",
	"index bloat", "replication lag", "cost reports", "feature flags", "rate limiting", "time zones",
	"the outage last spring", "vacuum", "long transactions", "hot partitions", "event sourcing",
}

type blogUser struct {
	id     int64
	joined time.Time
	active bool
}

func scnBlog(g *scnGen) {
	r := g.r
	asOf := g.asOf

	// Users, joined in id order over five years.
	nu := g.n(5000)
	joins := make([]time.Time, nu)
	for i := range joins {
		joins[i] = r.recent(asOf.AddDate(-5, 0, 0), asOf.AddDate(0, 0, -1))
	}
	sort.Slice(joins, func(i, j int) bool { return joins[i].Before(joins[j]) })
	authorRank := r.Perm(nu) // authorRank[k] is the k-th most prolific author
	prolific := map[int]bool{}
	for k := 0; k < max(1, nu/50); k++ {
		prolific[authorRank[k]] = true
	}
	users := make([]blogUser, nu)
	for i := range users {
		id := g.id("users")
		p := r.person()
		var uname string
		for uname == "" || !g.uniq("username", uname) {
			if r.pct(60) {
				uname = strings.ToLower(strings.ReplaceAll(slugify(p.First), "-", "")) + fmt.Sprint(r.rangeI(1, 9999))
			} else {
				uname = strings.ToLower(p.First[:1]+strings.ReplaceAll(slugify(p.Last), "-", "")) + fmt.Sprint(r.rangeI(1, 99))
			}
			if len(uname) > 40 {
				uname = uname[:40]
			}
		}
		var bio any
		if !r.pct(40) {
			bio = sentence(r.Rand, 6, 18)
		}
		status := r.pickW("active", 94, "suspended", 2, "deleted", 4)
		users[i] = blogUser{id: id, joined: joins[i], active: status == "active"}
		g.emit("users", scnRow{"id": id, "username": uname, "email": emailAt(p, id, sampleDomain(r.Rand)),
			"display_name": p.First + " " + p.Last, "bio": bio, "is_verified": prolific[i] && r.pct(60) || r.pct(1),
			"status": status, "created_at": joins[i]})
		g.unit()
	}
	joinedBy := func(t time.Time) int { return sort.Search(nu, func(i int) bool { return joins[i].After(t) }) }
	// pickUser is a user who had joined by t, the popular ones first.
	userZ := newZipf(r, nu, 1.0)
	userRank := r.Perm(nu)
	pickUser := func(t time.Time) int {
		prefix := joinedBy(t)
		if prefix == 0 {
			return -1
		}
		for tries := 0; tries < 8; tries++ {
			if u := userRank[userZ.sample(r)]; u < prefix {
				return u
			}
		}
		return r.Intn(prefix)
	}

	// Tags.
	for _, t := range blogTags {
		g.emit("tags", scnRow{"id": g.id("tags"), "name": t, "slug": slugify(t)})
		g.unit()
	}
	tagZ := newZipf(r, len(blogTags), 0.9)

	// Posts: authors by a long tail; comments and likes by the post's popularity.
	np := g.n(10000)
	authorZ := newZipf(r, nu, 1.1)
	popRank := r.Perm(np)
	var sumW float64
	weights := make([]float64, np)
	for i := range weights {
		weights[i] = 1 / math.Pow(float64(popRank[i]+1), 0.9)
		sumW += weights[i]
	}
	targetComments, targetLikes := float64(g.n(30000)), float64(g.n(60000))
	day := 24 * time.Hour
	for i := 0; i < np; i++ {
		ai := authorRank[authorZ.sample(r)%nu]
		author := users[ai]
		created := r.recent(author.joined, asOf.Add(-time.Hour))
		status := r.pickW("draft", 10, "published", 84, "archived", 6)
		var published any
		var pubT time.Time
		if status != "draft" {
			pubT = created.Add(time.Duration(r.Float64() * float64(minDur(asOf.Sub(created), 3*day))))
			published = pubT
		}
		updated := created
		if r.pct(30) {
			updated = created.Add(time.Duration(r.Float64() * float64(asOf.Sub(created))))
		}
		title := pick(r.Rand, blogTitleStarts) + " " + pick(r.Rand, blogTitleEnds)
		id := g.id("posts")
		slug := slugify(title)
		if !g.uniq("slug", slug) {
			slug = fmt.Sprintf("%s-%d", slug, id)
			g.uniq("slug", slug)
		}
		words := int(math.Round(math.Exp(math.Log(400) + 0.6*r.NormFloat64())))
		words = max(150, min(words, 2500))
		var body strings.Builder
		for body.Len() < words*6 {
			if body.Len() > 0 {
				body.WriteString("\n\n")
			}
			body.WriteString(paragraph(r.Rand, 3, 7))
		}
		views := 0
		if status != "draft" {
			views = int(math.Exp(math.Log(200)+1.2*r.NormFloat64()) * (1 + weights[i]*50))
		}
		var cover any
		if r.pct(55) {
			cover = fmt.Sprintf("https://img.example.org/covers/%d.jpg", id)
		}
		g.emit("posts", scnRow{"id": id, "author_id": author.id, "title": title, "slug": slug, "body": body.String(),
			"status": status, "created_at": created, "published_at": published, "updated_at": updated, "view_count": views,
			"details": map[string]any{"words": words, "readingMinutes": max(1, words/230), "cover": cover}})

		used := map[int]bool{}
		for k, nt := 0, 1+r.weighted(30, 30, 20, 12, 8); k < nt; k++ {
			t := tagZ.sample(r)
			if used[t] {
				continue
			}
			used[t] = true
			g.emit("post_tags", scnRow{"post_id": id, "tag_id": int64(t + 1)})
		}

		if status != "draft" {
			// Comments: a thread, most of it in the first days after publishing.
			e := targetComments * weights[i] / sumW / 0.9
			nc := int(e)
			if r.Float64() < e-math.Floor(e) {
				nc++
			}
			type cm struct {
				id int64
				at time.Time
			}
			var thread []cm
			for k := 0; k < nc; k++ {
				at := pubT.Add(time.Duration(math.Min(r.ExpFloat64()*float64(4*day), float64(asOf.Sub(pubT)))))
				var parent any
				if len(thread) > 0 && r.pct(40) {
					p := thread[r.Intn(len(thread))]
					parent = p.id
					if at.Before(p.at) {
						at = p.at.Add(time.Duration(r.Float64() * float64(minDur(asOf.Sub(p.at), day))))
					}
				}
				u := pickUser(at)
				if u < 0 {
					continue
				}
				cid := g.id("comments")
				g.emit("comments", scnRow{"id": cid, "post_id": id, "author_id": users[u].id, "parent_id": parent,
					"body": sentence(r.Rand, 4, 40), "is_deleted": r.pct(2), "created_at": at})
				thread = append(thread, cm{cid, at})
			}
			// Likes: distinct users who had joined by then.
			e = targetLikes * weights[i] / sumW / 0.9
			nl := int(e)
			if r.Float64() < e-math.Floor(e) {
				nl++
			}
			liked := map[int]bool{}
			for k := 0; k < nl; k++ {
				at := pubT.Add(time.Duration(math.Min(r.ExpFloat64()*float64(6*day), float64(asOf.Sub(pubT)))))
				u := pickUser(at)
				for tries := 0; u >= 0 && liked[u] && tries < 6; tries++ {
					u = r.Intn(joinedBy(at)) // a popular post: anyone who had joined by then
				}
				if u < 0 || liked[u] {
					continue
				}
				liked[u] = true
				g.emit("likes", scnRow{"user_id": users[u].id, "post_id": id, "created_at": at})
			}
		}
		g.unit()
	}

	// Follows: anyone may follow, popular users are followed most; never oneself, no pair twice.
	followeeZ := newZipf(r, nu, 1.05)
	for k, nf := 0, g.n(25000); k < nf; k++ {
		a := r.Intn(nu)
		b := userRank[followeeZ.sample(r)]
		if a == b || !g.uniq("follow", fmt.Sprint(a, ">", b)) {
			continue
		}
		since := maxT(users[a].joined, users[b].joined)
		g.emit("follows", scnRow{"follower_id": users[a].id, "followee_id": users[b].id,
			"created_at": since.Add(time.Duration(r.Float64() * float64(asOf.Sub(since))))})
		g.unit()
	}
}
