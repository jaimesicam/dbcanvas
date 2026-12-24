package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// k3dkubectl.go — what may be said about a kubectl that failed.
//
// Its error goes to the browser and to deployment logs, and four things in it can be a password:
//   - stdout: a `get secrets` that fails half-way has printed what it did read, and a jsonpath or
//     go-template that does not fit prints the whole object it was given;
//   - the command: a patch, a --from-literal or the words of an exec are arguments;
//   - stderr of an apply, which repeats the whole patch when the API server refuses it;
//   - stderr of an older API server, which quotes the JSON around what it could not read.
//
// kubectl says why it failed on stderr, so nothing useful is lost.

// kubectlTellsMore are the commands that print more than objects, and whose output is still worth
// having when they fail: the end of a log, what a command in a pod said before it stopped.
var kubectlTellsMore = map[string]bool{"exec": true, "logs": true, "rollout": true, "drain": true}

// kubectlProgress are the ones that print sentences only ("0 of 1 updated replicas are available"),
// which belong to the reason.
var kubectlProgress = map[string]bool{"rollout": true, "drain": true}

// kubectlVerb is the command among kubectl's arguments.
func kubectlVerb(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-n" || args[i] == "--namespace":
			i++
		case !strings.HasPrefix(args[i], "-"):
			return args[i]
		}
	}
	return ""
}

// kubectlLine is the command without the values it carries, and those values.
func kubectlLine(args []string) (line string, hidden []string) {
	patch := kubectlVerb(args) == "patch"
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		flag, val, has := strings.Cut(a, "=")
		isPatch := patch && (flag == "-p" || flag == "--patch")
		switch {
		case a == "--": // what runs in the pod: a script, or a client with its password
			return strings.Join(append(out, "-- …"), " "), hidden
		case isPatch || flag == "--from-literal":
			if !has {
				if i++; i < len(args) {
					val = args[i]
				}
			}
			if isPatch {
				hidden = append(hidden, kubectlPatchValues(val)...)
				out = append(out, flag+" …")
				continue
			}
			key, v, _ := strings.Cut(val, "=")
			hidden = append(hidden, v)
			out = append(out, flag+"="+key+"=…")
		default:
			out = append(out, a)
		}
	}
	return strings.Join(out, " "), hidden
}

// kubectlPatchValues are a patch as it is and as kubectl quotes it, and the values one of a Secret
// or ConfigMap sets, in base64 and in clear. The fields of a custom resource are not among them:
// "Invalid value" is no help without the value.
func kubectlPatchValues(patch string) []string {
	out := []string{patch, strings.Trim(fmt.Sprintf("%q", patch), `"`)}
	var p struct {
		Data       map[string]any `json:"data"`
		StringData map[string]any `json:"stringData"`
	}
	if json.Unmarshal([]byte(patch), &p) != nil {
		return out
	}
	for _, m := range []map[string]any{p.Data, p.StringData} {
		for _, v := range m {
			s, _ := v.(string)
			out = append(out, s)
			if b, err := base64.StdEncoding.DecodeString(s); err == nil {
				out = append(out, string(b))
			}
		}
	}
	return out
}

var (
	kubectlAppliedPatch = regexp.MustCompile(`(?s)applying patch:\n.*?\nto:\n.*?\nfor: `)
	kubectlJSONContext  = regexp.MustCompile(`(?s),? error found in #\d+ byte of \.\.\..*`)
)

// kubectlReason is why a kubectl failed, in its own words, without the hidden values and without
// anything it read.
func kubectlReason(verb string, res ExecResult, hidden ...string) string {
	s := kubectlAppliedPatch.ReplaceAllString(res.Stderr, "applying the change to ")
	s = kubectlJSONContext.ReplaceAllString(s, "")
	if kubectlProgress[verb] {
		s = strings.TrimSpace(s) + "\n" + res.Stdout
	}
	// The longest first, so that a value inside another does not leave the rest of it.
	hidden = slices.Clone(hidden)
	slices.SortFunc(hidden, func(a, b string) int { return len(b) - len(a) })
	for _, h := range hidden {
		if len(h) > 3 { // a shorter one is part of ordinary words
			s = strings.ReplaceAll(s, h, "…")
		}
	}
	if s = strings.TrimSpace(s); s == "" {
		return fmt.Sprintf("kubectl ended with code %d and gave no reason", res.Code)
	}
	return s
}
