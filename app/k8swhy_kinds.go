package main

import (
	"encoding/json"
	"fmt"
	"time"
)

// k8swhy_kinds.go: the kinds beside the workloads, as k8skinds.go tones them.

// k8sWhyKinds are the readings of the kinds that have a rule there, by kind in lower case.
var k8sWhyKinds map[string]func(*k8sWhyer, *k3dRawItem) *k8sWhy

func init() { // the readings call each other through why(), which reads this map
	k8sWhyKinds = map[string]func(*k8sWhyer, *k3dRawItem) *k8sWhy{
		"endpointslice":           (*k8sWhyer).slice,
		"lease":                   (*k8sWhyer).lease,
		"ingress":                 (*k8sWhyer).ingress,
		"horizontalpodautoscaler": (*k8sWhyer).autoscaler,
		"certificate":             (*k8sWhyer).certificate,
		"certificaterequest":      (*k8sWhyer).certRequest,
		"issuer":                  (*k8sWhyer).issuer,
		"clusterissuer":           (*k8sWhyer).issuer,
		"volumesnapshot":          (*k8sWhyer).snapshot,
		"volumesnapshotcontent":   (*k8sWhyer).snapshot,
	}
}

func (w *k8sWhyer) slice(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	ns, svc := it.Metadata.Namespace, it.Metadata.Labels["kubernetes.io/service-name"]
	to := whyUIDOf(w.m.find("Service", ns, svc))
	who := "Service " + svc
	if svc == "" {
		who = "its Service"
	}
	ready := 0
	var bad []*whyPod
	var bare, leaving []string
	eps := k8sSliceEndpoints(it)
	for _, e := range eps {
		pod := w.m.find("Pod", ns, e.Pod)
		switch {
		case e.Ready:
			ready++
		case e.Term:
			leaving = append(leaving, orDefault(e.Pod, e.IP))
		case pod != nil && e.Pod != "":
			bad = append(bad, w.podOf(pod))
		default:
			bare = append(bare, orDefault(e.Pod, e.IP))
		}
	}
	src := w.src("endpointslice endpoints", it.Metadata.Annotations["endpoints.kubernetes.io/last-change-trigger-time"])
	if n := len(leaving); n > 0 {
		y.fact("", whyList(leaving, 4)+plural(n, " is", " are")+" leaving", "It gets no new connections", src, "")
	}
	if len(bad)+len(bare) == 0 {
		y.Healthy = true
		y.Lead = "All its " + whyCount(ready, "address is", "addresses are") + " ready: " + who + " sends traffic there."
		if ready == 1 {
			y.Lead = "Its address is ready: " + who + " sends traffic there."
		}
		if ready == 0 {
			y.Lead = "It has no ready address: " + who + " leads nowhere through it."
			if up := w.why(to); up != nil && !up.Healthy {
				y.fact("", who, up.Lead, "the Service's own reading", to)
			}
		}
		return y
	}
	n := len(bad) + len(bare)
	start := fmt.Sprintf("%d of its %d addresses %s not ready, so %s sends nothing there", n, len(eps), plural(n, "is", "are"), who)
	if len(eps) == 1 {
		start = "Its only address is not ready, so " + who + " leads nowhere"
	}
	y.Lead = start + "."
	if len(bad) > 0 {
		y.Lead = w.quote(start, bad)
	}
	y.fact(toneWarn, fmt.Sprintf("%d of %d ready", ready, len(eps)), "", src, to)
	w.podFacts(y, bad, "It would be ready if")
	if len(bare) > 0 {
		y.fact(toneWarn, whyList(bare, 4)+plural(len(bare), " is", " are")+" not ready", "No pod on the board has this address", src, "")
		if len(bad) == 0 {
			y.fix("It would be ready if", "whatever answers at "+whyList(bare, 4)+" is well again")
		}
	}
	return y
}

// k8sStaleLease is when a lease nobody renews means that its holder is gone.
const k8sStaleLease = 2 * time.Minute

func (w *k8sWhyer) lease(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{Healthy: true}
	var s struct{ RenewTime string }
	json.Unmarshal(it.Spec, &s)
	holder := k8sLeaseHolder(it)
	if holder == "" {
		y.Lead = "Nobody holds it."
		return y
	}
	y.Lead = holder + " holds it: that one is in charge."
	tone, to := toneOK, ""
	if d, ok := w.since(s.RenewTime); ok && d > k8sStaleLease {
		y.Lead = holder + " held it last and no longer renews it."
		tone = toneWarn
	}
	if n := w.nodeOf(holder); n != nil && it.Metadata.Namespace == "kube-node-lease" {
		to = k8sUID(n.it)
		y.Lead = "Node " + holder + " renews it to say that it is alive."
		if n.lost() {
			y.Healthy, tone = false, toneBad
			y.Lead = "Node " + holder + " no longer renews it, which is how the cluster knows that the node does not answer."
			y.fix(fixReady, "node "+holder+" answers again")
		}
	} else if p := w.m.find("Pod", it.Metadata.Namespace, holder); p != nil {
		to = k8sUID(p)
	}
	y.fact(tone, "Held by "+holder, "", w.src("lease, renewed", s.RenewTime), to)
	return y
}

// hasKind says whether the moment holds any object of a kind: only then does a missing one mean
// that it does not exist.
func (w *k8sWhyer) hasKind(kind string) bool { return len(w.m.ofKind(kind)) > 0 }

func (w *k8sWhyer) ingress(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{Healthy: true, Lead: "It lets traffic in, and all its Services answer."}
	var s struct {
		DefaultBackend *whyBackend
		TLS            []struct{ SecretName string }
		Rules          []struct {
			HTTP struct {
				Paths []struct{ Backend whyBackend }
			}
		}
	}
	json.Unmarshal(it.Spec, &s)
	backs := map[string]bool{}
	add := func(b whyBackend) {
		if n := orDefault(b.Service.Name, b.ServiceName); n != "" {
			backs[n] = true
		}
	}
	if s.DefaultBackend != nil {
		add(*s.DefaultBackend)
	}
	for _, r := range s.Rules {
		for _, p := range r.HTTP.Paths {
			add(p.Backend)
		}
	}
	ns := it.Metadata.Namespace
	for _, n := range sortedBoolKeys(backs) {
		svc := w.m.find("Service", ns, n)
		if svc == nil {
			y.fact(toneBad, "Service "+n+" does not exist", "The Ingress names it, and namespace "+ns+" has none of that name", "ingress spec", "")
			y.fix("It would work if", "Service "+n+" is made in namespace "+ns)
			if y.Healthy {
				y.Healthy, y.Lead = false, "It sends traffic to Service "+n+", which does not exist."
			}
			continue
		}
		up := w.why(k8sUID(svc))
		if up == nil || up.Healthy {
			y.fact(toneOK, "Service "+n+" answers", "", "the Service's own reading", k8sUID(svc))
			continue
		}
		y.fact(toneWarn, "Service "+n, up.Lead, "the Service's own reading", k8sUID(svc))
		y.fix("It would work if", up.Fixes...)
		if y.Healthy {
			y.Healthy, y.Lead = false, "It sends traffic to Service "+n+": "+whyTail(up.Lead)+"."
		}
	}
	for _, t := range s.TLS {
		if t.SecretName == "" || !w.hasKind("Secret") || w.m.find("Secret", ns, t.SecretName) != nil {
			continue
		}
		y.fact(toneBad, "Secret "+t.SecretName+" does not exist", "Its certificate should be in there", "ingress spec.tls", "")
		y.fix("It would work if", "Secret "+t.SecretName+" is made in namespace "+ns)
		if y.Healthy {
			y.Healthy, y.Lead = false, "It has no certificate: Secret "+t.SecretName+" does not exist."
		}
	}
	return y
}

type whyBackend struct {
	Service     struct{ Name string }
	ServiceName string // extensions/v1beta1
}

func (w *k8sWhyer) autoscaler(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	var s struct {
		ScaleTargetRef struct{ Kind, Name string }
		MaxReplicas    int
	}
	json.Unmarshal(it.Spec, &s)
	var st struct{ CurrentReplicas, DesiredReplicas int }
	json.Unmarshal(it.Status, &st)
	conds := whyConditions(it)
	active, _ := whyCondition(conds, "ScalingActive")
	able, _ := whyCondition(conds, "AbleToScale")
	limited, _ := whyCondition(conds, "ScalingLimited")
	target := s.ScaleTargetRef.Kind + " " + s.ScaleTargetRef.Name
	t := w.m.find(s.ScaleTargetRef.Kind, it.Metadata.Namespace, s.ScaleTargetRef.Name)
	say := func(c whyCond, tone string) {
		y.raw(c.Message)
		y.fact(tone, whyWords(c.Reason), whyCut(c.Message, 240), w.src("autoscaler condition "+c.Type, c.At), "")
	}
	switch {
	case able.Status == "False" && t == nil && w.hasKind(s.ScaleTargetRef.Kind):
		y.Lead = "It cannot scale " + target + ", which does not exist."
		say(able, toneBad)
		y.fix("It would scale if", target+" exists")
	case able.Status == "False":
		y.Lead = "It cannot scale " + target + whyColon(whyCut(able.Message, 160)) + "."
		say(able, toneBad)
	case active.Status == "False" && active.Reason == "ScalingDisabled":
		y.Healthy = true
		y.Lead = "It is off, because " + target + " is scaled to 0."
		say(active, toneDone)
	case active.Status == "False":
		y.Lead = "It does not scale, because it cannot read how busy the pods of " + s.ScaleTargetRef.Name + " are."
		say(active, toneBad)
		if whyHas(active.Message, "missing request") {
			y.Lead = "It does not scale, because the pods of " + s.ScaleTargetRef.Name + " do not say how much they ask for."
			y.fix("It would scale if", "every container of "+target+" has a request for what is measured")
		} else {
			y.fix("It would scale if", "the metrics server runs and answers", "the metric it names exists")
		}
	case limited.Status == "True" && limited.Reason == "TooManyReplicas":
		y.Lead = fmt.Sprintf("It wants more pods than its maximum of %d.", s.MaxReplicas)
		say(limited, toneWarn)
		y.fix("It would add more if", "its maximum is higher")
	case st.DesiredReplicas != st.CurrentReplicas:
		y.Lead = fmt.Sprintf("It is scaling %s from %d to %d.", target, st.CurrentReplicas, st.DesiredReplicas)
		y.fact(toneWarn, fmt.Sprintf("%d of %d pods", st.CurrentReplicas, st.DesiredReplicas), "", "autoscaler status", whyUIDOf(t))
	default:
		y.Healthy = true
		y.Lead = fmt.Sprintf("It keeps %s at %s.", target, whyCount(st.CurrentReplicas, "pod", "pods"))
		y.fact(toneOK, whyCount(st.CurrentReplicas, "pod", "pods"), "", "autoscaler status", whyUIDOf(t))
	}
	return y
}

// ---------------------------------------------------------------- cert-manager

// issuerFact quotes the issuer of a certificate when it is what holds it up. It returns its sentence.
func (w *k8sWhyer) issuerFact(y *k8sWhy, it *k3dRawItem) string {
	var s struct {
		IssuerRef struct{ Kind, Name, Group string }
	}
	json.Unmarshal(it.Spec, &s)
	kind, ns := orDefault(s.IssuerRef.Kind, "Issuer"), it.Metadata.Namespace
	if kind == "ClusterIssuer" {
		ns = ""
	}
	if s.IssuerRef.Name == "" || (s.IssuerRef.Group != "" && s.IssuerRef.Group != "cert-manager.io") {
		return ""
	}
	i := w.m.find(kind, ns, s.IssuerRef.Name)
	if i == nil {
		if !w.hasKind("Issuer") && !w.hasKind("ClusterIssuer") {
			return "" // the kind is not on the board, so nothing follows from it
		}
		y.fact(toneBad, kind+" "+s.IssuerRef.Name+" does not exist", "It should sign the certificate", "spec.issuerRef", "")
		y.fix(fixReady, kind+" "+s.IssuerRef.Name+" is made")
		return "its issuer " + s.IssuerRef.Name + " does not exist"
	}
	up := w.why(k8sUID(i))
	if up == nil || up.Healthy {
		return ""
	}
	y.fact(toneBad, kind+" "+s.IssuerRef.Name, up.Lead, "the issuer's own reading", k8sUID(i))
	y.fix(fixReady, up.Fixes...)
	return "its issuer " + s.IssuerRef.Name + " is not ready: " + whyTail(up.Lead)
}

func (w *k8sWhyer) certificate(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	var st struct {
		NotAfter               string
		FailedIssuanceAttempts int
	}
	json.Unmarshal(it.Status, &st)
	conds := whyConditions(it)
	ready, _ := whyCondition(conds, "Ready")
	issuing, _ := whyCondition(conds, "Issuing")
	y.raw(ready.Message, issuing.Message)
	left := time.Duration(0)
	if t := whyTime(st.NotAfter); !t.IsZero() {
		left = t.Sub(w.m.At)
	}
	valid := func() {
		if st.NotAfter == "" {
			return
		}
		if left > 0 {
			y.fact("", "The one in use is valid for "+whyDur(left)+" more", "", "certificate status.notAfter", "")
		} else {
			y.fact(toneBad, "The one in use has expired", "", w.src("certificate status.notAfter", st.NotAfter), "")
		}
	}
	if ready.Status == "True" && issuing.Status != "True" && st.FailedIssuanceAttempts == 0 {
		y.Healthy = true
		y.Lead = "The certificate is there and valid."
		valid()
		return y
	}
	why := w.issuerFact(y, it)
	for _, r := range w.related(k8sUID(it), edgeOwns, "CertificateRequest", false) {
		if up := w.why(k8sUID(r)); up != nil && !up.Healthy {
			y.fact(toneWarn, "Request "+r.Metadata.Name, up.Lead, w.src("certificate request, made", r.Metadata.CreationTimestamp), k8sUID(r))
			why = orDefault(why, whyTail(up.Lead))
			y.raw(up.Raw...)
		}
	}
	last := issuing.Message
	switch {
	case ready.Status == "True" && issuing.Status == "True":
		y.Lead = "The certificate is being renewed" + whyColon(why) + "."
	case ready.Status == "True":
		y.Lead = "The certificate is valid, but renewing it failed" + whyColon(orDefault(why, whyCut(last, 160))) + "."
	case issuing.Status == "True" && st.FailedIssuanceAttempts == 0, ready.Status == "":
		y.Lead = "The certificate is being issued" + whyColon(why) + "."
	default:
		y.Lead = "There is no certificate" + whyColon(orDefault(why, whyCut(orDefault(last, ready.Message), 160))) + "."
	}
	if ready.Status != "True" && ready.Status != "" {
		y.fact(toneWarn, orDefault(whyWords(ready.Reason), "Not ready"), whyCut(ready.Message, 240), w.src("certificate condition Ready", ready.At), "")
	}
	if n := st.FailedIssuanceAttempts; n > 0 {
		y.fact(toneBad, "It failed "+whyTimes(n), whyCut(last, 240), w.src("certificate condition Issuing", issuing.At), "")
	}
	valid()
	y.fix(fixReady, "its issuer signs it")
	return y
}

func (w *k8sWhyer) certRequest(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	conds := whyConditions(it)
	for _, c := range conds {
		y.raw(c.Message)
	}
	src := func(c whyCond) string { return w.src("certificate request condition "+c.Type, c.At) }
	if c, _ := whyCondition(conds, "Denied"); c.Status == "True" {
		y.Lead = "It was denied" + whyColon(whyCut(c.Message, 160)) + "."
		y.fact(toneBad, "Denied", whyCut(c.Message, 240), src(c), "")
		return y
	}
	if c, _ := whyCondition(conds, "InvalidRequest"); c.Status == "True" {
		y.Lead = "The request is not valid" + whyColon(whyCut(c.Message, 160)) + "."
		y.fact(toneBad, "Not valid", whyCut(c.Message, 240), src(c), "")
		return y
	}
	c, _ := whyCondition(conds, "Ready")
	switch {
	case c.Status == "True":
		y.Healthy = true
		y.Lead = "The certificate was signed."
		y.fact(toneDone, "Signed", "", src(c), "")
	case c.Reason == "Failed":
		y.Lead = "Signing failed" + whyColon(whyCut(c.Message, 160)) + "."
		y.fact(toneBad, "Failed", whyCut(c.Message, 240), src(c), "")
		w.issuerFact(y, it)
	default:
		why := w.issuerFact(y, it)
		y.Lead = "It waits to be signed" + whyColon(orDefault(why, whyCut(c.Message, 160))) + "."
		y.fact(toneWarn, "Not signed yet", whyCut(c.Message, 240), src(c), "")
		y.fix(fixReady, "its issuer signs it")
	}
	return y
}

func (w *k8sWhyer) issuer(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	c, _ := whyCondition(whyConditions(it), "Ready")
	y.raw(c.Message)
	src := w.src("issuer condition Ready", c.At)
	if c.Status == "True" {
		y.Healthy = true
		y.Lead = "It is ready to sign certificates."
		y.fact(toneOK, "Ready", whyCut(c.Message, 200), src, "")
		return y
	}
	if c.Status == "" {
		y.Lead = "It has not been checked yet."
		y.fact(toneWarn, "No answer from cert-manager yet", "", w.src("issuer, made", it.Metadata.CreationTimestamp), "")
		y.fix(fixReady, "cert-manager is running")
		return y
	}
	y.Lead = "It cannot sign" + whyColon(whyCut(c.Message, 160)) + "."
	var s struct{ CA struct{ SecretName string } }
	json.Unmarshal(it.Spec, &s)
	if n := s.CA.SecretName; n != "" && whyHas(c.Message, "not found") {
		y.Lead = "It cannot sign, because Secret " + n + " with its authority does not exist."
		y.fix(fixReady, "Secret "+n+" exists and holds the authority's certificate and key")
	}
	y.fact(toneBad, orDefault(whyWords(c.Reason), "Not ready"), whyCut(c.Message, 240), src, "")
	return y
}

// ---------------------------------------------------------------- snapshots

func (w *k8sWhyer) snapshot(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	var s struct {
		VolumeSnapshotClassName string
		Source                  struct{ PersistentVolumeClaimName string }
	}
	json.Unmarshal(it.Spec, &s)
	var st struct {
		ReadyToUse *bool
		Error      *struct{ Message, Time string }
	}
	json.Unmarshal(it.Status, &st)
	made := w.src("snapshot, made", it.Metadata.CreationTimestamp)
	claim := s.Source.PersistentVolumeClaimName
	switch {
	case st.Error != nil:
		y.Lead = "It could not be taken" + whyColon(whyCut(st.Error.Message, 160)) + "."
		y.fact(toneBad, "Failed", whyCut(st.Error.Message, 240), w.src("snapshot status.error", st.Error.Time), "")
		y.raw(st.Error.Message)
	case st.ReadyToUse != nil && *st.ReadyToUse:
		y.Healthy = true
		y.Lead = "It is taken and can be used."
		y.fact(toneOK, "Ready to use", "", made, "")
		return y
	default:
		y.Lead = "It is being taken."
		y.fact(toneWarn, "Not ready to use yet", "", made, "")
		y.fix(fixFinish, "the storage driver finishes it")
	}
	if claim != "" && w.hasKind("PersistentVolumeClaim") {
		if c := w.m.find("PersistentVolumeClaim", it.Metadata.Namespace, claim); c == nil {
			y.Lead = "It cannot be taken: claim " + claim + " does not exist."
			y.fact(toneBad, "Claim "+claim+" does not exist", "", "snapshot spec.source", "")
			y.Fixes = nil
			y.fix(fixFinish, "claim "+claim+" exists")
		} else if up := w.why(k8sUID(c)); up != nil && !up.Healthy {
			y.fact(toneWarn, "Claim "+claim, up.Lead, "the claim's own reading", k8sUID(c))
		}
	}
	if n := s.VolumeSnapshotClassName; n != "" && w.hasKind("VolumeSnapshotClass") && w.m.find("VolumeSnapshotClass", "", n) == nil {
		y.Lead = "It cannot be taken: snapshot class " + n + " does not exist."
		y.fact(toneBad, "Snapshot class "+n+" does not exist", "", "snapshot spec", "")
		y.Fixes = nil
		y.fix(fixFinish, "snapshot class "+n+" is made")
	}
	return y
}
