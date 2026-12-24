package main

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// opslintrules2.go: the rules about backups, TLS, versions, storage, probes and the support matrix.

// ---------------------------------------------------------------- backups

// opsStore is a backup storage as the custom resource (or Everest's BackupStorage) describes it.
type opsStore struct {
	Name, Path string // where it stands
	Type       string // s3 | azure | gcs | filesystem …
	Secret     string
	SecretPath string
	Own        bool // it gets its rights without a Secret: a role of the node or of the service account
	Bucket     string
	BucketPath string
	o          *opsObj // where it is written
}

func (l *opsLinter) stores() (out []opsStore) {
	switch l.eng {
	case "pxc", "ps", "psmdb":
		m, _ := l.o.Get("spec.backup.storages").(map[string]any)
		for _, name := range whySortedKeys(m) {
			path := "spec.backup.storages." + name
			st, _ := m[name].(map[string]any)
			s := opsStore{Name: name, Path: path, Type: opsText1(st["type"]), o: l.o}
			for _, k := range []string{"s3", "minio", "gcs", "azure", "oss", "oci"} {
				x, _ := st[k].(map[string]any)
				if x == nil {
					continue
				}
				s.Type = firstNonEmpty(s.Type, k)
				s.SecretPath = path + "." + k + ".credentialsSecret"
				s.Secret = opsText1(x["credentialsSecret"])
				if k == "oci" { // it names its Secret in a block of its own
					s.SecretPath = path + ".oci.credentials.secretName"
					s.Secret = l.str(s.SecretPath)
				}
				for _, b := range []string{"bucket", "container"} {
					if v := opsText1(x[b]); v != "" {
						s.Bucket, s.BucketPath = v, path+"."+k+"."+b
					}
				}
			}
			if s.SecretPath == "" {
				s.Own = true // a volume needs none
			}
			// PSMDB's replica sets, and any pod, can carry a service account with a role.
			for _, p := range l.data() {
				if l.o.Get(p.Path+".serviceAccountName") != nil && s.Secret == "" {
					s.Own = true
				}
			}
			out = append(out, s)
		}
	case "pg", "pgo":
		conf := opsList(l.o.Get("spec.backups.pgbackrest.configuration"))
		secret := ""
		for _, c := range conf {
			if x, _ := c["secret"].(map[string]any); x != nil {
				secret = firstNonEmpty(secret, opsText1(x["name"]))
			}
		}
		for i, r := range opsList(l.o.Get("spec.backups.pgbackrest.repos")) {
			name := opsText1(r["name"])
			path := fmt.Sprintf("spec.backups.pgbackrest.repos[%d]", i)
			if name != "" {
				path = "spec.backups.pgbackrest.repos[name=" + name + "]"
			}
			s := opsStore{Name: name, Path: path, o: l.o}
			for _, k := range []string{"s3", "gcs", "azure", "volume"} {
				x, _ := r[k].(map[string]any)
				if x == nil {
					continue
				}
				s.Type, s.SecretPath, s.Secret = k, "spec.backups.pgbackrest.configuration", secret
				s.Own = k == "volume" || k == "s3" && slices.Contains([]string{"auto", "web-id"}, l.str("spec.backups.pgbackrest.global."+name+"-s3-key-type")) ||
					k == "gcs" && l.str("spec.backups.pgbackrest.global."+name+"-gcs-key-type") == "auto" || k == "azure" && l.str("spec.backups.pgbackrest.global."+name+"-azure-key-type") == "auto"
				for _, b := range []string{"bucket", "container"} {
					if v := opsText1(x[b]); v != "" {
						s.Bucket, s.BucketPath = v, path+"."+k+"."+b
					}
				}
			}
			out = append(out, s)
		}
	case "cnpg":
		const p = "spec.backup.barmanObjectStore"
		if l.o.Get(p) != nil {
			s := opsStore{Name: "the object store", Path: p, o: l.o, Bucket: l.str(p + ".destinationPath"), BucketPath: p + ".destinationPath", Type: "s3", SecretPath: p + ".s3Credentials"}
			switch {
			case l.o.Get(p+".azureCredentials") != nil:
				s.Type, s.SecretPath = "azure", p+".azureCredentials"
			case l.o.Get(p+".googleCredentials") != nil:
				s.Type, s.SecretPath = "gcs", p+".googleCredentials"
			}
			s.Own = l.on(p+".s3Credentials.inheritFromIAMRole") || l.on(p+".azureCredentials.inheritFromAzureAD") || l.on(p+".googleCredentials.gkeEnvironment")
			cred, _ := l.o.Get(s.SecretPath).(map[string]any)
			for _, k := range whySortedKeys(cred) {
				if x, _ := cred[k].(map[string]any); x != nil && s.Secret == "" {
					s.Secret = opsText1(x["name"])
				}
			}
			out = append(out, s)
		}
	case "everest":
		for _, o := range l.c.Kind("BackupStorage") {
			if o.Metadata.Namespace != l.cl.NS {
				continue
			}
			out = append(out, opsStore{Name: o.Metadata.Name, Path: "spec", Type: o.Str("spec.type"), Secret: o.Str("spec.credentialsSecretName"), SecretPath: "spec.credentialsSecretName",
				Bucket: o.Str("spec.bucket"), BucketPath: "spec.bucket", o: o})
		}
	}
	return out
}

// word names a storage inside a sentence.
func (s opsStore) word() string {
	if strings.HasPrefix(s.Name, "the ") {
		return s.Name
	}
	return "the backup storage " + s.Name
}

func opsStoreNamed(l []opsStore, name string) *opsStore {
	for i := range l {
		if l[i].Name == name {
			return &l[i]
		}
	}
	return nil
}

// opsPlan is a backup schedule and the storage it names.
type opsPlan struct{ Name, When, Store, Path string }

func (l *opsLinter) plans() (out []opsPlan) {
	list, store := "", "storageName"
	switch l.eng {
	case "pxc", "ps":
		list = "spec.backup.schedule"
	case "psmdb":
		list = "spec.backup.tasks"
	case "everest":
		list, store = "spec.backup.schedules", "backupStorageName"
	default:
		return nil
	}
	for i, s := range opsList(l.o.Get(list)) {
		if (l.eng == "psmdb" || l.eng == "everest") && opsText1(s["enabled"]) == "false" {
			continue
		}
		out = append(out, opsPlan{Name: firstNonEmpty(opsText1(s["name"]), fmt.Sprint(i+1)), When: opsText1(s["schedule"]), Store: opsText1(s[store]), Path: fmt.Sprintf("%s[%d].%s", list, i, store)})
	}
	return out
}

func lintBackupStorage(l *opsLinter) {
	stores, plans := l.stores(), l.plans()
	switch l.eng {
	case "ps", "psmdb":
		if l.on("spec.backup.enabled") && len(stores) == 0 {
			d := "No backup can be made: there is nowhere to write one."
			if len(plans) > 0 {
				d = fmt.Sprintf("%s set, and each run fails: there is nowhere to write a backup.", whyCount(len(plans), "schedule is", "schedules are"))
			}
			l.add(opsLint{Title: "Backups are switched on and have no storage", Detail: d, Field: "spec.backup.storages", Better: "a storage under spec.backup.storages, and a schedule that names it"}, "Backups are on, and no storage is described")
			return
		}
	case "pg", "pgo":
		if l.str("spec.backups.enabled") == "false" {
			l.add(opsLint{Title: "Backups are switched off", Detail: "There is no repository, so there are no backups, no archive of the WAL and no point-in-time recovery.", Field: "spec.backups.enabled", Value: "false",
				Better: "true, with a repository"}, "Backups are switched off")
			return
		}
		if len(stores) == 0 && l.o.Get("spec.backups") != nil {
			l.add(opsLint{Title: "Backups have no repository", Detail: "pgBackRest has nowhere to write backups or the WAL.", Field: "spec.backups.pgbackrest.repos", Better: "a repository with a volume or a bucket"}, "No repository is described")
		}
		for _, s := range stores {
			if s.Type == "" {
				l.add(opsLint{Title: "The repository " + s.Name + " has no place to write to", Detail: "It names neither a volume nor a bucket.", Field: s.Path, Better: "a volume, s3, gcs or azure"}, "This repository has no storage")
			}
		}
		return
	case "cnpg":
		for _, o := range l.c.Kind("ScheduledBackup") {
			if o.Metadata.Namespace != l.cl.NS || o.Str("spec.cluster.name") != l.o.Metadata.Name || o.Str("spec.suspend") == "true" {
				continue
			}
			method := firstNonEmpty(o.Str("spec.method"), "barmanObjectStore")
			need := map[string]string{"barmanObjectStore": "spec.backup.barmanObjectStore", "volumeSnapshot": "spec.backup.volumeSnapshot", "plugin": "spec.plugins"}[method]
			if need == "" || l.o.Get(need) != nil {
				continue
			}
			l.add(opsLint{Title: "The scheduled backup " + o.Metadata.Name + " has no storage", Detail: "It uses the method " + method + ", and the cluster does not say where that writes. Each run fails.", Field: need, Better: need + " in the cluster"},
				"The cluster describes no storage for this method")
		}
		return
	}
	for _, p := range plans {
		switch {
		case p.Store == "":
			l.add(opsLint{Title: "The backup schedule " + p.Name + " names no storage", Detail: "Its runs have nowhere to write to.", Field: p.Path, Better: "the name of a storage"}, "No storage is named")
		case l.eng == "everest" && len(l.c.Kind("BackupStorage")) == 0:
			l.skip("The capture has no BackupStorage objects, so whether " + p.Store + " exists is not known.")
		case opsStoreNamed(stores, p.Store) == nil:
			l.add(opsLint{Title: "The backup schedule " + p.Name + " goes to a storage that does not exist", Detail: "No storage has the name " + p.Store + ". Each run on " + p.When + " fails.", Field: p.Path, Value: p.Store,
				Better: opsKnownStores(stores)}, "It names the storage "+p.Store)
		}
	}
}

func opsKnownStores(l []opsStore) string {
	if len(l) == 0 {
		return "a storage of that name"
	}
	names := make([]string, len(l))
	for i, s := range l {
		names[i] = s.Name
	}
	return "one of the storages there are: " + opsAnd(names)
}

var opsNoSecret = regexp.MustCompile(`(?i)secrets? \\*"([^"\\]+)\\*" not found`)

// opsSecretWord is what the capture says about one Secret.
type opsSecretWord struct {
	Known bool
	There bool
	At    int64 // when somebody said that it is not there
	Cite  opsCite
}

// opsSecretThere says whether a Secret is there. Most captures do not list Secrets: then only somebody's
// complaint settles it, and a pod that started with the Secret after it takes the complaint back.
func opsSecretThere(c *opsCase, ns, name string) opsSecretWord {
	if o := c.Obj("Secret", ns, name); o != nil {
		return opsSecretWord{Known: true, There: true}
	}
	for _, o := range c.Kind("Secret") {
		if o.Metadata.Namespace == ns {
			return opsSecretWord{Known: true, At: c.At.UnixMilli(), Cite: c.Cite(o, "metadata.name", "The Secrets of the namespace are listed, and "+name+" is not among them")}
		}
	}
	complaint := opsMemo(c, "lint.nosecret", func() map[string]opsSecretWord {
		out := map[string]opsSecretWord{}
		note := func(ns, msg string, at int64, ct func() opsCite) {
			for _, m := range opsNoSecret.FindAllStringSubmatch(msg, -1) {
				if k := ns + "/" + m[1]; !out[k].Known || at > out[k].At {
					out[k] = opsSecretWord{Known: true, At: at, Cite: ct()}
				}
			}
		}
		for _, p := range c.Kind("Pod") {
			for _, list := range []string{"initContainerStatuses", "containerStatuses"} {
				for i, st := range opsList(p.Get("status." + list)) {
					w, _ := opsAt(st, "state.waiting.message").(string)
					note(p.Metadata.Namespace, w, c.At.UnixMilli(), func() opsCite {
						return c.Cite(p, fmt.Sprintf("status.%s[%d].state.waiting.message", list, i), "The pod waits for it")
					})
				}
			}
		}
		for _, e := range c.Moment.Events { // also those of a pod that is gone
			note(e.Namespace, e.Message, opsMS(firstNonEmpty(e.Last, e.First, e.Created)), func() opsCite { return c.CiteEvent(e, "Kubernetes reported it missing") })
		}
		for _, kind := range []string{"PerconaXtraDBClusterBackup", "PerconaServerMySQLBackup", "PerconaServerMongoDBBackup", "PerconaPGBackup", "Backup"} {
			for _, o := range c.Kind(kind) {
				for _, f := range []string{"status.error", "status.stateDescription", "status.stateDesc"} {
					note(o.Metadata.Namespace, o.Str(f), opsMS(firstNonEmpty(o.Str("status.stoppedAt"), o.Str("status.completed"), o.Str("status.startedAt"), o.Metadata.CreationTimestamp)), func() opsCite { return c.Cite(o, f, "The backup failed for lack of it") })
				}
			}
		}
		return out
	})
	if w := complaint[ns+"/"+name]; w.Known {
		for _, p := range c.Kind("Pod") {
			if p.Metadata.Namespace != ns || !strings.Contains(string(p.Spec), `"`+name+`"`) {
				continue
			}
			for _, st := range opsList(p.Get("status.containerStatuses")) {
				for _, f := range []string{"state.running.startedAt", "state.terminated.startedAt"} {
					if opsMS(opsText1(opsAt(st, f))) > w.At {
						return opsSecretWord{Known: true, There: true}
					}
				}
			}
		}
		return w
	}
	for _, x := range c.M.Certs { // a certificate is in the archive under its Secret's name
		if x.Secret == name {
			return opsSecretWord{Known: true, There: true}
		}
	}
	return opsSecretWord{}
}

func lintBackupSecret(l *opsLinter) {
	for _, s := range l.stores() {
		plans := l.plans()
		used := len(plans) == 0 && s.Type != "" && len(l.stores()) == 1
		for _, p := range plans {
			used = used || p.Store == s.Name
		}
		if s.Type == "" || s.Own || opsIsExample(s) {
			continue
		}
		if s.Secret == "" {
			l.addAt(opsLint{Title: strings.Replace(s.word(), "the ", "The ", 1) + " names no Secret", Detail: "Backups go there without credentials. That works only when the nodes or the service account have a role for the bucket.", Field: s.SecretPath,
				Better: "the Secret with the keys of the bucket, or a role for the service account"}, s.o, s.SecretPath, "No Secret is named")
			continue
		}
		w := opsSecretThere(l.c, l.cl.NS, s.Secret)
		if w.Known && !w.There {
			now := w.At == 0 || l.c.At.UnixMilli()-w.At < 2*60*1000 // 0: the capture leaves the time out
			title, d := "The Secret "+s.Secret+" of "+s.word()+" does not exist", "Every backup to this storage fails until the Secret is there. "+w.Cite.Claim+"."
			if !now {
				title = "The Secret " + s.Secret + " of " + s.word() + " was missing"
				d = "Every backup to this storage fails until the Secret is there. " + w.Cite.Claim + " at " + time.UnixMilli(w.At).UTC().Format("2 Jan 15:04 UTC") + ", and nothing after that in the capture shows it."
			}
			if !used {
				d += " No schedule uses this storage."
			}
			l.addAt(opsLint{Title: title, Detail: d, Field: s.SecretPath, Value: s.Secret, Better: "a Secret of that name in the namespace " + l.cl.NS}, s.o, s.SecretPath, "It names the Secret "+s.Secret)
		} else if !w.Known && used {
			l.skip("The capture does not list Secrets, and nothing complains about " + s.Secret + ".")
		}
	}
}

func opsIsExample(s opsStore) bool {
	return strings.HasSuffix(s.Bucket, "-NAME-HERE") || s.Bucket == "operator-testing"
}

func lintBackupExample(l *opsLinter) {
	for _, s := range l.stores() {
		if !opsIsExample(s) {
			continue
		}
		used := ""
		for _, p := range l.plans() {
			if p.Store == s.Name {
				used = p.Name
			}
		}
		d := "The bucket's name is the placeholder of the operator's cr.yaml. No schedule uses the storage, so nothing fails; a backup by hand to it would."
		if used != "" {
			d = "The bucket's name is the placeholder of the operator's cr.yaml, and the schedule " + used + " writes to it. Those backups fail."
		} else if len(l.stores()) == 1 {
			d = "The bucket's name is the placeholder of the operator's cr.yaml, and it is the only storage: this cluster cannot be backed up yet."
		}
		l.addAt(opsLint{Title: "The backup storage " + s.Name + " is still the example from cr.yaml", Detail: d, Field: s.BucketPath, Value: s.Bucket, Better: "a real bucket, or no such storage"}, s.o, s.BucketPath, "The bucket is a placeholder")
	}
}

func lintPITR(l *opsLinter) {
	stores := l.stores()
	switch l.eng {
	case "pxc":
		if !l.on("spec.backup.pitr.enabled") {
			return
		}
		f := "spec.backup.pitr.storageName"
		switch n := l.str(f); {
		case n == "":
			l.add(opsLint{Title: "Point-in-time recovery is on and names no storage", Detail: "The binary logs are not collected, so the cluster can be restored only to the moment of a backup.", Field: f, Better: opsKnownStores(stores)}, "No storage is named")
		case opsStoreNamed(stores, n) == nil:
			l.add(opsLint{Title: "Point-in-time recovery goes to a storage that does not exist", Detail: "No storage has the name " + n + ". The binary logs are not collected, so the cluster can be restored only to the moment of a backup.",
				Field: f, Value: n, Better: opsKnownStores(stores)}, "It names the storage "+n)
		}
	case "ps":
		if l.on("spec.backup.pitr.enabled") && l.o.Get("spec.backup.pitr.binlogServer.storage") == nil {
			l.add(opsLint{Title: "Point-in-time recovery is on and has no storage", Detail: "The binlog server has nowhere to write the binary logs, so the cluster can be restored only to the moment of a backup.",
				Field: "spec.backup.pitr.binlogServer.storage", Better: "a bucket for the binlog server"}, "The binlog server has no storage")
		}
	case "psmdb":
		if l.on("spec.backup.pitr.enabled") && len(stores) == 0 {
			l.add(opsLint{Title: "Point-in-time recovery is on and has no storage", Detail: "The oplog is not collected: Percona Backup for MongoDB writes it to the backup storage, and there is none.",
				Field: "spec.backup.pitr.enabled", Value: "true", Better: "a storage under spec.backup.storages"}, "Point-in-time recovery is on")
		}
	case "everest":
		if !l.on("spec.backup.pitr.enabled") {
			return
		}
		f := "spec.backup.pitr.backupStorageName"
		n := l.str(f)
		switch {
		case n == "" && l.db == "pxc":
			l.add(opsLint{Title: "Point-in-time recovery is on and names no storage", Detail: "The binary logs are not collected, so the cluster can be restored only to the moment of a backup.", Field: f, Better: opsKnownStores(stores)}, "No storage is named")
		case n == "" && len(l.plans()) == 0:
			l.add(opsLint{Title: "Point-in-time recovery is on and there is no backup storage", Detail: "It writes to the storage of the backups, and no schedule names one.", Field: "spec.backup.pitr.enabled", Value: "true", Better: "a backup schedule with a storage"}, "Point-in-time recovery is on")
		case n != "" && len(l.c.Kind("BackupStorage")) == 0:
			l.skip("The capture has no BackupStorage objects, so whether " + n + " exists is not known.")
		case n != "" && opsStoreNamed(stores, n) == nil:
			l.add(opsLint{Title: "Point-in-time recovery goes to a storage that does not exist", Detail: "There is no BackupStorage " + n + " in the namespace.", Field: f, Value: n, Better: opsKnownStores(stores)}, "It names the storage "+n)
		}
	default:
		l.none() // PostgreSQL archives its WAL to the repository of the backups: there is no switch of its own
	}
}

// ---------------------------------------------------------------- TLS

func lintTLS(l *opsLinter) {
	switch l.eng {
	case "pxc":
		if l.str("spec.tls.enabled") == "false" {
			l.add(opsLint{Title: "TLS is off", Detail: "Passwords and data travel in clear between the members, the proxies and the applications.", Field: "spec.tls.enabled", Value: "false", Better: "true"}, "TLS is switched off")
		}
	case "psmdb":
		if strings.EqualFold(l.str("spec.tls.mode"), "disabled") {
			l.add(opsLint{Title: "TLS is off", Detail: "Passwords and data travel in clear between the members and the applications.", Field: "spec.tls.mode", Value: l.str("spec.tls.mode"), Better: "preferTLS, or requireTLS once every application uses it"}, "TLS is switched off")
		}
	default:
		l.none() // these operators always set TLS up; there is no field that turns it off
	}
}

// ---------------------------------------------------------------- versions

func lintCRVersion(l *opsLinter) {
	f := "spec.crVersion"
	switch l.eng {
	case "cnpg", "pgo":
		l.none()
		return
	case "everest":
		f = "spec.engine.crVersion"
		if want := l.str("status.recommendedCRVersion"); want != "" && l.cr != "" && want != l.cr {
			l.add(opsLint{Title: "The database is behind its operator: " + l.cr + ", and " + want + " is recommended", Detail: "The operator still treats it as release " + l.cr + ", so what the newer one brought does not reach it.", Field: f, Value: l.cr,
				Better: want + ", from the database's page in OpenEverest"}, "The database is of release "+l.cr)
		}
		return
	}
	switch {
	case l.cr == "":
		l.skip("The custom resource does not name its version.")
		return
	case l.op == "":
		l.skip("The capture does not say which release of the operator runs.")
		return
	}
	d := compareVersions(l.cr, l.op)
	if d > 0 {
		l.add(opsLint{Title: "The custom resource is newer than the operator: " + l.cr + ", and the operator is " + l.op, Detail: "The operator does not know what the newer release added. This is what is left when an operator was put back, or when the custom resource was upgraded first.",
			Field: f, Value: l.cr, Better: "the operator at " + l.cr + ", or crVersion " + l.op}, "The custom resource is of release "+l.cr)
		return
	}
	if d == 0 {
		return
	}
	behind := opsMinorsBehind(l.cr, l.op)
	text := "The operator still runs the cluster as release " + l.cr + " did, so what came after does not reach it."
	if behind < 0 || behind > 2 {
		text += " An operator supports its own release and the two minor releases before it: this one is outside that."
	}
	l.add(opsLint{Title: "The custom resource is behind the operator: " + l.cr + ", and the operator is " + l.op, Detail: text, Field: f, Value: l.cr,
		Better: l.op + ". The change restarts the members one by one"}, "The custom resource is of release "+l.cr)
}

// image is the field of the database's image and its value. Without one in the custom resource, what the
// pods run.
func (l *opsLinter) image() (field, image string) {
	switch l.eng {
	case "pxc":
		field = "spec.pxc.image"
	case "ps":
		field = "spec.mysql.image"
	case "psmdb", "pg", "pgo":
		field = "spec.image"
	case "cnpg":
		field = "spec.imageName"
	case "everest":
		field = "spec.engine.version"
		if v := l.str(field); v != "" {
			return field, v
		}
	}
	if image = l.str(field); image != "" {
		return field, image
	}
	for _, p := range l.data() {
		for _, pod := range p.Pods {
			if s := pod.Str("spec.containers[name=" + p.Container + "].image"); s != "" {
				return field, s
			}
		}
	}
	return field, ""
}

func lintMatrixKube(l *opsLinter) {
	r, k := l.release()
	if r == nil {
		return
	}
	if k.node == nil {
		l.skip("The capture has no nodes, so the version of Kubernetes is not known.")
		return
	}
	low, high, what := r.kubeRange(k.Platform)
	if low == "" {
		if l.eng == "pgo" {
			l.skip("Crunchy names the versions of Kubernetes only on its own site, which DBCanvas does not carry.")
		} else {
			l.skip("The release notes name no version of Kubernetes for " + firstNonEmpty(k.Platform, "this platform") + ".")
		}
		return
	}
	bad := ""
	switch {
	case compareVersions(k.Low, low) < 0:
		bad = k.Low
	case compareVersions(k.High, high) > 0:
		bad = k.High
	default:
		return
	}
	name := opsLintOperator[l.eng]
	x := opsLint{Title: fmt.Sprintf("Kubernetes %s is outside what %s %s was tested with", bad, name, r.Release), Field: "status.nodeInfo.kubeletVersion", Value: k.Full,
		Detail: "The release was tested on " + what + ". It may well work on others; the project did not test that. The list was read on " + opsMatrix().Read + ".",
		Better: opsBetterRelease(l.eng, l.op, k.Low, k.High, k.Platform, what), Doc: r.page()}
	if l.eng == "cnpg" {
		x.Title = fmt.Sprintf("Kubernetes %s is outside what %s %s supports", bad, name, r.Release)
		x.Detail = "The release supports Kubernetes " + opsAnd(r.Supported) + "."
		if slices.Contains(r.AlsoTested, bad) {
			x.Detail += " It was also tested on " + bad + ", without support."
		}
	}
	l.addAt(x, k.node, x.Field, "The node runs "+k.Full)
}

var opsLintOperator = map[string]string{"pxc": "the PXC operator", "ps": "the Percona Server for MySQL operator", "psmdb": "the MongoDB operator", "pg": "the PostgreSQL operator",
	"pgo": "Crunchy's operator", "cnpg": "CloudNativePG", "everest": "OpenEverest"}

// release is the matrix's row for the operator that runs, with the Kubernetes under it; it says why not.
func (l *opsLinter) release() (*opsRelease, opsKube) {
	k := opsKubeOf(l.c)
	if l.op == "" {
		l.skip("The capture does not say which release of the operator runs.")
		return nil, k
	}
	r := opsReleaseOf(l.eng, l.op)
	if r == nil {
		l.skip("Release " + l.op + " is not in DBCanvas's support matrix.")
	}
	return r, k
}

// opsBetterRelease names a newer release that was tested with this Kubernetes, when the matrix has one.
func opsBetterRelease(engine, now, low, high, platform, what string) string {
	best := ""
	for i := range opsMatrix().Releases {
		r := &opsMatrix().Releases[i]
		if r.Operator != engine || compareVersions(r.Release, now) <= 0 {
			continue
		}
		a, b, _ := r.kubeRange(platform)
		if a != "" && compareVersions(low, a) >= 0 && compareVersions(high, b) <= 0 && (best == "" || compareVersions(r.Release, best) < 0) {
			best = r.Release
		}
	}
	if best != "" {
		return "operator " + best + ", which was tested with it, or " + what
	}
	return what
}

func lintMatrixDB(l *opsLinter) {
	r, _ := l.release()
	if r == nil {
		return
	}
	eng := l.eng
	if eng == "everest" { // it offers what the operator beneath it offers
		eng = l.db
		if o := l.under(); o != nil {
			op := opsVersionOf(o.Str("spec.template.spec.containers[0].image"))
			r = opsReleaseOf(eng, op)
		} else {
			r = nil
		}
		if r == nil {
			l.skip("The release of the operator beneath OpenEverest is not in the capture, or not in the matrix.")
			return
		}
	}
	f, image := l.image()
	if image == "" {
		l.skip("The capture does not say which image the database runs.")
		return
	}
	v := opsDBVersion(opsLintImageTag(image))
	if l.eng == "everest" && l.str(f) != "" {
		v = opsDBVersion(image)
	}
	if v == "" {
		l.skip("The image " + image + " does not name its version.")
		return
	}
	known := r.versions()
	if len(known) == 0 {
		l.skip("The matrix has no list of databases for this release.")
		return
	}
	series, list := opsLintSeries(eng, v), opsSeriesList(eng, known)
	name := opsLintOperator[eng]
	x := opsLint{Field: f, Value: image, Doc: r.page()}
	switch {
	case !slices.Contains(list, series):
		x.Title = fmt.Sprintf("Release %s of %s does not come with version %s of the database", r.Release, name, series)
		if eng == "cnpg" {
			x.Title = fmt.Sprintf("%s %s does not support PostgreSQL %s", name, r.Release, series)
		}
		x.Detail = "It comes with " + opsAnd(list) + "."
		x.Better = firstNonEmpty(r.recommendedFor(eng, list[0]), list[0])
		if n := r.recommendedFor(eng, list[len(list)-1]); compareVersions(series, list[len(list)-1]) < 0 {
			x.Better = firstNonEmpty(n, list[len(list)-1]) + ", one major version at a time"
		}
	case len(r.Postgres) > 0:
		return // only majors are known
	default:
		shipped := ""
		if d := opsDefaultsOf(eng, r.Release); d != nil {
			shipped = opsLintImageTag(opsText1(d.Set[strings.TrimPrefix(f, "spec.")]))
		}
		if slices.Contains(known, v) || opsDBVersion(shipped) == v {
			return
		}
		best := r.recommendedFor(eng, series)
		x.Title = fmt.Sprintf("Version %s of the database is not one that release %s of %s offers", v, r.Release, name)
		x.Detail = "Of " + series + " it offers " + opsAnd(opsOfSeries(eng, known, series)) + ". Another one can work, and was not tested with it."
		x.Better = firstNonEmpty(best, "one of these")
	}
	o, claim := l.o, "The database runs "+image
	if l.str(f) == "" {
		claim = "The custom resource names no image; the pods run " + image
	}
	l.addAt(x, o, f, claim)
}

func opsOfSeries(engine string, versions []string, series string) (out []string) {
	for _, v := range versions {
		if opsLintSeries(engine, v) == series {
			out = append(out, v)
		}
	}
	return out
}

func lintMatrixOperator(l *opsLinter) {
	r, _ := l.release()
	if r == nil {
		return
	}
	switch l.eng {
	case "cnpg":
		end, err := time.Parse("January 2, 2006", r.Ends)
		if err != nil {
			end, err = time.Parse("2 Jan 2006", r.Ends)
		}
		if err != nil {
			end, err = time.Parse("Jan 2, 2006", r.Ends)
		}
		if err != nil || !l.c.At.After(end) {
			return
		}
		dep := l.operatorObj()
		if dep == nil {
			return
		}
		l.addAt(opsLint{Title: "CloudNativePG " + r.Release + " was no longer supported when the capture was taken", Detail: "Its support ended on " + r.Ends + ": no fixes come for it any more.", Field: "spec.template.spec.containers[0].image",
			Value: l.cl.Version, Better: "a release that is supported", Doc: r.page()}, dep, "spec.template.spec.containers[0].image", "The operator's release is "+l.op)
	case "everest":
		ok := r.Operators[l.db]
		o := l.under()
		if o == nil || len(ok) == 0 {
			l.skip("The capture does not show the operator beneath OpenEverest.")
			return
		}
		v := opsVersionOf(o.Str("spec.template.spec.containers[0].image"))
		if v == "" || slices.Contains(ok, v) {
			return
		}
		l.addAt(opsLint{Title: "OpenEverest " + r.Release + " does not come with " + v + " of " + opsLintOperator[l.db], Detail: "It is tested with " + opsAnd(ok) + ".", Field: "spec.template.spec.containers[0].image", Value: v,
			Better: ok[len(ok)-1] + ", upgraded from OpenEverest", Doc: r.page()}, o, "spec.template.spec.containers[0].image", "The operator beneath is "+v)
	default:
		l.none()
	}
}

func (l *opsLinter) operatorObj() *opsObj {
	if d := l.c.From(l.o, edgeManages); len(d) > 0 {
		return d[0]
	}
	return nil
}

// under is the Deployment of the database's operator beneath OpenEverest, in the cluster's namespace.
func (l *opsLinter) under() *opsObj {
	group := map[string]string{"pxc": "pxc.percona.com", "psmdb": "psmdb.percona.com", "pg": "pgv2.percona.com"}[l.db]
	for _, d := range l.c.Kind("Deployment") {
		for _, w := range k8sManagedGroups[group] {
			if d.Metadata.Namespace == l.cl.NS && strings.HasPrefix(d.Metadata.Name, w) {
				return d
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------- volumes

// opsVolume is how full a claim is, as far as the capture tells.
type opsVolume struct {
	Share float64 // of its capacity; 1 when a program was told that it is full
	Text  string  // "91% full"
	Cite  *opsCite
}

const opsNearFull = 0.8

var (
	opsFullLine = regexp.MustCompile(`(?i)no space left on device|disk is full|\(errno: 28\b|Errcode: 28\b`)
	opsInfoSize = regexp.MustCompile(`database size: ([\d.]+)([KMGT]?B)`)
)

// opsVolumes reads what the capture knows about the use of its claims: the kubelet's numbers where they are
// there, a program that ran out of space, and for PostgreSQL the size pgBackRest saw, which is the least
// that the volume holds.
func opsVolumes(c *opsCase) map[string]opsVolume {
	return opsMemo(c, "lint.volumes", func() map[string]opsVolume {
		out := map[string]opsVolume{}
		put := func(claim *opsObj, v opsVolume) {
			if uid := k8sUID(claim.k3dRawItem); v.Share > out[uid].Share {
				out[uid] = v
			}
		}
		for uid, u := range k8sUsageOf(c.Moment) {
			if o := c.byUID[uid]; o != nil && o.Kind == "PersistentVolumeClaim" && u.VolCap > 0 {
				s := float64(u.VolUsed) / float64(u.VolCap)
				put(o, opsVolume{Share: s, Text: fmt.Sprintf("%.0f%% full", 100*s)})
			}
		}
		claimOf := func(ns, pod string) *opsObj { // the claim of the data, not of a backup repository
			p := c.Obj("Pod", ns, pod)
			var data *opsObj
			for _, cl := range c.To(p, edgeMounts) {
				if cl.Kind == "PersistentVolumeClaim" && !strings.Contains(cl.Metadata.Name, "repo") && (data == nil || strings.Contains(cl.Metadata.Name, "data")) {
					data = cl
				}
			}
			return data
		}
		b := c.Logs()
		for _, e := range b.Events {
			if !opsFullLine.MatchString(e.Message) || e.Src < 0 || e.Src >= len(b.Sources) {
				continue
			}
			p := strings.Split(c.LogFile(b.Sources[e.Src].Name), "/")
			if len(p) < 3 {
				continue
			}
			if cl := claimOf(p[0], p[1]); cl != nil && out[k8sUID(cl.k3dRawItem)].Share < 1 {
				ct := c.CiteLog(e, p[1]+" was told that there is no space left")
				put(cl, opsVolume{Share: 1, Text: "full: a write failed for lack of space", Cite: &ct})
			}
		}
		for f, data := range c.Files {
			p := strings.Split(f, "/")
			if len(p) == 4 && p[0] == "dbcanvas-extra" && p[3] == "df.txt" { // `df -kP`, which DBCanvas's own capture adds
				for i, line := range strings.Split(string(data), "\n") {
					w := strings.Fields(line)
					cl := claimOf(p[1], p[2])
					if len(w) < 6 || cl == nil {
						continue
					}
					if n, ok := k8sNumber(strings.TrimSuffix(w[4], "%")); ok && strings.HasSuffix(w[4], "%") {
						ct := c.CiteLine(f, i+1, w[4], p[2]+"'s data volume is "+w[4]+" full")
						put(cl, opsVolume{Share: n / 100, Text: w[4] + " full", Cite: &ct})
					}
				}
			}
			if len(p) != 3 || p[2] != "pgbackrest-info.log" {
				continue
			}
			all := opsInfoSize.FindAllStringSubmatch(string(data), -1)
			cl := claimOf(p[0], p[1])
			if len(all) == 0 || cl == nil {
				continue
			}
			last := all[len(all)-1]
			n, _ := k8sNumber(last[1])
			n *= math.Pow(1024, float64(strings.Index("BKMGT", last[2][:1])))
			if has := k8sBytes(firstNonEmpty(cl.Str("status.capacity.storage"), cl.Str("spec.resources.requests.storage"))); has > 0 {
				ct := c.CiteText(f, last[0], "The database is "+last[1]+last[2]+", without its WAL")
				put(cl, opsVolume{Share: n / float64(has), Text: fmt.Sprintf("at least %.0f%% full", 100*n/float64(has)), Cite: &ct})
			}
		}
		return out
	})
}

func lintExpand(l *opsLinter) {
	use := opsVolumes(l.c)
	unknown, classes := 0, map[string]bool{}
	for _, cl := range l.c.Kind("PersistentVolumeClaim") {
		if l.c.pickOf[k8sUID(cl.k3dRawItem)] != l.cl.ID {
			continue
		}
		name := cl.Str("spec.storageClassName")
		sc := l.c.Obj("StorageClass", "", name)
		if name == "" || sc == nil || sc.Str("allowVolumeExpansion") == "true" {
			continue
		}
		v, ok := use[k8sUID(cl.k3dRawItem)]
		if !ok {
			unknown++
			classes[name] = true
			continue
		}
		if v.Share < opsNearFull {
			continue
		}
		d := "The storage class " + name + " does not allow a volume to grow, so a larger size in the custom resource is refused."
		if v.Cite != nil {
			d += " " + v.Cite.Claim + "."
		}
		l.addAt(opsLint{Title: "The volume " + cl.Metadata.Name + " is " + v.Text + " and cannot be made larger", Detail: d, Field: "allowVolumeExpansion", Value: firstNonEmpty(sc.Str("allowVolumeExpansion"), "not set"),
			Better: "a storage class with allowVolumeExpansion: true. Members are moved to it one by one, each with a new volume"}, sc, "allowVolumeExpansion", "The class does not allow a volume to grow")
	}
	if unknown > 0 {
		l.skip(fmt.Sprintf("The class %s cannot make a volume larger, and the capture does not say how full %s.", opsAnd(whySortedKeys(classes)), plural(unknown, "the volume is", "the volumes are")))
	}
}

// ---------------------------------------------------------------- probes

// opsProbeDef are the timings an operator gives a probe that the custom resource leaves alone, in seconds:
// read from its source (CheckNSetDefaults) of every release in the matrix.
type opsProbeDef struct {
	Field      string // under the part's path
	From, To   string // releases it holds for: From <= release < To
	Initial    int
	Period     int
	Timeout    int
	Failure    int
	Success    int
	StartupMax int // PSMDB: startupDelaySeconds
}

var opsProbeDefs = map[string][]opsProbeDef{
	"pxc/pxc":     {{Field: "livenessProbes", Initial: 300, Timeout: 5, Failure: 3, Success: 1, Period: 10}, {Field: "readinessProbes", Initial: 15, Period: 30, Failure: 5, Success: 1, Timeout: 15}},
	"pxc/haproxy": {{Field: "livenessProbes", Initial: 60, Timeout: 5, Failure: 4, Period: 30, Success: 1}, {Field: "readinessProbes", Initial: 15, Period: 5, Timeout: 1, Success: 1, Failure: 3}},
	"ps/mysql": {{Field: "startupProbe", To: "1.3.0", Initial: 15, Period: 10, Failure: 1, Success: 1, Timeout: 12 * 3600}, {Field: "startupProbe", From: "1.3.0", Initial: 15, Period: 10, Failure: 1, Success: 1, Timeout: 7 * 24 * 3600},
		{Field: "livenessProbe", Initial: 15, Period: 10, Failure: 3, Success: 1, Timeout: 10}, {Field: "readinessProbe", Initial: 30, Period: 5, Failure: 3, Success: 1, Timeout: 3}},
	"ps/haproxy": {{Field: "livenessProbe", To: "0.12.0", Period: 5, Failure: 3, Success: 1, Timeout: 3}, {Field: "readinessProbe", To: "0.12.0", Period: 5, Failure: 3, Success: 1, Timeout: 3},
		{Field: "livenessProbe", From: "0.12.0", Initial: 60, Timeout: 3, Period: 30, Success: 1, Failure: 4}, {Field: "readinessProbe", From: "0.12.0", Initial: 15, Timeout: 1, Period: 5, Success: 1, Failure: 3}},
	"ps/router":     {{Field: "startupProbe", Initial: 5, Period: 5, Failure: 1, Success: 1, Timeout: 3}, {Field: "readinessProbe", Period: 5, Failure: 3, Success: 1, Timeout: 3}},
	"psmdb/mongod":  {{Field: "livenessProbe", Initial: 60, Period: 30, Timeout: 10, Failure: 4, StartupMax: 7200}, {Field: "readinessProbe", Initial: 10, Timeout: 2, Period: 3, Success: 1, Failure: 8}},
	"psmdb/cfg":     {{Field: "livenessProbe", Initial: 60, Period: 30, Timeout: 10, Failure: 4, StartupMax: 7200}, {Field: "readinessProbe", Initial: 10, Timeout: 2, Period: 3, Success: 1, Failure: 3}},
	"psmdb/mongos":  {{Field: "livenessProbe", Initial: 60, Period: 30, Timeout: 10, Failure: 4, StartupMax: 10}, {Field: "readinessProbe", Initial: 10, Timeout: 1, Period: 1, Success: 1, Failure: 3}},
	"cnpg/postgres": {{Field: "probes.startup", Period: 10, Timeout: 5, Success: 1}, {Field: "probes.liveness", Period: 10, Timeout: 5, Success: 1}, {Field: "probes.readiness", Period: 10, Timeout: 5, Success: 1, Failure: 3}},
}

func (d opsProbeDef) of(key string) int {
	return map[string]int{"initialDelaySeconds": d.Initial, "periodSeconds": d.Period, "timeoutSeconds": d.Timeout, "failureThreshold": d.Failure, "successThreshold": d.Success, "startupDelaySeconds": d.StartupMax}[key]
}

func lintProbes(l *opsLinter) {
	switch l.eng {
	case "pg", "pgo", "everest":
		l.none()
		return
	}
	type change struct {
		field   string
		has     int
		was     int
		tighter bool
	}
	report := func(p opsLintPart, probe string, ch []change) {
		if len(ch) == 0 {
			return
		}
		var is, was []string
		tight := false
		for _, x := range ch {
			k := x.field[strings.LastIndex(x.field, ".")+1:]
			is = append(is, fmt.Sprintf("%s: %d", k, x.has))
			if x.was > 0 {
				was = append(was, fmt.Sprintf("%s: %d", k, x.was))
			}
			tight = tight || x.tighter
		}
		word := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(probe[strings.LastIndex(probe, ".")+1:], "s"), "Probe"), "Delay")
		d := "More time than usual: a member that hangs is noticed later."
		switch {
		case tight && word == "liveness":
			d = "Less time than usual: a member that is only slow, under load or while it recovers, is killed and starts again from the beginning."
		case tight && word == "startup":
			d = "Less time than usual: a member that needs long to start, for a recovery or a full copy, is killed before it is done."
		case tight:
			d = "Less time than usual: a member that is only slow is taken out of the Service, and the others get its load."
		}
		if len(was) == 0 {
			d = "DBCanvas does not know this operator's own value for it."
		}
		l.add(opsLint{Title: "The " + word + " probe of the " + p.podsWord() + " has its own timing", Detail: d, Field: ch[0].field, Value: strings.Join(is, ", "), Better: strings.Join(was, ", ")}, "The timing is set here")
	}
	rel := firstNonEmpty(l.cr, l.op)
	for _, p := range l.parts {
		key := l.eng + "/" + p.Container
		if p.Name == "config servers" {
			key = "psmdb/cfg"
		}
		names := []string{"startupProbe", "livenessProbe", "readinessProbe", "startupProbes", "livenessProbes", "readinessProbes"}
		if l.eng == "cnpg" {
			names = []string{"probes.startup", "probes.liveness", "probes.readiness"}
		}
		for _, name := range names {
			var def opsProbeDef
			for _, d := range opsProbeDefs[key] {
				if d.Field == name && (d.From == "" || compareVersions(rel, d.From) >= 0) && (d.To == "" || compareVersions(rel, d.To) < 0) {
					def = d
				}
			}
			var ch []change
			for _, k := range []string{"initialDelaySeconds", "periodSeconds", "timeoutSeconds", "failureThreshold", "successThreshold", "startupDelaySeconds"} {
				f := p.Path + "." + name + "." + k
				v := l.num(f)
				if v < 0 || v == def.of(k) {
					continue
				}
				was := def.of(k)
				ch = append(ch, change{f, v, was, was > 0 && v < was && k != "successThreshold"})
			}
			report(p, name, ch)
		}
	}
	// Fields of their own beside the probes.
	for _, x := range []struct {
		eng, field, probe string
		part, was         int
	}{
		{"pxc", "spec.pxc.livenessDelaySec", "liveness", 0, 300}, {"pxc", "spec.pxc.readinessDelaySec", "readiness", 0, 15},
		{"cnpg", "spec.startDelay", "startup", 0, 3600}, {"cnpg", "spec.livenessProbeTimeout", "liveness", 0, 30},
	} {
		if v := l.num(x.field); x.eng == l.eng && v >= 0 && v != x.was {
			report(l.parts[x.part], x.probe, []change{{x.field, v, x.was, v < x.was}})
		}
	}
}
