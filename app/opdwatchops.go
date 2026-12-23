package main

import (
	"encoding/json"
	"regexp"
	"strings"
)

// opdwatchops.go: what the watcher knows of each operator before it has read anything: how to find
// it in a cluster, where its metrics are, what its controllers reconcile and watch, and which field
// managers it writes under. What the operator says itself (its log names every kind it watches)
// is added to this.

type opdwOperatorDef struct {
	Key     string
	Label   string
	Groups  []string // of k8sManagedGroups: the names of its Deployment
	Deploys []string // more names
	Writers []string // field managers; its Deployment's name is one always
	Ctls    []opdwCtlDef
}

// opdwCtlDef is a controller. Names are how releases called it, in metrics and logs.
type opdwCtlDef struct {
	Names []string
	Kind  string
	Main  bool
	Also  []string // kinds it watches beside its own
}

var opdwOperators = []opdwOperatorDef{
	{"everest", "OpenEverest", []string{"everest.percona.com"}, []string{"everest-operator", "everest-operator-controller-manager"}, []string{"everest-operator"}, []opdwCtlDef{
		{[]string{"DatabaseCluster", "databasecluster"}, "DatabaseCluster", true, []string{"PerconaXtraDBCluster", "PerconaServerMongoDB", "PerconaPGCluster", "Secret", "BackupStorage", "MonitoringConfig", "DatabaseEngine", "DatabaseClusterBackup", "DatabaseClusterRestore"}},
		{[]string{"DatabaseEngine", "databaseengine"}, "DatabaseEngine", false, []string{"Deployment"}},
		{[]string{"DatabaseClusterBackup", "databaseclusterbackup"}, "DatabaseClusterBackup", false, []string{"PerconaXtraDBClusterBackup", "PerconaServerMongoDBBackup", "PerconaPGBackup"}},
		{[]string{"DatabaseClusterRestore", "databaseclusterrestore"}, "DatabaseClusterRestore", false, []string{"PerconaXtraDBClusterRestore", "PerconaServerMongoDBRestore", "PerconaPGRestore"}},
		{[]string{"BackupStorage", "backupstorage"}, "BackupStorage", false, []string{"Secret"}},
		{[]string{"MonitoringConfig", "monitoringconfig"}, "MonitoringConfig", false, []string{"Secret"}},
	}},
	{"pxc", "PXC operator", []string{"pxc.percona.com"}, nil, nil, []opdwCtlDef{
		{[]string{"pxc-controller", "perconaxtradbcluster-controller"}, "PerconaXtraDBCluster", true, []string{"Secret"}},
		{[]string{"pxcbackup-controller", "perconaxtradbclusterbackup-controller"}, "PerconaXtraDBClusterBackup", false, nil},
		{[]string{"pxcrestore-controller", "perconaxtradbclusterrestore-controller"}, "PerconaXtraDBClusterRestore", false, nil},
	}},
	{"ps", "MySQL operator", []string{"ps.percona.com"}, nil, nil, []opdwCtlDef{
		{[]string{"ps-controller"}, "PerconaServerMySQL", true, []string{"Secret", "ConfigMap"}},
		{[]string{"psbackup-controller"}, "PerconaServerMySQLBackup", false, nil},
		{[]string{"psrestore-controller"}, "PerconaServerMySQLRestore", false, []string{"Job"}},
		{[]string{"psclusterset-controller"}, "PerconaServerMySQLClusterSet", false, []string{"Deployment", "Job", "Secret"}},
	}},
	{"psmdb", "MongoDB operator", []string{"psmdb.percona.com"}, nil, nil, []opdwCtlDef{
		{[]string{"psmdb-controller"}, "PerconaServerMongoDB", true, nil},
		{[]string{"psmdbbackup-controller", "perconaservermongodbbackup-controller"}, "PerconaServerMongoDBBackup", false, []string{"Pod"}},
		{[]string{"psmdbrestore-controller", "perconaservermongodbrestore-controller"}, "PerconaServerMongoDBRestore", false, []string{"Pod"}},
		{[]string{"psmdbclustersync-controller"}, "PerconaServerMongoDBClusterSync", false, []string{"Deployment", "Secret"}},
	}},
	{"pg", "PostgreSQL operator", []string{"pgv2.percona.com"}, nil,
		[]string{"perconapgcluster-controller", "postgrescluster-controller", "perconapgbackup-controller", "perconapgrestore-controller", "pgupgrade-controller", "pgadmin-controller"}, []opdwCtlDef{
			{[]string{"perconapgcluster"}, "PerconaPGCluster", true, []string{"PostgresCluster", "Service", "Secret", "ConfigMap", "Pod", "Job", "PerconaPGBackup", "PerconaPGRestore"}},
			{[]string{"postgrescluster"}, "PostgresCluster", false, opdwCrunchyOwns},
			{[]string{"perconapgbackup"}, "PerconaPGBackup", false, nil},
			{[]string{"perconapgrestore"}, "PerconaPGRestore", false, nil},
			{[]string{"perconapgupgrade"}, "PerconaPGUpgrade", false, nil},
			{[]string{"pgupgrade"}, "PGUpgrade", false, []string{"Job", "PostgresCluster"}},
			{[]string{"pgadmin"}, "PGAdmin", false, []string{"ConfigMap", "PersistentVolumeClaim", "Secret", "StatefulSet", "Service", "PostgresCluster"}},
		}},
	{"cnpg", "CloudNativePG", []string{"postgresql.cnpg.io"}, []string{"cloudnative-pg"}, []string{"cloudnative-pg", "manager"}, []opdwCtlDef{
		{[]string{"cluster"}, "Cluster", true, []string{"Pod", "Job", "Service", "Secret", "ConfigMap", "PersistentVolumeClaim", "PodDisruptionBudget", "Node", "Pooler", "ImageCatalog", "ClusterImageCatalog", "EndpointSlice", "Lease"}},
		{[]string{"backup"}, "Backup", false, []string{"Cluster"}},
		{[]string{"scheduled-backup"}, "ScheduledBackup", false, nil},
		{[]string{"pooler"}, "Pooler", false, []string{"Deployment", "Service", "ServiceAccount", "Role", "RoleBinding", "Secret"}},
		{[]string{"plugin"}, "Service", false, []string{"Secret"}},
		{[]string{"database-role"}, "DatabaseRole", false, nil},
	}},
	{"pgo", "Crunchy Postgres operator", nil, []string{"pgo", "postgres-operator"},
		[]string{"postgrescluster-controller", "pgupgrade-controller", "pgadmin-controller", "crunchybridgecluster-controller"}, []opdwCtlDef{
			{[]string{"postgrescluster"}, "PostgresCluster", true, opdwCrunchyOwns},
			{[]string{"pgupgrade"}, "PGUpgrade", false, []string{"Job", "PostgresCluster"}},
			{[]string{"pgadmin"}, "PGAdmin", false, []string{"ConfigMap", "PersistentVolumeClaim", "Secret", "StatefulSet", "Service", "PostgresCluster"}},
			{[]string{"crunchybridgecluster"}, "CrunchyBridgeCluster", false, []string{"Secret"}},
		}},
}

var opdwCrunchyOwns = []string{"ConfigMap", "Endpoints", "PersistentVolumeClaim", "Secret", "Service", "ServiceAccount", "Deployment", "StatefulSet", "Job", "Role", "RoleBinding", "CronJob", "PodDisruptionBudget", "Pod", "PerconaPGBackup"}

func opdwOperatorOf(key string) *opdwOperatorDef {
	switch key {
	case "cloudnativepg":
		key = "cnpg"
	case "crunchy":
		key = "pgo"
	}
	for i := range opdwOperators {
		if opdwOperators[i].Key == key {
			return &opdwOperators[i]
		}
	}
	return nil
}

func (d *opdwOperatorDef) deployNames() []string {
	out := append([]string(nil), d.Deploys...)
	for _, g := range d.Groups {
		out = append(out, k8sManagedGroups[g]...)
	}
	return out
}

// ctl is the definition of a controller by its name, in any case.
func (d *opdwOperatorDef) ctl(name string) *opdwCtlDef {
	for i := range d.Ctls {
		for _, n := range d.Ctls[i].Names {
			if strings.EqualFold(n, name) {
				return &d.Ctls[i]
			}
		}
	}
	return nil
}

// opdwEndpoint is a place the metrics may be at.
type opdwEndpoint struct {
	Scheme string
	Port   string
}

// opdwPod is one operator's pod, as the cluster describes it.
type opdwPod struct {
	Op        string
	Deploy    string
	NS, Name  string
	Container string
	Version   string
	IP        string
	Ready     bool
	Restarts  int
	Phase     string
	Why       string // why it is not up, in words
	Metrics   []opdwEndpoint
	NoMetrics string // the operator was told not to serve them, or only to itself
}

func (p *opdwPod) key() string { return p.NS + "/" + p.Name }

// opdwPodsOf finds the pods of every database operator in a cluster. A Deployment without a pod
// gives an entry with no Name, so the page can say that the operator is not up.
func opdwPodsOf(m *k8sMoment) (out []opdwPod) {
	pods := m.ofKind("Pod")
	for _, dep := range m.ofKind("Deployment") {
		def := opdwDeployOf(dep)
		if def == nil {
			continue
		}
		found := false
		for _, p := range pods {
			if p.Metadata.Namespace != dep.Metadata.Namespace || !opdwOwnedByDeploy(p, dep.Metadata.Name) || p.Metadata.DeletionTimestamp != "" {
				continue
			}
			o := opdwReadPod(p)
			if o.Phase == "Succeeded" || o.Phase == "Failed" {
				continue
			}
			o.Op, o.Deploy = def.Key, dep.Metadata.Name
			out = append(out, o)
			found = true
		}
		if !found {
			var spec struct{ Replicas *int }
			json.Unmarshal(dep.Spec, &spec)
			why := "Its Deployment " + dep.Metadata.Name + " has no pod."
			if spec.Replicas != nil && *spec.Replicas == 0 {
				why = "Its Deployment " + dep.Metadata.Name + " is scaled to 0."
			}
			out = append(out, opdwPod{Op: def.Key, Deploy: dep.Metadata.Name, NS: dep.Metadata.Namespace, Phase: "Missing", Why: why})
		}
	}
	return out
}

func opdwDeployOf(dep *k3dRawItem) *opdwOperatorDef {
	l := dep.Metadata.Labels
	for i := range opdwOperators {
		def := &opdwOperators[i]
		for _, n := range def.deployNames() {
			name := dep.Metadata.Name
			if name == n || strings.HasSuffix(name, "-"+n) || l["app.kubernetes.io/name"] == n && l["app.kubernetes.io/component"] != "webhook" {
				return def
			}
		}
	}
	return nil
}

var opdwPodSuffix = regexp.MustCompile(`^-[a-z0-9]{6,10}-[a-z0-9]{5}$`)

func opdwOwnedByDeploy(pod *k3dRawItem, deploy string) bool {
	rest, ok := strings.CutPrefix(pod.Metadata.Name, deploy)
	return ok && opdwPodSuffix.MatchString(rest)
}

var opdwMetricsArg = regexp.MustCompile(`^--?(?:metrics-bind-address|metrics-addr|metrics-address)(?:=(.*))?$`)

func opdwReadPod(it *k3dRawItem) opdwPod {
	type container struct {
		Name          string
		Image         string
		Command, Args []string
		Ports         []struct {
			Name          string
			ContainerPort json.Number
		}
	}
	var spec struct{ Containers []container }
	var st struct {
		Phase, PodIP      string
		ContainerStatuses []struct {
			Name         string
			Ready        bool
			RestartCount int
			State        struct {
				Waiting    *struct{ Reason, Message string }
				Terminated *struct{ Reason string }
			}
		}
	}
	json.Unmarshal(it.Spec, &spec)
	json.Unmarshal(it.Status, &st)
	p := opdwPod{NS: it.Metadata.Namespace, Name: it.Metadata.Name, IP: st.PodIP, Phase: st.Phase}
	var c *container
	for i := range spec.Containers {
		x := &spec.Containers[i]
		if x.Name == k3dDebugWatchdog || strings.Contains(x.Name, "kube-rbac-proxy") {
			continue
		}
		if c == nil || strings.Contains(x.Name, "operator") || x.Name == "manager" {
			c = x
			if x.Name == "manager" {
				break
			}
		}
	}
	if c == nil {
		return p
	}
	p.Container = c.Name
	if img, _, _ := strings.Cut(c.Image, "@"); strings.Contains(img[strings.LastIndexByte(img, '/')+1:], ":") {
		p.Version = img[strings.LastIndexByte(img, ':')+1:]
	}
	for _, s := range st.ContainerStatuses {
		if s.Name != c.Name {
			continue
		}
		p.Ready, p.Restarts = s.Ready, s.RestartCount
		if w := s.State.Waiting; w != nil {
			p.Why = "It waits: " + strings.TrimSpace(orDefault(w.Reason, "starting")) + "."
		} else if s.State.Terminated != nil {
			p.Why = "It ended: " + orDefault(s.State.Terminated.Reason, "no reason given") + "."
		}
	}
	add := func(scheme, port string) {
		for _, e := range p.Metrics {
			if e.Port == port {
				return
			}
		}
		p.Metrics = append(p.Metrics, opdwEndpoint{scheme, port})
	}
	words := append(append([]string(nil), c.Command...), c.Args...)
	scheme, addr := "http", ""
	for i, w := range words {
		if strings.HasPrefix(strings.TrimLeft(w, "-"), "metrics-secure") && !strings.HasSuffix(w, "=false") {
			scheme = "https"
		}
		if m := opdwMetricsArg.FindStringSubmatch(w); m != nil {
			if addr = m[1]; addr == "" && i+1 < len(words) {
				addr = words[i+1]
			}
		}
	}
	addr = strings.Trim(addr, `"'`)
	switch {
	case addr == "0":
		p.NoMetrics = "The operator runs with its metrics turned off (--metrics-bind-address=0)."
		return p
	case strings.HasPrefix(addr, "127.0.0.1:") || strings.HasPrefix(addr, "localhost:"):
		p.NoMetrics = "The operator serves its metrics only inside its own pod (" + addr + ")."
		return p
	case addr != "":
		port := addr[strings.LastIndexByte(addr, ':')+1:]
		if port == "8443" {
			scheme = "https"
		}
		add(scheme, port)
	}
	for _, x := range c.Ports {
		if strings.Contains(x.Name, "metrics") {
			s := "http"
			if strings.Contains(x.Name, "https") {
				s = "https"
			}
			add(s, x.ContainerPort.String())
		}
	}
	add("http", "8080")
	return p
}

// opdwStateOf says in one word and one sentence how the operator's pods are.
func opdwStateOf(pods []opdwPod) (state, why string) {
	if len(pods) == 0 {
		return "missing", "No database operator was found in this cluster."
	}
	for _, p := range pods {
		switch {
		case p.Phase == "Missing":
			return "missing", p.Why
		case p.Why != "":
			return "restarting", p.Name + ". " + p.Why
		case p.Phase == "Pending":
			return "pending", p.Name + " is not running yet."
		}
	}
	return "running", ""
}
