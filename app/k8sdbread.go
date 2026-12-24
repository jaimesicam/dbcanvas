package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// k8sdbread.go: the board asking the databases themselves, when somebody turned that on.
//
// One statement per member through kubectl exec, with the client and the account that are already in
// the container (k3dpods.go says where each operator mounts it). So DBCanvas reads no Secret for
// this, and no password is in a command line, a log line or the journal.
//
// Only on clusters of DBCanvas's own stacks: a cluster added by its kubeconfig is somebody's, and
// an exec in it is more than reading.

const (
	k8sDBReadLimit   = 8 * time.Second // for one member
	k8sDBReadAtATime = 4
)

const k8sMySQLLogin = `if [ -r /etc/mysql/mysql-users-secret/root ]; then MYSQL_PWD=$(cat /etc/mysql/mysql-users-secret/root)
elif [ -n "$MYSQL_ROOT_PASSWORD" ]; then MYSQL_PWD=$MYSQL_ROOT_PASSWORD
else echo "no root password in this container" >&2; exit 1; fi
export MYSQL_PWD
q() { mysql --connect-timeout=3 -uroot -N -B -e "$1" </dev/null 2>/dev/null || mysql --connect-timeout=3 -h127.0.0.1 -uroot -N -B -e "$1" </dev/null; }
`

// k8sDBScripts is what each kind of pod is asked, by k8sDBPod's kind (a proxy by its own name).
var k8sDBScripts = map[string]struct {
	containers []string
	script     string
	read       func(out string) (k8sDBReading, error)
}{
	"pxc": {[]string{"pxc"}, k8sMySQLLogin + `q "SHOW GLOBAL STATUS WHERE Variable_name IN ('wsrep_local_state_comment','wsrep_cluster_size','wsrep_cluster_status')"`, k8sReadGalera},
	"mysql": {[]string{"mysql", "database"}, k8sMySQLLogin + `q "SELECT 'group', MEMBER_STATE, MEMBER_ROLE, (SELECT COUNT(*) FROM performance_schema.replication_group_members WHERE MEMBER_STATE='ONLINE') FROM performance_schema.replication_group_members WHERE MEMBER_ID=@@server_uuid; SELECT 'readonly', @@super_read_only"
q 'SHOW REPLICA STATUS\G' | grep Seconds_Behind | tr -d ' '; true`, k8sReadMySQL},
	"mongo":  {[]string{"mongod"}, k8sMongoHello, k8sReadMongo},
	"config": {[]string{"mongod"}, k8sMongoHello, k8sReadMongo},
	"pg": {[]string{"database", "postgres"}, `q="SELECT pg_is_in_recovery(), CASE WHEN NOT pg_is_in_recovery() THEN 0 WHEN pg_last_wal_receive_lsn() <= pg_last_wal_replay_lsn() THEN 0 ELSE coalesce(round(extract(epoch FROM now() - pg_last_xact_replay_timestamp())), 0) END, (SELECT count(*) FROM pg_stat_replication)"
psql -w -U postgres -d postgres -AtXc "$q" </dev/null 2>/dev/null || psql -w -h 127.0.0.1 -U postgres -d postgres -AtXc "$q" </dev/null`, k8sReadPG},
	"haproxy": {[]string{"haproxy"}, `for s in /etc/haproxy/pxc/haproxy.sock /etc/haproxy/mysql/haproxy.sock; do [ -S $s ] && { echo "show stat" | socat stdio $s; exit; }; done; echo "no HAProxy socket in this container" >&2; exit 1`, k8sReadHAProxy},
	"proxysql": {[]string{"proxysql"}, `MYSQL_PWD=$PROXY_ADMIN_PASSWORD; [ -r /etc/mysql/mysql-users-secret/proxyadmin ] && MYSQL_PWD=$(cat /etc/mysql/mysql-users-secret/proxyadmin); export MYSQL_PWD
mysql --no-defaults --connect-timeout=3 -u"${PROXY_ADMIN_USER:-proxyadmin}" -h127.0.0.1 -P6032 --protocol=tcp -N -B -e "SELECT hostname FROM runtime_mysql_servers WHERE hostgroup_id IN (11, 8011) AND status='ONLINE' ORDER BY hostgroup_id, weight DESC LIMIT 1" </dev/null`, k8sReadProxySQL},
}

// hello needs no login, so none is used.
const k8sMongoHello = `js='const h=db.hello();print(JSON.stringify({p:!!h.isWritablePrimary,s:!!h.secondary,a:!!h.arbiterOnly,n:(h.hosts||[]).length+(h.passives||[]).length+(h.arbiters||[]).length,w:h.lastWrite?+h.lastWrite.lastWriteDate:0}))'
mongosh --quiet --norc --eval "$js" </dev/null 2>/dev/null || mongosh --quiet --norc --tls --tlsAllowInvalidCertificates --tlsAllowInvalidHostnames --eval "$js" </dev/null`

// k8sReadDB asks every member of the cluster's databases once, by pod uid. A member that does not
// answer has its error, short.
func (a *App) k8sReadDB(ctx context.Context, t k8sWatchTarget, m *k8sMoment) map[string]k8sDBReading {
	if t.StackID == 0 || t.Kubectl == nil || m == nil {
		return nil
	}
	return k8sAskDatabases(ctx, m, t.Kubectl)
}

func k8sAskDatabases(ctx context.Context, m *k8sMoment, kubectl func(ctx context.Context, args ...string) (string, error)) map[string]k8sDBReading {
	out := map[string]k8sDBReading{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, k8sDBReadAtATime)
	for _, c := range m.dbClusters() {
		for _, p := range c.pods {
			key := p.kind
			if key == "proxy" {
				key = p.proxy
			}
			ask, ok := k8sDBScripts[key]
			container := ""
			for _, s := range k8sPodStatusOf(p.it).ContainerStatuses {
				if s.State.Running != nil && slices.Contains(ask.containers, s.Name) {
					container = s.Name
				}
			}
			// A proxy is asked for the writer only, which only a PXC cluster needs it for.
			if !ok || container == "" || p.kind == "proxy" && c.engine != "pxc" {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				cctx, cancel := context.WithTimeout(ctx, k8sDBReadLimit)
				defer cancel()
				text, err := kubectl(cctx, "-n", p.it.Metadata.Namespace, "exec", p.it.Metadata.Name, "-c", container, "--", "sh", "-c", ask.script)
				var d k8sDBReading
				if err == nil {
					d, err = ask.read(text)
				}
				if err != nil {
					// The error of an exec repeats the script it ran; its last line is what went wrong.
					d = k8sDBReading{Err: k8sMaskText(truncate(k8sLastLine(err.Error()), 200))}
					if cctx.Err() != nil {
						d.Err = "it did not answer in time"
					}
				}
				d.At = time.Now()
				mu.Lock()
				out[k8sUID(p.it)] = d
				mu.Unlock()
			}()
		}
	}
	wg.Wait()
	k8sMongoLag(m, out)
	return out
}

func k8sLastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:])
}

func k8sReadGalera(out string) (k8sDBReading, error) {
	v := map[string]string{}
	for _, ln := range strings.Split(out, "\n") {
		if k, val, ok := strings.Cut(strings.TrimSpace(ln), "\t"); ok {
			v[strings.ToLower(k)] = val
		}
	}
	if v["wsrep_local_state_comment"] == "" {
		return k8sDBReading{}, fmt.Errorf("it said nothing about wsrep")
	}
	d := k8sDBReading{Role: "member", Facts: map[string]string{"state": v["wsrep_local_state_comment"], "size": v["wsrep_cluster_size"]}}
	if s := v["wsrep_cluster_status"]; s != "" && s != "Primary" {
		// Cut off from the majority: it answers nobody, whatever its own state says.
		d.Facts["state"] = "Not in the cluster (" + s + ")"
	}
	return d, nil
}

func k8sReadMySQL(out string) (k8sDBReading, error) {
	d := k8sDBReading{Facts: map[string]string{}}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		f := strings.Split(ln, "\t")
		switch {
		case f[0] == "group" && len(f) == 4 && f[1] != "OFFLINE":
			d.Role = map[string]string{"PRIMARY": "primary", "SECONDARY": "replica"}[f[2]]
			d.Facts["size"] = f[3]
			if f[1] != "ONLINE" {
				d.Role = "member"
				d.Facts["state"] = k8sUpper(strings.ToLower(f[1]))
			}
		case f[0] == "readonly" && len(f) == 2 && d.Role == "":
			d.Role = map[string]string{"0": "primary", "1": "replica"}[f[1]]
		case strings.HasPrefix(ln, "Seconds_Behind_Source:") && d.Role == "replica":
			d.Facts["lag"] = k8sLagWords(ln[strings.IndexByte(ln, ':')+1:])
		}
	}
	if d.Role == "" {
		return d, fmt.Errorf("it did not say what its role is")
	}
	return d, nil
}

func k8sLagWords(secs string) string {
	n, err := strconv.ParseFloat(secs, 64)
	switch {
	case err != nil: // NULL: replication does not run
		return "replication stopped"
	case n < 1:
		return "in step"
	}
	return k8sOpSpan(int64(n*1000)) + " behind"
}

func k8sReadPG(out string) (k8sDBReading, error) {
	f := strings.Split(strings.TrimSpace(out), "|")
	if len(f) != 3 {
		return k8sDBReading{}, fmt.Errorf("it did not say what its role is")
	}
	if f[0] == "t" {
		return k8sDBReading{Role: "replica", Facts: map[string]string{"lag": k8sLagWords(f[1])}}, nil
	}
	n, _ := strconv.Atoi(f[2])
	return k8sDBReading{Role: "primary", Facts: map[string]string{"lag": k8sCount(n, "replica connected", "replicas connected")}}, nil
}

func k8sReadMongo(out string) (k8sDBReading, error) {
	var h struct {
		P, S, A bool
		N       int
		W       int64
	}
	if i := strings.IndexByte(out, '{'); i < 0 || json.Unmarshal([]byte(strings.TrimSpace(out[i:])), &h) != nil {
		return k8sDBReading{}, fmt.Errorf("it did not answer hello")
	}
	d := k8sDBReading{Role: "member", Facts: map[string]string{}}
	switch {
	case h.P:
		d.Role = "primary"
	case h.S:
		d.Role = "secondary"
	case h.A:
		d.Role = "arbiter"
	default:
		d.Facts["state"] = "Neither primary nor secondary"
	}
	if h.N > 0 {
		d.Facts["size"] = strconv.Itoa(h.N)
	}
	if h.W > 0 {
		d.Facts["lastWrite"] = strconv.FormatInt(h.W, 10)
	}
	return d, nil
}

// k8sMongoLag says how far each secondary is behind its primary, from the last write each has.
func k8sMongoLag(m *k8sMoment, out map[string]k8sDBReading) {
	for _, c := range m.dbClusters() {
		if c.engine != "mongo" {
			continue
		}
		last := map[string]int64{}
		for _, p := range c.pods {
			if d := out[k8sUID(p.it)]; d.Role == "primary" {
				last[p.set], _ = strconv.ParseInt(d.Facts["lastWrite"], 10, 64)
			}
		}
		for _, p := range c.pods {
			d := out[k8sUID(p.it)]
			if at, _ := strconv.ParseInt(d.Facts["lastWrite"], 10, 64); d.Role == "secondary" && at > 0 && last[p.set] > 0 {
				d.Facts["lag"] = k8sLagWords(strconv.FormatFloat(max(0, float64(last[p.set]-at)/1000), 'f', 1, 64))
			}
		}
	}
}

// k8sReadHAProxy finds the server HAProxy sends writes to: the one that is not a backup while it is
// up, else the first backup that is.
func k8sReadHAProxy(out string) (k8sDBReading, error) {
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(strings.TrimSpace(out), "# ")))
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	rows, err := r.ReadAll()
	if err != nil || len(rows) == 0 {
		return k8sDBReading{}, fmt.Errorf("HAProxy's status could not be read")
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[h] = i
	}
	get := func(row []string, k string) string {
		if i, ok := col[k]; ok && i < len(row) {
			return row[i]
		}
		return ""
	}
	backup := ""
	d := k8sDBReading{Role: "proxy", Facts: map[string]string{}}
	for _, row := range rows[1:] {
		name := get(row, "svname")
		if get(row, "pxname") != "galera-nodes" || name == "BACKEND" || name == "FRONTEND" || !strings.HasPrefix(get(row, "status"), "UP") {
			continue
		}
		if get(row, "act") == "1" {
			d.Facts["writer"] = name
			return d, nil
		}
		if backup == "" {
			backup = name
		}
	}
	d.Facts["writer"] = backup
	return d, nil
}

func k8sReadProxySQL(out string) (k8sDBReading, error) {
	host, _, _ := strings.Cut(strings.TrimSpace(out), ".")
	return k8sDBReading{Role: "proxy", Facts: map[string]string{"writer": host}}, nil
}
