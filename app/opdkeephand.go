package main

import (
	"fmt"
	"path"
	"strings"
)

// opdkeephand.go: the same by hand. A Delve script that places the markers of a session or a pass,
// how to connect to the operator with it, and the kubectl lines around it.

const opdHandMarkers = 60 // a script longer than this is not read by anybody

// opdByHandFor writes the commands. A target without a debugger (Watch) gets the kubectl lines alone.
func opdByHandFor(t k3dDebugTarget, markers []opdMarker) []opdByHand {
	ns := firstNonEmpty(t.Namespace, "default")
	dep := firstNonEmpty(t.Deployment, k3dOperatorRepos[t.Operator])
	var out []opdByHand
	if t.NodePort != 0 || t.Status == "listening" || len(markers) > 0 {
		out = append(out, opdByHand{Label: "Connect Delve to the operator", Lang: "sh", Text: opdHandConnect(t, ns, dep)},
			opdByHand{Label: "markers.dlv: the same markers", Lang: "dlv", Text: opdHandScript(t, markers)})
	}
	var b strings.Builder
	if dep != "" {
		fmt.Fprintf(&b, "# what the operator says\nkubectl -n %s logs -f deployment/%s\n", shellWord(ns), shellWord(dep))
	}
	if kind := k3dDebugCRKind[t.Operator]; kind != "" && t.CR != "" {
		fmt.Fprintf(&b, "# make it reconcile now\nkubectl -n %s annotate %s %s dbcanvas-debug=\"$(date +%%s)\" --overwrite\n", shellWord(ns), kind, shellWord(t.CR))
		fmt.Fprintf(&b, "# the resource it works on, with who wrote what\nkubectl -n %s get %s %s -o yaml --show-managed-fields\n", shellWord(ns), kind, shellWord(t.CR))
	}
	if b.Len() > 0 {
		out = append(out, opdByHand{Label: "With kubectl", Lang: "sh", Text: strings.TrimSuffix(b.String(), "\n")})
	}
	return out
}

// shellWord quotes a word only when a shell would read it as more than one.
func shellWord(s string) string {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-/:=@", r)) {
			return shellQuote(s)
		}
	}
	if s == "" {
		return "''"
	}
	return s
}

func opdHandConnect(t k3dDebugTarget, ns, dep string) string {
	port := t.NodePort
	if port == 0 {
		port = k3dDebugNodePort
	}
	var b strings.Builder
	b.WriteString("# Leave the Operator debugger page first: two clients of one Delve stop each other's operator.\n")
	fmt.Fprintf(&b, "kubectl -n %s port-forward deployment/%s %d:%d &\n", shellWord(ns), shellWord(dep), k3dDebugPort, k3dDebugPort)
	fmt.Fprintf(&b, "dlv connect 127.0.0.1:%d --init markers.dlv\n", k3dDebugPort)
	fmt.Fprintf(&b, "# or without the port-forward, from where a node of the cluster answers:\n#   dlv connect <node address>:%d --init markers.dlv\n", port)
	if t.HostPort != 0 {
		fmt.Fprintf(&b, "# or through the port published on this computer:\n#   dlv connect 127.0.0.1:%d --init markers.dlv\n", t.HostPort)
	}
	b.WriteString("# Leave with: exit -c   (it lets the operator run on; it manages nothing while it is stopped)")
	return b.String()
}

// opdHandScript is the file for --init. dlv reads # as a comment, and a breakpoint's name takes
// letters and digits only.
func opdHandScript(t k3dDebugTarget, markers []opdMarker) string {
	var b strings.Builder
	line := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	if t.OperatorVer != "" {
		line("# %s %s", firstNonEmpty(t.Deployment, k3dOperatorRepos[t.Operator], "the operator"), t.OperatorVer)
	}
	if t.BuildDir != "" {
		line("# With the release's source beside you, dlv lists it:")
		line("#   config substitute-path %s ./%s", t.BuildDir, path.Base(firstNonEmpty(t.SrcDir, "source")))
	}
	n, more := 0, 0
	for _, m := range markers {
		if m.Off {
			continue
		}
		if n == opdHandMarkers {
			more++
			continue
		}
		n++
		name := fmt.Sprintf("m%d", n)
		line("")
		line("# %s", opdOneLine(opdMarkerSays(m)))
		if m.Watch != "" {
			line("# Only where %s is in scope, so not from this file. Stopped there:", opdOneLine(m.Watch))
			line("#   watch -w %s", opdOneLine(m.Watch))
			continue
		}
		spec := opdHandSpec(t, m)
		if spec == "" {
			line("# (it has no place in the code)")
			continue
		}
		if m.Return && m.AtLine == 0 {
			line("# dlv has no command for a function's returns: this stops where it begins, and stepout goes to its end.")
		}
		verb := "break"
		if m.Kind == "trace" && !(m.Return && m.AtLine == 0) {
			verb = "trace"
		}
		line("%s %s %s", verb, name, spec)
		cond, about := opdHandCond(m)
		if cond != "" {
			line("condition %s %s", name, cond)
		}
		if about != "" {
			line("# %s", about)
		}
		switch hit := strings.TrimSpace(m.Hit); {
		case hit != "":
			line("condition -hitcount %s %s", name, opdHandHit(hit))
		case m.Kind == "once":
			line("condition -hitcount %s == 1", name)
		}
		for _, x := range m.Exprs {
			if x = opdOneLine(x); x != "" {
				line("on %s print %s", name, x)
			}
		}
	}
	if more > 0 {
		line("\n# and %d more markers, left out", more)
	}
	line("")
	b.WriteString("continue")
	return b.String()
}

func opdOneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// opdHandHit gives Delve "== 3" from "3" and "==3" too.
func opdHandHit(s string) string {
	i := 0
	for i < len(s) && strings.IndexByte("<>=!%", s[i]) >= 0 {
		i++
	}
	if i == 0 {
		return "== " + s
	}
	return s[:i] + " " + strings.TrimSpace(s[i:])
}

func opdHandSpec(t k3dDebugTarget, m opdMarker) string {
	file, line := m.File, m.Line
	if m.AtLine > 0 && (m.Return || m.Func == "") {
		file, line = firstNonEmpty(m.AtFile, file), m.AtLine
	}
	if m.Func != "" && !(m.Return && m.AtLine > 0) {
		return m.Func
	}
	if file == "" || line <= 0 {
		return m.Func
	}
	switch {
	case strings.HasPrefix(file, "mod:"):
		file = "/go/pkg/mod/" + strings.TrimPrefix(file, "mod:")
	case strings.HasPrefix(file, "std:"):
		file = "/usr/local/go/src/" + strings.TrimPrefix(file, "std:")
	default:
		file = k3dDebugBuildPath(t.BuildDir, file)
	}
	return fmt.Sprintf("%s:%d", file, line)
}

// opdHandCond is the marker's condition with its object. How a function names the object it works
// on is known of Reconcile alone; for the others the script says what is missing.
func opdHandCond(m opdMarker) (cond, about string) {
	cond = opdOneLine(m.Cond)
	ns, name, ok := strings.Cut(m.Object, "/")
	if m.Object == "" {
		return cond, ""
	}
	if !ok {
		ns, name = "", m.Object
	}
	req := opdHandRequest(m.Func)
	if req == "" {
		return cond, "Only for " + opdOneLine(m.Object) + ": the session tells by the pass. Here, add this function's own object to the condition, such as cr.Name == \"" + name + "\"."
	}
	only := fmt.Sprintf("%s.NamespacedName.Name == %q", req, name)
	if ns != "" {
		only += fmt.Sprintf(" && %s.NamespacedName.Namespace == %q", req, ns)
	}
	if cond == "" {
		return only, ""
	}
	return only + " && (" + cond + ")", ""
}

// opdHandRequest is what a controller's Reconcile calls its request: the operator for Percona
// Server says req, the others request.
func opdHandRequest(fn string) string {
	if !strings.HasSuffix(fn, ".Reconcile") {
		return ""
	}
	for _, p := range []string{"ps.(", "psbackup.(", "psrestore.(", "standalone_pgadmin.("} {
		if strings.Contains("/"+fn, "/"+p) {
			return "req"
		}
	}
	return "request"
}

// opdMarkerSays is a marker as a sentence: "stop in deploy when pod.Name == "x", hit == 3".
func opdMarkerSays(m opdMarker) string {
	s := map[string]string{"trace": "read", "stop": "stop", "once": "stop once"}[m.Kind]
	if s == "" {
		s = firstNonEmpty(m.Kind, "stop")
	}
	switch {
	case m.Watch != "":
		s = "stop when " + m.Watch + " is written"
	case m.Kind == "trace" && len(m.Exprs) > 0:
		s += " " + strings.Join(m.Exprs, ", ")
	}
	where := firstNonEmpty(m.Label, m.Func, opdCodePlace(m.File, m.Line))
	if m.Watch == "" && where != "" {
		if m.Return {
			s += " where " + where + " returns"
		} else {
			s += " at " + where
		}
	}
	if m.Object != "" {
		s += ", only for " + m.Object
	}
	if m.Cond != "" {
		s += ", when " + m.Cond
	}
	if m.Hit != "" {
		s += ", hit " + m.Hit
	}
	return s
}
