package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dbcanvas/internal/clustercadet"
)

// A Cluster Cadet story plants a world in the cluster (namespaces, objects and files the
// story is about), runs its sites as labs with the story's names pinned, reads evidence off
// the cluster when a site passes, and plays a second person in the cluster (the actor) with
// a kubeconfig of their own. The world is planted in stages, never overwrites what the
// learner changed, and is put back after any site's reset if a lab took part of it.

// ccAuditLog is the story's audit trail on the control plane: the actor's requests are
// appended to it as they happen, in the shape of Kubernetes audit events.
const ccAuditLog = "/var/log/vantage/audit.log"

// clusterCadetWorld makes sure a story's world is planted up to stage: verify, plant what is
// missing, verify again. It records the stage so later resets keep the world whole.
func (a *App) clusterCadetWorld(ctx context.Context, st Stack, nodeID string, cp clusterCadetNode, set *clustercadet.Set, cl clustercadet.Cluster, story, stage string) *ccHealth {
	h := &ccHealth{}
	s, ok := set.Story(story)
	if !ok {
		h.Problems = []string{"no story " + story + " in the content packs"}
		return h
	}
	verify := func() ([]string, error) {
		script, err := s.WorldScript(stage, "verify", cl)
		if err != nil {
			return nil, err
		}
		out, err := a.ccExec(ctx, cp, script, nil, 90*time.Second)
		probs := clustercadet.ParseHealth(out)
		if err != nil && len(probs) == 0 {
			return nil, err
		}
		return probs, nil
	}
	probs, err := verify()
	if err != nil {
		h.Problems = []string{"checking the world: " + err.Error()}
		return h
	}
	if len(probs) > 0 {
		script, err := s.WorldScript(stage, "setup", cl)
		if err != nil {
			h.Problems = []string{err.Error()}
			return h
		}
		run := ccRunnerFor(st.ID, nodeID)
		run.labMu.Lock()
		out, err := a.ccExec(ctx, cp, script, nil, 8*time.Minute)
		run.labMu.Unlock()
		if err != nil {
			h.Problems = []string{"planting the world: " + err.Error() + " " + ccLastLines(out, 3)}
			return h
		}
		if probs, err = verify(); err != nil {
			h.Problems = []string{"checking the world: " + err.Error()}
			return h
		}
	}
	h.Problems = probs
	h.OK = len(probs) == 0
	if h.OK {
		a.clusterCadetUpdateConfig(st.ID, nodeID, func(c *clusterCadetConfig) {
			if c.World == nil {
				c.World = map[string]string{}
			}
			if worldStageIndex(s, stage) >= worldStageIndex(s, c.World[story]) {
				c.World[story] = stage
			}
		})
	}
	return h
}

func worldStageIndex(s *clustercadet.Story, stage string) int {
	for i, ws := range s.World.Stages {
		if ws.ID == stage {
			return i
		}
	}
	return -1
}

// clusterCadetEvidence reads a passed site's evidence off the cluster.
func (a *App) clusterCadetEvidence(ctx context.Context, cp clusterCadetNode, set *clustercadet.Set, cl clustercadet.Cluster, inst clustercadet.Instance) map[string]string {
	s, ok := set.Story(inst.Story)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, ev := range s.SiteEvidence(inst.Site) {
		text, err := a.ccExec(ctx, cp, clustercadet.EvidenceScript(ev, inst, cl), nil, 45*time.Second)
		if err != nil && strings.TrimSpace(text) == "" {
			text = "(could not be read: " + err.Error() + ")"
		}
		if len(text) > 4000 {
			text = text[:4000] + "\n…"
		}
		out[ev.ID] = strings.TrimRight(text, "\n")
	}
	return out
}

// clusterCadetActor runs one actor sequence against the API server with the actor's own
// kubeconfig and appends each request to the story's audit trail as it really went.
func (a *App) clusterCadetActor(ctx context.Context, cp clusterCadetNode, set *clustercadet.Set, cl clustercadet.Cluster, story, seq string) ([]ccActorStep, error) {
	s, ok := set.Story(story)
	if !ok {
		return nil, fmt.Errorf("no story %s", story)
	}
	script, sq, err := s.ActorScript(seq, cl)
	if err != nil {
		return nil, err
	}
	out, err := a.ccExec(ctx, cp, script, nil, 3*time.Minute)
	if err != nil && !strings.Contains(out, "STEP ") {
		return nil, err
	}
	steps := parseActorOutput(out, sq)
	// The audit trail gets one event per request, in the shape of a Kubernetes audit event.
	var lines []string
	for _, stp := range steps {
		code, decision := 200, "allow"
		if !stp.Allowed {
			code, decision = 403, "forbid"
		}
		ev := map[string]any{"kind": "Event", "apiVersion": "audit.k8s.io/v1", "level": "Metadata", "stage": "ResponseComplete",
			"requestReceivedTimestamp": stp.At, "verb": stp.Verb, "requestURI": stp.Object,
			"user":           map[string]any{"username": s.Actor.User, "groups": []string{"system:authenticated"}},
			"sourceIPs":      []string{"81.2.69.160"},
			"userAgent":      "kubectl/v1.36.2 (linux/amd64)",
			"objectRef":      map[string]any{"resource": stp.Object},
			"responseStatus": map[string]any{"code": code},
			"annotations":    map[string]any{"authorization.k8s.io/decision": decision}}
		raw, _ := json.Marshal(ev)
		lines = append(lines, string(raw))
	}
	if len(lines) > 0 {
		app := fmt.Sprintf("mkdir -p /var/log/vantage\ncat >> %s <<'CC_AUDIT_EOF'\n%s\nCC_AUDIT_EOF\n", ccAuditLog, strings.Join(lines, "\n"))
		a.ccExec(ctx, cp, app, nil, 30*time.Second)
	}
	return steps, nil
}

// parseActorOutput splits the actor script's output into its steps: each step's output
// ends with a line "STEP <n> <exit code>".
func parseActorOutput(out string, sq *clustercadet.ActorSequence) []ccActorStep {
	var steps []ccActorStep
	var buf []string
	now := time.Now().UTC()
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "STEP "); ok {
			f := strings.Fields(rest)
			if len(f) == 2 {
				n, _ := strconv.Atoi(f[0])
				rc, _ := strconv.Atoi(f[1])
				st := ccActorStep{Allowed: rc == 0, Output: strings.TrimSpace(strings.Join(buf, "\n")),
					At: now.Add(time.Duration(len(steps)) * 2 * time.Second).Format(time.RFC3339)}
				if n < len(sq.Steps) {
					st.Verb, st.Object = sq.Steps[n].Verb, sq.Steps[n].Object
				}
				if len(st.Output) > 600 {
					st.Output = st.Output[:600]
				}
				steps = append(steps, st)
				buf = nil
				continue
			}
		}
		buf = append(buf, line)
	}
	return steps
}

// clusterCadetAudit returns the story audit trail's last events, of one user if one is named.
func (a *App) clusterCadetAudit(ctx context.Context, cp clusterCadetNode, user string) ([]string, error) {
	filter := "cat"
	if user != "" {
		filter = "grep -F " + shellQuote(`"username":"`+user+`"`)
	}
	out, err := a.ccExec(ctx, cp, fmt.Sprintf("[ -f %s ] || exit 0\n%s %s | tail -n 60\n", ccAuditLog, filter, ccAuditLog), nil, 30*time.Second)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}
