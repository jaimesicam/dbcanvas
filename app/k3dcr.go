package main

import (
	"fmt"
	"strings"
)

// k3dcr.go — the cr.yaml rewrite applied before the custom resource is created.
//
// Percona's cr.yaml is written for a real, multi-node cluster. On a 1–3 node k3d cluster it will
// never schedule as shipped, so three things are changed before it is applied — and the file in
// /root on the first node is rewritten to match, so what you read is what ran:
//
//   1. antiAffinityTopologyKey → "none". Shipped as "kubernetes.io/hostname", which spreads the 3
//      database pods across 3 *nodes*; a single-node cluster then leaves 2 pods Pending forever.
//   2. Every section's own `resources:` block is commented out. The requests (600m CPU / 1G per
//      pod, plus HAProxy and the rest) exceed a small k3d budget, and a pod that cannot be
//      admitted never starts. Commenting them out lets the pods take what they need.
//   3. `expose` gets the frame's Service type (ClusterIP / NodePort / LoadBalancer), in every
//      section that has one — cr.yaml ships them all commented out.
//
// Rule 2 has one exception, and it matters: a `resources:` inside a **persistentVolumeClaim** is the
// storage size, which is *required* — comment it out and the operator rejects the CR. So the
// transform tracks PVC blocks and leaves their resources alone (crPVC). Indentation alone is not
// enough to tell the two apart: a PXC section's resources sit at 4 spaces, a PSMDB replset's at 4
// but its arbiter/mongos/config-server's at 6, while PVC resources turn up at 8 and 12.
//
// The transform is line-based on purpose: DBCanvas has no YAML dependency (even versions.yaml is
// hand-parsed), and a round-trip through a YAML library would reflow the file and throw away the
// comments that make cr.yaml worth reading.

// crStorageName is the single backup storage a K3D cluster gets. cr.yaml's shipped `schedules:`
// (and pitr) reference a storage *by name*, so replacing the storages block means every active
// storageName must be repointed at this one — the operator refuses the whole CR otherwise
// ("storage fs-pvc doesn't exist"), and never creates the cluster.
const crStorageName = "seaweedfs"

// crBinlogStorageName is the second storage, for point-in-time recovery.
//
// PITR is not a backup: it is a Deployment (the binlog collector) that uploads binary logs
// continuously, and `backup.pitr.storageName` is what says where. It gets a storage of its
// own so the binlogs can live in their own bucket — which is what makes two clusters in a
// replication pair able to run PITR at all, since two collectors writing one bucket
// interleave their binlog streams and neither can be replayed. Backups are per-object and
// do not have that problem, which is why they share happily and this does not.
const crBinlogStorageName = "seaweedfs-binlog"

// crPITR turns on the binlog collector. nil leaves cr.yaml's `pitr` as shipped (disabled).
type crPITR struct {
	// Enabled is what lands in the custom resource, and it is NOT simply "the user asked
	// for PITR". A cluster that is about to be seeded from another one deploys with the
	// collector off — see k3dPITROptions.
	Enabled bool
	// Storage is the storages entry the collector writes to: crBinlogStorageName when it has
	// a bucket of its own, else crStorageName (the backup storage).
	Storage string
	// Seconds is `timeBetweenUploads`; 0 leaves the shipped value (60).
	Seconds int
	// Binlog is the second storages entry to write, when the binlogs have their own bucket.
	// nil means Storage names one that already exists.
	Binlog *crS3
}

// crS3 points the operator's backups at a SeaweedFS node's S3 endpoint.
type crS3 struct {
	Bucket      string
	Region      string
	EndpointURL string // http(s)://<fqdn>:8333
	Secret      string // the k8s secret holding AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY
	// ForcePathStyle emits `forcePathStyle: true` (SeaweedFS does not do virtual-host bucket
	// addressing). The field only exists from PXC operator 1.20.0 — an older CRD rejects the entire
	// custom resource with a strict-decoding error ("unknown field ...forcePathStyle") and never
	// creates the cluster, so it is set from what the selected version's own cr.yaml knows about
	// (installPXCOperator). Backups work either way: xbcloud already uses path-style addressing
	// against a custom endpoint — verified on 1.19.1.
	ForcePathStyle bool
}

// crOptions drives crTransform.
type crOptions struct {
	Name string // metadata.name — the PXC cluster name
	// Proxy is the one that stays enabled: "haproxy" (cr.yaml's default) or "proxysql". They are
	// mutually exclusive — the operator runs one front end, not both.
	Proxy string
	// Expose is the Service type per section. They are independent: a cluster can keep its database
	// pods in-cluster (ClusterIP) while the proxy takes a LoadBalancer address.
	ExposePXC      string // ClusterIP | NodePort | LoadBalancer ("" = leave the section alone)
	ExposeHAProxy  string
	ExposeProxySQL string
	PMMHost        string // "" = leave PMM disabled
	S3             *crS3  // nil = leave the shipped (placeholder) storages alone
	// SourceChannel names the cross-cluster replication channel this cluster is the *source* of
	// ("" = not a source). It emits `replicationChannels: [{name, isSource: true}]`, which is all
	// the source end of a link needs — the operator grants the replication user from it.
	//
	// There is deliberately no replica-side equivalent. A replica's `sourcesList` is the source's
	// per-pod LoadBalancer addresses, which do not exist yet when this file is written, and — more
	// importantly — a replica that carries `isSource: false` from its first reconcile attaches
	// AUTO_POSITION to a GTID set whose binlogs the source has already purged, and the IO thread
	// dies with 1236. The replica's channel is patched in after its seed restore, by
	// reconcileK3DReplication (k3drepl.go).
	SourceChannel string
	// PITR is the binlog collector — nil leaves `backup.pitr` as cr.yaml ships it, disabled.
	PITR *crPITR
	// VaultSecret is the Secret holding keyring_vault.conf ("" = no encryption at rest). It is
	// written to `spec.vaultSecretName`, which cr.yaml ships commented out.
	//
	// Setting it is belt to the Secret's braces rather than the mechanism: the operator defaults
	// vaultSecretName to `<cluster>-vault` and mounts it whether or not the key is set, and the
	// PXC image turns encryption on because the mounted file exists. What the line buys is that
	// the cr.yaml left in /root says the cluster is encrypted — silence there would read as a
	// cluster that is not. See k3dvault.go.
	VaultSecret string
	// TLSIssuer / TLSSANs fill `spec.tls` when a replication link over SSL had DBCanvas issue the
	// cluster's certificates through cert-manager ("" / nil = leave the section as shipped).
	// TLSIssuer names the namespace's Issuer for the Intranet CA, so that a certificate the
	// operator ever has to make again comes from the same CA as the other cluster's; TLSSANs are
	// the extra DNS names. Only DNS names: the operator appends SANs to a Certificate's dnsNames,
	// where an IP address would not match a client dialling it. See k3dreplssl.go.
	TLSIssuer string
	TLSSANs   []string
}

// crExposeFor is the Service type for a section, or "" when that section should be left as shipped.
func (o crOptions) crExposeFor(section string) string {
	switch section {
	case "pxc":
		return o.ExposePXC
	case "haproxy":
		return o.ExposeHAProxy
	case "proxysql":
		return o.ExposeProxySQL
	}
	return ""
}

// crProxyEnabled reports whether a section is the chosen front end. cr.yaml ships haproxy enabled
// and proxysql disabled; picking one flips both.
func (o crOptions) crProxyEnabled(section string) (enabled, isProxy bool) {
	if section != "haproxy" && section != "proxysql" {
		return false, false
	}
	proxy := o.Proxy
	if proxy == "" {
		proxy = "haproxy" // cr.yaml's own default
	}
	return section == proxy, true
}

// crExposeBlocks are the expose keys each section owns. cr.yaml ships them all commented out, so
// the chosen Service type is inserted rather than uncommented (the commented examples carry
// cloud-specific keys we do not want).
var crExposeBlocks = map[string][]string{
	// pxc: per-pod services for the database itself.
	"pxc": {"expose:\n  enabled: true\n  type: %s"},
	// haproxy: the cluster's front door — primary + replica services.
	"haproxy": {
		"exposePrimary:\n  enabled: true\n  type: %s",
		"exposeReplicas:\n  enabled: true\n  type: %s",
	},
	// proxysql: the alternative front end.
	"proxysql": {"expose:\n  enabled: true\n  type: %s"},
}

// crTransform rewrites cr.yaml. It is intentionally forgiving: a key it does not recognise is
// passed through untouched, so a new operator release cannot break the deploy — at worst a knob is
// not applied, which the manager reports.
func crTransform(src string, o crOptions) string {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines)+40)

	inMetadata := false // the document's top-level metadata block
	section := ""       // the current 4-space section (pxc, haproxy, proxysql, pmm, backup, …)
	commentTo := -1     // >=0: commenting out a block until a line dedents to this indent
	dropTo := -1        // >=0: dropping lines (the shipped backup storages) until this indent
	pitrAt := -1        // >=0: inside `backup.pitr`, whose keys are one level in from this indent
	inStorages := false
	pvc := newCRPVC()
	// inserted holds the 4-space keys this transform has written into the *current* section, so
	// the shipped commented-out example of the same key can be marked when we reach it. See
	// crDuplicateWarning: cr.yaml documents `expose:` (and `replicationChannels:`) as a commented
	// block further down the section it was just inserted into, and uncommenting that block is the
	// obvious thing to do — which silently produces two of the same key in one map. Non-strict
	// decoding takes the last one, `--server-side` rejects the whole document, and either way the
	// file no longer says what it does. Observed live on a hand-edited cluster.
	inserted := map[string]bool{}

	for _, ln := range lines {
		ind, commented, body := crLine(ln)
		pvc.update(ind, commented, body)

		// Track `backup.pitr`, whose keys have to be told apart from the rest of the backup
		// section by more than their names: `enabled:` and `storageName:` both appear on either
		// side of it, and the general backup rules below would rewrite the collector's storage to
		// the *backup* storage — quietly sending the binlogs to the wrong bucket, which is not
		// visible until a point-in-time restore is attempted and finds nothing.
		if !commented && body != "" {
			if pitrAt >= 0 && ind <= pitrAt {
				pitrAt = -1
			}
			if section == "backup" && body == "pitr:" {
				pitrAt = ind
			}
		}
		inPITR := pitrAt >= 0 && ind > pitrAt

		// Close an open comment/drop range once the block dedents.
		if commentTo >= 0 && !commented && body != "" && ind <= commentTo {
			commentTo = -1
		}
		if dropTo >= 0 && !commented && body != "" && ind <= dropTo {
			dropTo = -1
		}
		if dropTo >= 0 {
			continue // inside the replaced storages block
		}
		if commentTo >= 0 {
			if commented || body == "" {
				out = append(out, ln) // already a comment (or blank) — leave it
			} else {
				out = append(out, "#"+ln)
			}
			continue
		}

		// metadata.name — what the operator names every resource it creates after.
		if !commented && ind == 0 && strings.HasPrefix(body, "metadata:") {
			inMetadata = true
			out = append(out, ln)
			continue
		}
		if !commented && ind == 0 && body != "" {
			inMetadata = false
		}
		if inMetadata && !commented && ind == 2 && strings.HasPrefix(body, "name:") && o.Name != "" {
			out = append(out, "  name: "+o.Name)
			continue
		}

		// Track the current spec section: an active 2-space key under `spec:`.
		if !commented && ind == 2 && strings.HasSuffix(body, ":") {
			section = strings.TrimSuffix(body, ":")
			out = append(out, ln)
			clear(inserted)
			// cr.yaml ships every expose block commented out, so the chosen Service type is
			// *inserted* at the top of the section rather than uncommented (the commented
			// examples carry cloud-specific keys we do not want).
			if blocks, ok := crExposeBlocks[section]; ok {
				if expose := o.crExposeFor(section); expose != "" {
					for _, b := range blocks {
						out = append(out, crIndent(fmt.Sprintf(b, expose), 4)...)
						inserted[crBlockKey(b)] = true
					}
				}
			}
			// The source end of a cross-cluster replication link. Same shape, same reason: the
			// shipped block is commented out, so this is inserted rather than uncommented.
			if section == "pxc" && o.SourceChannel != "" {
				block := fmt.Sprintf("replicationChannels:\n- name: %s\n  isSource: true", o.SourceChannel)
				out = append(out, crIndent(block, 4)...)
				inserted["replicationChannels"] = true
			}
			// `spec.tls`: cr.yaml ships `enabled: true` live and SANs / issuerConf commented out,
			// so these too are inserted beside it rather than uncommented.
			if section == "tls" {
				if len(o.TLSSANs) > 0 {
					out = append(out, crIndent("SANs:\n- "+strings.Join(o.TLSSANs, "\n- "), 4)...)
					inserted["SANs"] = true
				}
				if o.TLSIssuer != "" {
					out = append(out, crIndent("issuerConf:\n  name: "+o.TLSIssuer+"\n  kind: Issuer\n  group: cert-manager.io", 4)...)
					inserted["issuerConf"] = true
				}
			}
			continue
		}

		// vaultSecretName. Unlike every other rewrite here this one UNCOMMENTS the shipped line
		// rather than inserting a block: it is a single scalar at the top of spec, the shipped
		// value is a placeholder rather than an example carrying keys we do not want, and turning
		// it on in place keeps the file reading like the one Percona ships.
		if commented && ind == 2 && strings.HasPrefix(body, "vaultSecretName:") && o.VaultSecret != "" {
			out = append(out, "  vaultSecretName: "+o.VaultSecret)
			continue
		}

		// The shipped commented-out example of a key that was just inserted above it.
		if commented && ind == 4 && inserted[strings.TrimSuffix(body, ":")] {
			out = append(out, crDuplicateWarning(strings.TrimSuffix(body, ":")))
			out = append(out, ln)
			continue
		}

		if !commented {
			switch {
			// 0. The front end: exactly one of haproxy/proxysql stays enabled.
			case ind == 4 && strings.HasPrefix(body, "enabled:") && func() bool { _, isProxy := o.crProxyEnabled(section); return isProxy }():
				enabled, _ := o.crProxyEnabled(section)
				out = append(out, fmt.Sprintf("%senabled: %t", strings.Repeat(" ", ind), enabled))
				continue

			// 1. Anti-affinity: a single node cannot satisfy "one pod per node".
			case strings.HasPrefix(body, "antiAffinityTopologyKey:"):
				out = append(out, strings.Repeat(" ", ind)+`antiAffinityTopologyKey: "none"`)
				continue

			// 2. A section's own resources — never the PVC's (its storage size is required).
			case body == "resources:" && !pvc.inside():
				commentTo = ind
				out = append(out, "#"+ln)
				continue

			// 3. PMM.
			case section == "pmm" && ind == 4 && o.PMMHost != "" && body == "enabled: false":
				out = append(out, strings.Repeat(" ", ind)+"enabled: true")
				continue
			case section == "pmm" && ind == 4 && o.PMMHost != "" && strings.HasPrefix(body, "serverHost:"):
				out = append(out, strings.Repeat(" ", ind)+"serverHost: "+o.PMMHost)
				continue

			// 4a. Backups: the shipped schedule (and pitr) name a storage that the replacement
			//     below removes. Repoint them, or the operator rejects the CR outright.
			//     `pitr` is excluded because it has a storage of its own — see 4c.
			case section == "backup" && !inPITR && o.S3 != nil && strings.HasPrefix(body, "storageName:"):
				out = append(out, strings.Repeat(" ", ind)+"storageName: "+crStorageName)
				continue

			// 4b. Backups: replace the shipped placeholder storages with the SeaweedFS one, plus
			//     the binlog storage when point-in-time recovery has a bucket of its own.
			case section == "backup" && ind == 4 && body == "storages:" && o.S3 != nil:
				out = append(out, ln)
				out = append(out, crIndent(crSeaweedStorageNamed(crStorageName, o.S3), 6)...)
				if o.PITR != nil && o.PITR.Binlog != nil {
					out = append(out, crIndent(crSeaweedStorageNamed(crBinlogStorageName, o.PITR.Binlog), 6)...)
				}
				dropTo = ind // drop the shipped storage entries that follow
				inStorages = true
				continue

			// 4c. Point-in-time recovery: the collector's own three keys. cr.yaml ships the block
			//     present and disabled, so these are rewrites rather than insertions — and the
			//     storage is whichever one the binlogs were given, never the backup storage 4a
			//     would have pointed it at.
			case inPITR && o.PITR != nil && strings.HasPrefix(body, "enabled:"):
				out = append(out, fmt.Sprintf("%senabled: %t", strings.Repeat(" ", ind), o.PITR.Enabled))
				continue
			// The storage is repointed even when PITR was not asked for: the shipped
			// `STORAGE-NAME-HERE` does not exist once the storages block is replaced, and the
			// operator validates the name whether or not the collector is enabled — it rejected
			// the whole custom resource over it, which is what 4a was written for.
			case inPITR && o.S3 != nil && strings.HasPrefix(body, "storageName:"):
				storage := crStorageName
				if o.PITR != nil {
					storage = o.PITR.Storage
				}
				out = append(out, strings.Repeat(" ", ind)+"storageName: "+storage)
				continue
			case inPITR && o.PITR != nil && o.PITR.Seconds > 0 && strings.HasPrefix(body, "timeBetweenUploads:"):
				out = append(out, fmt.Sprintf("%stimeBetweenUploads: %d", strings.Repeat(" ", ind), o.PITR.Seconds))
				continue
			}
		}
		out = append(out, ln)
	}
	_ = inStorages
	return strings.Join(out, "\n")
}

// crBlockKey is the top-level key a crExposeBlocks template declares ("expose:\n  enabled…" →
// "expose"), which is what has to be matched against the shipped commented example further down.
func crBlockKey(block string) string {
	head, _, _ := strings.Cut(block, "\n")
	return strings.TrimSuffix(strings.TrimSpace(head), ":")
}

// crDuplicateWarning is the line written above a commented-out block whose key this transform has
// already set higher up the same section. It is a comment, so it changes nothing the operator
// reads — it exists for the person who opens the file in /root and reaches for that block.
func crDuplicateWarning(key string) string {
	return "#    NOTE: `" + key + "` is already set at the top of this section, from the frame's\n" +
		"#    settings. Uncommenting the block below would put two `" + key + "` keys in one map:\n" +
		"#    edit the one above instead."
}

// crSeaweedStorage is the one backup storage a K3D cluster gets: the stack's SeaweedFS node.
//
// verifyTLS is false. A SeaweedFS node serves plain HTTP by default, and even with TLS on it uses
// an Intranet-CA certificate that the backup pods do not trust — their image ships its own CA
// bundle, and nothing hands them the stack CA. Verifying would fail the backup; the traffic never
// leaves the stack network. (Giving the pods the CA is a separate, larger piece of work.)
func crSeaweedStorage(s *crS3) string { return crSeaweedStorageNamed(crStorageName, s) }

// crSeaweedStorageNamed is the same block under a chosen name, so point-in-time recovery can
// have a storage of its own (crBinlogStorageName) pointing at a different bucket on the same
// endpoint — or on a different SeaweedFS node, which is just a different endpoint and secret.
func crSeaweedStorageNamed(name string, s *crS3) string {
	block := fmt.Sprintf(`%s:
  type: s3
  verifyTLS: false
  s3:
    bucket: %s
    credentialsSecret: %s
    region: %s
    endpointUrl: %s`, name, s.Bucket, s.Secret, s.Region, s.EndpointURL)
	if s.ForcePathStyle {
		block += "\n    forcePathStyle: true"
	}
	return block
}

// crPVCKeys are the keys that open a volume-claim block — the one place a `resources:` must survive
// the rewrite, because there it carries the volume's *size*, which the operator requires. Every
// other resources block is a CPU/memory request that will not fit a k3d budget. The three operators
// spell the same idea three ways.
var crPVCKeys = map[string]bool{
	"persistentVolumeClaim": true, // PXC, PSMDB
	"dataVolumeClaimSpec":   true, // PG: the Postgres instances
	"volumeClaimSpec":       true, // PG: a pgBackRest PVC repo
}

// crPVC tracks whether the current line is inside one of those blocks.
type crPVC struct{ indent int }

func newCRPVC() *crPVC { return &crPVC{indent: -1} }

// update must be called for every line, in order, before the resources rule is applied to it.
func (p *crPVC) update(ind int, commented bool, body string) {
	if commented || body == "" {
		return
	}
	if p.indent >= 0 && ind <= p.indent {
		p.indent = -1 // the block dedented: we are out of it
	}
	if crPVCKeys[strings.TrimSuffix(body, ":")] {
		p.indent = ind
	}
}

func (p *crPVC) inside() bool { return p.indent >= 0 }

// crLine splits a cr.yaml line into its logical indent, whether it is commented, and its body.
// Comments in cr.yaml start at column 0 ("#      limits:"), so a commented line's logical indent is
// the indentation *after* the '#'.
func crLine(ln string) (indent int, commented bool, body string) {
	s := ln
	if strings.HasPrefix(s, "#") {
		commented = true
		s = s[1:]
	}
	trimmed := strings.TrimLeft(s, " ")
	return len(s) - len(trimmed), commented, strings.TrimRight(trimmed, " ")
}

// crIndent indents a multi-line block by n spaces.
func crIndent(block string, n int) []string {
	pad := strings.Repeat(" ", n)
	var out []string
	for _, ln := range strings.Split(block, "\n") {
		if ln == "" {
			out = append(out, "")
			continue
		}
		out = append(out, pad+ln)
	}
	return out
}

// ---------------------------------------------------------------- secrets.yaml

// k3dSecretsPasswords maps the users in the operator's deploy/secrets.yaml to DBCanvas's own
// credentials. DBCanvas's node passwords are the single source of truth for every
// deployed database, so a PXC cluster running under the operator uses the same ones — its root
// password is the MYSQL_ROOT_PASSWORD you already know.
//
// `xtrabackup` and any key not listed keep the value the operator ships: they are internal users
// with no node password of its own, and inventing one would be a password nobody could look up.
func k3dSecretsPasswords() map[string]string {
	sec := mysqlFamilySecrets()
	return map[string]string{
		"root":        sec.RootPassword,
		"monitor":     sec.MonitorPassword,
		"replication": sec.ReplPassword,
		"operator":    sec.AdminPassword,
		"proxyadmin":  envOr("PROXYSQL_ADMIN_PASSWORD", "admin_password"),
	}
}

// secretsTransform rewrites the operator's deploy/secrets.yaml before it is applied. Two things
// matter: the secret must be named `<cluster>-secrets` (what cr.yaml's secretsName defaults to —
// a mismatch and the operator quietly generates its own random passwords instead), and the
// passwords are the node passwords, like every other database DBCanvas deploys.
//
// It must be applied BEFORE cr.yaml: the operator reads the secret while creating the cluster, and
// a secret that shows up afterwards does not change the users it already made.
func secretsTransform(src, clusterName string, pw map[string]string) string {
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
			if v, ok := pw[key]; ok && v != "" {
				out = append(out, "  "+key+": "+v)
				continue
			}
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}
