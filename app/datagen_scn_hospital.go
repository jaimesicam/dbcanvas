package main

import (
	"fmt"
	"math"
	"time"
)

// ------------------------------------------------------------- hospital
//
// The hospital scenario (catalog/scenarios/hospital.yaml). A year of outpatient visits and
// four weeks booked ahead, in half-hour slots on the days each doctor works, with each patient
// going back to the same doctor in a department; inpatient stays put in a free bed of the
// department's ward; prescriptions and lab results tied to the visit or stay they came from;
// and an invoice for every completed visit and every stay that ended, priced from the
// department's fee or daily rate plus the lab tests, split with the patient's insurer.

var hspDepts = []struct {
	name         string
	floor        int
	fee, rate    cents // rate 0: no ward
	codes, descs [5]string
}{
	{"Cardiology", 3, 18000, 145000, [5]string{"I10", "I20.9", "I48.91", "I50.9", "I21.9"}, [5]string{"Essential hypertension", "Angina pectoris", "Atrial fibrillation", "Heart failure", "Acute myocardial infarction"}},
	{"Orthopedics", 4, 15000, 120000, [5]string{"M17.11", "S82.201A", "M54.5", "S52.501A", "M75.100"}, [5]string{"Osteoarthritis of right knee", "Fracture of tibia", "Low back pain", "Fracture of radius", "Rotator cuff tear"}},
	{"Pediatrics", 2, 12000, 98000, [5]string{"J06.9", "H66.90", "J45.909", "A08.4", "R50.9"}, [5]string{"Upper respiratory infection", "Otitis media", "Asthma", "Viral gastroenteritis", "Fever"}},
	{"Neurology", 5, 19000, 138000, [5]string{"G43.909", "G40.909", "I63.9", "G20", "G35"}, [5]string{"Migraine", "Epilepsy", "Cerebral infarction", "Parkinson's disease", "Multiple sclerosis"}},
	{"Oncology", 6, 21000, 152000, [5]string{"C50.919", "C34.90", "C18.9", "C61", "D64.9"}, [5]string{"Breast cancer", "Lung cancer", "Colon cancer", "Prostate cancer", "Anemia"}},
	{"General Medicine", 1, 11000, 95000, [5]string{"E11.9", "J18.9", "N39.0", "E78.5", "K21.9"}, [5]string{"Type 2 diabetes", "Pneumonia", "Urinary tract infection", "Hyperlipidemia", "Gastro-esophageal reflux"}},
	{"Obstetrics", 7, 14000, 110000, [5]string{"Z34.90", "O80", "O24.419", "O13.9", "O82"}, [5]string{"Supervision of normal pregnancy", "Normal delivery", "Gestational diabetes", "Gestational hypertension", "Cesarean delivery"}},
	{"Dermatology", 8, 13000, 0, [5]string{"L20.9", "L40.0", "L70.0", "C44.91", "B35.1"}, [5]string{"Atopic dermatitis", "Psoriasis", "Acne", "Basal cell carcinoma", "Onychomycosis"}},
	{"Surgery", 9, 20000, 165000, [5]string{"K35.80", "K80.20", "K40.90", "K56.60", "T81.4XXA"}, [5]string{"Acute appendicitis", "Gallstones", "Inguinal hernia", "Bowel obstruction", "Post-procedure infection"}},
}

const (
	hspCardio, hspOrtho, hspPeds, hspNeuro, hspOnco, hspGen, hspObst, hspDerm, hspSurg = 0, 1, 2, 3, 4, 5, 6, 7, 8
)

var hspMeds = []struct{ name, form, strength string }{
	{"Amoxicillin", "capsule", "500 mg"}, {"Ibuprofen", "tablet", "400 mg"}, {"Paracetamol", "tablet", "500 mg"}, {"Metformin", "tablet", "850 mg"},
	{"Lisinopril", "tablet", "10 mg"}, {"Atorvastatin", "tablet", "20 mg"}, {"Amlodipine", "tablet", "5 mg"}, {"Metoprolol", "tablet", "50 mg"},
	{"Omeprazole", "capsule", "20 mg"}, {"Salbutamol", "inhaler", "100 mcg"}, {"Prednisone", "tablet", "20 mg"}, {"Warfarin", "tablet", "5 mg"},
	{"Apixaban", "tablet", "5 mg"}, {"Levothyroxine", "tablet", "50 mcg"}, {"Sertraline", "tablet", "50 mg"}, {"Gabapentin", "capsule", "300 mg"},
	{"Levetiracetam", "tablet", "500 mg"}, {"Sumatriptan", "tablet", "50 mg"}, {"Tramadol", "capsule", "50 mg"}, {"Morphine", "injection", "10 mg/mL"},
	{"Ceftriaxone", "injection", "1 g"}, {"Insulin glargine", "injection", "100 U/mL"}, {"Furosemide", "tablet", "40 mg"}, {"Clopidogrel", "tablet", "75 mg"},
	{"Hydrocortisone", "cream", "1%"}, {"Tretinoin", "cream", "0.05%"}, {"Cetirizine", "syrup", "5 mg/5 mL"}, {"Azithromycin", "syrup", "200 mg/5 mL"},
	{"Ondansetron", "tablet", "4 mg"}, {"Ferrous sulfate", "tablet", "325 mg"},
}

var hspTests = []struct {
	code, name, unit string
	lo, hi           cents
}{
	{"GLU", "Glucose", "mg/dL", 7000, 9900}, {"HGB", "Hemoglobin", "g/dL", 1200, 1750}, {"WBC", "White blood cells", "10^3/uL", 400, 1100},
	{"PLT", "Platelets", "10^3/uL", 15000, 45000}, {"NA", "Sodium", "mmol/L", 13500, 14500}, {"K", "Potassium", "mmol/L", 350, 510},
	{"CREAT", "Creatinine", "mg/dL", 60, 130}, {"ALT", "Alanine aminotransferase", "U/L", 700, 5600}, {"TSH", "Thyroid stimulating hormone", "mIU/L", 40, 400},
	{"HBA1C", "Hemoglobin A1c", "%", 400, 560}, {"CHOL", "Total cholesterol", "mg/dL", 12500, 20000}, {"CRP", "C-reactive protein", "mg/L", 0, 1000},
	{"TROP", "Troponin I", "ng/L", 0, 1400}, {"INR", "INR", "ratio", 80, 120},
}

// hspMedWeights: the common drugs (first in the list) are prescribed far more often.
var hspMedWeights = func() []float64 {
	w := make([]float64, len(hspMeds))
	for i := range w {
		w[i] = 1 / math.Pow(float64(i+1), 0.7)
	}
	return w
}()

func scnHospital(g *scnGen) {
	r := g.r
	asOf := g.asOf.Truncate(time.Second)
	today := dateOnly(asOf)
	start := today.AddDate(-1, 0, 0)
	end := today.AddDate(0, 0, 28)

	for _, d := range hspDepts {
		var rate any
		if d.rate > 0 {
			rate = d.rate
		}
		g.emit("departments", scnRow{"id": g.id("departments"), "name": d.name, "floor": d.floor, "consult_fee": d.fee, "daily_rate": rate})
		g.unit()
	}
	nd := g.n(54)
	docDept := make([]int, nd)
	docOff := make([]time.Weekday, nd)
	byDept := make([][]int, len(hspDepts))
	for i := 0; i < nd; i++ {
		d := i % len(hspDepts)
		docDept[i], docOff[i] = d, time.Weekday(1+r.Intn(5))
		byDept[d] = append(byDept[d], i)
		p := r.person()
		id := g.id("doctors")
		g.emit("doctors", scnRow{"id": id, "department_id": int64(d + 1), "first_name": p.First, "last_name": p.Last,
			"license_no": fmt.Sprintf("MD%07d", 1000000+permute(id, 9000000)), "hired_on": dateOnly(start.AddDate(-r.rangeI(0, 30), -r.Intn(12), 0))})
		g.unit()
	}
	type bed struct {
		room int64
		no   int
		busy [][2]time.Time
	}
	beds := make([][]*bed, len(hspDepts))
	rooms := int(math.Ceil(6 * g.scale))
	for d, dep := range hspDepts {
		if dep.rate == 0 {
			continue
		}
		for k := 0; k < rooms; k++ {
			id := g.id("rooms")
			nb := 1 + r.weighted(40, 60)
			g.emit("rooms", scnRow{"id": id, "department_id": int64(d + 1), "room_no": fmt.Sprintf("%d-%d", dep.floor, 101+k), "beds": nb})
			g.unit()
			for b := 1; b <= nb; b++ {
				beds[d] = append(beds[d], &bed{room: id, no: b})
			}
		}
	}
	for d, dep := range hspDepts {
		for k := range dep.codes {
			g.emit("diagnoses", scnRow{"id": g.id("diagnoses"), "icd10": dep.codes[k], "description": dep.descs[k], "department_id": int64(d + 1)})
			g.unit()
		}
	}
	for _, m := range hspMeds {
		g.emit("medications", scnRow{"id": g.id("medications"), "name": m.name, "form": m.form, "strength": m.strength})
		g.unit()
	}
	for _, t := range hspTests {
		g.emit("lab_tests", scnRow{"id": g.id("lab_tests"), "code": t.code, "name": t.name, "unit": t.unit, "ref_low": t.lo, "ref_high": t.hi})
		g.unit()
	}

	// Patients.
	np := g.n(6000)
	type patient struct {
		id     int64
		dob    time.Time
		female bool
		cover  int64 // percent the insurer pays
		usual  map[int]int
		slots  map[int64]bool
		stays  [][2]time.Time
	}
	pats := make([]*patient, np)
	for i := range pats {
		p := r.person()
		age := []int{r.Intn(18), r.rangeI(18, 45), r.rangeI(46, 65), r.rangeI(66, 95)}[r.weighted(20, 35, 25, 20)]
		dob := dateOnly(today.AddDate(-age, 0, -r.Intn(365)))
		female := p.Gender == "F"
		ins := r.pickW("none", 10, "public", 50, "private", 40)
		id := g.id("patients")
		pats[i] = &patient{id: id, dob: dob, female: female, cover: map[string]int64{"none": 0, "public": 80, "private": 90}[ins], usual: map[int]int{}, slots: map[int64]bool{}}
		sex := "M"
		if female {
			sex = "F"
		}
		g.emit("patients", scnRow{"id": id, "mrn": fmt.Sprintf("M%08d", id), "first_name": p.First, "last_name": p.Last, "date_of_birth": dob, "sex": sex,
			"blood_type": r.pickW("O+", 37, "O-", 7, "A+", 30, "A-", 6, "B+", 9, "B-", 2, "AB+", 4, "AB-", 1), "insurance": ins,
			"phone": fmt.Sprintf("(%03d) %03d-%04d", r.rangeI(201, 989), r.rangeI(200, 999), r.Intn(10000))})
		g.unit()
	}
	ageAt := func(p *patient, t time.Time) int { return int(t.Sub(p.dob).Hours() / 24 / 365.25) }

	docSlots := map[[2]int64]bool{}
	labs := func(pid, doc int64, appt, adm any, from, to time.Time, n int) int {
		for _, ti := range r.Perm(len(hspTests))[:n] {
			t := hspTests[ti]
			at := from.Add(time.Duration(r.Int63n(int64(to.Sub(from))/int64(time.Minute)+1)) * time.Minute)
			res := at.Add(time.Duration(r.rangeI(120, 48*60)) * time.Minute)
			row := scnRow{"id": g.id("lab_results"), "patient_id": pid, "doctor_id": doc, "appointment_id": appt, "admission_id": adm,
				"test_id": int64(ti + 1), "collected_at": at, "resulted_at": nil, "value": nil, "flag": nil}
			if !res.After(asOf) {
				mid, sd := float64(t.lo+t.hi)/2, float64(t.hi-t.lo)/4
				if r.pct(20) {
					mid += float64(t.hi-t.lo) * 0.7 * float64(1-2*r.Intn(2))
				}
				v := cents(math.Max(0, math.Round(mid+sd*r.NormFloat64())))
				flag := "N"
				if v < t.lo {
					flag = "L"
				} else if v > t.hi {
					flag = "H"
				}
				row["resulted_at"], row["value"], row["flag"] = res, v, flag
			}
			g.emit("lab_results", row)
		}
		return n
	}
	scripts := func(pid, doc int64, appt, adm any, from, to time.Time, n int) {
		for k := 0; k < n; k++ {
			mi := r.weighted(hspMedWeights...)
			m := hspMeds[mi]
			dose := map[string]string{"tablet": "1 tablet", "capsule": "1 capsule", "syrup": "5 mL", "injection": "1 dose", "cream": "apply thinly", "inhaler": "2 puffs"}[m.form] +
				" " + r.pickW("once daily", 40, "twice daily", 35, "three times daily", 15, "as needed", 10)
			at := from.Add(time.Duration(r.Int63n(int64(to.Sub(from))/int64(time.Minute)+1)) * time.Minute)
			g.emit("prescriptions", scnRow{"id": g.id("prescriptions"), "patient_id": pid, "doctor_id": doc, "appointment_id": appt, "admission_id": adm,
				"medication_id": int64(mi + 1), "dose": dose,
				"days_supply": []int{5, 7, 10, 14, 30, 90}[r.weighted(15, 20, 15, 15, 25, 10)], "refills": r.weighted(60, 15, 10, 15), "prescribed_at": at})
		}
	}
	invoice := func(p *patient, appt, adm any, issued time.Time, amount cents) {
		covered := cents((int64(amount)*p.cover + 50) / 100)
		age := int(today.Sub(issued).Hours() / 24)
		status, paidOn := "open", any(nil)
		if (age <= 30 && r.pct(45)) || (age > 30 && r.pct(92)) {
			status, paidOn = "paid", issued.AddDate(0, 0, r.Intn(min(age, 60)+1))
		} else if age > 30 {
			status = "overdue"
		}
		g.emit("invoices", scnRow{"id": g.id("invoices"), "patient_id": p.id, "appointment_id": appt, "admission_id": adm, "issued_on": issued,
			"amount": amount, "insurance_covered": covered, "patient_due": amount - covered, "status": status, "paid_on": paidOn})
	}

	// Inpatient stays first, so visits can stay clear of them.
	for k, na := 0, g.n(3000); k < na; k++ {
		p := pats[r.Intn(np)]
		if ageAt(p, today) < 50 && r.pct(25) {
			continue // older patients are admitted more often
		}
		var d int
		kind := r.pickW("emergency", 55, "elective", 45)
		age := ageAt(p, today)
		switch {
		case age < 17:
			d = hspPeds
		case p.female && age >= 19 && age <= 44 && r.pct(35):
			d, kind = hspObst, "maternity"
		default:
			d = []int{hspCardio, hspOrtho, hspNeuro, hspOnco, hspGen, hspSurg}[r.weighted(22, 16, 12, 10, 28, 12)]
		}
		from := start
		if b := p.dob.AddDate(0, 0, 7); b.After(from) {
			from = b
		}
		if !from.Before(asOf) {
			continue
		}
		in := r.between(from, asOf).Truncate(time.Minute)
		if kind == "elective" {
			in = dateOnly(in).Add(time.Duration(7*60+r.Intn(180)) * time.Minute)
			if wd := in.Weekday(); wd == time.Saturday || wd == time.Sunday || in.After(asOf) || in.Before(from) {
				continue
			}
		}
		median := 3.0
		if kind == "maternity" {
			median = 2
		}
		los := int(math.Max(1, math.Min(30, math.Round(math.Exp(math.Log(median)+0.6*r.NormFloat64())))))
		out := dateOnly(in).AddDate(0, 0, los).Add(time.Duration(10*60+r.Intn(240)) * time.Minute)
		stillIn := out.After(asOf)
		busyTo := out
		if stillIn {
			busyTo = end.AddDate(1, 0, 0)
		}
		clash := false
		for _, s := range p.stays {
			if in.Before(s[1]) && s[0].Before(busyTo) {
				clash = true
			}
		}
		if clash {
			continue
		}
		var bd *bed
		for _, bi := range r.Perm(len(beds[d])) {
			b := beds[d][bi]
			free := true
			for _, s := range b.busy {
				if in.Before(s[1]) && s[0].Before(busyTo) {
					free = false
					break
				}
			}
			if free {
				bd = b
				break
			}
		}
		if bd == nil {
			continue
		}
		bd.busy = append(bd.busy, [2]time.Time{in, busyTo})
		p.stays = append(p.stays, [2]time.Time{in, busyTo})
		doc := g.ref("doctors", byDept[d][r.Intn(len(byDept[d]))])
		dx := r.Intn(5)
		if kind == "maternity" {
			dx = []int{1, 4}[r.weighted(70, 30)]
		}
		id := g.id("admissions")
		var disch any
		last := asOf
		if !stillIn {
			disch, last = out, out
		}
		g.emit("admissions", scnRow{"id": id, "patient_id": p.id, "department_id": int64(d + 1), "room_id": bd.room, "bed": bd.no, "doctor_id": doc,
			"kind": kind, "diagnosis_id": int64(d*5 + dx + 1), "admitted_at": in, "discharged_at": disch})
		scripts(p.id, doc, nil, id, in, last, r.rangeI(1, 4))
		nl := labs(p.id, doc, nil, id, in, last, r.rangeI(2, 6))
		if !stillIn {
			nights := int64(dateOnly(out).Sub(dateOnly(in)).Hours()/24 + 0.5)
			invoice(p, nil, id, dateOnly(out), hspDepts[d].rate*cents(nights)+cents(4500*nl))
		}
		g.unit()
	}

	// Outpatient visits.
	for _, p := range pats {
		n := []int{0, 1, 2, 3, 4, 6, 8, 12}[r.weighted(8, 14, 16, 16, 14, 14, 10, 8)]
		for v := 0; v < n; v++ {
			age := ageAt(p, today)
			var d int
			switch {
			case age < 17:
				d = []int{hspPeds, hspDerm, hspOrtho}[r.weighted(75, 10, 15)]
			case p.female && age >= 19 && age <= 44:
				d = []int{hspObst, hspGen, hspDerm, hspCardio, hspOrtho, hspNeuro, hspOnco, hspSurg}[r.weighted(20, 30, 10, 5, 10, 8, 4, 5)]
			default:
				d = []int{hspGen, hspCardio, hspOrtho, hspNeuro, hspOnco, hspDerm, hspSurg}[r.weighted(30, 18, 15, 10, 7, 10, 8)]
			}
			di, ok := p.usual[d]
			if !ok {
				di = byDept[d][r.Intn(len(byDept[d]))]
				p.usual[d] = di
			}
			from := start
			if b := p.dob.AddDate(0, 0, 7); b.After(from) {
				from = b
			}
			var at time.Time
			for try := 0; try < 20; try++ {
				day := dateOnly(r.between(from, end))
				if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday || wd == docOff[di] {
					continue
				}
				t := day.Add(time.Duration(8*60+30*r.Intn(18)) * time.Minute)
				key := [2]int64{int64(di), t.Unix()}
				if t.Before(from) || docSlots[key] || p.slots[t.Unix()] {
					continue
				}
				inStay := false
				for _, s := range p.stays {
					if !t.Before(s[0].Add(-24*time.Hour)) && t.Before(s[1].Add(24*time.Hour)) {
						inStay = true
					}
				}
				if inStay {
					continue
				}
				docSlots[key], p.slots[t.Unix()] = true, true
				at = t
				break
			}
			if at.IsZero() {
				continue
			}
			doc := g.ref("doctors", di)
			status := r.pickW("scheduled", 90, "cancelled", 10)
			if !at.After(asOf) {
				status = r.pickW("completed", 85, "no_show", 7, "cancelled", 8)
			}
			var dx any
			id := g.id("appointments")
			if status == "completed" {
				dx = int64(d*5 + r.Intn(5) + 1)
			}
			g.emit("appointments", scnRow{"id": id, "patient_id": p.id, "doctor_id": doc, "scheduled_at": at, "status": status, "diagnosis_id": dx})
			if status == "completed" {
				done := at.Add(28 * time.Minute)
				if done.After(asOf) {
					done = asOf
				}
				from := at.Add(10 * time.Minute)
				if from.After(done) {
					from = at
				}
				if r.pct(50) {
					scripts(p.id, doc, id, nil, from, done, r.rangeI(1, 2))
				}
				nl := 0
				if r.pct(33) {
					nl = labs(p.id, doc, id, nil, from, done, r.rangeI(1, 3))
				}
				invoice(p, id, nil, dateOnly(at), hspDepts[d].fee+cents(4500*nl))
			}
			g.unit()
		}
	}
}
