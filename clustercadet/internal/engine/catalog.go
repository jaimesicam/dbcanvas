package engine

import "encoding/json"

// Catalog is every content pack DBCanvas loaded, without the scripts it runs on the cluster.
type Catalog struct {
	Engine  int     `json:"engine"`
	Packs   []Pack  `json:"packs"`
	Tracks  []Track `json:"tracks"`
	Stories []Story `json:"stories,omitempty"`
}

// Pack is one content pack.
type Pack struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Version string   `json:"version"`
	Modules []Module `json:"modules"`
	Skills  []Skill  `json:"skills"`
	Labs    []Lab    `json:"labs"`
	// Glossary is the pack's terms, underlined in lessons.
	Glossary []GlossaryEntry `json:"glossary,omitempty"`
}

// GlossaryEntry is one term and its definition.
type GlossaryEntry struct {
	Term   string `json:"term"`
	Text   string `json:"text"`
	Source string `json:"source"`
}

// Track is a skill map: areas, and the modules in them in order.
type Track struct {
	ID      string        `json:"id"`
	Pack    string        `json:"pack"`
	Title   string        `json:"title"`
	Story   string        `json:"story,omitempty"`
	Areas   []Area        `json:"areas"`
	Modules []TrackModule `json:"modules"`
	// PassMark is the mock exam's pass mark in percent; 0 means ExamPassMark.
	PassMark int `json:"passMark,omitempty"`
	// Rush shapes the track's full rush; nil keeps the default one.
	Rush *Rush `json:"rush,omitempty"`
}

// Rush is a track's full Friday rush: a number of tickets from TicketsMin to TicketsMax on a
// clock of Minutes, spread over kubeconfig Contexts, with at least MinNodeTickets node-level
// tickets, and FixedVariants variants that draw the same tickets each time.
type Rush struct {
	TicketsMin     int      `json:"ticketsMin"`
	TicketsMax     int      `json:"ticketsMax"`
	Minutes        int      `json:"minutes"`
	Contexts       []string `json:"contexts,omitempty"`
	MinNodeTickets int      `json:"minNodeTickets,omitempty"`
	FixedVariants  int      `json:"fixedVariants,omitempty"`
}

// Area groups modules; Share is its part of the practice time, in percent.
type Area struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Share int    `json:"share"`
}

// TrackModule places a module (by global ID) on a track, with requirements the track adds.
type TrackModule struct {
	Module   string   `json:"module"`
	Requires []string `json:"requires,omitempty"`
	Area     string   `json:"area,omitempty"` // overrides the module's own area on this track
}

// Module is a group of skills; IDs are global (<pack>/<code>).
type Module struct {
	ID       string   `json:"id"`
	Code     string   `json:"code"`
	Title    string   `json:"title"`
	Area     string   `json:"area"`
	Requires []string `json:"requires,omitempty"`
	Skills   []string `json:"skills"`
	Docs     []Link   `json:"docs,omitempty"`
}

// Link is a documentation link.
type Link struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Levels in order.
var Levels = []string{"basic", "intermediate", "advanced"}

// Skill is one skill at up to three levels; ID is global (<pack>/<id>).
type Skill struct {
	ID          string            `json:"id"`
	Pack        string            `json:"pack"`
	Module      string            `json:"module"`
	Title       string            `json:"title"`
	Needs       Needs             `json:"needs"`
	DocsVersion string            `json:"docsVersion,omitempty"`
	Levels      map[string]*Level `json:"levels"`
	Gotchas     []Gotcha          `json:"gotchas,omitempty"`
	Gate        GateRule          `json:"gate"`
}

// Needs is what a skill needs from the stack.
type Needs struct {
	Kubeadm  bool     `json:"kubeadm,omitempty"`
	MinNodes int      `json:"minNodes,omitempty"`
	Addons   []string `json:"addons,omitempty"`
	// Capabilities the linked cluster must have (Cluster.Capabilities).
	Capabilities []string `json:"capabilities,omitempty"`
}

// GateRule sets how strict a skill's gate is.
type GateRule struct {
	RecallMin     float64 `json:"recallMin"`
	LabTimeFactor float64 `json:"labTimeFactor"`
}

// Gotcha is a trap worth knowing, shown from its level up.
type Gotcha struct {
	Level  string `json:"level"`
	Text   string `json:"text"`
	Source string `json:"source"`
}

// Level is one level of a skill.
type Level struct {
	Title         string         `json:"title"`
	Story         string         `json:"story,omitempty"`
	Card          []Block        `json:"card"`
	ConceptChecks []ConceptCheck `json:"conceptChecks,omitempty"`
	Imperative    []string       `json:"imperative,omitempty"`
	YAML          string         `json:"yaml,omitempty"`
	HandEdits     string         `json:"handEdits,omitempty"`
	KnowByHeart   []Card         `json:"knowByHeart,omitempty"`
	LookItUp      []string       `json:"lookItUp,omitempty"`
	Hook          string         `json:"hook,omitempty"`
	Labs          LevelLabs      `json:"labs"`
	ReadMore      []Link         `json:"readMore,omitempty"`
	// Lesson, when there is one, replaces the card: sections, each with something to do.
	Lesson  []Section `json:"lesson,omitempty"`
	Minutes int       `json:"minutes,omitempty"`
}

// Section is one section of a lesson. The page draws its blocks; the engine reads only the
// exercises they name.
type Section struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Minutes int               `json:"minutes,omitempty"`
	Blocks  []json.RawMessage `json:"blocks"`
}

// exercises lists the exercise labs a level's lesson names, in order.
func (l *Level) exercises() []string {
	var out []string
	for _, s := range l.Lesson {
		for _, raw := range s.Blocks {
			var b struct {
				Kind string `json:"kind"`
				Lab  string `json:"lab"`
			}
			if json.Unmarshal(raw, &b) == nil && b.Kind == "exercise" && b.Lab != "" {
				out = append(out, b.Lab)
			}
		}
	}
	return out
}

// sectionIDs lists a level's lesson sections.
func (l *Level) sectionIDs() []string {
	var out []string
	for _, s := range l.Lesson {
		out = append(out, s.ID)
	}
	return out
}

// LevelLabs names a level's guided lab and its gate labs.
type LevelLabs struct {
	Guided string   `json:"guided,omitempty"`
	Gate   []string `json:"gate,omitempty"`
}

// Block is one block of a concept card. Kind says which fields it uses.
type Block struct {
	Kind    string   `json:"kind"` // text | picture | scene | sandbox | try_it | yaml | before_after
	Text    string   `json:"text,omitempty"`
	Caption string   `json:"caption,omitempty"`
	SVG     string   `json:"svg,omitempty"`
	Before  string   `json:"before,omitempty"`
	After   string   `json:"after,omitempty"`
	Scene   *Scene   `json:"scene,omitempty"`
	Sandbox *Sandbox `json:"sandbox,omitempty"`
	Source  string   `json:"source"`
}

// Sandbox is a diagram with switches; the first outcome whose When matches is drawn.
type Sandbox struct {
	Width    int         `json:"width"`
	Height   int         `json:"height"`
	Boxes    []SceneBox  `json:"boxes"`
	Arrows   []SceneLine `json:"arrows,omitempty"`
	Switches []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		On    bool   `json:"on,omitempty"`
	} `json:"switches"`
	Outcomes []struct {
		When      map[string]bool `json:"when"`
		Show      []string        `json:"show,omitempty"`
		Hide      []string        `json:"hide,omitempty"`
		Highlight []string        `json:"highlight,omitempty"`
		Text      string          `json:"text"`
	} `json:"outcomes"`
}

// Scene is an animated diagram: boxes, arrows, and steps that change them.
type Scene struct {
	Width  int         `json:"width"`
	Height int         `json:"height"`
	Boxes  []SceneBox  `json:"boxes"`
	Arrows []SceneLine `json:"arrows,omitempty"`
	Steps  []SceneStep `json:"steps"`
}

// SceneBox is a box in a scene.
type SceneBox struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Sub    string `json:"sub,omitempty"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	W      int    `json:"w"`
	H      int    `json:"h"`
	Tone   string `json:"tone,omitempty"` // plain | control | node | pod | data
	Hidden bool   `json:"hidden,omitempty"`
}

// SceneLine is an arrow between two boxes.
type SceneLine struct {
	ID     string `json:"id"`
	From   string `json:"from"`
	To     string `json:"to"`
	Label  string `json:"label,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
}

// SceneStep is one step: its caption, what appears, disappears or lights up, a token that
// travels along an arrow, and an optional question to answer before the step plays.
type SceneStep struct {
	Caption   string   `json:"caption"`
	Show      []string `json:"show,omitempty"`
	Hide      []string `json:"hide,omitempty"`
	Highlight []string `json:"highlight,omitempty"`
	Travel    string   `json:"travel,omitempty"` // an arrow ID
	Predict   *Predict `json:"predict,omitempty"`
}

// Predict is a question asked before a step plays.
type Predict struct {
	Q       string   `json:"q"`
	Options []string `json:"options"`
	Answer  int      `json:"answer"`
}

// ConceptCheck is a scenario question with one right option.
type ConceptCheck struct {
	Q       string   `json:"q"`
	Options []string `json:"options"`
	Answer  int      `json:"answer"`
	Why     string   `json:"why"`
}

// Card is a know-by-heart item, answered by typing.
type Card struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"` // command | flag | path | field | cloze
	Prompt string   `json:"prompt"`
	Answer string   `json:"answer"`
	Accept []string `json:"accept,omitempty"`
	Source string   `json:"source"`
}

// Lab is what the app knows of a lab before it is set up.
type Lab struct {
	ID         string `json:"id"`
	Skill      string `json:"skill"`
	Title      string `json:"title"`
	Scope      string `json:"scope"`
	TargetTime int    `json:"targetTime"`
	// Kind is "" for a lab, "exercise" for one inside a lesson, "drill" for a drill.
	Kind string `json:"kind,omitempty"`
	Area string `json:"area,omitempty"`
	// Docs are the pages that solve it, for a rush's debrief of a ticket never set up.
	Docs []Link `json:"docs,omitempty"`
}

// AreaNone is the area of a module that counts in no area of the track: it gets no
// Friday-rush tickets and no share of practice.
const AreaNone = "none"

// index is the catalog looked up by ID.
type index struct {
	cat     *Catalog
	modules map[string]*Module
	skills  map[string]*Skill
	labs    map[string]*Lab
	cards   map[string]cardRef
	area    map[string]string // module ID → area ID within the track
	track   *Track
}

type cardRef struct {
	skill, level string
	card         *Card
}

func newIndex(c *Catalog, trackID string) *index {
	ix := &index{cat: c, modules: map[string]*Module{}, skills: map[string]*Skill{}, labs: map[string]*Lab{},
		cards: map[string]cardRef{}, area: map[string]string{}}
	if c == nil {
		return ix
	}
	for pi := range c.Packs {
		p := &c.Packs[pi]
		for i := range p.Modules {
			ix.modules[p.Modules[i].ID] = &p.Modules[i]
		}
		for i := range p.Skills {
			s := &p.Skills[i]
			ix.skills[s.ID] = s
			for lv, l := range s.Levels {
				for ci := range l.KnowByHeart {
					cd := &l.KnowByHeart[ci]
					ix.cards[cd.ID] = cardRef{skill: s.ID, level: lv, card: cd}
				}
			}
		}
		for i := range p.Labs {
			ix.labs[p.Labs[i].ID] = &p.Labs[i]
		}
	}
	for si := range c.Stories {
		for i := range c.Stories[si].Labs {
			l := &c.Stories[si].Labs[i]
			if ix.labs[l.ID] == nil {
				ix.labs[l.ID] = l
			}
		}
	}
	for i := range c.Tracks {
		if c.Tracks[i].ID == trackID || ix.track == nil {
			ix.track = &c.Tracks[i]
		}
	}
	if ix.track != nil {
		for _, tm := range ix.track.Modules {
			if m := ix.modules[tm.Module]; m != nil {
				ix.area[m.ID] = m.Area
				if tm.Area != "" {
					ix.area[m.ID] = tm.Area
				}
			}
		}
	}
	return ix
}

// requires is a module's requirements on the current track. Tracks are independent courses:
// a requirement on a module the track does not list (another course's module) is dropped, so
// nothing on a track waits for progress made on a different one.
func (ix *index) requires(moduleID string) []string {
	m := ix.modules[moduleID]
	if m == nil {
		return nil
	}
	all := append([]string(nil), m.Requires...)
	if ix.track == nil {
		return all
	}
	on := map[string]bool{}
	for _, tm := range ix.track.Modules {
		on[tm.Module] = true
		if tm.Module == moduleID {
			all = append(all, tm.Requires...)
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range all {
		if on[r] && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}
