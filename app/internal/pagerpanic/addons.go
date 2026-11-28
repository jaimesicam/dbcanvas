package pagerpanic

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Addon is a component the systems check installs on the cluster before a shift, for the
// tasks that need it (requires: [addon:NAME]).
type Addon struct {
	Name string `json:"name"`
	// Manifest is a file of Kubernetes objects, relative to the bank file.
	Manifest string `json:"manifest"`
	// Images join the bank's images, pulled onto every node before the add-on is applied.
	Images []string `json:"images"`
	// Namespace is where the add-on runs; the systems check counts it as the game's own.
	Namespace string `json:"namespace"`
	// Ready is a script on the control plane that exits 0 once the add-on works.
	Ready string `json:"ready"`
	// Requires takes the values a task's requires does; node requirements apply to every
	// node. An add-on whose requirements the cluster does not meet is skipped.
	Requires []string `json:"requires"`

	// content is the manifest, read when the bank is loaded.
	content []byte
}

// Content is the add-on's manifest as it was read with the bank.
func (a Addon) Content() []byte { return a.content }

// Supports says whether the cluster can run the add-on, and if not, why.
func (a Addon) Supports(env Env) (bool, string) {
	return env.meets(a.Requires, map[string]bool{"all-nodes": true})
}

// Addon finds an add-on by name.
func (b *Bank) Addon(name string) (Addon, bool) {
	for _, a := range b.Addons {
		if a.Name == name {
			return a, true
		}
	}
	return Addon{}, false
}

// PullImages are the images the systems check pulls onto every node: the bank's, and those
// of every add-on the cluster can run (counting the add-ons it depends on as ready), each
// once, in order.
func (b *Bank) PullImages(env Env) []string {
	seen := map[string]bool{}
	var out []string
	add := func(imgs []string) {
		for _, i := range imgs {
			if !seen[i] {
				seen[i] = true
				out = append(out, i)
			}
		}
	}
	add(b.Images)
	env.Addons = nil
	for _, a := range b.Addons {
		env.Addons = append(env.Addons, a.Name)
	}
	for _, a := range b.Addons {
		if ok, _ := a.Supports(env); ok {
			add(a.Images)
		}
	}
	return out
}

// Tool is a binary pp_tool installs on a node: a download per architecture, checked
// against its SHA-256.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// URL and SHA256 are keyed by architecture: amd64, arm64.
	URL    map[string]string `json:"url"`
	SHA256 map[string]string `json:"sha256"`
	// Path is the binary inside a .tar.gz or .zip download, where {{arch}} stands for the
	// architecture; empty when the download is the binary itself.
	Path string `json:"path"`
}

// ToolArchs are the architectures a tool may name.
var ToolArchs = []string{"amd64", "arm64"}

var (
	toolURLRe  = regexp.MustCompile(`^https://[A-Za-z0-9._~:/?=&%+@,-]+$`)
	toolPathRe = regexp.MustCompile(`^[A-Za-z0-9._+-][A-Za-z0-9._/+-]*$`)
	sha256Re   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	archRe     = regexp.MustCompile(`\{\{\s*arch\s*\}\}`)
)

// PathFor is the tool's path inside its download for an architecture.
func (t Tool) PathFor(arch string) string { return archRe.ReplaceAllString(t.Path, arch) }

// validateExtras checks the bank's add-ons and tools.
func (b *Bank) validateExtras(bad func(string, ...any)) {
	dir := filepath.Dir(b.File)
	names := map[string]bool{}
	for _, a := range b.Addons {
		names[a.Name] = true
	}
	seen := map[string]bool{}
	for i, a := range b.Addons {
		where := fmt.Sprintf("addon %d (%s)", i+1, a.Name)
		if !idRe.MatchString(a.Name) {
			bad("%s: name must be lowercase letters, digits and dashes", where)
		}
		if seen[a.Name] {
			bad("%s: the name is used twice", where)
		}
		seen[a.Name] = true
		switch {
		case a.Manifest == "":
			bad("%s: manifest is missing", where)
		case filepath.IsAbs(a.Manifest) || strings.Contains(filepath.ToSlash(a.Manifest), ".."):
			bad("%s: manifest %q must be a path inside the bank's folder", where, a.Manifest)
		default:
			if fi, err := os.Stat(filepath.Join(dir, a.Manifest)); err != nil || fi.IsDir() {
				bad("%s: manifest %s is not a file next to the bank (%s)", where, a.Manifest, filepath.Join(dir, a.Manifest))
			}
		}
		if a.Namespace == "" {
			bad("%s: namespace is missing", where)
		} else if !idRe.MatchString(a.Namespace) {
			bad("%s: namespace %q is not a namespace name", where, a.Namespace)
		}
		if strings.TrimSpace(a.Ready) == "" {
			bad("%s: ready is missing (a script that exits 0 once the add-on works)", where)
		}
		if strings.Contains(a.Ready, readyEOF) {
			bad("%s: ready may not contain %s", where, readyEOF)
		}
		for _, img := range a.Images {
			if strings.TrimSpace(img) == "" || strings.ContainsAny(img, " \t\"'") {
				bad("%s: image %q is not an image reference", where, img)
			}
		}
		for _, r := range a.Requires {
			q, err := parseRequire(r)
			if err != nil {
				bad("%s: requires %q: %v", where, r, err)
				continue
			}
			if q.kind == "addon" && (!names[q.addon] || q.addon == a.Name) {
				bad("%s: requires %q: no other add-on of the bank is called %s", where, r, q.addon)
			}
		}
	}
	for i, t := range b.Tasks {
		for _, r := range t.Requires {
			if q, err := parseRequire(r); err == nil && q.kind == "addon" && !names[q.addon] {
				bad("task %d (%s): requires %q: the bank has no add-on %s", i+1, t.ID, r, q.addon)
			}
		}
	}
	seen = map[string]bool{}
	for i, t := range b.Tools {
		where := fmt.Sprintf("tool %d (%s)", i+1, t.Name)
		if !idRe.MatchString(t.Name) {
			bad("%s: name must be lowercase letters, digits and dashes", where)
		}
		if seen[t.Name] {
			bad("%s: the name is used twice", where)
		}
		seen[t.Name] = true
		if t.Version == "" {
			bad("%s: version is missing", where)
		}
		if len(t.URL) == 0 {
			bad("%s: url names no architecture (amd64, arm64)", where)
		}
		for _, arch := range sortedKeys(t.URL) {
			u := t.URL[arch]
			if arch != "amd64" && arch != "arm64" {
				bad("%s: url: %q is not an architecture (amd64, arm64)", where, arch)
				continue
			}
			if !toolURLRe.MatchString(u) {
				bad("%s: url %s: %q is not an https URL", where, arch, u)
			}
			if !sha256Re.MatchString(t.SHA256[arch]) {
				bad("%s: sha256 %s: 64 lowercase hex digits are needed for each url", where, arch)
			}
			if t.Path != "" {
				if p := t.PathFor(arch); !toolPathRe.MatchString(p) || strings.Contains(p, "..") {
					bad("%s: path %q is not a relative path in the download", where, t.Path)
				}
			}
		}
		for arch := range t.SHA256 {
			if _, ok := t.URL[arch]; !ok {
				bad("%s: sha256 names %s, which has no url", where, arch)
			}
		}
	}
}

// loadAddons reads every add-on's manifest, relative to the bank file.
func (b *Bank) loadAddons() []string {
	var errs []string
	dir := filepath.Dir(b.File)
	for i := range b.Addons {
		data, err := os.ReadFile(filepath.Join(dir, b.Addons[i].Manifest))
		if err != nil {
			errs = append(errs, fmt.Sprintf("addon %s: %v", b.Addons[i].Name, err))
			continue
		}
		b.Addons[i].content = data
	}
	return errs
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---------------------------------------------------------------- pp_tool

// toolPrelude is pp_tool, which every script gets. It reads a tool's download from
// pp_tool_spec, which the bank defines (ToolSpec).
//
//	pp_tool NAME   install the bank's tool NAME to /usr/local/bin/NAME on this node, if missing
const toolPrelude = `pp_tool() {
  local name="$1" dir="${PP_TOOL_DIR:-/usr/local/bin}" arch url sum path tmp
  [ -n "$name" ] || { echo "pp_tool: name a tool" >&2; return 2; }
  [ -x "$dir/$name" ] && return 0
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo "pp_tool: $(uname -m) is not an architecture the bank's tools come for" >&2; return 1 ;;
  esac
  set -- $(pp_tool_spec "$name" "$arch")
  [ $# -ge 2 ] || { echo "pp_tool: the bank has no tool $name for $arch" >&2; return 1; }
  url="$1" sum="$2" path="${3:-}"
  tmp=$(mktemp -d) || return 1
  if ! curl -fsSL --retry 3 -o "$tmp/download" "$url"; then
    rm -rf "$tmp"; echo "pp_tool: could not download $url" >&2; return 1
  fi
  if ! echo "$sum  $tmp/download" | sha256sum -c - >/dev/null 2>&1; then
    rm -rf "$tmp"; echo "pp_tool: $url does not match its sha256" >&2; return 1
  fi
  if [ -n "$path" ]; then
    case "$url" in
      *.zip) (cd "$tmp" && unzip -q -o download "$path") ;;
      *) tar -xzf "$tmp/download" -C "$tmp" "$path" ;;
    esac || { rm -rf "$tmp"; echo "pp_tool: $path is not in $url" >&2; return 1; }
  else
    path=download
  fi
  mkdir -p "$dir" &&
    install -m 0755 "$tmp/$path" "$dir/.$name.$$" &&
    mv -f "$dir/.$name.$$" "$dir/$name" || { rm -rf "$tmp"; echo "pp_tool: could not install $dir/$name" >&2; return 1; }
  rm -rf "$tmp"
}
`

// ToolSpec is pp_tool_spec for a list of tools: given a name and an architecture, it
// prints the download URL, its SHA-256 and the binary's path inside it.
func ToolSpec(tools []Tool) string {
	var b strings.Builder
	b.WriteString("pp_tool_spec() {\n  case \"$1/$2\" in\n")
	for _, t := range tools {
		for _, arch := range ToolArchs {
			u, ok := t.URL[arch]
			if !ok {
				continue
			}
			fmt.Fprintf(&b, "    %s/%s) echo '%s' '%s'", t.Name, arch, u, t.SHA256[arch])
			if p := t.PathFor(arch); p != "" {
				fmt.Fprintf(&b, " '%s'", p)
			}
			b.WriteString(" ;;\n")
		}
	}
	b.WriteString("  esac\n}\n")
	return b.String()
}

// Script is a task's script as DBCanvas runs it, with the bank's tools for pp_tool.
func (t Task) Script(body string, setE bool) string {
	return scriptWith(body, setE, t.toolSpec)
}

// ---------------------------------------------------------------- systems check scripts

// ProbeScript finds a node's AppArmor and seccomp. It prints one line:
// "PPPROBE apparmor=0|1 seccomp=0|1".
const ProbeScript = `aa=0
if [ -d /sys/kernel/security/apparmor ]; then
  if command -v aa-status >/dev/null 2>&1 && aa-status --enabled >/dev/null 2>&1; then aa=1
  elif [ "$(cat /sys/module/apparmor/parameters/enabled 2>/dev/null)" = Y ]; then aa=1; fi
fi
sc=0
if grep -Eq '^Seccomp:[[:space:]]*[0-9]' /proc/self/status 2>/dev/null && [ -e /proc/sys/kernel/seccomp/actions_avail ]; then sc=1; fi
echo "PPPROBE apparmor=$aa seccomp=$sc"
`

// ParseProbe reads what ProbeScript printed. runtime is "container" or "vm", which DBCanvas
// knows from where the node runs.
func ParseProbe(out, runtime string) (NodeFacts, bool) {
	f := NodeFacts{Runtime: runtime}
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "PPPROBE ")
		if !ok {
			continue
		}
		for _, kv := range strings.Fields(rest) {
			switch kv {
			case "apparmor=1":
				f.AppArmor = true
			case "seccomp=1":
				f.Seccomp = true
			}
		}
		return f, true
	}
	return f, false
}

// AddonDir is where the systems check puts add-on manifests on the control plane.
const AddonDir = "/var/lib/pagerpanic/addons"

// ManifestPath is where the add-on's manifest goes on the control plane.
func (a Addon) ManifestPath() string { return AddonDir + "/" + a.Name + ".yaml" }

// InstallScript applies the add-on's manifest, already on the control plane, unless every
// object in it exists. Jobs are left out of that test: a finished Job may delete itself.
// It prints "PPADDON applied" or "PPADDON present".
func (a Addon) InstallScript() string {
	return fmt.Sprintf(`f=%q
missing=$(kubectl get -f "$f" -o name 2>&1 >/dev/null | grep -i 'not found' | grep -vi 'jobs\.batch' || true)
if [ -n "$missing" ]; then
  kubectl apply -f "$f" >/dev/null
  echo "PPADDON applied"
else
  echo "PPADDON present"
fi
`, a.ManifestPath())
}

// ReadyScript runs the add-on's ready script until it exits 0, for at most secs seconds;
// then it shows the last try's output and fails. The ready script runs in its own bash
// with errexit and pipefail, so a failing line fails it.
func (a Addon) ReadyScript(secs int) string {
	return fmt.Sprintf(`ready=$(mktemp)
trap 'rm -f "$ready"' EXIT
cat > "$ready" <<'%[1]s'
%[2]s
%[1]s
end=$(( $(date +%%s) + %[3]d ))
until bash -eo pipefail "$ready" >/dev/null 2>&1; do
  if [ "$(date +%%s)" -ge "$end" ]; then
    bash -eo pipefail "$ready" 2>&1 | tail -n 3
    exit 1
  fi
  sleep 5
done
`, readyEOF, strings.TrimRight(a.Ready, "\n"), secs)
}

// readyEOF ends the ready script's here-document; validation keeps it out of the script.
const readyEOF = "PP_ADDON_READY_EOF"
