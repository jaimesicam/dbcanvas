package clustercadet

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// A story pack (packs/story/<id>/) lays a story over the skill packs: books of chapters of
// sites, where a site is one lab (from a skill pack, or one of the story's own labs), framed
// as a place in the story, that answers an open question with a finding. Its world is what
// the story plants in the cluster once, and keeps there whatever the labs do.

// StoryDir is the folder under the packs directory that holds story packs.
const StoryDir = "story"

// WorldLabel marks every namespace a story's world owns; labs never touch them.
const WorldLabel = "clustercadet.world"

// WorldDir is where a world's files go on the control plane.
const WorldDir = "/var/lib/vantage/world"

// maxWorldFiles is the largest a world's files may be once packed; they travel inside a
// script's argument.
const maxWorldFiles = 96 << 10

// StoryFile is story.yaml.
type StoryFile struct {
	ID      string `yaml:"id" json:"id"`
	Title   string `yaml:"title" json:"title"`
	Version string `yaml:"version" json:"version"`
	Engine  int    `yaml:"engine" json:"engine"`
	Tagline string `yaml:"tagline" json:"tagline"`
	Premise string `yaml:"premise" json:"premise"`
	// Nodes names the cluster's nodes in the story: control_plane, worker1, worker2.
	Nodes     map[string]string `yaml:"nodes" json:"nodes"`
	Books     []BookFile        `yaml:"books" json:"books"`
	Questions []QuestionFile    `yaml:"questions" json:"questions"`
	Sites     []SiteFile        `yaml:"sites" json:"sites"`
}

// BookFile is one book: a track's worth of chapters.
type BookFile struct {
	ID    string `yaml:"id" json:"id"`
	Title string `yaml:"title" json:"title"`
	Track string `yaml:"track" json:"track"`
	Days  []int  `yaml:"days" json:"days"`
	// World is the world stage the book needs; starting a book plants every stage up to it.
	World      string        `yaml:"world" json:"world"`
	OpensWith  []string      `yaml:"opens_with" json:"opensWith"`
	ClosesWhen []string      `yaml:"closes_when" json:"closesWhen"`
	Opening    string        `yaml:"opening" json:"opening"`
	Ending     string        `yaml:"ending" json:"ending"`
	Recap      string        `yaml:"recap" json:"recap"`
	Chapters   []ChapterFile `yaml:"chapters" json:"chapters"`
}

// ChapterFile groups sites.
type ChapterFile struct {
	ID    string `yaml:"id" json:"id"`
	Title string `yaml:"title" json:"title"`
	Intro string `yaml:"intro" json:"intro"`
}

// QuestionFile is an open question; it closes when every site that answers it is done.
type QuestionFile struct {
	ID     string `yaml:"id" json:"id"`
	Book   string `yaml:"book" json:"book"`
	Text   string `yaml:"text" json:"text"`
	Detail string `yaml:"detail" json:"detail"`
}

// SiteFile is one site: a lab in the story.
type SiteFile struct {
	ID      string            `yaml:"id" json:"id"`
	Chapter string            `yaml:"chapter" json:"chapter"`
	Lab     string            `yaml:"lab" json:"lab"`
	Title   string            `yaml:"title" json:"title"`
	Place   string            `yaml:"place" json:"place"`
	Answers string            `yaml:"answers" json:"answers"`
	Opens   []string          `yaml:"opens" json:"opens"`
	Frame   string            `yaml:"frame" json:"frame"`
	Task    string            `yaml:"task" json:"task,omitempty"`
	Vars    map[string]string `yaml:"vars" json:"-"`
	Finding FindingFile       `yaml:"finding" json:"finding"`
	// Evidence is read from the cluster when the site's checks pass, before its reset.
	Evidence []EvidenceFile `yaml:"evidence" json:"evidence"`
	// TeoKnew is the level (<pack>/<skill>/<level>) whose concept card the site offers.
	TeoKnew string `yaml:"teo_knew" json:"teoKnew"`
	// Optional sites write a finding but answer nothing; they are deeper, never required.
	Optional bool `yaml:"optional" json:"optional,omitempty"`
}

// FindingFile is what a site establishes.
type FindingFile struct {
	ID     string `yaml:"id" json:"id"`
	Module string `yaml:"module" json:"module"`
	Text   string `yaml:"text" json:"text"`
	Detail string `yaml:"detail" json:"detail,omitempty"`
}

// EvidenceFile is one thing a site copies out of the cluster.
type EvidenceFile struct {
	ID    string `yaml:"id" json:"id"`
	Label string `yaml:"label" json:"label"`
	Run   string `yaml:"run" json:"-"`
}

// MailFile is one email.
type MailFile struct {
	ID          string   `yaml:"id" json:"id"`
	From        string   `yaml:"from" json:"from"`
	Subject     string   `yaml:"subject" json:"subject"`
	When        WhenFile `yaml:"when" json:"when"`
	Body        string   `yaml:"body" json:"body"`
	Attachments []string `yaml:"attachments" json:"attachments,omitempty"`
	Note        string   `yaml:"note" json:"note,omitempty"`
}

// WhenFile says when something happens; one field is set.
type WhenFile struct {
	Day       int    `yaml:"day" json:"day,omitempty"`
	Finding   string `yaml:"finding" json:"finding,omitempty"`
	Question  string `yaml:"question" json:"question,omitempty"` // when it closes
	BookStart string `yaml:"book_start" json:"bookStart,omitempty"`
	BookDone  string `yaml:"book_done" json:"bookDone,omitempty"`
	Finale    string `yaml:"finale" json:"finale,omitempty"` // won | lost | step id
}

// StormFile is a storm: several things break at once, on the rush engine.
type StormFile struct {
	ID      string   `yaml:"id" json:"id"`
	Book    string   `yaml:"book" json:"book"`
	Title   string   `yaml:"title" json:"title"`
	Intro   string   `yaml:"intro" json:"intro"`
	When    WhenFile `yaml:"when" json:"when"`
	Factor  float64  `yaml:"factor" json:"factor"`
	Tickets []struct {
		Lab   string `yaml:"lab" json:"lab"`
		Title string `yaml:"title" json:"title"`
	} `yaml:"tickets" json:"tickets"`
	Debrief string      `yaml:"debrief" json:"debrief"`
	Finding FindingFile `yaml:"finding" json:"finding"`
}

// FinaleFile is the last night: steps in order against a clock.
type FinaleFile struct {
	Book       string       `yaml:"book" json:"book"`
	Title      string       `yaml:"title" json:"title"`
	Intro      string       `yaml:"intro" json:"intro"`
	Opens      string       `yaml:"opens" json:"opens"` // the question whose closing opens the finale
	StartClock string       `yaml:"start_clock" json:"startClock"`
	EndClock   string       `yaml:"end_clock" json:"endClock"`
	Factor     float64      `yaml:"factor" json:"factor"`
	Steps      []FinaleStep `yaml:"steps" json:"steps"`
	Won        string       `yaml:"won" json:"won"`
	Lost       string       `yaml:"lost" json:"lost"`
	Epilogue   string       `yaml:"epilogue" json:"epilogue"`
	// Cleanup runs on the control plane after the finale, won or lost.
	Cleanup string `yaml:"cleanup" json:"-"`
}

// FinaleStep is one step of the finale: a site with a time on the clock.
type FinaleStep struct {
	ID        string            `yaml:"id" json:"id"`
	Lab       string            `yaml:"lab" json:"lab"`
	Title     string            `yaml:"title" json:"title"`
	Clock     string            `yaml:"clock" json:"clock"`
	Task      string            `yaml:"task" json:"task,omitempty"`
	Vars      map[string]string `yaml:"vars" json:"-"`
	Narration string            `yaml:"narration" json:"narration"`
	Evidence  []EvidenceFile    `yaml:"evidence" json:"evidence"`
	// Actor is the actor sequence that runs once this step passes.
	Actor string `yaml:"actor" json:"actor,omitempty"`
}

// ActorFile is the other person in the cluster.
type ActorFile struct {
	User       string          `yaml:"user" json:"user"`
	Kubeconfig string          `yaml:"kubeconfig" json:"-"`
	Sequences  []ActorSequence `yaml:"sequences" json:"sequences"`
}

// ActorSequence is what the actor does at one moment.
type ActorSequence struct {
	ID    string      `yaml:"id" json:"id"`
	When  WhenFile    `yaml:"when" json:"when"`
	Steps []ActorStep `yaml:"steps" json:"steps"`
	// Allowed and Denied are the narration when every step was allowed, or any was denied.
	Allowed string `yaml:"allowed" json:"allowed"`
	Denied  string `yaml:"denied" json:"denied"`
}

// ActorStep is one request: kubectl arguments run with the actor's kubeconfig.
type ActorStep struct {
	Verb   string `yaml:"verb" json:"verb"`
	Object string `yaml:"object" json:"object"`
	Run    string `yaml:"run" json:"-"`
}

// WorldFile is world/world.yaml: the stages a world is planted in.
type WorldFile struct {
	Stages []WorldStage `yaml:"stages" json:"stages"`
}

// WorldStage is one stage: a setup script that plants it (idempotent, never overwriting
// what the learner changed) and a verify script that prints one PROBLEM line per thing
// missing.
type WorldStage struct {
	ID     string `yaml:"id" json:"id"`
	Title  string `yaml:"title" json:"title"`
	Setup  string `yaml:"setup" json:"-"`
	Verify string `yaml:"verify" json:"-"`
}

// Story is a loaded, checked story pack.
type Story struct {
	Dir    string
	File   StoryFile
	Mail   []MailFile
	Storms []StormFile
	Finale *FinaleFile
	Actor  *ActorFile
	World  WorldFile
	Recaps map[string]string // book ID → text
	Labs   map[string]*LabFile
	files  string // base64 tar.gz of world/files
	sites  map[string]*SiteFile
}

// Site finds a site by ID.
func (st *Story) Site(id string) (*SiteFile, bool) {
	s, ok := st.sites[id]
	return s, ok
}

// Step finds a finale step by ID.
func (st *Story) Step(id string) (*FinaleStep, bool) {
	if st.Finale == nil {
		return nil, false
	}
	for i := range st.Finale.Steps {
		if st.Finale.Steps[i].ID == id {
			return &st.Finale.Steps[i], true
		}
	}
	return nil, false
}

// Story finds a story by ID.
func (s *Set) Story(id string) (*Story, bool) {
	if s == nil {
		return nil, false
	}
	for _, st := range s.Stories {
		if st.File.ID == id {
			return st, true
		}
	}
	return nil, false
}

// ---------------------------------------------------------------- loading

func loadStories(dir string, set *Set) []error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		st, serrs := loadStory(filepath.Join(dir, e.Name()), set)
		if len(serrs) > 0 {
			errs = append(errs, serrs...)
			continue
		}
		set.Stories = append(set.Stories, st)
		for id, l := range st.Labs {
			set.storyLabs[id] = l
		}
	}
	return errs
}

func loadStory(dir string, set *Set) (*Story, []error) {
	st := &Story{Dir: dir, Recaps: map[string]string{}, Labs: map[string]*LabFile{}, sites: map[string]*SiteFile{}}
	name := filepath.Base(dir)
	if err := readYAML(filepath.Join(dir, "story.yaml"), &st.File); err != nil {
		return nil, []error{fmt.Errorf("story %s: %v", name, err)}
	}
	var errs []error
	bad := func(f string, a ...any) {
		errs = append(errs, fmt.Errorf("story %s: "+f, append([]any{name}, a...)...))
	}
	f := &st.File
	if f.ID != name || !idRe.MatchString(f.ID) {
		bad("the id must match its folder")
	}
	if f.Engine < 1 || f.Engine > EngineVersion {
		bad("needs engine %d; this DBCanvas has engine %d", f.Engine, EngineVersion)
	}
	optional := func(file string, v any) {
		p := filepath.Join(dir, file)
		if _, err := os.Stat(p); err != nil {
			return
		}
		if err := readYAML(p, v); err != nil {
			bad("%v", err)
		}
	}
	optional("mail.yaml", &st.Mail)
	optional("storms.yaml", &st.Storms)
	var fin FinaleFile
	if _, err := os.Stat(filepath.Join(dir, "finale.yaml")); err == nil {
		optional("finale.yaml", &fin)
		st.Finale = &fin
	}
	var act ActorFile
	if _, err := os.Stat(filepath.Join(dir, "actor.yaml")); err == nil {
		optional("actor.yaml", &act)
		st.Actor = &act
	}
	optional(filepath.Join("world", "world.yaml"), &st.World)
	for i := range st.World.Stages {
		ws := &st.World.Stages[i]
		for _, p := range []*string{&ws.Setup, &ws.Verify} {
			if strings.HasSuffix(*p, ".sh") && !strings.Contains(*p, "\n") {
				b, err := os.ReadFile(filepath.Join(dir, "world", *p))
				if err != nil {
					bad("world stage %s: %v", ws.ID, err)
					continue
				}
				*p = string(b)
			}
		}
	}
	if files, err := packDir(filepath.Join(dir, "world", "files")); err != nil {
		bad("world files: %v", err)
	} else {
		st.files = files
	}
	for _, b := range f.Books {
		if b.Recap == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, b.Recap))
		if err != nil {
			bad("book %s: %v", b.ID, err)
			continue
		}
		st.Recaps[b.ID] = string(raw)
	}
	// The story's own labs.
	labFiles, _ := filepath.Glob(filepath.Join(dir, "labs", "*.yaml"))
	for _, lf := range labFiles {
		var l LabFile
		if err := readYAML(lf, &l); err != nil {
			bad("%v", err)
			continue
		}
		if l.ID != strings.TrimSuffix(filepath.Base(lf), ".yaml") {
			bad("lab %s: the id must match its file name", l.ID)
		}
		st.Labs[l.ID] = &l
	}
	for i := range f.Sites {
		st.sites[f.Sites[i].ID] = &f.Sites[i]
	}
	for _, p := range checkStory(st, set) {
		bad("%s", p)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return st, nil
}

// packDir packs a folder as a base64 tar.gz; an absent folder is an empty string.
func packDir(dir string) (string, error) {
	if _, err := os.Stat(dir); err != nil {
		return "", nil
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	var paths []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, p)
		}
		return nil
	})
	sort.Strings(paths)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		rel, _ := filepath.Rel(dir, p)
		mode := int64(0o644)
		if strings.HasSuffix(p, ".sh") {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: filepath.ToSlash(rel), Mode: mode, Size: int64(len(b))}); err != nil {
			return "", err
		}
		tw.Write(b)
	}
	tw.Close()
	gz.Close()
	out := base64.StdEncoding.EncodeToString(buf.Bytes())
	if len(out) > maxWorldFiles {
		return "", fmt.Errorf("the world's files are %d bytes packed; the most is %d", len(out), maxWorldFiles)
	}
	return out, nil
}

var bannedWords = regexp.MustCompile(`(?i)\b(awesome|congrat\w*|great job|well done|order up|amazing|yay|woohoo)\b`)

// toneProblems lints story text: no exclamation marks, no emoji, no cheering.
func toneProblems(where, s string) []string {
	var out []string
	if strings.Contains(s, "!") {
		out = append(out, where+": no exclamation marks in story text")
	}
	if m := bannedWords.FindString(s); m != "" {
		out = append(out, fmt.Sprintf("%s: %q does not belong in the story's voice", where, m))
	}
	for _, r := range s {
		if r >= 0x1F300 && r <= 0x1FAFF || r >= 0x2600 && r <= 0x27BF {
			out = append(out, where+": no emoji in story text")
			break
		}
	}
	return out
}

func checkStory(st *Story, set *Set) []string {
	var out []string
	add := func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }
	f := &st.File
	tone := func(where, s string) { out = append(out, toneProblems(where, s)...) }
	tone("premise", f.Premise)
	books := map[string]*BookFile{}
	chapters := map[string]string{} // chapter → book
	for i := range f.Books {
		b := &f.Books[i]
		books[b.ID] = b
		if !idRe.MatchString(b.ID) || b.Title == "" {
			add("book %q needs an id and a title", b.ID)
		}
		if len(b.Days) != 2 || b.Days[0] < 1 || b.Days[1] < b.Days[0] {
			add("book %s: days is [first, last]", b.ID)
		}
		found := b.World == ""
		for _, ws := range st.World.Stages {
			if ws.ID == b.World {
				found = true
			}
		}
		if !found {
			add("book %s: world stage %q is not in world/world.yaml", b.ID, b.World)
		}
		tone("book "+b.ID, b.Opening+b.Ending)
		for _, c := range b.Chapters {
			if _, dup := chapters[c.ID]; dup {
				add("chapter %s is in two books", c.ID)
			}
			chapters[c.ID] = b.ID
			tone("chapter "+c.ID, c.Title+c.Intro)
		}
	}
	questions := map[string]*QuestionFile{}
	for i := range f.Questions {
		q := &f.Questions[i]
		if questions[q.ID] != nil {
			add("question %s appears twice", q.ID)
		}
		questions[q.ID] = q
		if books[q.Book] == nil {
			add("question %s: book %q is not in the story", q.ID, q.Book)
		}
		tone("question "+q.ID, q.Text+q.Detail)
	}
	opened := map[string]bool{}
	answered := map[string]bool{}
	findings := map[string]bool{}
	for _, b := range f.Books {
		for _, q := range b.OpensWith {
			opened[q] = true
			if questions[q] == nil {
				add("book %s opens %s, which is not a question", b.ID, q)
			}
		}
		for _, q := range b.ClosesWhen {
			if questions[q] == nil {
				add("book %s closes on %s, which is not a question", b.ID, q)
			}
		}
	}
	labOK := func(id string) bool {
		if _, ok := st.Labs[id]; ok {
			return true
		}
		_, ok := set.Lab(id)
		return ok
	}
	seen := map[string]bool{}
	for _, s := range f.Sites {
		where := "site " + s.ID
		if seen[s.ID] || !idRe.MatchString(s.ID) {
			add("%s: the id is bad or appears twice", where)
		}
		seen[s.ID] = true
		if _, ok := chapters[s.Chapter]; !ok {
			add("%s: chapter %q is not in a book", where, s.Chapter)
		}
		if !labOK(s.Lab) {
			add("%s: lab %q is in no pack", where, s.Lab)
		}
		if s.Title == "" || s.Frame == "" {
			add("%s: needs a title and a frame", where)
		}
		if s.Optional {
			if s.Answers != "" {
				add("%s: an optional site answers nothing", where)
			}
		} else if questions[s.Answers] == nil {
			add("%s: answers %q, which is not a question", where, s.Answers)
		} else {
			answered[s.Answers] = true
		}
		for _, q := range s.Opens {
			if questions[q] == nil {
				add("%s: opens %q, which is not a question", where, q)
			}
			opened[q] = true
		}
		if s.Finding.ID == "" || s.Finding.Text == "" || s.Finding.Module == "" {
			add("%s: the finding needs an id, a module and a text", where)
		}
		if findings[s.Finding.ID] {
			add("%s: finding %s appears twice", where, s.Finding.ID)
		}
		findings[s.Finding.ID] = true
		for _, e := range s.Evidence {
			if e.ID == "" || e.Label == "" || strings.TrimSpace(e.Run) == "" {
				add("%s: evidence needs an id, a label and a run script", where)
			}
		}
		if s.TeoKnew != "" && strings.Count(s.TeoKnew, "/") != 2 {
			add("%s: teo_knew is <pack>/<skill>/<level>", where)
		}
		if l, ok := set.Lab(s.Lab); ok {
			for k := range s.Vars {
				if _, known := l.Variables[k]; !known {
					add("%s: pins %q, which lab %s does not declare", where, k, s.Lab)
				}
			}
		}
		tone(where, s.Title+s.Frame+s.Task+s.Finding.Text+s.Finding.Detail)
	}
	for id := range questions {
		if !opened[id] {
			add("question %s is never opened", id)
		}
		if !answered[id] {
			add("question %s is never answered by a site", id)
		}
	}
	for _, m := range st.Mail {
		if m.ID == "" || m.From == "" || m.Subject == "" || m.Body == "" {
			add("mail %q needs an id, a sender, a subject and a body", m.ID)
		}
		checkWhen(&out, "mail "+m.ID, m.When, books, findings, questions)
		tone("mail "+m.ID, m.Subject+m.Body+m.Note)
	}
	for _, s := range st.Storms {
		if books[s.Book] == nil || len(s.Tickets) == 0 {
			add("storm %s needs a book and tickets", s.ID)
		}
		for _, t := range s.Tickets {
			if !labOK(t.Lab) {
				add("storm %s: lab %q is in no pack", s.ID, t.Lab)
			}
		}
		checkWhen(&out, "storm "+s.ID, s.When, books, findings, questions)
		tone("storm "+s.ID, s.Title+s.Intro+s.Debrief+s.Finding.Text)
	}
	if fin := st.Finale; fin != nil {
		if books[fin.Book] == nil || questions[fin.Opens] == nil || len(fin.Steps) == 0 {
			add("the finale needs a book, the question that opens it, and steps")
		}
		for _, s := range fin.Steps {
			if !labOK(s.Lab) {
				add("finale step %s: lab %q is in no pack", s.ID, s.Lab)
			}
			if s.Actor != "" && !actorHas(st.Actor, s.Actor) {
				add("finale step %s: actor sequence %q is not in actor.yaml", s.ID, s.Actor)
			}
			tone("finale step "+s.ID, s.Title+s.Narration+s.Task)
		}
		tone("finale", fin.Intro+fin.Won+fin.Lost+fin.Epilogue)
	}
	if a := st.Actor; a != nil {
		if a.User == "" || a.Kubeconfig == "" {
			add("actor.yaml needs a user and a kubeconfig path")
		}
		for _, sq := range a.Sequences {
			if len(sq.Steps) == 0 {
				add("actor sequence %s has no steps", sq.ID)
			}
			checkWhen(&out, "actor sequence "+sq.ID, sq.When, books, findings, questions)
			tone("actor sequence "+sq.ID, sq.Allowed+sq.Denied)
		}
	}
	for id, l := range st.Labs {
		// A story lab uses a skill from a skill pack: <pack>/<skill>.
		pack, skill, _ := strings.Cut(l.Skill, "/")
		var sk *SkillFile
		for _, p := range set.Packs {
			if p.File.ID == pack {
				for _, x := range p.Skills {
					if x.ID == skill {
						sk = x
					}
				}
			}
		}
		if sk == nil {
			add("lab %s: skill %q is in no pack (write <pack>/<skill>)", id, l.Skill)
			continue
		}
		var labBad []string
		checkLab(&Pack{File: PackFile{ID: "story"}}, id, l, map[string]*SkillFile{l.Skill: sk}, func(f string, a ...any) {
			labBad = append(labBad, fmt.Sprintf(f, a...))
		})
		out = append(out, labBad...)
		if _, clash := set.Lab(id); clash {
			add("lab %s is also in a skill pack", id)
		}
	}
	return out
}

func actorHas(a *ActorFile, id string) bool {
	if a == nil {
		return false
	}
	for _, s := range a.Sequences {
		if s.ID == id {
			return true
		}
	}
	return false
}

func checkWhen(out *[]string, where string, w WhenFile, books map[string]*BookFile, findings map[string]bool, questions map[string]*QuestionFile) {
	n := 0
	for _, set := range []bool{w.Day > 0, w.Finding != "", w.Question != "", w.BookStart != "", w.BookDone != "", w.Finale != ""} {
		if set {
			n++
		}
	}
	if n != 1 {
		*out = append(*out, where+": when names exactly one of day, finding, question, book_start, book_done, finale")
	}
	if w.Finding != "" && !findings[w.Finding] {
		*out = append(*out, fmt.Sprintf("%s: finding %q is written by no site", where, w.Finding))
	}
	if w.Question != "" && questions[w.Question] == nil {
		*out = append(*out, fmt.Sprintf("%s: question %q is not in the story", where, w.Question))
	}
	for _, b := range []string{w.BookStart, w.BookDone} {
		if b != "" && books[b] == nil {
			*out = append(*out, fmt.Sprintf("%s: book %q is not in the story", where, b))
		}
	}
}

// ---------------------------------------------------------------- running a story

// storyEnv is the preamble every story script runs with: the admin kubeconfig, the world
// folder and the nodes' real names.
func storyEnv(c Cluster) string {
	var b strings.Builder
	b.WriteString("export KUBECONFIG=" + Kubeconfig + "\n")
	fmt.Fprintf(&b, "export WORLD=%s CP=%s\n", WorldDir, sq(c.ControlPlane))
	for i, w := range c.Workers {
		fmt.Fprintf(&b, "export W%d=%s\n", i+1, sq(w))
	}
	return b.String()
}

// WorldScript plants (op setup) or checks (op verify) the stages up to and including stage.
// Setup unpacks the world's files first; verify prints one PROBLEM line per thing missing.
func (st *Story) WorldScript(stage, op string, c Cluster) (string, error) {
	var b strings.Builder
	if op == "setup" {
		b.WriteString("set -e\n")
	}
	b.WriteString(storyEnv(c))
	if op == "setup" && st.files != "" {
		fmt.Fprintf(&b, "mkdir -p %s\necho %s | base64 -d | tar xzf - -C %s\n", WorldDir, st.files, WorldDir)
	}
	found := false
	for _, ws := range st.World.Stages {
		body := ws.Verify
		if op == "setup" {
			body = ws.Setup
		}
		fmt.Fprintf(&b, "# ---- stage %s\n%s\n", ws.ID, body)
		if ws.ID == stage {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("the world has no stage %q", stage)
	}
	return b.String(), nil
}

// EvidenceScript reads one piece of evidence; inst fills in a site lab's placeholders.
func EvidenceScript(ev EvidenceFile, inst Instance, c Cluster) string {
	run, err := inst.Render(ev.Run)
	if err != nil {
		run = ev.Run
	}
	return storyEnv(c) + run + "\n"
}

// ActorScript runs an actor sequence: each step is kubectl with the actor's kubeconfig, and
// prints one line per step, "STEP <n> <exit code>", after its output.
func (st *Story) ActorScript(seq string, c Cluster) (string, *ActorSequence, error) {
	a := st.Actor
	if a == nil {
		return "", nil, fmt.Errorf("the story has no actor")
	}
	for i := range a.Sequences {
		sq := &a.Sequences[i]
		if sq.ID != seq {
			continue
		}
		var b strings.Builder
		b.WriteString(storyEnv(c))
		for n, s := range sq.Steps {
			fmt.Fprintf(&b, "( KUBECONFIG=%s; export KUBECONFIG; %s ) >/tmp/cc-actor.out 2>&1; rc=$?\nhead -c 600 /tmp/cc-actor.out\necho; echo \"STEP %d $rc\"\n", a.Kubeconfig, s.Run, n)
		}
		return b.String(), sq, nil
	}
	return "", nil, fmt.Errorf("no actor sequence %q", seq)
}

// CleanupScript is the finale's cleanup.
func (st *Story) CleanupScript(c Cluster) string {
	if st.Finale == nil || strings.TrimSpace(st.Finale.Cleanup) == "" {
		return ""
	}
	return storyEnv(c) + st.Finale.Cleanup + "\n"
}

// SiteLab resolves what a site or finale step runs: its lab, pinned variables and task.
func (s *Set) SiteLab(story, site string) (*LabFile, map[string]string, string, string, error) {
	st, ok := s.Story(story)
	if !ok {
		return nil, nil, "", "", fmt.Errorf("no story %q", story)
	}
	var labID, title, task string
	var vars map[string]string
	if si, ok := st.Site(site); ok {
		labID, title, task, vars = si.Lab, si.Title, si.Task, si.Vars
	} else if step, ok := st.Step(site); ok {
		labID, title, task, vars = step.Lab, step.Title, step.Task, step.Vars
	} else {
		return nil, nil, "", "", fmt.Errorf("story %s has no site %q", story, site)
	}
	l, ok := s.Lab(labID)
	if !ok {
		return nil, nil, "", "", fmt.Errorf("no lab %s", labID)
	}
	_ = title
	return l, vars, task, title, nil
}

// SiteEvidence lists a site's (or finale step's) evidence.
func (st *Story) SiteEvidence(site string) []EvidenceFile {
	if si, ok := st.Site(site); ok {
		return si.Evidence
	}
	if step, ok := st.Step(site); ok {
		return step.Evidence
	}
	return nil
}

// Pin sets a drawn instance's pinned variables; a pinned value may use placeholders.
func (inst *Instance) Pin(vars map[string]string) error {
	for k, v := range vars {
		out, err := inst.Render(v)
		if err != nil {
			return err
		}
		inst.Vars[k] = out
	}
	return nil
}

// ---------------------------------------------------------------- the app's view

// PublicStory is a story as the app sees it: no scripts.
type PublicStory struct {
	StoryFile
	Mail   []MailFile        `json:"mail"`
	Storms []StormFile       `json:"storms"`
	Finale *FinaleFile       `json:"finale,omitempty"`
	Actor  *ActorFile        `json:"actor,omitempty"`
	Stages []WorldStage      `json:"stages"`
	Recaps map[string]string `json:"recaps"`
	Labs   []any             `json:"labs"`
}

func publicStory(st *Story) PublicStory {
	ps := PublicStory{StoryFile: st.File, Mail: st.Mail, Storms: st.Storms, Finale: st.Finale, Actor: st.Actor,
		Stages: st.World.Stages, Recaps: st.Recaps, Labs: []any{}}
	if ps.Mail == nil {
		ps.Mail = []MailFile{}
	}
	if ps.Storms == nil {
		ps.Storms = []StormFile{}
	}
	ids := make([]string, 0, len(st.Labs))
	for id := range st.Labs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		l := st.Labs[id]
		ps.Labs = append(ps.Labs, map[string]any{"id": id, "skill": l.Skill, "title": l.Title, "scope": l.Scope, "targetTime": l.TargetTime})
	}
	return ps
}
