package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// k8skinds.go: the rules for the kinds beside the workloads (who is served, who leads, what lets
// traffic in, certificates, snapshots), and which operators a cluster has when nobody said so.
//
// The three rules of k3dstates.go hold: one object at a time, toned by its own status only. No
// rule reads a clock, so a certificate is red when it says it expired, never because of its date.

// k8sBuiltinGroup says whether an API group is Kubernetes' own. A kind outside them can share a
// built-in's name (Knative has a Service) and is not read by the built-in's rule.
func k8sBuiltinGroup(g string) bool {
	switch g {
	case "", "apps", "batch", "policy", "autoscaling", "extensions":
		return true
	}
	return strings.HasSuffix(g, ".k8s.io") && g != "snapshot.storage.k8s.io" && g != "metrics.k8s.io"
}

// k8sKindRules are the rules by "group/kind", lower case.
var k8sKindRules = map[string]func(*k3dStateObj, k3dRawItem){
	"discovery.k8s.io/endpointslice":                k8sSliceState,
	"coordination.k8s.io/lease":                     k8sLeaseState,
	"networking.k8s.io/ingress":                     k8sIngressState,
	"extensions/ingress":                            k8sIngressState,
	"networking.k8s.io/networkpolicy":               k8sPolicyState,
	"autoscaling/horizontalpodautoscaler":           k8sAutoscalerState,
	"storage.k8s.io/storageclass":                   k8sStorageClassState,
	"cert-manager.io/certificate":                   k8sCertificateState,
	"cert-manager.io/certificaterequest":            k8sCertRequestState,
	"cert-manager.io/issuer":                        k8sIssuerState,
	"cert-manager.io/clusterissuer":                 k8sIssuerState,
	"snapshot.storage.k8s.io/volumesnapshot":        k8sSnapshotState,
	"snapshot.storage.k8s.io/volumesnapshotcontent": k8sSnapshotState,
	"snapshot.storage.k8s.io/volumesnapshotclass":   k8sSnapshotClassState,
}

// k8sKindRule finds an object's rule. An object without an apiVersion (an old capture) goes by its kind.
func k8sKindRule(it *k3dRawItem) func(*k3dStateObj, k3dRawItem) {
	g, k := k8sGroupOf(it), strings.ToLower(it.Kind)
	if g != "" {
		return k8sKindRules[g+"/"+k]
	}
	if it.APIVersion == "" {
		for key, f := range k8sKindRules {
			if strings.HasSuffix(key, "/"+k) {
				return f
			}
		}
	}
	return nil
}

// k8sCond is one textbook condition.
type k8sCond struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func k8sConds(status json.RawMessage) map[string]k8sCond {
	var st struct {
		Conditions []k8sCond `json:"conditions"`
	}
	json.Unmarshal(status, &st)
	out := map[string]k8sCond{}
	for _, c := range st.Conditions {
		out[c.Type] = c
	}
	return out
}

func k8sSliceState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		AddressType string `json:"addressType"`
		Ports       []struct {
			Name string `json:"name"`
			Port *int   `json:"port"`
		} `json:"ports"`
	}
	json.Unmarshal(it.Raw, &s)
	ready, waiting, leaving := 0, []string{}, 0
	eps := k8sSliceEndpoints(&it)
	for _, e := range eps {
		switch {
		case e.Ready:
			ready++
		case e.Term:
			leaving++
		default:
			waiting = append(waiting, orDefault(e.Pod, e.IP))
		}
	}
	o.add("Service", it.Metadata.Labels["kubernetes.io/service-name"], "")
	switch {
	case len(eps) == 0:
		// Normal for a Service nobody backs yet, or on purpose: the slice itself is not broken.
		o.Summary = "no addresses"
		o.add("Ready addresses", "0", "")
	case len(waiting) > 0:
		o.Summary = fmt.Sprintf("%d/%d ready", ready, len(eps))
		o.add("Ready addresses", fmt.Sprintf("%d/%d", ready, len(eps)), toneWarn)
	default:
		o.Summary = fmt.Sprintf("%d/%d ready", ready, len(eps))
		o.add("Ready addresses", fmt.Sprintf("%d/%d", ready, len(eps)), toneOK)
	}
	o.add("Not ready", k8sSomeOf(waiting, 3), toneWarn)
	if leaving > 0 {
		o.add("Leaving", strconv.Itoa(leaving), "")
	}
	var ports []string
	for _, p := range s.Ports {
		if p.Port != nil {
			ports = append(ports, strings.TrimSpace(p.Name+" "+strconv.Itoa(*p.Port)))
		}
	}
	o.add("Ports", k8sSomeOf(ports, 4), "")
	if s.AddressType != "IPv4" {
		o.add("Addresses", s.AddressType, "")
	}
}

// k8sSomeOf lists the first few and counts the rest.
func k8sSomeOf(list []string, most int) string {
	if len(list) <= most {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(list[:most], ", "), len(list)-most)
}

// k8sLeaseHolder is a lease's holder without the random part most controllers add: "pod_uuid" → "pod".
func k8sLeaseHolder(it *k3dRawItem) string {
	var s struct {
		HolderIdentity string `json:"holderIdentity"`
	}
	json.Unmarshal(it.Spec, &s)
	if i := strings.LastIndex(s.HolderIdentity, "_"); i > 0 && len(s.HolderIdentity)-i-1 >= 32 {
		return s.HolderIdentity[:i]
	}
	return s.HolderIdentity
}

func k8sLeaseState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		AcquireTime          string `json:"acquireTime"`
		RenewTime            string `json:"renewTime"`
		LeaseDurationSeconds int    `json:"leaseDurationSeconds"`
		LeaseTransitions     int    `json:"leaseTransitions"`
	}
	json.Unmarshal(it.Spec, &s)
	holder := k8sLeaseHolder(&it)
	if holder == "" {
		o.Summary = "not held"
	} else {
		o.Summary = "held by " + holder
	}
	o.add("Holder", holder, "")
	// To the minute: a lease is renewed every few seconds and that is not news.
	if t, err := time.Parse(time.RFC3339Nano, s.RenewTime); err == nil {
		o.add("Renewed", t.UTC().Truncate(time.Minute).Format(time.RFC3339), "")
	}
	o.add("Held since", k8sWholeSecond(s.AcquireTime), "")
	if s.LeaseTransitions > 0 {
		o.add("Times taken over", strconv.Itoa(s.LeaseTransitions), "")
	}
	if s.LeaseDurationSeconds > 0 {
		o.add("Free after", (time.Duration(s.LeaseDurationSeconds)*time.Second).String()+" without renewal", "")
	}
}

func k8sWholeSecond(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format(time.RFC3339)
}

func k8sIngressState(o *k3dStateObj, it k3dRawItem) {
	type backend struct {
		Service *struct {
			Name string `json:"name"`
		} `json:"service"`
		ServiceName string `json:"serviceName"` // extensions/v1beta1
	}
	var s struct {
		ClassName      string   `json:"ingressClassName"`
		DefaultBackend *backend `json:"defaultBackend"`
		TLS            []struct {
			SecretName string `json:"secretName"`
		} `json:"tls"`
		Rules []struct {
			Host string `json:"host"`
			HTTP struct {
				Paths []struct {
					Path    string  `json:"path"`
					Backend backend `json:"backend"`
				} `json:"paths"`
			} `json:"http"`
		} `json:"rules"`
	}
	json.Unmarshal(it.Spec, &s)
	var st struct {
		LoadBalancer struct {
			Ingress []struct{ IP, Hostname string } `json:"ingress"`
		} `json:"loadBalancer"`
	}
	json.Unmarshal(it.Status, &st)
	var hosts, addrs, secrets []string
	svcs := map[string]bool{}
	to := func(b backend) {
		if b.Service != nil {
			svcs[b.Service.Name] = true
		} else if b.ServiceName != "" {
			svcs[b.ServiceName] = true
		}
	}
	if s.DefaultBackend != nil {
		to(*s.DefaultBackend)
	}
	for _, r := range s.Rules {
		hosts = append(hosts, orDefault(r.Host, "any host"))
		for _, p := range r.HTTP.Paths {
			to(p.Backend)
		}
	}
	for _, a := range st.LoadBalancer.Ingress {
		addrs = append(addrs, orDefault(a.IP, a.Hostname))
	}
	for _, t := range s.TLS {
		secrets = append(secrets, orDefault(t.SecretName, "the controller's own certificate"))
	}
	o.Summary = orDefault(k8sSomeOf(hosts, 1), "any host")
	o.add("Hosts", k8sSomeOf(hosts, 3), "")
	o.add("Services", k8sSomeOf(sortedBoolKeys(svcs), 3), "")
	// Some controllers never publish an address, so its absence is said and not coloured.
	o.add("Address", orDefault(k8sSomeOf(addrs, 3), "none published"), "")
	o.add("Class", orDefault(s.ClassName, it.Metadata.Annotations["kubernetes.io/ingress.class"]), "")
	o.add("TLS", k8sSomeOf(secrets, 3), "")
}

// k8sSelectorText is a selector as kubectl prints one.
func k8sSelectorText(s *k8sSelector) string {
	if s == nil || (len(s.MatchLabels) == 0 && len(s.MatchExpressions) == 0) {
		return "every pod in the namespace"
	}
	var parts []string
	for _, k := range sortedKeys(s.MatchLabels) {
		parts = append(parts, k+"="+s.MatchLabels[k])
	}
	for _, e := range s.MatchExpressions {
		switch e.Operator {
		case "In", "NotIn":
			parts = append(parts, fmt.Sprintf("%s %s (%s)", e.Key, strings.ToLower(e.Operator), strings.Join(e.Values, ", ")))
		case "Exists":
			parts = append(parts, e.Key)
		case "DoesNotExist":
			parts = append(parts, "!"+e.Key)
		}
	}
	return strings.Join(parts, ", ")
}

func k8sPolicyState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		PodSelector *k8sSelector      `json:"podSelector"`
		PolicyTypes []string          `json:"policyTypes"`
		Ingress     []json.RawMessage `json:"ingress"`
		Egress      []json.RawMessage `json:"egress"`
	}
	json.Unmarshal(it.Spec, &s)
	in, out := len(s.PolicyTypes) == 0, len(s.Egress) > 0 // what Kubernetes assumes when it is left out
	for _, t := range s.PolicyTypes {
		in, out = in || t == "Ingress", out || t == "Egress"
	}
	say := func(rules []json.RawMessage) string {
		if len(rules) == 0 {
			return "nothing allowed"
		}
		for _, r := range rules {
			if s := strings.TrimSpace(string(r)); s == "{}" || s == "null" {
				return "everything allowed"
			}
		}
		return fmt.Sprintf("only what %d %s", len(rules), plural(len(rules), "rule allows", "rules allow"))
	}
	var sum []string
	o.add("Applies to", k8sSelectorText(s.PodSelector), "")
	if in {
		o.add("Incoming", say(s.Ingress), "")
		sum = append(sum, "incoming")
	}
	if out {
		o.add("Outgoing", say(s.Egress), "")
		sum = append(sum, "outgoing")
	}
	o.Summary = "limits " + strings.Join(sum, " and ") + " traffic"
}

func k8sAutoscalerState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		ScaleTargetRef struct{ Kind, Name string } `json:"scaleTargetRef"`
		MinReplicas    *int                        `json:"minReplicas"`
		MaxReplicas    int                         `json:"maxReplicas"`
	}
	json.Unmarshal(it.Spec, &s)
	var st struct {
		CurrentReplicas int    `json:"currentReplicas"`
		DesiredReplicas int    `json:"desiredReplicas"`
		LastScaleTime   string `json:"lastScaleTime"`
	}
	json.Unmarshal(it.Status, &st)
	low := 1
	if s.MinReplicas != nil {
		low = *s.MinReplicas
	}
	c := k8sConds(it.Status)
	o.Summary = fmt.Sprintf("%d %s", st.CurrentReplicas, plural(st.CurrentReplicas, "replica", "replicas"))
	tone := toneOK
	if st.DesiredReplicas != st.CurrentReplicas {
		tone = toneWarn
		o.Summary = fmt.Sprintf("%d → %d replicas", st.CurrentReplicas, st.DesiredReplicas)
	}
	active := c["ScalingActive"]
	switch {
	case active.Status == "False" && active.Reason == "ScalingDisabled":
		tone = toneDone
		o.Summary = "off: the workload is scaled to 0"
	case active.Status == "False":
		o.Summary = "not scaling"
	}
	o.add("Replicas", fmt.Sprintf("%d, wants %d", st.CurrentReplicas, st.DesiredReplicas), tone)
	o.add("Range", fmt.Sprintf("%d to %d", low, s.MaxReplicas), "")
	if s.ScaleTargetRef.Name != "" {
		o.add("Scales", s.ScaleTargetRef.Kind+"/"+s.ScaleTargetRef.Name, "")
	}
	if active.Status == "False" && active.Reason != "ScalingDisabled" {
		o.add("Scaling", strings.TrimSpace(active.Reason+" "+active.Message), toneBad)
	}
	if a := c["AbleToScale"]; a.Status == "False" {
		o.add("Able to scale", strings.TrimSpace(a.Reason+" "+a.Message), toneBad)
	}
	if l := c["ScalingLimited"]; l.Status == "True" && l.Reason == "TooManyReplicas" {
		o.add("Limited", "it wants more than its maximum", toneWarn)
	}
	o.add("Last scaled", st.LastScaleTime, "")
}

func k8sStorageClassState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		Provisioner          string `json:"provisioner"`
		ReclaimPolicy        string `json:"reclaimPolicy"`
		VolumeBindingMode    string `json:"volumeBindingMode"`
		AllowVolumeExpansion *bool  `json:"allowVolumeExpansion"`
	}
	json.Unmarshal(it.Raw, &s)
	o.Summary = orDefault(s.Provisioner, "—")
	if it.Metadata.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" ||
		it.Metadata.Annotations["storageclass.beta.kubernetes.io/is-default-class"] == "true" {
		o.Summary = "the default"
		o.add("Default", "yes", "")
	}
	o.add("Provisioner", s.Provisioner, "")
	switch s.VolumeBindingMode {
	case "WaitForFirstConsumer":
		o.add("Makes a volume", "when a pod asks for it", "")
	case "Immediate":
		o.add("Makes a volume", "at once", "")
	}
	o.add("When the claim goes", map[string]string{"Delete": "the volume is deleted", "Retain": "the volume is kept"}[s.ReclaimPolicy], "")
	if s.AllowVolumeExpansion != nil && *s.AllowVolumeExpansion {
		o.add("Can grow", "yes", "")
	} else {
		o.add("Can grow", "no", "")
	}
}

// ---------------------------------------------------------------- cert-manager

func k8sCertificateState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		SecretName  string                      `json:"secretName"`
		DNSNames    []string                    `json:"dnsNames"`
		IPAddresses []string                    `json:"ipAddresses"`
		IssuerRef   struct{ Kind, Name string } `json:"issuerRef"`
		IsCA        bool                        `json:"isCA"`
	}
	json.Unmarshal(it.Spec, &s)
	var st struct {
		NotAfter               string `json:"notAfter"`
		RenewalTime            string `json:"renewalTime"`
		FailedIssuanceAttempts int    `json:"failedIssuanceAttempts"`
	}
	json.Unmarshal(it.Status, &st)
	c := k8sConds(it.Status)
	ready, issuing := c["Ready"], c["Issuing"].Status == "True"
	switch {
	case ready.Status == "True" && issuing:
		o.Summary = "being renewed"
		o.add("Ready", "True, being renewed", toneWarn)
	case ready.Status == "True":
		o.Summary = "ready"
		o.add("Ready", "True", toneOK)
	case ready.Status == "" || (issuing && st.FailedIssuanceAttempts == 0):
		// On its way: the Ready condition is False until the first certificate is signed.
		o.Summary = "being issued"
		o.add("Ready", "being issued", toneWarn)
	default:
		o.Summary = "not ready"
		o.add("Ready", strings.TrimSpace(ready.Status+" "+ready.Reason), toneBad)
		o.add("Says", ready.Message, "")
	}
	if st.FailedIssuanceAttempts > 0 {
		o.add("Failed attempts", strconv.Itoa(st.FailedIssuanceAttempts), toneWarn)
		if m := c["Issuing"]; m.Status == "False" {
			o.add("Last attempt", strings.TrimSpace(m.Reason+" "+m.Message), "")
		}
	}
	o.add("Expires", st.NotAfter, "")
	o.add("Renews", st.RenewalTime, "")
	if s.IssuerRef.Name != "" {
		o.add("Issuer", orDefault(s.IssuerRef.Kind, "Issuer")+"/"+s.IssuerRef.Name, "")
	}
	o.add("Secret", s.SecretName, "")
	o.add("Names", k8sSomeOf(append(append([]string{}, s.DNSNames...), s.IPAddresses...), 3), "")
	if s.IsCA {
		o.add("Signs others", "yes", "")
	}
}

func k8sCertRequestState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		IssuerRef struct{ Kind, Name string } `json:"issuerRef"`
	}
	json.Unmarshal(it.Spec, &s)
	c := k8sConds(it.Status)
	ready := c["Ready"]
	switch {
	case c["Denied"].Status == "True":
		o.Summary = "denied"
		o.add("Denied", strings.TrimSpace(c["Denied"].Reason+" "+c["Denied"].Message), toneBad)
	case c["InvalidRequest"].Status == "True":
		o.Summary = "invalid"
		o.add("Invalid", strings.TrimSpace(c["InvalidRequest"].Reason+" "+c["InvalidRequest"].Message), toneBad)
	case ready.Status == "True":
		o.Summary = "issued"
		o.add("Ready", "True", toneDone)
	case ready.Reason == "Failed":
		o.Summary = "failed"
		o.add("Ready", "False Failed", toneBad)
		o.add("Says", ready.Message, "")
	default:
		o.Summary = "waiting"
		o.add("Ready", strings.TrimSpace(orDefault(ready.Status, "False")+" "+orDefault(ready.Reason, "Pending")), toneWarn)
		o.add("Says", ready.Message, "")
	}
	if s.IssuerRef.Name != "" {
		o.add("Issuer", orDefault(s.IssuerRef.Kind, "Issuer")+"/"+s.IssuerRef.Name, "")
	}
	o.add("For", it.Metadata.Annotations["cert-manager.io/certificate-name"], "")
	o.add("Revision", it.Metadata.Annotations["cert-manager.io/certificate-revision"], "")
}

func k8sIssuerState(o *k3dStateObj, it k3dRawItem) {
	var s map[string]json.RawMessage
	json.Unmarshal(it.Spec, &s)
	how := ""
	for key, name := range map[string]string{"selfSigned": "signs itself", "ca": "a certificate authority in a Secret",
		"acme": "ACME", "vault": "Vault", "venafi": "Venafi"} {
		if _, ok := s[key]; ok {
			how = name
		}
	}
	ready := k8sConds(it.Status)["Ready"]
	switch ready.Status {
	case "True":
		o.Summary = "ready"
		o.add("Ready", "True", toneOK)
	case "":
		o.Summary = "being set up"
		o.add("Ready", "not checked yet", toneWarn)
	default:
		o.Summary = "not ready"
		o.add("Ready", strings.TrimSpace(ready.Status+" "+ready.Reason), toneBad)
		o.add("Says", ready.Message, "")
	}
	o.add("Kind of issuer", how, "")
	var ca struct {
		SecretName string `json:"secretName"`
	}
	json.Unmarshal(s["ca"], &ca)
	o.add("Secret", ca.SecretName, "")
}

// ---------------------------------------------------------------- snapshots

// k8sSnapshotState reads a VolumeSnapshot and the VolumeSnapshotContent behind it.
func k8sSnapshotState(o *k3dStateObj, it k3dRawItem) {
	var s struct {
		ClassName      string                           `json:"volumeSnapshotClassName"`
		DeletionPolicy string                           `json:"deletionPolicy"`
		Driver         string                           `json:"driver"`
		Ref            struct{ Namespace, Name string } `json:"volumeSnapshotRef"`
		Source         struct {
			Claim   string `json:"persistentVolumeClaimName"`
			Content string `json:"volumeSnapshotContentName"`
		} `json:"source"`
	}
	json.Unmarshal(it.Spec, &s)
	var st struct {
		ReadyToUse  *bool           `json:"readyToUse"`
		RestoreSize json.RawMessage `json:"restoreSize"`  // a quantity here, bytes on the content
		Creation    json.RawMessage `json:"creationTime"` // a time here, nanoseconds on the content
		Content     string          `json:"boundVolumeSnapshotContentName"`
		Error       *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(it.Status, &st)
	switch {
	case st.Error != nil:
		o.Summary = "failed"
		o.add("Error", orDefault(st.Error.Message, "no message"), toneBad)
	case st.ReadyToUse != nil && *st.ReadyToUse:
		o.Summary = "ready to use"
		o.add("Ready to use", "yes", toneOK)
	default:
		o.Summary = "being taken"
		o.add("Ready to use", "not yet", toneWarn)
	}
	o.add("Claim", s.Source.Claim, "")
	size := strings.Trim(string(st.RestoreSize), `"`)
	if n, err := strconv.ParseInt(size, 10, 64); err == nil && n > 0 {
		size = humanBytes(float64(n))
	}
	if size != "null" && size != "0" {
		o.add("Size", size, "")
	}
	if at := strings.Trim(string(st.Creation), `"`); at != "null" {
		if n, err := strconv.ParseInt(at, 10, 64); err == nil {
			at = time.Unix(0, n).UTC().Format(time.RFC3339)
		}
		o.add("Taken", at, "")
	}
	if s.Ref.Name != "" {
		o.add("Snapshot", s.Ref.Namespace+"/"+s.Ref.Name, "")
	}
	o.add("Content", orDefault(st.Content, s.Source.Content), "")
	o.add("Class", s.ClassName, "")
	o.add("Driver", s.Driver, "")
	o.add("When it goes", map[string]string{"Delete": "the stored snapshot is deleted", "Retain": "the stored snapshot is kept"}[s.DeletionPolicy], "")
}

func k8sSnapshotClassState(o *k3dStateObj, it k3dRawItem) {
	var s struct{ Driver, DeletionPolicy string }
	json.Unmarshal(it.Raw, &s)
	o.Summary = orDefault(s.Driver, "—")
	o.add("Driver", s.Driver, "")
	o.add("When a snapshot goes", map[string]string{"Delete": "its stored data is deleted", "Retain": "its stored data is kept"}[s.DeletionPolicy], "")
}

// ---------------------------------------------------------------- which operators

// k8sOperatorGroups maps an operator's key (a frame's k3dOperator) to the API groups it serves, in
// the order operators are named. OpenEverest comes first: the others' clusters under it are its own.
var k8sOperatorGroups = []struct {
	Key    string
	Groups []string
}{
	{"everest", []string{"everest.percona.com"}},
	{"pxc", []string{"pxc.percona.com"}},
	{"ps", []string{"ps.percona.com"}},
	{"psmdb", []string{"psmdb.percona.com"}},
	{"pg", []string{"pgv2.percona.com", "upstream.pgv2.percona.com", "pg.percona.com"}},
	{"cnpg", []string{"postgresql.cnpg.io"}},
	{"pgo", []string{"postgres-operator.crunchydata.com"}},
}

func k8sOperatorOfGroup(g string) string {
	for _, o := range k8sOperatorGroups {
		for _, x := range o.Groups {
			if x == g {
				return o.Key
			}
		}
	}
	return ""
}

// k8sSeenOperators is where each operator shows in a moment: operator key → namespaces of its
// custom resources, or of its Deployment while it has none.
func k8sSeenOperators(m *k8sMoment) map[string]map[string]bool {
	seen, byDep := map[string]map[string]bool{}, map[string]map[string]bool{}
	put := func(to map[string]map[string]bool, key, ns string) {
		if to[key] == nil {
			to[key] = map[string]bool{}
		}
		if ns != "" {
			to[key][ns] = true
		}
	}
	for i := range m.Items {
		it := &m.Items[i]
		g := k8sGroupOf(it)
		if key := k8sOperatorOfGroup(g); key != "" {
			// Percona's PostgreSQL operator makes Crunchy's object under its own.
			if key == "pgo" && len(it.Metadata.OwnerReferences) > 0 {
				key = "pg"
			}
			put(seen, key, it.Metadata.Namespace)
			continue
		}
		if g != "apps" || it.Kind != "Deployment" {
			continue
		}
		name, inst := it.Metadata.Name, it.Metadata.Labels["app.kubernetes.io/name"]
		for _, o := range k8sOperatorGroups {
			for _, n := range k8sManagedGroups[o.Groups[0]] {
				// The first name is the operator's own; the rest are chart and bundle spellings, and
				// Crunchy's also lists who else serves its group.
				if o.Key == "pgo" && n != "pgo" {
					continue
				}
				if name == n || inst == n || strings.HasSuffix(name, "-"+n) {
					put(byDep, o.Key, it.Metadata.Namespace)
				}
			}
		}
	}
	for key, ns := range byDep {
		if seen[key] == nil {
			seen[key] = ns
		}
	}
	return seen
}

// k8sOperatorsOf lists the database operators of a moment by key, the frame's own first. A Kubeadm
// cluster, a cluster by kubeconfig and an uploaded capture say nothing else about theirs.
func k8sOperatorsOf(m *k8sMoment) []string {
	seen := k8sSeenOperators(m)
	out := []string{}
	if m.Operator != "" {
		out = append(out, m.Operator)
	}
	for _, o := range k8sOperatorGroups {
		if seen[o.Key] != nil && o.Key != m.Operator {
			out = append(out, o.Key)
		}
	}
	return out
}

// k8sNameOperator fills a moment's operator and namespace from what is in it when the source gave none.
func k8sNameOperator(m *k8sMoment) {
	if m.Operator != "" && m.Namespace != "" {
		return
	}
	seen := k8sSeenOperators(m)
	if m.Operator == "" {
		for _, o := range k8sOperatorGroups {
			if seen[o.Key] != nil {
				m.Operator = o.Key
				break
			}
		}
	}
	if m.Namespace == "" && m.Operator != "" {
		ns := make([]string, 0, len(seen[m.Operator]))
		for n := range seen[m.Operator] {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		if len(ns) > 0 {
			m.Namespace = ns[0]
		}
	}
}

// k8sFoundOperators remembers a cluster's operators for a short while: the source list is read
// again whenever a page opens.
var k8sFoundOperators sync.Map // container id → k8sFound

type k8sFound struct {
	at   time.Time
	keys []string
	ns   string
}

// k8sFindOperators says which database operators a cluster has when its frame does not: from its
// watcher when one runs, else from the definitions it serves and where their clusters are.
func (a *App) k8sFindOperators(ctx context.Context, src, containerID string) (keys []string, namespace string) {
	if w := k8sWatchRunning(src); w != nil {
		w.mu.Lock()
		b := w.board
		w.mu.Unlock()
		if b != nil {
			return b.Operators, b.Namespace
		}
	}
	if v, ok := k8sFoundOperators.Load(containerID); ok && time.Since(v.(k8sFound).at) < time.Minute {
		return v.(k8sFound).keys, v.(k8sFound).ns
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := a.kubectl(ctx, containerID, "get", "customresourcedefinitions", "-o", "name", "--request-timeout=8s")
	if err != nil {
		return nil, ""
	}
	keys, dbs := k8sOperatorsOfCRDs(out)
	if len(dbs) > 0 {
		if out, err := a.kubectl(ctx, containerID, "get", dbs[0], "-A", "--request-timeout=8s", "-o", `jsonpath={.items[*].metadata.namespace}`); err == nil {
			if f := strings.Fields(out); len(f) > 0 {
				sort.Strings(f)
				namespace = f[0]
			}
		}
	}
	k8sFoundOperators.Store(containerID, k8sFound{time.Now(), keys, namespace})
	return keys, namespace
}

// k8sOperatorsOfCRDs reads `kubectl get crd -o name`: the operators, and the resource name of each
// one's database clusters.
func k8sOperatorsOfCRDs(names string) (keys, databases []string) {
	have := map[string]string{} // group → its cluster resource
	groups := map[string]bool{}
	for _, l := range strings.Fields(names) {
		_, n, _ := strings.Cut(l, "/")
		res, g, _ := strings.Cut(n, ".")
		groups[g] = true
		if k8sIsDatabaseKind(strings.TrimSuffix(res, "s")) {
			have[g] = n
		}
	}
	for _, o := range k8sOperatorGroups {
		// Percona's PostgreSQL operator can install Crunchy's group with its own.
		if o.Key == "pgo" && containsStr(keys, "pg") {
			continue
		}
		for _, g := range o.Groups {
			if groups[g] {
				keys = append(keys, o.Key)
				if have[g] != "" {
					databases = append(databases, have[g])
				}
				break
			}
		}
	}
	return keys, databases
}

// k8sLateKinds are the kinds drawn after the custom resources, in this order: what starts folded.
var k8sLateKinds = func() map[string]int {
	out := map[string]int{}
	for i, k := range []string{"horizontalpodautoscaler", "ingress", "networkpolicy", "certificate", "certificaterequest", "issuer",
		"clusterissuer", "volumesnapshot", "volumesnapshotcontent", "volumesnapshotclass", "endpointslice", "lease", "storageclass", "configmap", "secret"} {
		out[k] = i
	}
	return out
}()
