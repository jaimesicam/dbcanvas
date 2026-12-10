package main

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// ------------------------------------------------------------- school
//
// The school scenario (catalog/scenarios/school.yaml). Three terms of sixteen weeks: two that
// ended and the one in progress (ten weeks in at the as-of time). Each term, every student in
// attendance picks four or five courses, sections are opened to meet the demand and put on the
// timetable where a teacher of the course's department and a room in its building are free,
// and students are seated in a section of each course that fits their own timetable. The whole
// plan is made in memory first, since a student's status depends on where they were seated.

var schDepts = []struct{ code, name, bldg string }{
	{"MATH", "Mathematics", "A"}, {"PHYS", "Physics", "B"}, {"CHEM", "Chemistry", "B"}, {"BIOL", "Biology", "C"},
	{"CSCI", "Computer Science", "D"}, {"ENGL", "English", "E"}, {"HIST", "History", "E"}, {"ECON", "Economics", "F"},
}

var schTopics = map[string][]string{
	"MATH": {"Calculus I", "Calculus II", "Linear Algebra", "Discrete Mathematics", "Probability", "Statistics", "Differential Equations", "Real Analysis"},
	"PHYS": {"Mechanics", "Electricity and Magnetism", "Waves and Optics", "Thermodynamics", "Modern Physics", "Quantum Mechanics", "Astrophysics", "Physics Lab"},
	"CHEM": {"General Chemistry I", "General Chemistry II", "Organic Chemistry", "Analytical Chemistry", "Physical Chemistry", "Biochemistry", "Inorganic Chemistry", "Chemistry Lab"},
	"BIOL": {"Cell Biology", "Genetics", "Ecology", "Microbiology", "Evolution", "Human Physiology", "Botany", "Neuroscience"},
	"CSCI": {"Intro to Programming", "Data Structures", "Algorithms", "Databases", "Operating Systems", "Computer Networks", "Machine Learning", "Software Engineering"},
	"ENGL": {"Composition", "Creative Writing", "British Literature", "American Literature", "Shakespeare", "Poetry", "Rhetoric", "Literary Theory"},
	"HIST": {"World History", "Ancient Rome", "Medieval Europe", "Modern Europe", "US History", "History of Asia", "History of Science", "Economic History"},
	"ECON": {"Microeconomics", "Macroeconomics", "Econometrics", "Game Theory", "Public Finance", "International Trade", "Labor Economics", "Behavioral Economics"},
}

type schSlot struct{ days, at string }

var schSlots = []schSlot{
	{"MWF", "08:00"}, {"MWF", "09:00"}, {"MWF", "10:00"}, {"MWF", "11:00"}, {"MWF", "13:00"}, {"MWF", "14:00"}, {"MWF", "15:00"},
	{"TR", "08:00"}, {"TR", "09:30"}, {"TR", "11:00"}, {"TR", "13:00"}, {"TR", "14:30"}, {"TR", "16:00"},
}

var schAssign = []struct {
	title      string
	week, wday int // due: the term's week (1-based) and weekday from Monday
	hour, max  int
	weight     int
	exam       bool
}{
	{"Homework 1", 3, 4, 23, 20, 10, false}, {"Homework 2", 6, 4, 23, 20, 10, false}, {"Midterm exam", 8, 2, 12, 100, 25, true},
	{"Homework 3", 10, 4, 23, 20, 10, false}, {"Homework 4", 13, 4, 23, 20, 10, false}, {"Final exam", 16, 3, 12, 100, 35, true},
}

type schSection struct {
	course, term, no, teacher, slot, cap int
	room                                 string
	id                                   int64
	assignIDs                            []int64
}

type schEnroll struct {
	student, section int
	dropped          time.Time
}

func scnSchool(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	today := dateOnly(asOf)
	cur := today.AddDate(0, 0, -70)
	cur = cur.AddDate(0, 0, -((int(cur.Weekday()) + 6) % 7)) // a Monday
	starts := []time.Time{cur.AddDate(0, 0, -294), cur.AddDate(0, 0, -147), cur}
	ends := make([]time.Time, 3)
	for k, s := range starts {
		ends[k] = s.AddDate(0, 0, 7*15+4)
		g.emit("terms", scnRow{"id": g.id("terms"), "name": "Term " + s.Format("Jan 2006"), "starts_on": s, "ends_on": ends[k]})
		g.unit()
	}

	for _, d := range schDepts {
		g.emit("departments", scnRow{"id": g.id("departments"), "code": d.code, "name": d.name, "building": d.bldg})
		g.unit()
	}
	nt := g.n(48)
	tDept := make([]int, nt)
	byDept := make([][]int, len(schDepts))
	for i := 0; i < nt; i++ {
		d := i % len(schDepts)
		tDept[i] = d
		byDept[d] = append(byDept[d], i)
		p := r.person()
		id := g.id("teachers")
		g.emit("teachers", scnRow{"id": id, "department_id": int64(d + 1), "first_name": p.First, "last_name": p.Last,
			"email": emailAt(p, id, "faculty.example.edu"), "hired_on": starts[0].AddDate(-r.rangeI(0, 25), -r.Intn(12), 0)})
		g.unit()
	}

	// Courses: eight per department; popularity falls with the level, and intro courses are big.
	type course struct {
		dept, cap int
		pop       float64
	}
	var courses []course
	var pops []float64
	for d, dep := range schDepts {
		for k, title := range schTopics[dep.code] {
			level := 100 + 100*(k/2)
			if k%2 == 1 {
				level += 10
			}
			cp := []int{40, 35, 30, 24}[k/2]
			pop := 1 / math.Pow(float64(k+1), 0.6) * (0.7 + 0.6*r.Float64())
			courses = append(courses, course{d, cp, pop})
			pops = append(pops, pop)
			g.emit("courses", scnRow{"id": g.id("courses"), "department_id": int64(d + 1), "code": fmt.Sprintf("%s%d", dep.code, level+k%2),
				"title": title, "credits": []int{3, 4}[r.weighted(70, 30)]})
			g.unit()
		}
	}
	roomsPer := int(math.Ceil(6 * g.scale))

	// Students: when they started, and when (if) they left.
	ns := g.n(1000)
	first := make([]int, ns)
	last := make([]int, ns)
	leftAs := make([]string, ns)
	ability := make([]float64, ns)
	for i := range first {
		first[i] = r.weighted(60, 20, 20)
		last[i] = 2
		ability[i] = math.Max(40, math.Min(99, 77+9*r.NormFloat64()))
		if first[i] < 2 {
			switch x := r.Intn(100); {
			case x < 8:
				last[i], leftAs[i] = first[i]+r.Intn(2-first[i]), "graduated"
			case x < 12:
				last[i], leftAs[i] = first[i]+r.Intn(2-first[i]), "withdrawn"
			}
		}
	}

	// Each term: demand, sections, timetable, seating.
	var sections []*schSection
	var enrolls []schEnroll
	termOf := map[int][]int{} // student → enrollment indexes, current term
	for k := 0; k < 3; k++ {
		picks := map[int][]int{}
		demand := make([]int, len(courses))
		for s := 0; s < ns; s++ {
			if k < first[s] || k > last[s] {
				continue
			}
			n := []int{4, 5}[r.weighted(60, 40)]
			var cs []int
			for len(cs) < n {
				c := r.weighted(pops...)
				if !hasInt(cs, c) {
					cs = append(cs, c)
				}
			}
			picks[s] = cs
			for _, c := range cs {
				demand[c]++
			}
		}
		teacherBusy := map[[2]int]bool{} // teacher, slot
		roomBusy := map[[2]any]bool{}    // room, slot
		load := make([]int, nt)
		byCourse := make([][]*schSection, len(courses))
		for c, cr := range courses {
			nsec := int(math.Ceil(float64(demand[c]) / (float64(cr.cap) * 0.85)))
			for no := 1; no <= nsec; no++ {
				sec := &schSection{course: c, term: k, no: no, cap: cr.cap, slot: -1}
				for _, sl := range r.Perm(len(schSlots)) {
					best := -1
					for _, t := range byDept[cr.dept] {
						if !teacherBusy[[2]int{t, sl}] && (best < 0 || load[t] < load[best]) {
							best = t
						}
					}
					if best < 0 {
						continue
					}
					room := ""
					for _, ri := range r.Perm(roomsPer) {
						cand := fmt.Sprintf("%s-%d", schDepts[cr.dept].bldg, 101+ri)
						if !roomBusy[[2]any{cand, sl}] {
							room = cand
							break
						}
					}
					if room == "" {
						continue
					}
					sec.slot, sec.teacher, sec.room = sl, best, room
					teacherBusy[[2]int{best, sl}], roomBusy[[2]any{room, sl}] = true, true
					load[best]++
					break
				}
				if sec.slot >= 0 {
					sections = append(sections, sec)
					byCourse[c] = append(byCourse[c], sec)
				}
			}
		}
		seated := map[*schSection]int{}
		secIdx := map[*schSection]int{}
		for i, s := range sections {
			secIdx[s] = i
		}
		for s := 0; s < ns; s++ {
			cs, ok := picks[s]
			if !ok {
				continue
			}
			used := map[int]bool{}
			placed := 0
			for _, c := range cs {
				opts := byCourse[c]
				for _, j := range r.Perm(len(opts)) {
					sec := opts[j]
					if seated[sec] >= sec.cap || used[sec.slot] {
						continue
					}
					seated[sec]++
					used[sec.slot] = true
					e := schEnroll{student: s, section: secIdx[sec]}
					if placed > 0 && r.pct(4) {
						e.dropped = starts[k].AddDate(0, 0, r.rangeI(3, 27))
					}
					placed++
					enrolls = append(enrolls, e)
					if k == 2 {
						termOf[s] = append(termOf[s], len(enrolls)-1)
					}
					break
				}
			}
			if placed == 0 && k == 2 {
				leftAs[s] = "withdrawn" // could not be seated this term: no longer active
			}
		}
	}

	// Emit: students, then each section with its assignments, then each enrollment with its grades.
	for s := 0; s < ns; s++ {
		p := r.person()
		id := g.id("students")
		status := "active"
		if leftAs[s] != "" {
			status = leftAs[s]
		}
		g.emit("students", scnRow{"id": id, "student_no": fmt.Sprintf("S%07d", id), "first_name": p.First, "last_name": p.Last,
			"email": emailAt(p, id, "students.example.edu"), "date_of_birth": dateOnly(starts[first[s]].AddDate(-r.rangeI(18, 23), 0, -r.Intn(365))),
			"enrolled_on": starts[first[s]], "status": status})
		g.unit()
	}
	type due struct {
		at  time.Time
		max int
		w   int
	}
	dues := map[int64]due{}
	for _, sec := range sections {
		sec.id = g.id("sections")
		sl := schSlots[sec.slot]
		g.emit("sections", scnRow{"id": sec.id, "course_id": int64(sec.course + 1), "term_id": int64(sec.term + 1), "section_no": sec.no,
			"teacher_id": g.ref("teachers", sec.teacher), "room": sec.room, "days": sl.days, "starts_at": sl.at, "capacity": sec.cap})
		for _, a := range schAssign {
			at := starts[sec.term].AddDate(0, 0, 7*(a.week-1)+a.wday).Add(time.Duration(a.hour) * time.Hour)
			id := g.id("assignments")
			sec.assignIDs = append(sec.assignIDs, id)
			dues[id] = due{at, a.max, a.weight}
			g.emit("assignments", scnRow{"id": id, "section_id": sec.id, "title": a.title, "due_at": at, "max_points": a.max, "weight": a.weight})
		}
		g.unit()
	}
	enrollID := make([]int64, len(enrolls))
	for i, e := range enrolls {
		sec := sections[e.section]
		k := sec.term
		id := g.id("enrollments")
		enrollID[i] = id
		ab := ability[e.student]
		var grades []scnRow
		var thousandths int64
		if e.dropped.IsZero() {
			for ai, a := range schAssign {
				d := dues[sec.assignIDs[ai]]
				if d.at.After(asOf) {
					continue
				}
				var pts int64 // tenths
				var sub any
				late := false
				miss := 1.0
				if !a.exam {
					miss = 4
					if ab < 65 {
						miss = 10
					}
				}
				if !r.pct(miss) {
					pct := math.Max(0, math.Min(100, ab+8*r.NormFloat64()))
					pts = int64(math.Round(pct*float64(a.max)/100*2)) * 5
					at := d.at.Add(-time.Duration(r.rangeI(1, 4*24*60)) * time.Minute)
					if a.exam {
						at = d.at.Add(-time.Duration(r.rangeI(0, 90)) * time.Minute)
					} else if r.pct(8) {
						if l := d.at.Add(time.Duration(r.rangeI(5, 72*60)) * time.Minute); !l.After(asOf) {
							at, late = l, true
						}
					}
					sub = at.Truncate(time.Second)
				}
				thousandths += pts * int64(a.weight) * 100 / int64(a.max)
				grades = append(grades, scnRow{"id": g.id("grades"), "assignment_id": sec.assignIDs[ai], "enrollment_id": id,
					"points": scnDec1(pts), "submitted_at": sub, "late": late})
			}
		}
		status := "enrolled"
		var dropped, score, letter any
		switch {
		case !e.dropped.IsZero():
			status, dropped = "dropped", e.dropped
		case k < 2:
			status = "completed"
			sc := (thousandths + 5) / 10
			score = cents(sc)
			letter = "F"
			for i, cut := range []int64{9000, 8000, 7000, 6000} {
				if sc >= cut {
					letter = string("ABCD"[i])
					break
				}
			}
		}
		at := starts[k].Add(-time.Duration(r.rangeI(60, 14*24*60)) * time.Minute)
		g.emit("enrollments", scnRow{"id": id, "student_id": g.ref("students", e.student), "section_id": sec.id, "enrolled_at": at, "status": status,
			"dropped_on": dropped, "final_score": score, "letter": letter})
		for _, gr := range grades {
			g.emit("grades", gr)
		}
		g.unit()
	}

	// Attendance, for the term in progress.
	for i, e := range enrolls {
		sec := sections[e.section]
		if sec.term != 2 {
			continue
		}
		days := schSlots[sec.slot].days
		absent := math.Max(2, math.Min(25, 3+(80-ability[e.student])/3))
		for d := starts[2]; d.Before(today) && !d.After(ends[2]); d = d.AddDate(0, 0, 1) {
			if !e.dropped.IsZero() && !d.Before(e.dropped) {
				break
			}
			if !strings.ContainsRune(days, rune("UMTWRFS"[d.Weekday()])) {
				continue
			}
			st := "present"
			switch x := r.Float64() * 100; {
			case x < absent:
				st = "absent"
			case x < absent+2:
				st = "excused"
			case x < absent+7:
				st = "late"
			}
			g.emit("attendance", scnRow{"id": g.id("attendance"), "enrollment_id": enrollID[i], "class_date": d, "status": st})
		}
		g.unit()
	}
}
