// Package clustercadet is DBCanvas's side of Cluster Cadet: it loads the content packs,
// draws and renders labs into the scripts DBCanvas runs on a cluster's nodes, and keeps
// the learner's progress in the data folder. The Cluster Cadet app gets the packs without
// their scripts, and never runs anything itself.
package clustercadet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// EngineVersion is the newest pack format this DBCanvas understands. A pack that needs a
// newer one is refused, so a new primitive is an engine release.
const EngineVersion = 1

// Levels in order, and the most words of card text each may have.
var Levels = []string{"basic", "intermediate", "advanced"}

var levelWords = map[string]int{"basic": 60, "intermediate": 120, "advanced": 200}

// ---------------------------------------------------------------- source files

// PackFile is pack.yaml.
type PackFile struct {
	ID       string       `yaml:"id" json:"id"`
	Title    string       `yaml:"title" json:"title"`
	Version  string       `yaml:"version" json:"version"`
	Engine   int          `yaml:"engine" json:"engine"`
	Requires []string     `yaml:"requires" json:"requires"`
	Modules  []ModuleFile `yaml:"modules" json:"modules"`
	Track    *TrackFile   `yaml:"track" json:"track"`
	// Curriculum maps modules to an outside curriculum, for coverage reports only; never shown.
	Curriculum map[string][]string `yaml:"curriculum" json:"curriculum"`
	// Glossary is the pack's terms, underlined in lessons with their definition on hover.
	Glossary []GlossaryEntry `yaml:"glossary" json:"glossary"`
}

// GlossaryEntry is one term and its one-sentence definition.
type GlossaryEntry struct {
	Term   string `yaml:"term" json:"term"`
	Text   string `yaml:"text" json:"text"`
	Source string `yaml:"source" json:"source"`
}

// ModuleFile is one module in pack.yaml.
type ModuleFile struct {
	Code     string   `yaml:"code" json:"code"`
	Title    string   `yaml:"title" json:"title"`
	Area     string   `yaml:"area" json:"area"`
	Requires []string `yaml:"requires" json:"requires"`
	Skills   []string `yaml:"skills" json:"skills"`
	Docs     []Link   `yaml:"docs" json:"docs"`
}

// TrackFile is the skill map a pack defines.
type TrackFile struct {
	ID    string `yaml:"id" json:"id"`
	Title string `yaml:"title" json:"title"`
	// Order sorts the tracks: the lowest is the one a new learner starts on.
	Order int    `yaml:"order" json:"order"`
	Story string `yaml:"story" json:"story"`
	Areas []Area `yaml:"areas" json:"areas"`
	// PassMark is the score, in percent, that passes a mock exam on this track (66 when unset).
	PassMark int `yaml:"pass_mark" json:"pass_mark"`
	// Rush shapes the track's full Friday rush; without it a full rush is the default one.
	Rush    *RushFile `yaml:"rush" json:"rush,omitempty"`
	Modules []struct {
		Module   string   `yaml:"module" json:"module"`
		Requires []string `yaml:"requires" json:"requires"`
		// Area places a module from another pack in one of this track's areas.
		Area string `yaml:"area" json:"area"`
	} `yaml:"modules" json:"modules"`
}

// RushFile shapes a track's full Friday rush: how many tickets (drawn from Tickets[0] to
// Tickets[1]), a fixed clock in minutes, the kubeconfig contexts the tickets are spread over (one
// per ticket, created by DBCanvas as the ticket is set up), how many node-level tickets at least,
// and how many fixed variants (the same tickets each time) besides the random one.
type RushFile struct {
	Tickets        []int    `yaml:"tickets" json:"tickets"`
	Minutes        int      `yaml:"minutes" json:"minutes"`
	Contexts       []string `yaml:"contexts" json:"contexts,omitempty"`
	MinNodeTickets int      `yaml:"min_node_tickets" json:"min_node_tickets,omitempty"`
	FixedVariants  int      `yaml:"fixed_variants" json:"fixed_variants,omitempty"`
}

// Area groups modules on a track.
type Area struct {
	ID    string `yaml:"id" json:"id"`
	Title string `yaml:"title" json:"title"`
	Share int    `yaml:"share" json:"share"`
}

// Link is a documentation link.
type Link struct {
	Title string `yaml:"title" json:"title"`
	URL   string `yaml:"url" json:"url"`
}

// SkillFile is skills/<id>.yaml.
type SkillFile struct {
	ID          string                `yaml:"id" json:"id"`
	Module      string                `yaml:"module" json:"module"`
	Title       string                `yaml:"title" json:"title"`
	Needs       Needs                 `yaml:"needs" json:"needs"`
	DocsVersion string                `yaml:"docs_version" json:"docs_version"`
	Gate        GateRule              `yaml:"gate" json:"gate"`
	Levels      map[string]*LevelFile `yaml:"levels" json:"levels"`
	Gotchas     []Gotcha              `yaml:"gotchas" json:"gotchas"`
}

// Needs is what a skill needs from the stack.
type Needs struct {
	Kubeadm  bool     `yaml:"kubeadm" json:"kubeadm,omitempty"`
	MinNodes int      `yaml:"min_nodes" json:"min_nodes,omitempty"`
	Addons   []string `yaml:"addons" json:"addons,omitempty"`
	// Capabilities are features of the nodes' kernel or runtime, or of the cluster's network,
	// that the skill's labs need (see Capabilities). A skill whose capability the linked
	// cluster lacks says so on the skill map; it is never offered with a stand-in.
	Capabilities []string `yaml:"capabilities" json:"capabilities,omitempty"`
}

// Capabilities a skill can need, as DBCanvas probes them when it links a cluster.
var Capabilities = map[string]string{
	"kernel.apparmor":  "AppArmor in the nodes' kernel",
	"kernel.btf":       "eBPF with BTF in the nodes' kernel",
	"kernel.wireguard": "WireGuard in the nodes' kernel",
	"runtime.runsc":    "nodes that can run gVisor (runsc)",
	"runtime.vm":       "nodes that are virtual machines, each with its own kernel",
	"cni.calico":       "the Calico pod network",
	"cni.cilium":       "the Cilium pod network",
}

// GateRule sets how strict a gate is.
type GateRule struct {
	RecallMin     float64 `yaml:"recall_min" json:"recall_min"`
	LabTimeFactor float64 `yaml:"lab_time_factor" json:"lab_time_factor"`
}

// Gotcha is a trap worth knowing.
type Gotcha struct {
	Level  string `yaml:"level" json:"level"`
	Text   string `yaml:"text" json:"text"`
	Source string `yaml:"source" json:"source"`
}

// LevelFile is one level of a skill.
type LevelFile struct {
	Title         string         `yaml:"title" json:"title"`
	Story         string         `yaml:"story" json:"story"`
	Card          []BlockFile    `yaml:"card" json:"card"`
	ConceptChecks []ConceptCheck `yaml:"concept_checks" json:"concept_checks"`
	Imperative    []string       `yaml:"imperative" json:"imperative"`
	YAML          string         `yaml:"yaml" json:"yaml"`
	HandEdits     string         `yaml:"hand_edits" json:"hand_edits"`
	KnowByHeart   []CardFile     `yaml:"know_by_heart" json:"know_by_heart"`
	LookItUp      []string       `yaml:"look_it_up" json:"look_it_up"`
	Hook          string         `yaml:"hook" json:"hook"`
	Labs          struct {
		Guided string   `yaml:"guided" json:"guided"`
		Gate   []string `yaml:"gate" json:"gate"`
	} `yaml:"labs" json:"labs"`
	ReadMore []Link `yaml:"read_more" json:"read_more"`
	// Lesson replaces the card with sections, each with something to do (see LessonBlock).
	// Minutes is the level's estimated time to read and do it.
	Lesson  []SectionFile `yaml:"lesson" json:"lesson"`
	Minutes int           `yaml:"minutes" json:"minutes"`
}

// SectionFile is one section of a lesson: one idea, with an activity.
type SectionFile struct {
	ID      string        `yaml:"id" json:"id"`
	Title   string        `yaml:"title" json:"title"`
	Minutes int           `yaml:"minutes" json:"minutes"`
	Blocks  []LessonBlock `yaml:"blocks" json:"blocks"`
}

// LessonBlock is one block of a lesson section; Kind says which fields it uses.
//
//	text            text
//	callout         style (why | trap | fast | deeper), text
//	table           columns, rows, caption
//	terminal_step   commands, safe (read-only: may be run with one click), expect, notice
//	exercise        lab (a lab of kind exercise in this pack)
//	predict         q, options, answer
//	quiz            questions (as concept checks)
//	annotated_yaml  text (the YAML), notes (line number → note), cover (lines to blank)
//	file_edit       path, text (what and why), before, after, commands (back up, watch)
//	docs_hunt       items (q, accept: URLs, path: the menu path)
//	scene, sandbox, picture, before_after, yaml   as on a card
type LessonBlock struct {
	Kind      string         `yaml:"kind" json:"kind"`
	Text      string         `yaml:"text" json:"text,omitempty"`
	Caption   string         `yaml:"caption" json:"caption,omitempty"`
	Source    string         `yaml:"source" json:"source,omitempty"`
	Style     string         `yaml:"style" json:"style,omitempty"`
	Commands  []string       `yaml:"commands" json:"commands,omitempty"`
	Safe      bool           `yaml:"safe" json:"safe,omitempty"`
	Expect    string         `yaml:"expect" json:"expect,omitempty"`
	Notice    string         `yaml:"notice" json:"notice,omitempty"`
	Lab       string         `yaml:"lab" json:"lab,omitempty"`
	Q         string         `yaml:"q" json:"q,omitempty"`
	Options   []string       `yaml:"options" json:"options,omitempty"`
	Answer    int            `yaml:"answer" json:"answer"`
	Why       string         `yaml:"why" json:"why,omitempty"`
	Questions []ConceptCheck `yaml:"questions" json:"questions,omitempty"`
	Columns   []string       `yaml:"columns" json:"columns,omitempty"`
	Rows      [][]string     `yaml:"rows" json:"rows,omitempty"`
	Notes     map[int]string `yaml:"notes" json:"notes,omitempty"`
	Cover     []int          `yaml:"cover" json:"cover,omitempty"`
	Path      string         `yaml:"path" json:"path,omitempty"`
	Before    string         `yaml:"before" json:"before,omitempty"`
	After     string         `yaml:"after" json:"after,omitempty"`
	Items     []DocsHunt     `yaml:"items" json:"items,omitempty"`
	Scene     *Scene         `yaml:"scene" json:"scene,omitempty"`
	Sandbox   *Sandbox       `yaml:"sandbox" json:"sandbox,omitempty"`
	Picture   string         `yaml:"picture" json:"picture,omitempty"`
	SVG       string         `yaml:"-" json:"svg,omitempty"`
}

// DocsHunt is one "find it in the docs" item: the learner pastes the page's address.
type DocsHunt struct {
	Q      string   `yaml:"q" json:"q"`
	Accept []string `yaml:"accept" json:"accept"`
	Path   string   `yaml:"path" json:"path"`
}

// BlockFile is one block of a concept card: exactly one of text, picture, scene, try_it,
// yaml or before (with after).
type BlockFile struct {
	Text    string   `yaml:"text" json:"text"`
	Picture string   `yaml:"picture" json:"picture"` // an SVG file in the pack
	Scene   *Scene   `yaml:"scene" json:"scene"`
	Sandbox *Sandbox `yaml:"sandbox" json:"sandbox"`
	TryIt   string   `yaml:"try_it" json:"try_it"`
	YAML    string   `yaml:"yaml" json:"yaml"`
	Before  string   `yaml:"before" json:"before"`
	After   string   `yaml:"after" json:"after"`
	Caption string   `yaml:"caption" json:"caption"`
	Source  string   `yaml:"source" json:"source"`
}

// SceneBox is a box in a scene or a sandbox.
type SceneBox struct {
	ID     string `yaml:"id" json:"id"`
	Label  string `yaml:"label" json:"label"`
	Sub    string `yaml:"sub" json:"sub,omitempty"`
	X      int    `yaml:"x" json:"x"`
	Y      int    `yaml:"y" json:"y"`
	W      int    `yaml:"w" json:"w"`
	H      int    `yaml:"h" json:"h"`
	Tone   string `yaml:"tone" json:"tone,omitempty"`
	Hidden bool   `yaml:"hidden" json:"hidden,omitempty"`
}

// SceneArrow is an arrow between two boxes.
type SceneArrow struct {
	ID     string `yaml:"id" json:"id"`
	From   string `yaml:"from" json:"from"`
	To     string `yaml:"to" json:"to"`
	Label  string `yaml:"label" json:"label,omitempty"`
	Hidden bool   `yaml:"hidden" json:"hidden,omitempty"`
}

// Scene is an animated diagram.
type Scene struct {
	Width  int          `yaml:"width" json:"width"`
	Height int          `yaml:"height" json:"height"`
	Boxes  []SceneBox   `yaml:"boxes" json:"boxes"`
	Arrows []SceneArrow `yaml:"arrows" json:"arrows,omitempty"`
	Steps  []struct {
		Caption   string   `yaml:"caption" json:"caption"`
		Show      []string `yaml:"show" json:"show,omitempty"`
		Hide      []string `yaml:"hide" json:"hide,omitempty"`
		Highlight []string `yaml:"highlight" json:"highlight,omitempty"`
		Travel    string   `yaml:"travel" json:"travel,omitempty"`
		Predict   *struct {
			Q       string   `yaml:"q" json:"q"`
			Options []string `yaml:"options" json:"options"`
			Answer  int      `yaml:"answer" json:"answer"`
		} `yaml:"predict" json:"predict,omitempty"`
	} `yaml:"steps" json:"steps"`
}

// Sandbox is a diagram with switches: each combination of switches picks an outcome that
// shows, hides and highlights parts of the diagram and explains the result in one line.
type Sandbox struct {
	Width    int          `yaml:"width" json:"width"`
	Height   int          `yaml:"height" json:"height"`
	Boxes    []SceneBox   `yaml:"boxes" json:"boxes"`
	Arrows   []SceneArrow `yaml:"arrows" json:"arrows,omitempty"`
	Switches []struct {
		ID    string `yaml:"id" json:"id"`
		Label string `yaml:"label" json:"label"`
		On    bool   `yaml:"on" json:"on,omitempty"`
	} `yaml:"switches" json:"switches"`
	// Outcomes are tried in order; the first whose when matches the switches is shown. A
	// switch a when leaves out matches either way.
	Outcomes []struct {
		When      map[string]bool `yaml:"when" json:"when"`
		Show      []string        `yaml:"show" json:"show,omitempty"`
		Hide      []string        `yaml:"hide" json:"hide,omitempty"`
		Highlight []string        `yaml:"highlight" json:"highlight,omitempty"`
		Text      string          `yaml:"text" json:"text"`
	} `yaml:"outcomes" json:"outcomes"`
}

// ConceptCheck is a scenario question.
type ConceptCheck struct {
	Q       string   `yaml:"q" json:"q"`
	Options []string `yaml:"options" json:"options"`
	Answer  int      `yaml:"answer" json:"answer"`
	Why     string   `yaml:"why" json:"why"`
}

// CardFile is a know-by-heart item.
type CardFile struct {
	ID     string   `yaml:"id" json:"id"`
	Kind   string   `yaml:"kind" json:"kind"`
	Prompt string   `yaml:"prompt" json:"prompt"`
	Answer string   `yaml:"answer" json:"answer"`
	Accept []string `yaml:"accept" json:"accept,omitempty"`
	Source string   `yaml:"source" json:"source"`
}

// LabFile is labs/<id>.yaml.
type LabFile struct {
	ID    string `yaml:"id" json:"id"`
	Skill string `yaml:"skill" json:"skill"`
	// Kind is "" for a lab (guided, gate, review), "exercise" for one done inside a lesson,
	// in a cc-learn-* namespace, or "drill" for a short timed task on the Drills page.
	Kind string `yaml:"kind" json:"kind,omitempty"`
	// Area is a drill's area on the track.
	Area       string              `yaml:"area" json:"area,omitempty"`
	Title      string              `yaml:"title" json:"title"`
	Scope      string              `yaml:"scope" json:"scope"`
	TargetTime int                 `yaml:"target_time" json:"target_time"`
	Variables  map[string][]string `yaml:"variables" json:"variables"`
	Namespaces []string            `yaml:"namespaces" json:"namespaces"`
	Setup      string              `yaml:"setup" json:"setup"`
	Task       string              `yaml:"task" json:"task"`
	Hints      []string            `yaml:"hints" json:"hints"`
	Checks     []Check             `yaml:"checks" json:"checks"`
	Solution   struct {
		Imperative []string `yaml:"imperative" json:"imperative"`
		YAML       string   `yaml:"yaml" json:"yaml"`
		Tip        string   `yaml:"tip" json:"tip"`
	} `yaml:"solution" json:"solution"`
	Docs []Link `yaml:"docs" json:"docs"`
	// Steps split a guided lab's task into the sub-steps its checks test. Each step names
	// its checks by their 1-based number in checks:, as the lab page numbers them; a check
	// belongs to at most one step, and checks in no step are shown after the steps.
	Steps []LabStep `yaml:"steps" json:"steps,omitempty"`
	// Expect names what Kubernetes States should see happen while the lab is done:
	// "drain {{node}}", "update web". A step may name its own.
	Expect string `yaml:"expect" json:"expect,omitempty"`
	Reset  string `yaml:"reset" json:"reset"`
	// Solve is the reference solution as a script, run by the self-test (never shown).
	Solve string `yaml:"solve" json:"solve"`
}

// AreaNone is the area of a module that counts in no area of the track: no Friday-rush
// tickets, no share of practice (G0 Working kit, which every module requires). The skill map
// shows it in a lane of its own, before the track's areas.
const AreaNone = "none"

// LabStep is one sub-step of a lab: a title and the checks (1-based) that test it.
type LabStep struct {
	Title  string `yaml:"title" json:"title"`
	Checks []int  `yaml:"checks" json:"checks"`
	Expect string `yaml:"expect" json:"expect,omitempty"`
}

// expectRe is an operation as Kubernetes States knows it, and the object it happens to.
var expectRe = regexp.MustCompile(`^(drain|update|scale|backup|restore|failover|restarts|resize|certificate)( \S+)?$`)

// AddonFile is addons/<name>.yaml: something a skill needs on the cluster, installed by
// DBCanvas the first time a lab of that skill starts.
type AddonFile struct {
	Name  string `yaml:"name" json:"name"`
	Title string `yaml:"title" json:"title"`
	// Check exits 0 when the add-on is installed and working; Install puts it there.
	Check   string `yaml:"check" json:"check"`
	Install string `yaml:"install" json:"install"`
	Docs    []Link `yaml:"docs" json:"docs"`
	// Assets are what Install would download, kept by DBCanvas so a second install needs no
	// internet: see AddonAsset.
	Assets []AddonAsset `yaml:"assets" json:"assets,omitempty"`
}

// AddonAsset is one download an add-on's install needs, kept in DBCanvas's cache
// (<data>/assets/addons/<add-on>/<arch>/<name>) and put on the cluster before Install runs.
// Exactly one of:
//   - URL (or URLs, by arch): a file fetched once by DBCanvas ({{arch}} is amd64 or arm64,
//     {{uname}} x86_64 or aarch64), put on every node as /root/.clustercadet/assets/<add-on>/<name>;
//     SHA256 by arch, when set, is checked.
//   - Image: a container image saved once by DBCanvas and imported into containerd on every
//     node, so Pods and ctr find it without a registry.
//   - Harvest: a path the first Install leaves on the control plane (a database, a folder of
//     .deb files); DBCanvas keeps a copy and puts it back before later installs.
type AddonAsset struct {
	Name    string            `yaml:"name" json:"name"`
	URL     string            `yaml:"url" json:"url,omitempty"`
	URLs    map[string]string `yaml:"urls" json:"urls,omitempty"` // by arch, where the names differ more than {{arch}}
	Image   string            `yaml:"image" json:"image,omitempty"`
	Harvest string            `yaml:"harvest" json:"harvest,omitempty"`
	SHA256  map[string]string `yaml:"sha256" json:"sha256,omitempty"`
}

var addonAssetNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)

// checkAddonAssets is what is wrong with an add-on's assets.
func checkAddonAssets(a *AddonFile) []string {
	var bad []string
	seen := map[string]bool{}
	for _, as := range a.Assets {
		n := 0
		for _, v := range []string{as.URL, as.Image, as.Harvest} {
			if v != "" {
				n++
			}
		}
		if len(as.URLs) > 0 {
			n++
		}
		for arch, u := range as.URLs {
			if (arch != "amd64" && arch != "arm64") || !strings.HasPrefix(u, "https://") {
				bad = append(bad, fmt.Sprintf("add-on %s: asset %s: urls are https, by arch (amd64, arm64)", a.Name, as.Name))
			}
		}
		switch {
		case !addonAssetNameRe.MatchString(as.Name) || seen[as.Name]:
			bad = append(bad, fmt.Sprintf("add-on %s: asset name %q is missing, repeated or not a plain file name", a.Name, as.Name))
		case n != 1:
			bad = append(bad, fmt.Sprintf("add-on %s: asset %s needs exactly one of url (or urls), image and harvest", a.Name, as.Name))
		case as.URL != "" && !strings.HasPrefix(as.URL, "https://"):
			bad = append(bad, fmt.Sprintf("add-on %s: asset %s: the url must be https", a.Name, as.Name))
		case as.Image != "" && (strings.Count(as.Image, "/") < 2 || !strings.Contains(as.Image[strings.LastIndex(as.Image, "/"):], ":") || strings.HasSuffix(as.Image, ":latest")):
			bad = append(bad, fmt.Sprintf("add-on %s: asset %s: the image is registry/repository:tag with a pinned tag (%s)", a.Name, as.Name, as.Image))
		case as.Harvest != "" && (!strings.HasPrefix(as.Harvest, "/") || strings.Contains(as.Harvest, "..") || strings.HasSuffix(as.Harvest, "/")):
			bad = append(bad, fmt.Sprintf("add-on %s: asset %s: harvest is an absolute path", a.Name, as.Name))
		}
		for arch := range as.SHA256 {
			if arch != "amd64" && arch != "arm64" {
				bad = append(bad, fmt.Sprintf("add-on %s: asset %s: sha256 is by arch (amd64, arm64)", a.Name, as.Name))
			}
		}
		seen[as.Name] = true
	}
	return bad
}

// Pack is a loaded, checked pack.
type Pack struct {
	Dir    string
	File   PackFile
	Skills []*SkillFile
	Labs   map[string]*LabFile
	Addons map[string]*AddonFile
	// svg holds the pictures, by path inside the pack.
	svg map[string]string
}

// Set is every pack loaded from one directory.
type Set struct {
	Packs []*Pack
	labs  map[string]*Pack // lab ID → its pack
	// Stories are the story packs (packs/story/<id>), and storyLabs their own labs.
	Stories   []*Story
	storyLabs map[string]*LabFile
}

// LabAddons lists the add-ons a lab's skill needs, in order.
func (s *Set) LabAddons(labID string) ([]*AddonFile, error) {
	if s == nil {
		return nil, nil
	}
	p, ok := s.labs[labID]
	if !ok {
		if sl, isStory := s.storyLabs[labID]; isStory {
			// A story lab names its skill as <pack>/<skill>.
			pack, skill, _ := strings.Cut(sl.Skill, "/")
			for _, q := range s.Packs {
				if q.File.ID == pack {
					p, ok = q, true
					l := *sl
					l.Skill = skill
					return addonsOf(s, p, &l), nil
				}
			}
		}
		return nil, fmt.Errorf("no lab %s", labID)
	}
	return addonsOf(s, p, p.Labs[labID]), nil
}

func addonsOf(s *Set, p *Pack, l *LabFile) []*AddonFile {
	var out []*AddonFile
	for _, sk := range p.Skills {
		if sk.ID != l.Skill {
			continue
		}
		for _, a := range sk.Needs.Addons {
			pack, name, _ := strings.Cut(ref(p.File.ID, a), "/")
			for _, q := range s.Packs {
				if q.File.ID == pack && q.Addons[name] != nil {
					out = append(out, q.Addons[name])
				}
			}
		}
	}
	return out
}

// Lab finds a lab by ID.
func (s *Set) Lab(id string) (*LabFile, bool) {
	if s == nil {
		return nil, false
	}
	p, ok := s.labs[id]
	if !ok {
		l, story := s.storyLabs[id]
		return l, story
	}
	return p.Labs[id], true
}

// ---------------------------------------------------------------- loading

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// LoadDir loads every pack under dir (one folder each). Packs with errors are left out
// and their errors returned; the rest still load.
func LoadDir(dir string) (*Set, []error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []error{err}
	}
	set := &Set{labs: map[string]*Pack{}, storyLabs: map[string]*LabFile{}}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || e.Name() == StoryDir {
			continue
		}
		p, perrs := loadPack(filepath.Join(dir, e.Name()))
		if len(perrs) > 0 {
			errs = append(errs, perrs...)
			continue
		}
		set.Packs = append(set.Packs, p)
	}
	sort.Slice(set.Packs, func(i, j int) bool { return set.Packs[i].File.ID < set.Packs[j].File.ID })
	// Cross-pack checks: required packs, module and skill references, unique lab IDs.
	ok := map[string]*Pack{}
	for _, p := range set.Packs {
		ok[p.File.ID] = p
	}
	var good []*Pack
	for _, p := range set.Packs {
		perrs := crossCheck(p, ok)
		if len(perrs) > 0 {
			errs = append(errs, perrs...)
			delete(ok, p.File.ID)
			continue
		}
		good = append(good, p)
	}
	set.Packs = nil
	for _, p := range good {
		if _, still := ok[p.File.ID]; !still {
			continue
		}
		dup := false
		for id := range p.Labs {
			if q, taken := set.labs[id]; taken {
				errs = append(errs, fmt.Errorf("pack %s: lab %s is also in pack %s", p.File.ID, id, q.File.ID))
				dup = true
			}
		}
		if dup {
			continue
		}
		for id := range p.Labs {
			set.labs[id] = p
		}
		set.Packs = append(set.Packs, p)
	}
	errs = append(errs, loadStories(filepath.Join(dir, StoryDir), set)...)
	return set, errs
}

func readYAML(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %v", filepath.Base(path), err)
	}
	return nil
}

// splitOptionRe matches an unquoted option that starts like the second half of a sentence:
// in a flow list, "[Yes, until it expires, No]" is three options, not two.
var splitOptionRe = regexp.MustCompile(`^(which|until|since|and|but|so|with|including|outside|next|never|always|only|when|then|because|unless|while)\b`)

// lintOptions reads a content file as YAML nodes and checks every `options` list: each option
// must be a plain string (an unquoted Yes or 10250 decodes as a bool or a number), and a list has
// 2 to 5 options. An unquoted comma inside a flow list splits one option into several, which this
// catches through the count, or through the answer that no longer fits.
func lintOptions(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var root yaml.Node
	if yaml.Unmarshal(b, &root) != nil {
		return nil
	}
	var probs []string
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if k.Value == "options" && v.Kind == yaml.SequenceNode {
					if len(v.Content) < 2 || len(v.Content) > 5 {
						probs = append(probs, fmt.Sprintf("line %d: %d options; a question needs 2 to 5 (quote an option that contains a comma)", v.Line, len(v.Content)))
					}
					for j, o := range v.Content {
						if o.Kind != yaml.ScalarNode || o.Tag != "!!str" {
							probs = append(probs, fmt.Sprintf("line %d: option %q is not a plain string; quote it", o.Line, o.Value))
						} else if j > 0 && v.Style&yaml.FlowStyle != 0 && o.Style == 0 && splitOptionRe.MatchString(o.Value) {
							probs = append(probs, fmt.Sprintf("line %d: option %q looks like the rest of the option before it, split at a comma; quote the whole option", o.Line, o.Value))
						}
					}
				}
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&root)
	return probs
}

func loadPack(dir string) (*Pack, []error) {
	p := &Pack{Dir: dir, Labs: map[string]*LabFile{}, Addons: map[string]*AddonFile{}, svg: map[string]string{}}
	if err := readYAML(filepath.Join(dir, "pack.yaml"), &p.File); err != nil {
		return nil, []error{fmt.Errorf("pack %s: %v", filepath.Base(dir), err)}
	}
	var errs []error
	fail := func(f string, a ...any) {
		errs = append(errs, fmt.Errorf("pack %s: "+f, append([]any{p.File.ID}, a...)...))
	}
	f := &p.File
	if !idRe.MatchString(f.ID) || f.ID != filepath.Base(dir) {
		fail("the id must be lowercase letters, digits and dashes, and match its folder (%s)", filepath.Base(dir))
	}
	if f.Title == "" || f.Version == "" {
		fail("needs a title and a version")
	}
	if f.Engine < 1 || f.Engine > EngineVersion {
		fail("needs engine %d; this DBCanvas has engine %d", f.Engine, EngineVersion)
	}
	skillFiles, _ := filepath.Glob(filepath.Join(dir, "skills", "*.yaml"))
	sort.Strings(skillFiles)
	for _, sf := range skillFiles {
		s := &SkillFile{}
		if err := readYAML(sf, s); err != nil {
			fail("%v", err)
			continue
		}
		for _, pr := range lintOptions(sf) {
			fail("%s: %s", filepath.Base(sf), pr)
		}
		if s.ID+".yaml" != filepath.Base(sf) {
			fail("skill file %s has id %q", filepath.Base(sf), s.ID)
		}
		p.Skills = append(p.Skills, s)
	}
	labFiles, _ := filepath.Glob(filepath.Join(dir, "labs", "*.yaml"))
	sort.Strings(labFiles)
	for _, lf := range labFiles {
		l := &LabFile{}
		if err := readYAML(lf, l); err != nil {
			fail("%v", err)
			continue
		}
		for _, pr := range lintOptions(lf) {
			fail("%s: %s", filepath.Base(lf), pr)
		}
		if l.ID+".yaml" != filepath.Base(lf) {
			fail("lab file %s has id %q", filepath.Base(lf), l.ID)
		}
		p.Labs[l.ID] = l
	}
	addonFiles, _ := filepath.Glob(filepath.Join(dir, "addons", "*.yaml"))
	sort.Strings(addonFiles)
	for _, af := range addonFiles {
		a := &AddonFile{}
		if err := readYAML(af, a); err != nil {
			fail("%v", err)
			continue
		}
		if a.Name+".yaml" != filepath.Base(af) || !idRe.MatchString(a.Name) || a.Title == "" || strings.TrimSpace(a.Check) == "" || strings.TrimSpace(a.Install) == "" {
			fail("add-on %s needs a name matching its file, a title, a check and an install script", filepath.Base(af))
			continue
		}
		for _, e := range checkAddonAssets(a) {
			fail("%s", e)
		}
		p.Addons[a.Name] = a
	}
	for _, e := range checkPack(p) {
		fail("%s", e)
	}
	return p, errs
}

// ref turns a module or skill reference into a global ID: "W1" is in this pack, "pack/W1"
// names another.
func ref(pack, r string) string {
	if strings.Contains(r, "/") {
		return r
	}
	return pack + "/" + r
}

// checkPack checks one pack on its own.
func checkPack(p *Pack) []string {
	var errs []string
	bad := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	modules := map[string]*ModuleFile{}
	for i := range p.File.Modules {
		m := &p.File.Modules[i]
		if m.Code == "" || m.Title == "" || m.Area == "" {
			bad("module %q needs a code, a title and an area", m.Code)
		}
		if modules[m.Code] != nil {
			bad("module %s is listed twice", m.Code)
		}
		modules[m.Code] = m
		for _, d := range m.Docs {
			if !docsURL(d.URL) {
				bad("module %s: docs link %q must be https", m.Code, d.URL)
			}
		}
	}
	for _, g := range p.File.Glossary {
		if g.Term == "" || g.Text == "" || !AllowedSource(g.Source) {
			bad("glossary term %q needs text and a source on an allowed documentation site", g.Term)
		}
	}
	skills := map[string]*SkillFile{}
	for _, s := range p.Skills {
		where := "skill " + s.ID
		if !idRe.MatchString(s.ID) {
			bad("%s: bad id", where)
		}
		skills[s.ID] = s
		m := modules[s.Module]
		if m == nil {
			bad("%s: module %q is not in pack.yaml", where, s.Module)
		} else if !contains(m.Skills, s.ID) {
			bad("%s: module %s does not list it", where, s.Module)
		}
		if s.Title == "" {
			bad("%s: needs a title", where)
		}
		if len(s.Levels) == 0 {
			bad("%s: has no levels", where)
		}
		for _, c := range s.Needs.Capabilities {
			if Capabilities[c] == "" {
				bad("%s: unknown capability %q", where, c)
			}
		}
		if s.Gate.RecallMin < 0 || s.Gate.RecallMin > 1 || s.Gate.LabTimeFactor < 0 {
			bad("%s: gate recall_min is 0 to 1 and lab_time_factor positive", where)
		}
		for lv, l := range s.Levels {
			if levelWords[lv] == 0 {
				bad("%s: unknown level %q", where, lv)
				continue
			}
			checkLevel(p, s, lv, l, bad)
		}
		for _, g := range s.Gotchas {
			if levelWords[g.Level] == 0 || !docsURL(g.Source) || g.Text == "" {
				bad("%s: a gotcha needs a level, text and an https source", where)
			}
		}
	}
	for _, m := range p.File.Modules {
		for _, sid := range m.Skills {
			if skills[sid] == nil {
				bad("module %s lists skill %s, which has no file", m.Code, sid)
			}
		}
	}
	for id, l := range p.Labs {
		checkLab(p, id, l, skills, bad)
	}
	if t := p.File.Track; t != nil {
		if !idRe.MatchString(t.ID) || t.Title == "" || len(t.Areas) == 0 {
			bad("track needs an id, a title and areas")
		}
		areas := map[string]bool{}
		share := 0
		for _, a := range t.Areas {
			areas[a.ID] = true
			share += a.Share
		}
		if share != 100 {
			bad("track %s: the area shares add up to %d, not 100", t.ID, share)
		}
		if t.PassMark != 0 && (t.PassMark < 50 || t.PassMark > 100) {
			bad("track %s: pass_mark is a percent from 50 to 100", t.ID)
		}
		if r := t.Rush; r != nil {
			if len(r.Tickets) != 2 || r.Tickets[0] < 1 || r.Tickets[1] < r.Tickets[0] || r.Tickets[1] > 40 {
				bad("track %s: rush.tickets is [min, max], from 1 to 40", t.ID)
			}
			if r.Minutes < 10 || r.Minutes > 300 {
				bad("track %s: rush.minutes is from 10 to 300", t.ID)
			}
			if r.FixedVariants < 0 || r.FixedVariants > 5 {
				bad("track %s: rush.fixed_variants is from 0 to 5", t.ID)
			}
			for _, c := range r.Contexts {
				if !rushContextRE.MatchString(c) {
					bad("track %s: rush context %q is not a plain name (a-z, 0-9, -)", t.ID, c)
				}
			}
		}
		for _, m := range p.File.Modules {
			if !areas[m.Area] && m.Area != AreaNone {
				bad("module %s: area %q is not one of the track's", m.Code, m.Area)
			}
		}
		for id, l := range p.Labs {
			if l.Kind == "drill" && !areas[l.Area] {
				bad("drill %s: area %q is not one of the track's", id, l.Area)
			}
		}
	}
	return errs
}

func checkLevel(p *Pack, s *SkillFile, lv string, l *LevelFile, bad func(string, ...any)) {
	where := fmt.Sprintf("skill %s (%s)", s.ID, lv)
	if l.Title == "" || (len(l.Card) == 0 && len(l.Lesson) == 0) {
		bad("%s: needs a title and a card or a lesson", where)
	}
	if len(l.Lesson) > 0 {
		checkLesson(p, s, lv, l, where, bad)
	}
	words := 0
	for i, b := range l.Card {
		kinds := 0
		for _, set := range []bool{b.Text != "", b.Picture != "", b.Scene != nil, b.Sandbox != nil, b.TryIt != "", b.YAML != "", b.Before != ""} {
			if set {
				kinds++
			}
		}
		if kinds != 1 {
			bad("%s: card block %d must be exactly one of text, picture, scene, sandbox, try_it, yaml or before/after", where, i+1)
		}
		if !docsURL(b.Source) {
			bad("%s: card block %d needs an https source", where, i+1)
		}
		words += len(strings.Fields(b.Text)) + len(strings.Fields(b.Caption))
		if b.Picture != "" {
			svg, err := readSVG(p, b.Picture)
			if err != nil {
				bad("%s: %v", where, err)
			} else {
				p.svg[b.Picture] = svg
			}
		}
		if b.Scene != nil {
			checkScene(where, i+1, b.Scene, bad)
		}
		if b.Sandbox != nil {
			checkSandbox(where, i+1, b.Sandbox, bad)
		}
		if (b.Before == "") != (b.After == "") {
			bad("%s: card block %d: before and after go together", where, i+1)
		}
	}
	if max := levelWords[lv]; len(l.Lesson) == 0 && words > max {
		bad("%s: the card has %d words; a %s card has at most %d", where, words, lv, max)
	}
	for i, c := range l.ConceptChecks {
		if c.Q == "" || len(c.Options) < 2 || c.Answer < 0 || c.Answer >= len(c.Options) || c.Why == "" {
			bad("%s: concept check %d needs a question, 2+ options, the right one and why", where, i+1)
		}
	}
	seen := map[string]bool{}
	for _, c := range l.KnowByHeart {
		if !idRe.MatchString(c.ID) || seen[c.ID] {
			bad("%s: card %q needs a unique id", where, c.ID)
		}
		seen[c.ID] = true
		switch c.Kind {
		case "command", "flag", "path", "field", "cloze":
		default:
			bad("%s: card %s: kind is command, flag, path, field or cloze", where, c.ID)
		}
		if c.Prompt == "" || c.Answer == "" || !docsURL(c.Source) {
			bad("%s: card %s needs a prompt, an answer and an https source", where, c.ID)
		}
	}
	for _, d := range l.ReadMore {
		if !docsURL(d.URL) {
			bad("%s: read_more link %q must be https", where, d.URL)
		}
	}
	for _, id := range append([]string{l.Labs.Guided}, l.Labs.Gate...) {
		if id == "" {
			continue
		}
		lab, ok := p.Labs[id]
		if !ok {
			bad("%s: lab %s has no file", where, id)
		} else if lab.Skill != s.ID {
			bad("%s: lab %s belongs to skill %s", where, id, lab.Skill)
		}
	}
	if len(l.Labs.Gate) == 0 {
		bad("%s: needs at least one gate lab", where)
	}
	for _, id := range append([]string{l.Labs.Guided}, l.Labs.Gate...) {
		if lab := p.Labs[id]; lab != nil && lab.Kind != "" {
			bad("%s: lab %s is a %s, not a lab", where, id, lab.Kind)
		}
	}
	// A level taught with a lesson holds its labs to the lesson's standard: a guided lab
	// that guides, and checks that say why they failed.
	if len(l.Lesson) > 0 {
		if g := p.Labs[l.Labs.Guided]; g != nil && len(g.Hints) < 2 {
			bad("%s: guided lab %s needs at least 2 hints", where, l.Labs.Guided)
		}
		for _, id := range append([]string{l.Labs.Guided}, l.Labs.Gate...) {
			if lab := p.Labs[id]; lab != nil {
				for i, c := range lab.Checks {
					if strings.TrimSpace(c.Explain) == "" {
						bad("%s: lab %s check %d needs an explain", where, id, i+1)
					}
				}
			}
		}
	}
}

// lessonWords is the most words of prose (text and callout blocks) a level's lesson may have.
var lessonWords = map[string]int{"basic": 800, "intermediate": 1200, "advanced": 1600}

// sourceDomains are where a lesson block's source may point: kubernetes.io for Kubernetes,
// and each tool's own documentation for that tool.
var sourceDomains = []string{
	"kubernetes.io", "github.com/kubernetes", "github.com/kubernetes-sigs",
	"falco.org", "trivy.dev", "aquasecurity.github.io", "github.com/aquasecurity",
	"gvisor.dev", "istio.io", "docs.cilium.io", "docs.tigera.io", "docs.sigstore.dev",
	"kubesec.io", "docs.kubelinter.io", "github.com/stackrox", "github.com/controlplaneio",
	"apparmor.net", "gitlab.com/apparmor", "man7.org", "etcd.io", "helm.sh", "containerd.io",
	"github.com/containerd", "cyclonedx.org", "spdx.dev", "doc.traefik.io", "wiki.nftables.org",
	"docs.docker.com", "docs.podman.io", "www.openssl.org", "docs.openssl.org", "jqlang.org",
	"cisecurity.org", "www.cisecurity.org", "attack.mitre.org",
}

// AllowedSource reports whether a lesson may cite u.
func AllowedSource(u string) bool {
	if !docsURL(u) {
		return false
	}
	rest := strings.TrimPrefix(u, "https://")
	for _, d := range sourceDomains {
		if rest == d || strings.HasPrefix(rest, d+"/") || strings.HasPrefix(rest, d+"#") {
			return true
		}
	}
	return false
}

// activity kinds: a section needs one of these, so every idea comes with something to do.
var activity = map[string]bool{"terminal_step": true, "exercise": true, "predict": true, "quiz": true,
	"docs_hunt": true, "file_edit": true, "sandbox": true}

func checkLesson(p *Pack, s *SkillFile, lv string, l *LevelFile, where string, bad func(string, ...any)) {
	if n := len(l.Lesson); n < 4 || n > 10 {
		bad("%s: a lesson has 4 to 10 sections, not %d", where, n)
	}
	words := 0
	ids := map[string]bool{}
	for si, sec := range l.Lesson {
		sw := fmt.Sprintf("%s: section %d", where, si+1)
		if !idRe.MatchString(sec.ID) || ids[sec.ID] || sec.Title == "" {
			bad("%s needs a unique id and a title", sw)
		}
		ids[sec.ID] = true
		has := false
		for bi, b := range sec.Blocks {
			bw := fmt.Sprintf("%s block %d (%s)", sw, bi+1, b.Kind)
			if activity[b.Kind] || (b.Kind == "scene" && b.Scene != nil && sceneAsks(b.Scene)) || (b.Kind == "annotated_yaml" && len(b.Cover) > 0) {
				has = true
			}
			needSource := true
			switch b.Kind {
			case "text":
				if b.Text == "" {
					bad("%s needs text", bw)
				}
				words += len(strings.Fields(b.Text))
			case "callout":
				if b.Text == "" || !contains([]string{"why", "trap", "fast", "deeper"}, b.Style) {
					bad("%s needs text and a style: why, trap, fast or deeper", bw)
				}
				words += len(strings.Fields(b.Text))
			case "table":
				if len(b.Columns) < 2 || len(b.Rows) == 0 {
					bad("%s needs columns and rows", bw)
				}
				for _, r := range b.Rows {
					if len(r) != len(b.Columns) {
						bad("%s: every row has one cell per column", bw)
						break
					}
				}
			case "terminal_step":
				if len(b.Commands) == 0 {
					bad("%s needs commands", bw)
				}
			case "exercise":
				needSource = false
				lab := p.Labs[b.Lab]
				switch {
				case lab == nil:
					bad("%s: lab %q has no file", bw, b.Lab)
				case lab.Kind != "exercise":
					bad("%s: lab %s must be of kind exercise", bw, b.Lab)
				case lab.Skill != s.ID:
					bad("%s: lab %s belongs to skill %s", bw, b.Lab, lab.Skill)
				}
			case "predict":
				needSource = false
				if b.Q == "" || len(b.Options) < 2 || b.Answer < 0 || b.Answer >= len(b.Options) {
					bad("%s needs a question, 2+ options and the right one", bw)
				}
			case "quiz":
				needSource = false
				if len(b.Questions) == 0 {
					bad("%s needs questions", bw)
				}
				for qi, q := range b.Questions {
					if q.Q == "" || len(q.Options) < 2 || q.Answer < 0 || q.Answer >= len(q.Options) || q.Why == "" {
						bad("%s: question %d needs a question, 2+ options, the right one and why", bw, qi+1)
					}
				}
			case "annotated_yaml", "yaml":
				if b.Text == "" {
					bad("%s needs the YAML in text", bw)
				}
				lines := strings.Count(strings.TrimRight(b.Text, "\n"), "\n") + 1
				for n := range b.Notes {
					if n < 1 || n > lines {
						bad("%s: note for line %d, which is not in the YAML", bw, n)
					}
				}
				for _, n := range b.Cover {
					if b.Notes[n] == "" {
						bad("%s: covered line %d needs a note", bw, n)
					}
				}
			case "file_edit":
				if !strings.HasPrefix(b.Path, "/") || b.After == "" {
					bad("%s needs an absolute path and the lines after the edit", bw)
				}
			case "docs_hunt":
				needSource = false
				if len(b.Items) == 0 {
					bad("%s needs items", bw)
				}
				for ii, it := range b.Items {
					if it.Q == "" || len(it.Accept) == 0 || it.Path == "" {
						bad("%s: item %d needs a question, accepted addresses and the menu path", bw, ii+1)
					}
					for _, u := range it.Accept {
						if !AllowedSource(u) {
							bad("%s: item %d accepts %q, which is not on an allowed documentation site", bw, ii+1, u)
						}
					}
				}
			case "scene":
				if b.Scene == nil {
					bad("%s needs a scene", bw)
				} else {
					checkScene(sw, bi+1, b.Scene, bad)
				}
			case "sandbox":
				if b.Sandbox == nil {
					bad("%s needs a sandbox", bw)
				} else {
					checkSandbox(sw, bi+1, b.Sandbox, bad)
				}
			case "picture":
				svg, err := readSVG(p, b.Picture)
				if err != nil {
					bad("%s: %v", bw, err)
				}
				sec.Blocks[bi].SVG = svg
			case "before_after":
				if b.Before == "" || b.After == "" {
					bad("%s needs before and after", bw)
				}
			default:
				bad("%s: unknown kind", bw)
				needSource = false
			}
			if needSource && !AllowedSource(b.Source) {
				bad("%s needs a source on kubernetes.io or the tool's own documentation (got %q)", bw, b.Source)
			}
		}
		if !has {
			bad("%s has nothing to do: add a terminal step, an exercise, a prediction, a quiz or a docs hunt", sw)
		}
	}
	if max := lessonWords[lv]; words > max {
		bad("%s: the lesson has %d words of prose; a %s lesson has at most %d", where, words, lv, max)
	}
}

func sceneAsks(sc *Scene) bool {
	for _, st := range sc.Steps {
		if st.Predict != nil {
			return true
		}
	}
	return false
}

func checkScene(where string, n int, sc *Scene, bad func(string, ...any)) {
	ids := map[string]bool{}
	for _, b := range sc.Boxes {
		if b.ID == "" || ids[b.ID] {
			bad("%s: scene in block %d: box %q needs a unique id", where, n, b.ID)
		}
		ids[b.ID] = true
	}
	boxes := map[string]bool{}
	for k := range ids {
		boxes[k] = true
	}
	arrows := map[string]bool{}
	for _, a := range sc.Arrows {
		if a.ID == "" || ids[a.ID] || !boxes[a.From] || !boxes[a.To] {
			bad("%s: scene in block %d: arrow %q needs a unique id and two boxes", where, n, a.ID)
		}
		ids[a.ID] = true
		arrows[a.ID] = true
	}
	if len(sc.Steps) == 0 {
		bad("%s: scene in block %d has no steps", where, n)
	}
	for i, st := range sc.Steps {
		if st.Caption == "" {
			bad("%s: scene in block %d: step %d needs a caption", where, n, i+1)
		}
		for _, id := range append(append(append([]string(nil), st.Show...), st.Hide...), st.Highlight...) {
			if !ids[id] {
				bad("%s: scene in block %d: step %d names %q, which is not in the scene", where, n, i+1, id)
			}
		}
		if st.Travel != "" && !arrows[st.Travel] {
			bad("%s: scene in block %d: step %d travels along %q, which is not an arrow", where, n, i+1, st.Travel)
		}
		if p := st.Predict; p != nil && (p.Q == "" || len(p.Options) < 2 || p.Answer < 0 || p.Answer >= len(p.Options)) {
			bad("%s: scene in block %d: step %d: a prediction needs a question, 2+ options and the right one", where, n, i+1)
		}
	}
}

func checkSandbox(where string, n int, sb *Sandbox, bad func(string, ...any)) {
	ids := map[string]bool{}
	for _, b := range sb.Boxes {
		if b.ID == "" || ids[b.ID] {
			bad("%s: sandbox in block %d: box %q needs a unique id", where, n, b.ID)
		}
		ids[b.ID] = true
	}
	boxes := map[string]bool{}
	for k := range ids {
		boxes[k] = true
	}
	for _, a := range sb.Arrows {
		if a.ID == "" || ids[a.ID] || !boxes[a.From] || !boxes[a.To] {
			bad("%s: sandbox in block %d: arrow %q needs a unique id and two boxes", where, n, a.ID)
		}
		ids[a.ID] = true
	}
	sw := map[string]bool{}
	for _, s := range sb.Switches {
		if s.ID == "" || s.Label == "" || sw[s.ID] {
			bad("%s: sandbox in block %d: switch %q needs a unique id and a label", where, n, s.ID)
		}
		sw[s.ID] = true
	}
	if len(sb.Switches) == 0 || len(sb.Outcomes) == 0 {
		bad("%s: sandbox in block %d needs switches and outcomes", where, n)
	}
	for i, o := range sb.Outcomes {
		if o.Text == "" {
			bad("%s: sandbox in block %d: outcome %d needs a text", where, n, i+1)
		}
		for k := range o.When {
			if !sw[k] {
				bad("%s: sandbox in block %d: outcome %d names switch %q, which is not there", where, n, i+1, k)
			}
		}
		for _, id := range append(append(append([]string(nil), o.Show...), o.Hide...), o.Highlight...) {
			if !ids[id] {
				bad("%s: sandbox in block %d: outcome %d names %q, which is not in the diagram", where, n, i+1, id)
			}
		}
	}
	// Every combination of switches must have an outcome.
	for mask := 0; mask < 1<<len(sb.Switches) && len(sb.Switches) <= 6; mask++ {
		found := false
		for _, o := range sb.Outcomes {
			match := true
			for i, s := range sb.Switches {
				if want, ok := o.When[s.ID]; ok && want != (mask&(1<<i) != 0) {
					match = false
				}
			}
			if match {
				found = true
				break
			}
		}
		if !found {
			bad("%s: sandbox in block %d: some combination of switches has no outcome", where, n)
			break
		}
	}
}

func readSVG(p *Pack, rel string) (string, error) {
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") || filepath.Ext(clean) != ".svg" {
		return "", fmt.Errorf("picture %q must be an .svg file inside the pack", rel)
	}
	b, err := os.ReadFile(filepath.Join(p.Dir, clean))
	if err != nil {
		return "", fmt.Errorf("picture %s: %v", rel, err)
	}
	s := string(b)
	low := strings.ToLower(s)
	if !strings.Contains(low, "<svg") || strings.Contains(low, "<script") || strings.Contains(low, "javascript:") || regexp.MustCompile(`\son[a-z]+\s*=`).MatchString(low) || strings.Contains(low, "<foreignobject") {
		return "", fmt.Errorf("picture %s must be a plain SVG (no scripts, event handlers or foreignObject)", rel)
	}
	if i := strings.Index(low, "<svg"); i > 0 {
		s = s[i:]
	}
	return s, nil
}

func checkLab(p *Pack, id string, l *LabFile, skills map[string]*SkillFile, bad func(string, ...any)) {
	where := "lab " + id
	if !idRe.MatchString(id) {
		bad("%s: bad id", where)
	}
	if skills[l.Skill] == nil {
		bad("%s: skill %q is not in the pack", where, l.Skill)
	}
	switch l.Scope {
	case "namespace", "cluster", "node":
	default:
		bad("%s: scope is namespace, cluster or node", where)
	}
	switch l.Kind {
	case "":
	case "exercise":
		if len(l.Hints) == 0 || len(l.Solution.Imperative) == 0 && l.Solution.YAML == "" {
			bad("%s: an exercise needs hints and a solution", where)
		}
		for _, ns := range l.Namespaces {
			// A namespace may be a variable: every value it can take must be a lesson's.
			names := []string{ns}
			if m := placeholderRe.FindStringSubmatch(ns); m != nil && len(l.Variables[m[1]]) > 0 {
				names = nil
				for _, v := range l.Variables[m[1]] {
					names = append(names, strings.Replace(ns, m[0], v, 1))
				}
			}
			for _, n := range names {
				// The lesson's own steps use {{ns}}, which the page fills in as cc-learn-<skill>.
				if n != LessonNSPrefix+l.Skill {
					bad("%s: an exercise works in its lesson's namespace %s%s, not %q", where, LessonNSPrefix, l.Skill, n)
				}
			}
		}
	case "drill":
		if l.Area == "" {
			bad("%s: a drill needs an area", where)
		}
		if l.TargetTime > 600 {
			bad("%s: a drill's target_time is at most 600 seconds", where)
		}
	default:
		bad("%s: kind is exercise or drill, or left out", where)
	}
	if l.Expect != "" && !expectRe.MatchString(l.Expect) {
		bad("%s: expect %q is not an operation and an object, like \"drain {{node}}\"", where, l.Expect)
	}
	owner := map[int]int{}
	for si, st := range l.Steps {
		if st.Expect != "" && !expectRe.MatchString(st.Expect) {
			bad("%s: step %d: expect %q is not an operation and an object", where, si+1, st.Expect)
		}
		if strings.TrimSpace(st.Title) == "" || len(st.Checks) == 0 {
			bad("%s: step %d needs a title and at least one check", where, si+1)
		}
		for _, n := range st.Checks {
			if n < 1 || n > len(l.Checks) {
				bad("%s: step %d names check %d, which does not exist", where, si+1, n)
			} else if o, ok := owner[n]; ok {
				bad("%s: check %d is in step %d and step %d", where, n, o+1, si+1)
			} else {
				owner[n] = si
			}
		}
	}
	for i, c := range l.Checks {
		if l.Kind != "" && strings.TrimSpace(c.Explain) == "" {
			bad("%s: check %d needs an explain", where, i+1)
		}
	}
	if l.Title == "" || l.Task == "" || l.TargetTime <= 0 {
		bad("%s: needs a title, a task and a target_time", where)
	}
	if l.Scope == "namespace" && len(l.Namespaces) == 0 {
		bad("%s: a namespace lab names its namespaces, so the reset is exact", where)
	}
	if len(l.Checks) == 0 {
		bad("%s: has no checks", where)
	}
	if strings.TrimSpace(l.Solve) == "" {
		bad("%s: needs a solve script, so the self-test can prove the lab can be passed", where)
	}
	for i, c := range l.Checks {
		if err := c.validate(); err != nil {
			bad("%s: check %d: %v", where, i+1, err)
		}
	}
	for _, d := range l.Docs {
		if !docsURL(d.URL) {
			bad("%s: docs link %q must be https", where, d.URL)
		}
	}
	// Every placeholder must be a variable or a built-in.
	known := map[string]bool{}
	for k := range builtins {
		known[k] = true
	}
	for k, vals := range l.Variables {
		if !idRe.MatchString(strings.ReplaceAll(k, "_", "-")) || len(vals) == 0 {
			bad("%s: variable %q needs a name and at least one value", where, k)
		}
		if builtins[k] {
			bad("%s: variable %q shadows a built-in", where, k)
		}
		known[k] = true
	}
	raw, _ := json.Marshal(l)
	for _, m := range placeholderRe.FindAllStringSubmatch(string(raw), -1) {
		if !known[m[1]] {
			bad("%s: {{%s}} is not a variable or a built-in", where, m[1])
		}
	}
}

func crossCheck(p *Pack, packs map[string]*Pack) []error {
	var errs []error
	bad := func(f string, a ...any) {
		errs = append(errs, fmt.Errorf("pack %s: "+f, append([]any{p.File.ID}, a...)...))
	}
	visible := map[string]bool{p.File.ID: true}
	for _, r := range p.File.Requires {
		if packs[r] == nil {
			bad("requires pack %s, which is not loaded", r)
		}
		visible[r] = true
	}
	moduleExists := func(id string) bool {
		pack, code, _ := strings.Cut(id, "/")
		q := packs[pack]
		if q == nil || !visible[pack] {
			return false
		}
		for _, m := range q.File.Modules {
			if m.Code == code {
				return true
			}
		}
		return false
	}
	for _, sk := range p.Skills {
		for _, a := range sk.Needs.Addons {
			pack, name, _ := strings.Cut(ref(p.File.ID, a), "/")
			if q := packs[pack]; q == nil || !visible[pack] || q.Addons[name] == nil {
				bad("skill %s needs add-on %s, which is not in this pack or one it requires", sk.ID, a)
			}
		}
	}
	for _, m := range p.File.Modules {
		for _, r := range m.Requires {
			if !moduleExists(ref(p.File.ID, r)) {
				bad("module %s requires %s, which is not in this pack or one it requires", m.Code, r)
			}
		}
	}
	if t := p.File.Track; t != nil {
		areas := map[string]bool{}
		for _, a := range t.Areas {
			areas[a.ID] = true
		}
		for _, tm := range t.Modules {
			g := ref(p.File.ID, tm.Module)
			if !moduleExists(g) {
				bad("track %s lists module %s, which is not in this pack or one it requires", t.ID, tm.Module)
				continue
			}
			pack, code, _ := strings.Cut(g, "/")
			for _, m := range packs[pack].File.Modules {
				area := m.Area
				if tm.Area != "" {
					area = tm.Area
				}
				if m.Code == code && !areas[area] && area != AreaNone {
					bad("track %s: module %s is in area %q, which the track does not have (set area: on the track's entry)", t.ID, g, area)
				}
			}
			for _, r := range tm.Requires {
				if !moduleExists(ref(p.File.ID, r)) {
					bad("track %s: module %s requires %s, which is not loaded", t.ID, tm.Module, r)
				}
			}
		}
	}
	return errs
}

func docsURL(u string) bool { return strings.HasPrefix(u, "https://") && len(u) > len("https://x") }

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- the app's view

// Catalog is what the app gets: every pack without the scripts DBCanvas runs.
type Catalog struct {
	Engine  int           `json:"engine"`
	Packs   []PublicPack  `json:"packs"`
	Tracks  []any         `json:"tracks"`
	Stories []PublicStory `json:"stories"`
}

// PublicPack is a pack as the app sees it.
type PublicPack struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Version string `json:"version"`
	Modules []any  `json:"modules"`
	Skills  []any  `json:"skills"`
	Labs    []any  `json:"labs"`
	// Glossary is the pack's terms.
	Glossary []GlossaryEntry `json:"glossary,omitempty"`
}

// Catalog builds the app's view of the set, and a hash that changes with it.
func (s *Set) Catalog() (*Catalog, string) {
	c := &Catalog{Engine: EngineVersion, Packs: []PublicPack{}, Tracks: []any{}, Stories: []PublicStory{}}
	if s == nil {
		return c, ""
	}
	for _, p := range s.Packs {
		id := p.File.ID
		pp := PublicPack{ID: id, Title: p.File.Title, Version: p.File.Version, Modules: []any{}, Skills: []any{}, Labs: []any{}, Glossary: p.File.Glossary}
		for _, m := range p.File.Modules {
			var req, sk []string
			for _, r := range m.Requires {
				req = append(req, ref(id, r))
			}
			for _, x := range m.Skills {
				sk = append(sk, id+"/"+x)
			}
			pp.Modules = append(pp.Modules, map[string]any{"id": id + "/" + m.Code, "code": m.Code, "title": m.Title,
				"area": m.Area, "requires": req, "skills": sk, "docs": m.Docs})
		}
		for _, sk := range p.Skills {
			levels := map[string]any{}
			for lv, l := range sk.Levels {
				levels[lv] = publicLevel(p, sk, lv, l)
			}
			gate := sk.Gate
			if gate.RecallMin == 0 {
				gate.RecallMin = 0.9
			}
			if gate.LabTimeFactor == 0 {
				gate.LabTimeFactor = 2
			}
			pp.Skills = append(pp.Skills, map[string]any{"id": id + "/" + sk.ID, "pack": id, "module": id + "/" + sk.Module,
				"title": sk.Title, "docsVersion": sk.DocsVersion, "levels": levels, "gotchas": sk.Gotchas,
				"needs": map[string]any{"kubeadm": sk.Needs.Kubeadm, "minNodes": sk.Needs.MinNodes, "addons": sk.Needs.Addons, "capabilities": sk.Needs.Capabilities},
				"gate":  map[string]any{"recallMin": gate.RecallMin, "labTimeFactor": gate.LabTimeFactor}})
		}
		ids := make([]string, 0, len(p.Labs))
		for lid := range p.Labs {
			ids = append(ids, lid)
		}
		sort.Strings(ids)
		for _, lid := range ids {
			l := p.Labs[lid]
			pp.Labs = append(pp.Labs, map[string]any{"id": lid, "skill": id + "/" + l.Skill, "title": l.Title,
				"scope": l.Scope, "targetTime": l.TargetTime, "kind": l.Kind, "area": l.Area, "docs": l.Docs})
		}
		c.Packs = append(c.Packs, pp)
		if t := p.File.Track; t != nil {
			var mods []map[string]any
			for _, tm := range t.Modules {
				var req []string
				for _, r := range tm.Requires {
					req = append(req, ref(id, r))
				}
				mods = append(mods, map[string]any{"module": ref(id, tm.Module), "requires": req, "area": tm.Area})
			}
			c.Tracks = append(c.Tracks, map[string]any{"id": t.ID, "pack": id, "title": t.Title, "story": t.Story, "order": t.Order,
				"areas": t.Areas, "modules": mods, "passMark": t.PassMark, "rush": publicRush(t.Rush)})
		}
	}
	for _, st := range s.Stories {
		c.Stories = append(c.Stories, publicStory(st))
	}
	sort.SliceStable(c.Tracks, func(i, j int) bool {
		return c.Tracks[i].(map[string]any)["order"].(int) < c.Tracks[j].(map[string]any)["order"].(int)
	})
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return c, hex.EncodeToString(sum[:8])
}

func publicLevel(p *Pack, sk *SkillFile, lv string, l *LevelFile) map[string]any {
	var blocks []map[string]any
	for _, b := range l.Card {
		out := map[string]any{"source": b.Source}
		if b.Caption != "" {
			out["caption"] = b.Caption
		}
		switch {
		case b.Text != "":
			out["kind"], out["text"] = "text", b.Text
		case b.Picture != "":
			out["kind"], out["svg"] = "picture", p.svg[b.Picture]
		case b.Scene != nil:
			out["kind"], out["scene"] = "scene", b.Scene
		case b.Sandbox != nil:
			out["kind"], out["sandbox"] = "sandbox", b.Sandbox
		case b.TryIt != "":
			out["kind"], out["text"] = "try_it", b.TryIt
		case b.YAML != "":
			out["kind"], out["text"] = "yaml", b.YAML
		default:
			out["kind"], out["before"], out["after"] = "before_after", b.Before, b.After
		}
		blocks = append(blocks, out)
	}
	var cards []map[string]any
	for _, c := range l.KnowByHeart {
		cards = append(cards, map[string]any{"id": p.File.ID + "/" + sk.ID + "/" + lv + "/" + c.ID, "kind": c.Kind,
			"prompt": c.Prompt, "answer": c.Answer, "accept": c.Accept, "source": c.Source})
	}
	return map[string]any{"title": l.Title, "story": l.Story, "card": blocks, "conceptChecks": l.ConceptChecks,
		"imperative": l.Imperative, "yaml": l.YAML, "handEdits": l.HandEdits, "knowByHeart": cards,
		"lookItUp": l.LookItUp, "hook": l.Hook, "labs": map[string]any{"guided": l.Labs.Guided, "gate": l.Labs.Gate},
		"readMore": l.ReadMore, "lesson": l.Lesson, "minutes": l.Minutes}
}

var rushContextRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// publicRush is a track's rush settings as the app reads them, or nil.
func publicRush(r *RushFile) any {
	if r == nil || len(r.Tickets) != 2 {
		return nil
	}
	return map[string]any{"ticketsMin": r.Tickets[0], "ticketsMax": r.Tickets[1], "minutes": r.Minutes,
		"contexts": r.Contexts, "minNodeTickets": r.MinNodeTickets, "fixedVariants": r.FixedVariants}
}
