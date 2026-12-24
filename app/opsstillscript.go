package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// opsstillscript.go: the same questions as one bash script, for a cluster DBCanvas cannot reach, and reading
// what it printed. Every line that matters begins with "@@": a problem's number, the look's name, and what
// kubectl answered, so that a paste may carry prompts, quoting marks and anything else around it.
//
// The script reads: kubectl get and kubectl logs. Only when it is asked to (--ask-databases) does it also run
// one SELECT or SHOW in each database container, with the login that is already there. It needs no jq and
// runs on the bash 3.2 of a Mac.

const opsStillScript = `#!/bin/bash
# Is it still true? The problems of a capture, asked again on the running cluster.
#
#   bash still-true.sh                    print the answers
#   bash still-true.sh --ask-databases    also run one SELECT or SHOW in each database container
#   KUBECTL="kubectl --context prod" bash still-true.sh
#
# It only reads: kubectl get and kubectl logs. It prints names, states, counts and dates, and never what a
# Secret holds. Look through the output, then paste all of it into Operator Summary.
# shellcheck disable=SC2016 # the templates in single quotes are for kubectl, not for the shell
set -u
ask_db=no
for arg in "$@"; do
  case "$arg" in
    --ask-databases) ask_db=yes ;;
    *) echo "usage: bash still-true.sh [--ask-databases]" >&2; exit 2 ;;
  esac
done
read -r -a kube <<<"${KUBECTL:-kubectl}"
if ! command -v "${kube[0]}" >/dev/null 2>&1; then
  echo "${kube[0]} is not here. Run this where kubectl reaches the cluster." >&2
  exit 1
fi
err=$(mktemp) || exit 1
trap 'rm -f "$err"' EXIT

k() { "${kube[@]}" --request-timeout=20s "$@" 2>"$err" </dev/null; }
say() { printf '@@ %s\n' "$*"; }
# Only the start of a long line, and no password that a message may quote.
lines() {
  cut -c1-600 |
    sed -E -e 's/(([Pp]assword|PASSWORD|[Pp]asswd|[Tt]oken|[Ss]ecret[_-]?[Kk]ey)["'"'"']? ?[=:] ?)[^ ,;]+/\1***/g' -e "s|^|@@ $1 $2 |"
}
failed() {
  local why
  why=$(grep -v '^[[:space:]]*$' "$err" | tail -n 1 | cut -c1-300)
  case "$why" in
    *"(NotFound)"*) say "$1 $2 :absent" ;;
    *"have a resource type"*) say "$1 $2 :nokind" ;;
    *) say "$1 $2 :refused ${why:-kubectl gave no reason}" ;;
  esac
}
# look N NAME kubectl-arguments: fields of objects
look() {
  local n=$1 as=$2 text
  shift 2
  if text=$(k "$@"); then
    say "$n $as :found"
    [ -z "$text" ] || printf '%s\n' "$text" | lines "$n" "$as"
  else
    failed "$n" "$as"
  fi
}
# keys N NAME kubectl-arguments: the names of a Secret's keys, not their values
keys() {
  local n=$1 as=$2 text
  shift 2
  if text=$(k "$@"); then say "$n $as :found"; say "$n $as keys=$text"; else failed "$n" "$as"; fi
}
# setting N NAME PATTERN kubectl-arguments: the last line of a ConfigMap that sets one thing
setting() {
  local n=$1 as=$2 want=$3 text
  shift 3
  if text=$(k "$@"); then
    say "$n $as :found"
    say "$n $as line=$(printf '%s\n' "$text" | grep -iE "$want" | tail -n 1 | cut -c1-200)"
  else
    failed "$n" "$as"
  fi
}
# cert N NAME kubectl-arguments: the date a certificate ends
cert() {
  local n=$1 as=$2 text
  shift 2
  if ! command -v openssl >/dev/null 2>&1; then say "$n $as :refused openssl is not here to read the certificate"; return; fi
  if text=$(k "$@"); then
    say "$n $as :found"
    say "$n $as $(printf '%s' "$text" | openssl base64 -d -A 2>/dev/null | openssl x509 -noout -enddate 2>/dev/null)"
  else
    failed "$n" "$as"
  fi
}
# logs N NAME NAMESPACE DEPLOYMENT MINUTES TEXT: how often the operator logged a message, and when last
logs() {
  local n=$1 as=$2 ns=$3 deploy=$4 mins=$5 text=$6 pods pod out count=0 last='' was='' here
  if ! pods=$(k get pods -n "$ns" -o 'jsonpath={range .items[*]}{.metadata.name}{" "}{.spec.containers[0].name}{"\n"}{end}'); then failed "$n" "$as"; return; fi
  while read -r pod here; do
    case "$pod" in "$deploy"-*) ;; *) continue ;; esac
    if out=$(k logs "$pod" -n "$ns" -c "$here" "--since=${mins}m" --timestamps --tail=20000); then
      was=yes
      out=$(printf '%s\n' "$out" | grep -F -e "$text")
      [ -n "$out" ] || continue
      count=$((count + $(printf '%s\n' "$out" | wc -l)))
      last=$(printf '%s\n%s\n' "$last" "$(printf '%s\n' "$out" | tail -n 1 | cut -d' ' -f1)" | sort | tail -n 1)
    fi
  done <<<"$pods"
  if [ -z "$was" ]; then
    if [ -s "$err" ]; then failed "$n" "$as"; else say "$n $as :refused Deployment $deploy has no pod"; fi
    return
  fi
  say "$n $as :found"
  say "$n $as count=$count"
  say "$n $as last=$last"
}
# disk N NAME NAMESPACE CLAIM: how full a volume is, as the kubelet of its node measures it
disk() {
  local n=$1 as=$2 ns=$3 claim=$4 node out
  if ! k get persistentvolumeclaims "$claim" -n "$ns" -o name >/dev/null; then failed "$n" "$as"; return; fi
  node=$(k get pods -n "$ns" -o 'jsonpath={range .items[*]}{.spec.nodeName}{" "}{.spec.volumes[*].persistentVolumeClaim.claimName}{"\n"}{end}' |
    awk -v c="$claim" '{ for (i = 2; i <= NF; i++) if ($i == c) { print $1; exit } }')
  if [ -z "$node" ]; then say "$n $as :found"; return; fi
  if ! out=$(k get --raw "/api/v1/nodes/$node/proxy/stats/summary"); then failed "$n" "$as"; return; fi
  say "$n $as :found"
  printf '%s\n' "$out" | tr '{},' '\n' | awk -v c="$claim" -v ns="$ns" '
    function val(s) { sub(/^[^:]*:[ \t]*/, "", s); gsub(/["\r \t]/, "", s); return s }
    /"capacityBytes"/ { cap = val($0) }
    /"usedBytes"/ { used = val($0) }
    /"pvcRef"/ { ref = 1; next }
    ref && /"name"/ { name = val($0) }
    ref && /"namespace"/ { if (name == c && val($0) == ns) { print "used=" used; print "cap=" cap; exit } ref = 0 }
  ' | lines "$n" "$as"
}
# crash N NAME NAMESPACE POD CONTAINER: does the member wait after a crash of the whole cluster
crash() {
  local n=$1 as=$2 out
  say "$n $as :found"
  if out=$(k logs "$4" -n "$3" -c "$5" --tail=12); then
    say "$n $as -"
    say "$n $as name=$4"
    say "$n $as waits=$(printf '%s\n' "$out" | grep -c FULL_PXC_CLUSTER_CRASH)"
  fi
}
# db N NAME NAMESPACE POD CONTAINER STATEMENT: what a database says of itself
db() {
  local n=$1 as=$2 ns=$3 pod=$4 box=$5 text why
  if [ "$ask_db" = no ]; then say "$n $as :notasked run the script with --ask-databases to ask the databases too"; return; fi
  say "$n $as :found"
  say "$n $as -"
  say "$n $as name=$pod"
  if text=$(k exec "$pod" -n "$ns" -c "$box" -- sh -c "$6"); then
    printf '%s\n' "$text" | awk '{ gsub(/\t/, "\\t"); print "raw=" $0 }' | lines "$n" "$as"
  else
    why=$(grep -v '^[[:space:]]*$' "$err" | tail -n 1 | cut -c1-200)
    say "$n $as err=${why:-no answer}"
  fi
}

` + opsStillMark + `
say "0 end"
echo "# Done. Copy everything from the first @@ line to here."
`

// opsStillMark is where the questions of one capture go.
const opsStillMark = "# QUESTIONS"

func stillQ(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func stillQuoted(l ...string) string {
	out := make([]string, len(l))
	for i, s := range l {
		if out[i] = s; !stillNameRe.MatchString(s) && !regexp.MustCompile(`^-[a-z]$`).MatchString(s) {
			out[i] = stillQ(s)
		}
	}
	return strings.Join(out, " ")
}

// stillSettingRe finds a setting's line with grep -iE, as stillSettingLines does.
func stillSettingRe(s string) string {
	return `^[[:space:]"']*(loose[_-])?` + strings.NewReplacer("_", "[_-]", "-", "[_-]", ".", "[.]").Replace(s) + `["']?[[:space:]]*[:=]`
}

// opsStillScriptOf writes the script for a capture's problems. left are the ones no single look answers.
func opsStillScriptOf(c *opsCase, probs []*opsProblem) (text string, left []string) {
	var b strings.Builder
	line := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	line(`say "0 capture %s"`, c.At.UTC().Format(time.RFC3339))
	line(`say "0 now $(date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ)"`)
	for i, cl := range c.Clusters() {
		if o := c.ByRef(cl.Obj); o != nil {
			line("look 0 cluster%d %s", i, stillQuoted(stillArgs(stillUIDAsk(o))...))
		}
	}
	asked := map[string]string{} // the statements, each written once
	for i, p := range probs {
		t, err := stillTestOf(c, p)
		title := strings.Join(strings.Fields(p.Title), " ")
		if err != nil {
			left = append(left, title)
			continue
		}
		n := i + 1
		line("")
		line("echo %s", stillQ(fmt.Sprintf("# %d. %s", n, title)))
		line("say %s", stillQ(fmt.Sprintf("%d id %s", n, p.ID)))
		for _, q := range t.asks {
			args := stillQuoted(stillArgs(q)...)
			switch q.Do {
			case "":
				line("look %d %s %s", n, q.As, args)
			case "keys", "cert":
				line("%s %d %s %s", q.Do, n, q.As, args)
			case "setting":
				line("setting %d %s %s %s", n, q.As, stillQ(stillSettingRe(q.Text)), args)
			case "log":
				line("logs %d %s %s %d %s", n, q.As, stillQuoted(q.NS, q.Name), q.Mins, stillQ(q.Text))
			case "disk":
				line("disk %d %s %s", n, q.As, stillQuoted(q.NS, q.Name))
			case "crash":
				for _, pod := range q.Pods {
					line("crash %d %s %s %s", n, q.As, stillQuoted(q.NS), stillQuoted(strings.Split(pod, "/")[:2]...))
				}
			case "db":
				for _, pod := range q.Pods {
					f := strings.Split(pod, "/")
					v := asked[f[2]]
					if v == "" {
						v = "ask_" + f[2]
						asked[f[2]] = v
						line("%s=%s", v, stillQ(k8sDBScripts[f[2]].script))
					}
					line(`db %d %s %s "$%s"`, n, q.As, stillQuoted(q.NS, f[0], f[1]), v)
				}
			}
		}
	}
	line("")
	return strings.Replace(opsStillScript, opsStillMark+"\n", b.String(), 1), left
}

// ---------------------------------------------------------------- what they paste back

var stillLineRe = regexp.MustCompile(`^[\s>|]*@@ +(\d+) +(\S+)(?: (.*))?$`)

// stillPasted sorts the marked lines by problem and look.
func stillPasted(text string) (looks map[int]map[string][]string, ended bool) {
	looks = map[int]map[string][]string{}
	text = strings.NewReplacer("\u00a0", " ", "\r\n", "\n", "\r", "\n").Replace(strings.ToValidUTF8(text, "?"))
	for _, l := range strings.Split(text, "\n") {
		m := stillLineRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		if n == 0 && m[2] == "end" {
			ended = true
		}
		if n == 0 && m[2] == "capture" { // run twice and pasted whole: the last run counts
			looks, ended = map[int]map[string][]string{}, false
		}
		if looks[n] == nil {
			looks[n] = map[string][]string{}
		}
		looks[n][m[2]] = append(looks[n][m[2]], m[3])
	}
	return looks, ended
}

// stillGotOf reads one look's lines.
func stillGotOf(q stillAsk, lines []string) stillGot {
	if len(lines) == 0 {
		return stillGot{State: stillRefused, Why: "the pasted text has no answer to this"}
	}
	g := stillGot{}
	var rest []string
	for _, l := range lines {
		if !strings.HasPrefix(l, ":") {
			rest = append(rest, l)
			continue
		}
		state, why, _ := strings.Cut(l[1:], " ")
		if slices.Contains([]string{stillFound, stillAbsent, stillNoKind, stillRefused, stillNotAsked}, state) {
			g.State, g.Why = state, k8sMaskText(whyCut(why, 200))
		}
	}
	if g.State == "" {
		return stillGot{State: stillRefused, Why: "the pasted text is cut here"}
	}
	g.Rows = stillRows(rest, q.keys()...)
	switch q.Do {
	case "setting":
		if len(g.Rows) > 0 {
			g.Rows[0]["line"] = stillSettingLines(g.Rows[0]["line"], q.Text)
		}
	case "db":
		for _, r := range g.Rows {
			r["raw"] = strings.ReplaceAll(r["raw"], `\t`, "\t")
		}
		g.Rows = stillReadDB(g.Rows, q)
	}
	return g
}

func opsStillRead(c *opsCase, pick string, probs []*opsProblem, text string) (*opsStillReport, error) {
	looks, ended := stillPasted(text)
	if len(looks) == 0 {
		return nil, errors.New("there is no line of the script in this text. Its lines begin with @@. Paste everything it printed.")
	}
	r := &opsStillReport{Src: c.Src, Cluster: pick, How: "paste", Label: "the output of the script", Notes: []string{}, Same: "unknown"}
	first := func(as string) string {
		if l := looks[0][as]; len(l) > 0 {
			return strings.TrimSpace(l[0])
		}
		return ""
	}
	at := whyTime(first("now"))
	if at.IsZero() {
		at = time.Now()
		r.Notes = append(r.Notes, "The text does not say when the script ran, so ages are counted to now.")
	}
	if cap := whyTime(first("capture")); !cap.IsZero() && !cap.Equal(c.At.Truncate(time.Second)) {
		r.Notes = append(r.Notes, "The script was made from another capture than this one. Only problems both have are answered.")
	}
	if root := stillRoot(c, pick); root != nil {
		for i, cl := range c.Clusters() {
			if c.ByRef(cl.Obj) == root {
				q := stillUIDAsk(root)
				r.Same, r.Note = stillSame(root, stillUID(c, root), stillGotOf(q, looks[0]["cluster"+strconv.Itoa(i)]))
			}
		}
	}
	number := map[string]int{}
	for n, l := range looks {
		if id := l["id"]; n > 0 && len(id) > 0 {
			number[strings.TrimSpace(id[0])] = n
		}
	}
	unread := len(number)
	for _, p := range probs {
		if number[p.ID] > 0 {
			unread--
		}
	}
	r.Rows = stillAnswer(c, probs, at, func(i int, q stillAsk) stillGot {
		n := number[probs[i].ID]
		if n == 0 {
			return stillGot{State: stillRefused, Why: "the pasted text has no answer to this"}
		}
		return stillGotOf(q, looks[n][q.As])
	})
	if !ended {
		r.Notes = append(r.Notes, "The end of the output is missing: paste it whole, up to the line that says Done.")
	}
	if unread > 0 {
		r.Notes = append(r.Notes, whyCount(unread, "answer is", "answers are")+" about problems that are not in this view of the capture.")
	}
	r.CheckedAt, r.Counts = at.UnixMilli(), stillCounts(r.Rows)
	return r, nil
}
