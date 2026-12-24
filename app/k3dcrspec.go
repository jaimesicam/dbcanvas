package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// k3dcrspec.go: a K3D frame that is given its custom resource's whole spec (frame.K3DCRSpec), in
// place of the one the operator's cr.yaml ships. Operator Summary's "Deploy a copy" (opscopy.go)
// writes it from a capture; a stack file can be given one by hand.
//
// The spec takes the place of the shipped one instead of being laid over it: a setting cr.yaml ships
// and the given spec does not have must not appear on the copy. What only the deploy can know is put
// back afterwards (k3dCRGrafts): the names of the Secrets DBCanvas made, the SeaweedFS storage, PMM
// and its token's Secret, the certificate issuer, and a replication link.

// everestDBKind is the custom resource a given spec becomes on OpenEverest, which creates none itself.
const (
	everestDBAPIVersion = "everest.percona.com/v1alpha1"
	everestDBKind       = "DatabaseCluster"
)

func k3dHasCRSpec(f designFrame) bool {
	s := strings.TrimSpace(string(f.K3DCRSpec))
	return s != "" && s != "null" && s != "{}"
}

// k3dCRSpecIssues validates the option.
func k3dCRSpecIssues(f designFrame) []issue {
	if !k3dHasCRSpec(f) {
		return nil
	}
	if strings.TrimSpace(f.K3DOperator) == "" {
		return []issue{{Level: "warning", Message: "K3D cluster " + f.Label + " is given a custom resource (k3dCrSpec) and runs no operator, so nothing reads it"}}
	}
	var spec map[string]any
	if err := json.Unmarshal(f.K3DCRSpec, &spec); err != nil {
		return []issue{{Level: "error", Message: "K3D cluster " + f.Label + ": k3dCrSpec has to be the custom resource's spec, as a mapping"}}
	}
	for _, k := range []string{"apiVersion", "spec"} {
		if _, ok := spec[k]; ok {
			return []issue{{Level: "error", Message: "K3D cluster " + f.Label + ": k3dCrSpec is what stands under spec: in the custom resource, without apiVersion, kind, metadata and spec themselves"}}
		}
	}
	return nil
}

// k3dCRWithSpec puts the frame's spec into the custom resource about to be applied. Without one, cr
// comes back as it is.
func k3dCRWithSpec(cr []byte, frame designFrame, logln func(string)) ([]byte, error) {
	if !k3dHasCRSpec(frame) {
		return cr, nil
	}
	var doc, spec map[string]any
	if err := yaml.Unmarshal(cr, &doc); err != nil {
		return nil, fmt.Errorf("read the operator's custom resource: %w", err)
	}
	if err := json.Unmarshal(frame.K3DCRSpec, &spec); err != nil {
		return nil, fmt.Errorf("read k3dCrSpec: %w", err)
	}
	shipped, _ := doc["spec"].(map[string]any)
	put := k3dCRGrafts(frame, shipped, spec)
	doc["spec"] = spec
	out, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	head := "# The spec is the stack's own (k3dCrSpec), in place of the one the operator ships.\n"
	if frame.K3DCopyOf != "" {
		head += "# A copy of " + strings.ReplaceAll(frame.K3DCopyOf, "\n", " ") + ".\n"
	}
	if len(put) > 0 {
		head += "# Filled in by DBCanvas: " + strings.Join(put, ", ") + ".\n"
	}
	logln("the custom resource is the stack's own (k3dCrSpec), not the shipped cr.yaml" +
		map[bool]string{true: "; filled in: " + strings.Join(put, ", "), false: ""}[len(put) > 0])
	return append([]byte(head), out...), nil
}

// crMap is the map at a path, made when it is not there.
func crMap(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		next, ok := m[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[k] = next
		}
		m = next
	}
	return m
}

// crMerge lays src over dst: maps key by key, anything else whole.
func crMerge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				crMerge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

// k3dCRGrafts carries what the deploy decided from the transformed cr.yaml into the given spec, and
// answers with the names of the fields.
func k3dCRGrafts(frame designFrame, shipped, spec map[string]any) (put []string) {
	take := func(p string) {
		v := opsAt(shipped, p)
		if v == nil {
			return
		}
		keys := strings.Split(p, ".")
		at := crMap(spec, keys[:len(keys)-1]...)
		last := keys[len(keys)-1]
		if vm, ok := v.(map[string]any); ok {
			if am, ok := at[last].(map[string]any); ok {
				crMerge(am, vm)
				put = append(put, p)
				return
			}
		}
		at[last] = v
		put = append(put, p)
	}
	op := frame.K3DOperator

	// The store of this stack, beside any storage of the spec's own.
	if st, ok := opsAt(shipped, "backup.storages").(map[string]any); ok && (op == "pxc" || op == "ps" || op == "psmdb") {
		for _, name := range []string{crStorageName, crBinlogStorageName} {
			if st[name] != nil {
				crMap(spec, "backup", "storages")[name] = st[name]
				put = append(put, "backup.storages."+name)
			}
		}
		if crMap(spec, "backup")["image"] == nil && st[crStorageName] != nil {
			take("backup.image")
		}
	}
	// PMM is the stack's node or nothing.
	if on, _ := opsAt(shipped, "pmm.enabled").(bool); on && frame.PMMNodeID != "" {
		for _, k := range []string{"enabled", "serverHost", "secret", "image"} {
			take("pmm." + k)
		}
	}
	// Certificates from an Issuer DBCanvas made, and the host names in them.
	for _, k := range []string{"tls.issuerConf", "tls.SANs"} {
		take(k)
	}
	if frame.K3DStorage == "ceph" {
		take("enableVolumeExpansion")
		take("storageScaling")
	}

	switch op {
	case "pxc":
		take("secretsName")
		if frame.K3DVaultEncryption {
			take("vaultSecretName")
		}
		take("pxc.replicationChannels")
		if frame.K3DPITR {
			take("backup.pitr")
		}
	case "ps":
		take("secretsName")
		take("sslSecretName")
	case "psmdb":
		take("secrets")
		if frame.K3DVaultEncryption {
			sec := func(from, to map[string]any) {
				a, b := crYAMLMap(from["configuration"]), crYAMLMap(to["configuration"])
				if a["security"] == nil {
					return
				}
				crMerge(crMap(b, "security"), crMap(a, "security"))
				if y, err := yaml.Marshal(b); err == nil {
					to["configuration"] = string(y)
				}
			}
			ship := opsList(shipped["replsets"])
			for _, rs := range opsList(spec["replsets"]) {
				if len(ship) > 0 {
					sec(ship[0], rs)
				}
			}
			if a, ok := opsAt(shipped, "sharding.configsvrReplSet").(map[string]any); ok {
				if b, ok := opsAt(spec, "sharding.configsvrReplSet").(map[string]any); ok {
					sec(a, b)
				}
			}
			put = append(put, "the vault of mongod's configuration")
		}
		ship := opsList(shipped["replsets"])
		if rs := opsList(spec["replsets"]); len(ship) > 0 && len(rs) > 0 && ship[0]["splitHorizons"] != nil {
			rs[0]["splitHorizons"] = ship[0]["splitHorizons"]
			put = append(put, "replsets[0].splitHorizons")
		}
	case "pg", "pgo":
		// The users whose Secrets DBCanvas made beforehand: the superuser, and the application user
		// everything here connects as.
		have := map[string]bool{}
		users, _ := spec["users"].([]any)
		for _, u := range opsList(spec["users"]) {
			have[opsText1(u["name"])] = true
		}
		for _, u := range opsList(shipped["users"]) {
			if !have[opsText1(u["name"])] {
				users = append(users, u)
				put = append(put, "users: "+opsText1(u["name"]))
			}
		}
		if len(users) > 0 {
			spec["users"] = users
		}
		ship := opsList(opsAt(shipped, "backups.pgbackrest.repos"))
		if len(ship) > 0 && ship[0]["s3"] != nil {
			take("backups.pgbackrest.configuration")
			take("backups.pgbackrest.global")
			br := crMap(spec, "backups", "pgbackrest")
			repos, _ := br["repos"].([]any)
			found := false
			for _, r := range opsList(br["repos"]) {
				if opsText1(r["name"]) == opsText1(ship[0]["name"]) && r["volume"] == nil {
					r["s3"], found = ship[0]["s3"], true
				} else if opsText1(r["name"]) == opsText1(ship[0]["name"]) {
					delete(r, "volume")
					r["s3"], found = ship[0]["s3"], true
				}
			}
			if !found {
				br["repos"] = append([]any{ship[0]}, repos...)
			}
			put = append(put, "backups.pgbackrest.repos: repo1")
		} else {
			// No S3 here: a repository with nothing behind it gets a volume.
			var vol any
			if len(ship) > 0 {
				vol = ship[0]["volume"]
			}
			for _, r := range opsList(opsAt(spec, "backups.pgbackrest.repos")) {
				if r["volume"] == nil && r["s3"] == nil && r["gcs"] == nil && r["azure"] == nil && vol != nil {
					r["volume"] = vol
					put = append(put, "backups.pgbackrest.repos: a volume for "+opsText1(r["name"]))
				}
			}
		}
		take("standby")
		if frame.K3DTLSHosts {
			for _, k := range []string{"secrets.customTLSSecret", "secrets.customReplicationTLSSecret", "secrets.customRootCATLSSecret", "proxy.pgBouncer.customTLSSecret"} {
				take(k)
			}
		}
		if frame.K3DPGTDE {
			take("extensions.pg_tde")
		}
		if frame.K3DPGOMonitoring {
			take("monitoring")
		}
		if frame.K3DPgVector {
			take("databaseInitSQL")
			take("extensions.builtin")
		}
	case "cnpg":
		take("plugins")
	}
	sort.Strings(put)
	return put
}

// crYAMLMap reads a configuration written as YAML text inside a field; empty when it is none.
func crYAMLMap(v any) map[string]any {
	m := map[string]any{}
	if s, ok := v.(string); ok {
		if yaml.Unmarshal([]byte(s), &m) != nil || m == nil {
			m = map[string]any{}
		}
	}
	return m
}

// everestDBManifest is the DatabaseCluster a given spec becomes.
func everestDBManifest(name, ns string, spec json.RawMessage) ([]byte, error) {
	var s map[string]any
	if err := json.Unmarshal(spec, &s); err != nil {
		return nil, fmt.Errorf("read k3dCrSpec: %w", err)
	}
	return yaml.Marshal(map[string]any{"apiVersion": everestDBAPIVersion, "kind": everestDBKind,
		"metadata": map[string]any{"name": name, "namespace": ns}, "spec": s})
}

// kubectlApplyCR applies a custom resource. One written from a given spec may hold a field this
// release's CRD does not have (the spec comes from another version): kubectl would refuse the whole
// document, so it is asked to warn instead, and every field it left out is said in the log.
func (a *App) kubectlApplyCR(ctx context.Context, serverID, ns string, frame designFrame, manifest []byte, logln func(string)) error {
	if !k3dHasCRSpec(frame) {
		return a.kubectlApply(ctx, serverID, ns, manifest)
	}
	args := []string{"kubectl", "apply", "--validate=warn", "-f", "-"}
	if ns != "" {
		args = append(args, "-n", ns)
	}
	res, err := a.engCtx(ctx).ExecInput(ctx, serverID, "", args, []string{"KUBECONFIG=" + k8sKubeconfig}, bytes.TrimSpace(manifest))
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("kubectl apply: %s", strings.TrimSpace(res.Stderr+res.Stdout))
	}
	for _, l := range strings.Split(res.Stderr, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "Warning:") {
			logln("left out by this release: " + strings.TrimSpace(strings.TrimPrefix(l, "Warning:")))
		}
	}
	return nil
}
