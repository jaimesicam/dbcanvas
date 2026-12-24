package main

import (
	"context"
	"fmt"
	"math"
	"strings"
)

// k3dpsmdb.go — the Percona Operator for MongoDB (PSMDB) on a K3D cluster.
//
// Same strategy as the PXC operator (k3d.go, k3dcr.go): fetch the tag's source into /root on the
// first node, apply deploy/bundle.yaml, then secrets.yaml (renamed, with node passwords), then a
// rewritten deploy/cr.yaml. What differs is the custom resource itself, so PSMDB gets its own
// transform rather than bending crTransform out of shape:
//
//   - cr.yaml is *nested*: replsets is a list, and its members (arbiter, hidden, nonvoting) and the
//     sharding block (configsvrReplSet, mongos) each carry their own affinity/resources/expose. So
//     rules are keyed on the **path** of a line (spec.sharding.mongos.expose.type) rather than on a
//     section plus an indent, which is all PXC's flat cr.yaml needs.
//   - the front end is not a proxy but a *router*: sharding on gives 3 mongos + 3 config servers on
//     top of the replica set (9 pods), so DBCanvas defaults it off and lets the frame turn it on.
//   - the shipped backup storages are entirely commented out, so the SeaweedFS storage is inserted
//     rather than substituted, and nothing references a storage by name (no repointing to do).
//   - the users secret carries MONGODB_*_USER/PASSWORD pairs, and PMM 3's token lives in the same
//     secret under PMM_SERVER_TOKEN (PMM 2's PMM_SERVER_API_KEY is dropped — the operator picks the
//     PMM 2 code path whenever it is present and no token is).

// psmdbOptions drives psmdbTransform.
type psmdbOptions struct {
	Name          string // metadata.name — the MongoDB cluster's name
	Sharding      bool   // true: config servers + mongos routers; false: a plain replica set
	ExposeReplset string // ClusterIP | NodePort | LoadBalancer ("" = leave the section alone)
	ExposeMongos  string //
	PMMHost       string // "" = leave PMM disabled
	S3            *crS3  // nil = no backup storage
	// Vault is data-at-rest encryption keyed to the stack's OpenBao node (nil = unencrypted).
	// It is written in two places that must agree — `spec.secrets.vault` names the credentials
	// Secret, and each replica set's `configuration` carries the mongod `security.vault` block
	// that reads the files out of it. See k3dvault.go.
	Vault *k3dVault
	// Search turns on spec.search (mongot) and swaps spec.image for a PSMDB 8.3 server, which
	// search needs. See k3dsearch.go.
	Search bool
	// Horizons are the replica set's split-horizon names — the host names its certificate carries
	// (from operator 1.22.0) and mongod advertises to a client that dials one. "" = none. See
	// k3dtlshosts.go.
	Horizons string
	// CacheSizeGB is each data-bearing mongod's WiredTiger cache (0 = mongod's own default). The
	// transform comments every resources block out so the pods schedule on a small k3d cluster,
	// and a mongod with no memory limit sizes its cache from the whole host — on a 26 GB Docker VM
	// that is 12 GB for each of three pods inside an 8 GB cluster, which holds until the first
	// heavy write (a ClusterSync clone, a restore) and then starves the node. See psmdbCacheSizeGB.
	CacheSizeGB float64
}

// psmdbCacheSizeGB shares 35% of a K3D frame's memory budget among its data-bearing mongods —
// three for a replica set, six with config servers (mongos keeps no cache) — never below
// mongod's 0.25 GB minimum.
func psmdbCacheSizeGB(memoryGB int, sharding bool) float64 {
	if memoryGB <= 0 {
		memoryGB = 8
	}
	pods := 3.0
	if sharding {
		pods = 6
	}
	gb := float64(memoryGB) * 0.35 / pods
	if gb < 0.25 {
		gb = 0.25
	}
	return math.Floor(gb*100) / 100
}

// psmdbReplsetConfiguration is a replica set's `configuration:` — the mongod settings DBCanvas
// adds: the encryption block (k3dvault.go) and the cache size, in one block because a replica
// set has one configuration key. "" when there is nothing to add.
func psmdbReplsetConfiguration(o psmdbOptions, replset string) string {
	var b strings.Builder
	if o.Vault != nil {
		b.WriteString(psmdbVaultConfiguration(o.Vault, replset))
	} else if o.CacheSizeGB > 0 {
		b.WriteString("configuration: |")
	}
	if o.CacheSizeGB > 0 {
		fmt.Fprintf(&b, "\n  storage:\n    wiredTiger:\n      engineConfig:\n        cacheSizeGB: %g", o.CacheSizeGB)
	}
	return b.String()
}

// psmdbTransform rewrites the operator's cr.yaml for a small k3d cluster. Like crTransform it is
// line-based and forgiving: a key it does not recognise is passed through untouched.
func psmdbTransform(src string, o psmdbOptions) string {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines)+30)

	pvc := newCRPVC()
	path := newYPath()
	commentTo := -1 // >=0: commenting out a resources block until a line dedents to this indent
	// vaultInserted is whether `secrets.vault` has been written, so the shipped commented-out
	// example of the same key further down the block can be marked when we reach it — see the
	// crDuplicateWarning rule below.
	vaultInserted := false
	// searchInserted is the same thing for `search`, inserted beside spec.image, so the shipped
	// commented-out example at the bottom of the file can be marked too.
	searchInserted := false

	for _, ln := range lines {
		ind, commented, body := crLine(ln)
		pvc.update(ind, commented, body)

		// Checked before the commenting-out below, which is usually still running here: the
		// shipped example sits at the very end of the file, right after logcollector's
		// resources block.
		if commented && searchInserted && ind == 2 && body == "search:" {
			out = append(out, crDuplicateWarning("search"))
			out = append(out, ln)
			continue
		}
		if commentTo >= 0 && !commented && body != "" && ind <= commentTo {
			commentTo = -1
		}
		if commentTo >= 0 {
			if commented || body == "" {
				out = append(out, ln)
			} else {
				out = append(out, "#"+ln)
			}
			continue
		}

		key := path.update(ind, commented, body)
		p := path.String()

		// The shipped `#    vault: my-cluster-name-vault`, a few lines below the active one this
		// transform inserted into the same `secrets:` block. Marking it is crTransform's
		// crDuplicateWarning rule, and it is here for the same reason: uncommenting that line is
		// the obvious thing to do when you open cr.yaml in /root, and it would put two `vault`
		// keys in one map — non-strict decoding takes the last one, `--server-side` rejects the
		// document, and either way the file stops saying what it does.
		if commented && vaultInserted && ind == 4 && strings.HasPrefix(body, "vault:") {
			out = append(out, crDuplicateWarning("vault"))
			out = append(out, ln)
			continue
		}
		if commented || body == "" {
			out = append(out, ln)
			continue
		}

		switch {
		// The cluster's name, and everything cr.yaml names after it. `secrets.users` and
		// `secrets.encryptionKey` are spelled out in the shipped file ("my-cluster-name-secrets"),
		// so they do not follow metadata.name on their own — and a users secret the operator cannot
		// find means it quietly generates its own random passwords instead.
		case p == "metadata.name" && o.Name != "":
			out = append(out, "  name: "+o.Name)

		case strings.HasPrefix(p, "spec.secrets.") && o.Name != "" && strings.Contains(body, psmdbShippedName):
			out = append(out, strings.Repeat(" ", ind)+strings.ReplaceAll(body, psmdbShippedName, o.Name))

		// Encryption, half one: the credentials Secret. Inserted at the top of `secrets:` rather
		// than uncommented, because the shipped `#    vault: my-cluster-name-vault` sits below
		// keys this transform rewrites and a comment is not a line we can edit in place here.
		case p == "spec.secrets" && o.Vault != nil:
			out = append(out, ln)
			out = append(out, "    vault: "+o.Vault.Secret)
			vaultInserted = true

		// Encryption, half two: the mongod configuration, once per data-bearing replica set.
		// `size:` is the anchor because it is the first uncommented key of each of them and the
		// shipped `configuration:` is commented out — mongos is deliberately not included, since
		// a router stores no data and has no key to fetch.
		case p == "spec.replsets.size" && (o.Vault != nil || o.CacheSizeGB > 0 || o.Horizons != ""):
			out = append(out, ln)
			if o.Vault != nil || o.CacheSizeGB > 0 {
				out = append(out, crIndent(psmdbReplsetConfiguration(o, o.Name+"-rs0"), ind)...)
			}
			if o.Horizons != "" {
				out = append(out, crIndent(o.Horizons, ind)...)
			}
		case p == "spec.sharding.configsvrReplSet.size" && (o.Vault != nil || o.CacheSizeGB > 0) && o.Sharding:
			out = append(out, ln)
			out = append(out, crIndent(psmdbReplsetConfiguration(o, o.Name+"-cfg"), ind)...)

		// Vector search: a PSMDB 8.3 server (mongot attaches to nothing older) and the
		// operator's spec.search, written right under spec.image so the two read together.
		case p == "spec.image" && o.Search:
			out = append(out, "  image: "+psmdbSearchServerImage)
			out = append(out, crIndent(psmdbSearchBlock(), 2)...)
			searchInserted = true

		// A 1–3 node cluster cannot place one pod per node.
		case key == "antiAffinityTopologyKey":
			out = append(out, strings.Repeat(" ", ind)+`antiAffinityTopologyKey: "none"`)

		// Every CPU/memory request — but never the PVC's storage size.
		case body == "resources:" && !pvc.inside():
			commentTo = ind
			out = append(out, "#"+ln)

		// Sharding: config servers + mongos, or a plain replica set.
		case p == "spec.sharding.enabled":
			out = append(out, fmt.Sprintf("%senabled: %t", strings.Repeat(" ", ind), o.Sharding))

		// Expose. The replset block ships disabled; mongos has a type and no enabled key.
		case p == "spec.replsets.expose.enabled" && o.ExposeReplset != "":
			out = append(out, strings.Repeat(" ", ind)+"enabled: true")
		case p == "spec.replsets.expose.type" && o.ExposeReplset != "":
			out = append(out, strings.Repeat(" ", ind)+"type: "+o.ExposeReplset)
		case p == "spec.sharding.mongos.expose.type" && o.ExposeMongos != "":
			out = append(out, strings.Repeat(" ", ind)+"type: "+o.ExposeMongos)

		// PMM.
		case p == "spec.pmm.enabled" && o.PMMHost != "":
			out = append(out, strings.Repeat(" ", ind)+"enabled: true")
		case p == "spec.pmm.serverHost" && o.PMMHost != "":
			out = append(out, strings.Repeat(" ", ind)+"serverHost: "+o.PMMHost)

		// Backups: cr.yaml ships every storage commented out, so ours is inserted at the top of the
		// backup section (nothing references a storage by name, so there is nothing to repoint).
		case p == "spec.backup" && o.S3 != nil:
			out = append(out, ln)
			out = append(out, crIndent(psmdbSeaweedStorage(o.S3), 4)...)

		default:
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

// psmdbShippedName is the cluster name Percona's cr.yaml and secrets.yaml ship with; every resource
// they name after it has to follow the frame's name instead.
const psmdbShippedName = "my-cluster-name"

// psmdbSeaweedStorage is the one backup storage a PSMDB cluster gets: the stack's SeaweedFS node.
//
// insecureSkipTLSVerify mirrors the PXC storage's verifyTLS: false — the backup pods trust only
// their image's CA bundle and nothing hands them the Intranet CA, and the traffic never leaves the
// stack network. forcePathStyle is required outright: SeaweedFS has no virtual-host bucket
// addressing, and PBM (unlike xbcloud) does not assume path style for a custom endpoint.
func psmdbSeaweedStorage(s *crS3) string {
	block := fmt.Sprintf(`storages:
  %s:
    main: true
    type: s3
    s3:
      bucket: %s
      credentialsSecret: %s
      region: %s
      endpointUrl: %s
      insecureSkipTLSVerify: true`, crStorageName, s.Bucket, s.Secret, s.Region, s.EndpointURL)
	if s.ForcePathStyle {
		block += "\n      forcePathStyle: true"
	}
	return block
}

// psmdbSecretsPasswords maps the users in the operator's deploy/secrets.yaml to DBCanvas's own
// credentials: MONGODB_ADMIN_PASSWORD from the node passwords, like every other MongoDB DBCanvas deploys. The
// usernames the operator ships (userAdmin, clusterAdmin, …) are kept — they are the operator's, and
// renaming them would only make the cluster harder to reason about.
func psmdbSecretsPasswords() map[string]string {
	pw := envOr("MONGODB_ADMIN_PASSWORD", "admin_password")
	return map[string]string{
		"MONGODB_BACKUP_PASSWORD":          pw,
		"MONGODB_DATABASE_ADMIN_PASSWORD":  pw,
		"MONGODB_CLUSTER_ADMIN_PASSWORD":   pw,
		"MONGODB_CLUSTER_MONITOR_PASSWORD": pw,
		"MONGODB_USER_ADMIN_PASSWORD":      pw,
	}
}

// psmdbSecretsTransform rewrites deploy/secrets.yaml before it is applied: the secret is renamed to
// what the CR's `secrets.users` points at, the passwords are the node passwords, and the shipped
// PMM_SERVER_API_KEY is dropped.
//
// That last one is not cosmetic. The operator picks its PMM **2** code path whenever the secret
// carries PMM_SERVER_API_KEY and no PMM_SERVER_TOKEN — so leaving the shipped placeholder in place
// would point PMM 2 sidecars, authenticating with the literal string "apikey", at a PMM 3 server.
func psmdbSecretsTransform(src, clusterName string, pw map[string]string) string {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	inMetadata, inStringData := false, false
	for _, ln := range lines {
		ind, commented, body := crLine(ln)
		if !commented && ind == 0 && body != "" {
			inMetadata = strings.HasPrefix(body, "metadata:")
			inStringData = strings.HasPrefix(body, "stringData:")
			out = append(out, ln)
			continue
		}
		if inMetadata && !commented && ind == 2 && strings.HasPrefix(body, "name:") {
			out = append(out, "  name: "+clusterName+"-secrets")
			continue
		}
		if inStringData && !commented && ind == 2 && strings.Contains(body, ":") {
			key := strings.TrimSpace(strings.SplitN(body, ":", 2)[0])
			if key == "PMM_SERVER_API_KEY" {
				continue // PMM 2's credential: its presence alone selects the PMM 2 sidecar
			}
			if v, ok := pw[key]; ok && v != "" {
				out = append(out, "  "+key+": "+v)
				continue
			}
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}

// ---------------------------------------------------------------- yPath

// yPath tracks the path of the line being read ("spec.sharding.mongos.expose.type"), which is what
// PSMDB's nested cr.yaml needs to be rewritten safely — `expose.type` alone appears under the
// replica set, the config servers and the routers, and they do not all mean the same thing.
//
// List items are transparent: `replsets:` is a list whose one entry is `- name: rs0`, and its keys
// read better as spec.replsets.* than as spec.replsets[0].*.
type yPath struct {
	keys    []string
	indents []int
}

func newYPath() *yPath { return &yPath{} }

// update pops the stack back to the line's indent and pushes the line's own key. It returns the
// line's key ("" for a comment, a blank line, a list item or a scalar).
func (y *yPath) update(ind int, commented bool, body string) string {
	if commented || body == "" {
		return ""
	}
	pop := func(deeperThan int) {
		for len(y.indents) > 0 && y.indents[len(y.indents)-1] >= deeperThan {
			y.indents = y.indents[:len(y.indents)-1]
			y.keys = y.keys[:len(y.keys)-1]
		}
	}
	// A sequence element ("- name: rs0") is transparent: it sits at its parent key's own indent,
	// so popping it the usual way would throw the parent (replsets) away and leave every key of the
	// replica set hanging off "spec.name".
	if strings.HasPrefix(body, "-") {
		pop(ind + 1)
		return ""
	}
	pop(ind)
	key, _, isKey := strings.Cut(body, ":")
	if !isKey || key == "" {
		return "" // a scalar inside a block literal, not a key
	}
	y.keys = append(y.keys, key)
	y.indents = append(y.indents, ind)
	return key
}

// String is the path of the line last passed to update.
func (y *yPath) String() string { return strings.Join(y.keys, ".") }

// ---------------------------------------------------------------- the PSMDB operator

// installPSMDBOperator installs the Percona Operator for MongoDB and creates a cluster on it. The
// order is the same as PXC's, and for the same reasons: bundle (CRDs + operator) → secrets (the
// operator reads them while creating the cluster) → cr.yaml.
func (a *App) installPSMDBOperator(ctx context.Context, st Stack, frame designFrame, doc designDoc, serverID string, cfg *k3dConfig, pr *pxcProg) error {
	tarball, err := a.k3dFetchOperator(ctx, serverID, k3dOperatorRepos["psmdb"], cfg, pr)
	if err != nil {
		return err
	}
	if err := a.k3dApplyBundle(ctx, serverID, "percona-server-mongodb-operator", cfg, pr); err != nil {
		return err
	}
	// The debugger goes on BEFORE the custom resource, so a breakpoint set while the deploy is
	// still running catches the cluster's very first reconcile. Never fatal — see
	// k3dInstallDebugger.
	if k3dDebugOn(frame) {
		a.k3dInstallDebugger(ctx, st, frame, "percona-server-mongodb-operator", tarball, serverID, cfg, pr)
	}
	ns := cfg.Namespace

	// ---- secrets.yaml, BEFORE cr.yaml ----
	pr.phase("Applying secrets.yaml", 82)
	rawSecrets, err := tarFile(tarball, "deploy/secrets.yaml")
	if err != nil {
		return fmt.Errorf("read secrets.yaml from the operator source: %w", err)
	}
	newSecrets := psmdbSecretsTransform(string(rawSecrets), cfg.ClusterName, psmdbSecretsPasswords())
	if err := a.engCtx(ctx).CopyFile(ctx, serverID, cfg.OperatorSrc+"/deploy", "secrets.yaml", 0o600, []byte(newSecrets)); err != nil {
		pr.logln("could not write secrets.yaml back to the source tree: " + err.Error())
	}
	if err := a.kubectlApply(ctx, serverID, ns, []byte(newSecrets)); err != nil {
		return fmt.Errorf("apply secrets.yaml: %w", err)
	}
	pr.logln("secrets.yaml applied as " + cfg.ClusterName + "-secrets (the node passwords: dbcanvas passwords)")

	// ---- the certificate issuer, BEFORE cr.yaml ----
	// Only from psmdbUserIssuerMinVer: an older operator overwrites an Issuer of the configured
	// name with its own CA (k3dissuer.go). Validation refuses the combination; this is the belt.
	var issuer string
	if k3dIssuerOf(frame) != "" && compareVersions(cfg.OperatorVer, psmdbUserIssuerMinVer) < 0 {
		pr.logln("certificate issuer NOT used: operator " + cfg.OperatorVer + " overwrites an Issuer it did not make (fixed in " +
			psmdbUserIssuerMinVer + "), so it issues its own certificates")
	} else if issuer, err = a.k3dProvisionIssuer(ctx, st, frame, doc, serverID, cfg, pr); err != nil {
		return fmt.Errorf("certificate issuer: %w", err)
	}

	// ---- cr.yaml ----
	pr.phase("Applying cr.yaml", 88)
	raw, err := tarFile(tarball, "deploy/cr.yaml")
	if err != nil {
		return fmt.Errorf("read cr.yaml from the operator source: %w", err)
	}
	opts := psmdbOptions{
		Name:          cfg.ClusterName,
		Sharding:      cfg.Sharding,
		ExposeReplset: cfg.ExposeReplset,
		ExposeMongos:  cfg.ExposeMongos,
		CacheSizeGB:   psmdbCacheSizeGB(frame.K3DMemoryGB, cfg.Sharding),
	}
	if !cfg.Sharding {
		opts.ExposeMongos = "" // no routers to expose
	}
	if opts.S3 = a.k3dBackupSecret(ctx, st, frame, serverID, cfg, pr); opts.S3 != nil {
		// forcePathStyle is what makes SeaweedFS work, but an operator whose CRD predates the field
		// rejects the entire custom resource over it (strict decoding) — so the selected version's
		// own CRD is the authority. crd.yaml is part of the source we already downloaded.
		if crd, cerr := tarFile(tarball, "deploy/crd.yaml"); cerr == nil {
			opts.S3.ForcePathStyle = strings.Contains(string(crd), "forcePathStyle")
		}
		if !opts.S3.ForcePathStyle {
			pr.logln("operator " + cfg.OperatorVer + " has no forcePathStyle option — SeaweedFS needs path-style addressing, so backups may fail; use a newer operator")
		}
	}
	// PMM 3's pmm-client sidecars authenticate with a service token, which PSMDB reads from the
	// users secret under PMM_SERVER_TOKEN (that key is also what selects the PMM 3 sidecar).
	opts.PMMHost = a.k3dPMMToken(ctx, st, frame, doc, serverID, cfg.ClusterName+"-secrets", "PMM_SERVER_TOKEN", cfg, pr)

	// Data-at-rest encryption. Fatal if it fails, for the reason installPXCOperator gives: a
	// cluster that says it is encrypted and is not is worse than one that failed to deploy, and
	// WiredTiger establishes encryption when it creates the data files — never afterwards.
	//
	// Gated on the operator version as well as the checkbox. Validation already refuses a design
	// below psmdbVaultMinVer (k3dVaultIssues); this is the belt to that braces, for a design that
	// reached here anyway — writing `secrets.vault` into a CRD that has no such field would leave
	// the cluster unencrypted with every other sign saying otherwise.
	if k3dVaultOn(frame) && psmdbHasVault(cfg.OperatorVer) {
		// No server major: mongod reads `security.vault` from its configuration the same way in
		// every version, so unlike PXC there is no format to choose between.
		v, verr := a.k3dProvisionVault(ctx, st, frame, serverID, "", cfg, pr)
		if verr != nil {
			return fmt.Errorf("data-at-rest encryption: %w", verr)
		}
		opts.Vault = v
		cfg.VaultEncryption = v.Method + " → OpenBao " + v.VaultHost + " (KV v2 mount " + v.Mount + ")"
		keys := cfg.ClusterName + "-rs0"
		if cfg.Sharding {
			keys += " and " + cfg.ClusterName + "-cfg"
		}
		pr.logln("encryption at rest: " + v.Method + " keyed to " + v.VaultHost + ", mount " + v.Mount +
			" (keys " + keys + ", secret " + v.Secret + ")")
	} else if k3dVaultOn(frame) {
		pr.logln("data-at-rest encryption skipped: operator " + cfg.OperatorVer +
			" has no spec.secrets.vault (added in " + psmdbVaultMinVer + ") — the cluster is NOT encrypted")
	}

	// Vector search. Gated on the operator version as well as the checkbox, like encryption:
	// validation refuses the design below psmdbSearchMinVer (k3dSearchIssues), and an older CRD
	// has no spec.search — the API server would prune it and the cluster would come up without
	// mongot while the canvas said otherwise.
	exposeMode := ""
	if frame.K3DVectorSearch && psmdbHasSearch(cfg.OperatorVer) {
		opts.Search = true
		switch exposeMode = psmdbSearchExposeMode(true, cfg.Sharding, opts.ExposeReplset); exposeMode {
		case "nodeport":
			opts.ExposeReplset = "NodePort" // see psmdbSearchExposeMode
		case "none":
			opts.ExposeReplset = ""
		}
		cfg.VectorSearch = "mongot " + psmdbSearchImage + " on " + psmdbSearchServerImage
		pr.logln("vector search: spec.search on (" + psmdbSearchImage + "), server image " + psmdbSearchServerImage +
			" — one mongot StatefulSet per data-bearing replica set (" + cfg.ClusterName + "-rs0-search)")
	} else if frame.K3DVectorSearch {
		pr.logln("vector search skipped: operator " + cfg.OperatorVer + " has no spec.search (added in " +
			psmdbSearchMinVer + ") — the cluster has NO mongot")
	}

	// Host names: split horizons, for a replica set whose pods have LoadBalancer addresses to
	// publish them at. Validation says why any of the other cases gets none.
	if k3dTLSHostsOn(frame) && !cfg.Sharding && strings.EqualFold(opts.ExposeReplset, "LoadBalancer") &&
		compareVersions(cfg.OperatorVer, psmdbHorizonMinVer) >= 0 {
		opts.Horizons = psmdbSplitHorizons(cfg.ClusterName, envOr("DOMAIN", "example.net"))
		cfg.TLSHostsInCert = true
	}
	newCR := psmdbTransform(string(raw), opts)
	// mode is the operator's default, written out because the section is being created.
	newCR = k3dCRIssuer(newCR, string(raw), issuer, nil, cfg, pr.logln, "mode: preferTLS")
	newCR = k3dStorageCR(newCR, frame, cfg.Operator, cfg.OperatorVer, pr.logln)
	crOut, err := k3dCRWithSpec([]byte(newCR), frame, pr.logln)
	if err != nil {
		return err
	}
	newCR = string(crOut)
	if err := a.engCtx(ctx).CopyFile(ctx, serverID, cfg.OperatorSrc+"/deploy", "cr.yaml", 0o644, []byte(newCR)); err != nil {
		pr.logln("could not write the rewritten cr.yaml back to the source tree: " + err.Error())
	}
	if err := a.kubectlApplyCR(ctx, serverID, ns, frame, []byte(newCR), pr.logln); err != nil {
		return err
	}
	topology := "replica set (rs0)"
	if cfg.Sharding {
		topology = "sharded (rs0 + config servers + mongos)"
	}
	if opts.Search {
		topology += ", vector search"
	}
	switch exposeMode {
	case "nodeport":
		yml := psmdbSearchServicesYAML(cfg.ClusterName, "rs0", 3)
		if err := a.kubectlApply(ctx, serverID, ns, []byte(yml)); err != nil {
			pr.logln("could not create the members' LoadBalancers: " + err.Error())
		} else {
			cfg.VectorSearch += "; rs0 NodePort (operator) + LoadBalancer -ext (DBCanvas)"
			pr.logln("rs0 exposed as NodePort by the operator, with a LoadBalancer per member beside it (" + cfg.ClusterName +
				"-rs0-0..2" + psmdbExtSuffix + ") and " + cfg.ClusterName + "-rs0-search" + psmdbExtSuffix +
				" for mongot's metrics (:9946) and health (:8080). With spec.search on, the operator's own LoadBalancer exposure " +
				"leaves 1.23.x 'initializing' forever; NodePort does not")
		}
	case "none":
		pr.logln("rs0 not exposed: ClusterIP exposure with spec.search on would leave operator 1.23.x 'initializing', " +
			"and per-pod ClusterIP Services are unreachable from outside the cluster anyway")
	}
	pr.logln("cr.yaml applied (affinity none, resources commented out, " + topology + ")")
	return nil
}
