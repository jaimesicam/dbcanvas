package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"sigs.k8s.io/yaml"
)

// opscapture.go: taking a capture. pt-k8s-debug-collector runs in a container made for it, on a
// cluster of a stack (K3D, Kubeadm), on one added to Kubernetes States by its kubeconfig, or on any
// cluster by a kubeconfig that is given for this one capture.
//
// What the collector can leave out by a flag is left out by the flag. The rest is taken out of the
// archive on its way to disk (opscapturetrim.go), and capture.json in it says so (opsextra.go).
//
// A kubeconfig is a credential. It goes into the container over an exec's input into /dev/shm, which
// is memory: not into an argument, which Docker's events show, nor onto a disk. It is removed when the
// collector ends, and everything the collector said loses its values before anyone reads it. One that
// is given for a capture exists in this process until the capture ends, and nowhere else.

const (
	opsShmKubeconfig = "/dev/shm/kubeconfig.yaml"
	opsShownConf     = "kubeconfig.yaml" // what the command says where the path of it goes
	opsLogLinesMax   = 1_000_000
	opsNamespacesMax = 50
)

var errOpsCapturing = errors.New("a capture of this cluster is running already")

// opsCaptureTarget is a cluster to capture, and how to reach it from a container.
type opsCaptureTarget struct {
	ID       string // live:<stack>/<frame> | kc:<id> | kubeconfig:<n>
	Kind     string // k3d | kubeadm | kubeconfig
	Label    string
	Cluster  string // what the kept capture is called
	Operator string // when it is known
	StackID  int64
	FrameID  string
	key      string // of its job in App.captures

	conf    func(ctx context.Context) ([]byte, error)                 // the kubeconfig the collector gets
	connect func(ctx context.Context) (*k8sAPI, error)                // its API server, from this process
	kubectl func(ctx context.Context, args ...string) (string, error) // on one of its nodes; nil when that is not ours
	ours    bool                                                      // DBCanvas runs it, so the supplement is read
	network string                                                    // the container's; "" is Docker's own bridge
	hosts   []string
	server  string // a given kubeconfig's address, for what is said when it cannot be reached
}

// ---------------------------------------------------------------- which cluster

// opsLiveTarget is a cluster of a stack: frame and dep as k8sFrameAndServer gives them.
func (a *App) opsLiveTarget(st Stack, frame designFrame, dep Deployment) *opsCaptureTarget {
	t := &opsCaptureTarget{ID: fmt.Sprintf("live:%d/%s", st.ID, frame.ID), Kind: "k3d", Label: st.Name + " · " + orDefault(frame.Label, frame.ID),
		Operator: frame.K3DOperator, StackID: st.ID, FrameID: frame.ID, key: k8sCollectKey(st.ID, frame.ID), network: networkName(st.ID), ours: true}
	t.connect = func(ctx context.Context) (*k8sAPI, error) { return a.k8sConnectStack(ctx, st.ID, dep) }
	t.kubectl = func(ctx context.Context, args ...string) (string, error) {
		return a.kubectl(ctx, dep.ContainerID, args...)
	}
	if frame.Type != "kubeadm" {
		t.Cluster = k3dDeployedCluster(st.ID, frame, dep)
		t.conf = func(ctx context.Context) ([]byte, error) {
			conf, err := a.k3dFetchKubeconfig(ctx, dep.ContainerID, t.Cluster)
			return []byte(conf), err
		}
		return t
	}
	t.Kind, t.Cluster = "kubeadm", orDefault(frame.Label, frame.ID)
	// admin.conf names the control plane by its name in the stack's DNS, which a container without that
	// DNS cannot look up. Its address on the stack's network is in the certificate too, and so is
	// "kubernetes", whatever the address is by now.
	t.conf = func(ctx context.Context) ([]byte, error) {
		if !a.kubeadmInitialized(ctx, dep.ContainerID) {
			return nil, errors.New("this cluster has not been made yet: run kubeadm init on its control plane first")
		}
		raw, err := a.kubectl(ctx, dep.ContainerID, "config", "view", "--raw")
		if err != nil {
			return nil, err
		}
		ip, err := a.engCtx(ctx).ContainerIP(ctx, dep.ContainerID, networkName(st.ID))
		if err != nil || ip == "" {
			return nil, errors.New("the control plane has no address on the stack's network")
		}
		doc, err := k8sReadKubeconfig([]byte(raw))
		if err != nil {
			return nil, err
		}
		return opsPlainKubeconfig(doc, doc.CurrentContext, "https://"+ip+":6443", "kubernetes")
	}
	return t
}

// opsTargetOf is the cluster of live:<stack>/<frame> or kc:<id>.
func (a *App) opsTargetOf(ctx context.Context, src string) (*opsCaptureTarget, error) {
	kind, ref, _ := strings.Cut(src, ":")
	switch kind {
	case "live":
		s, _, err := a.k8sSourceOf(ctx, src)
		if err != nil {
			return nil, err
		}
		st, err := a.store.GetStack(s.StackID)
		if err != nil {
			return nil, errors.New("that stack is not here any more")
		}
		frame, dep, err := a.k8sFrameAndServer(st, buildDoc(st), s.FrameID)
		if err != nil {
			return nil, err
		}
		t := a.opsLiveTarget(st, frame, dep)
		t.Operator = orDefault(t.Operator, s.Operator)
		return t, nil
	case "kc":
		name, conf, err := a.k8sKubeconfigOf(ref)
		if err != nil {
			return nil, err
		}
		return opsGivenTarget("kc:"+ref, name, conf, "")
	}
	return nil, errors.New("src is live:<stack>/<frame>, kc:<id> or kubeconfig")
}

// opsGivenTarget is a cluster by a kubeconfig. Nothing but the one context's address and sign-in is
// taken from it.
func opsGivenTarget(id, name string, raw []byte, context_ string) (*opsCaptureTarget, error) {
	doc, err := k8sReadKubeconfig(raw)
	if err != nil {
		return nil, err
	}
	if context_ == "" {
		if _, context_, err = k8sKubeconfigContexts(raw); err != nil {
			return nil, err
		}
	}
	_, server, _, err := k8sOneContext(doc, context_)
	if err != nil {
		return nil, err
	}
	u0 := server
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return nil, errors.New("the kubeconfig's server address is not a URL")
	}
	if u.User != nil {
		return nil, errors.New("this kubeconfig has a user name or a password in its server address. Use one with a token or a client certificate")
	}
	t := &opsCaptureTarget{ID: id, Kind: "kubeconfig", Label: orDefault(name, context_), key: captureKey(0, id, k8sCollectKind), FrameID: id}
	t.Cluster = t.Label
	serverName := ""
	if ip := net.ParseIP(u.Hostname()); k8sLoopback(u.Hostname()) || ip != nil && ip.IsUnspecified() { // k3d writes 0.0.0.0
		// This machine, seen from a container on it. Where containers share the machine's network its
		// loopback is theirs; elsewhere Docker's name for the machine leads there, and the certificate
		// is still checked for the name it was made for.
		if nodeDialMode() == nodeDialDirect {
			t.network = "host"
		} else {
			serverName = u.Hostname()
			u.Host = "host.docker.internal"
			if p := opsPortOf(server); p != "" {
				u.Host += ":" + p
			}
			server = u.String()
			t.hosts = []string{opsGatewayName + ":host-gateway"}
		}
	}
	conf, err := opsPlainKubeconfig(doc, context_, server, serverName)
	if err != nil {
		return nil, err
	}
	t.conf = func(context.Context) ([]byte, error) { return bytes.Clone(conf), nil }
	near, err := opsPlainKubeconfig(doc, context_, "", "") // the address as this process sees it
	if err != nil {
		return nil, err
	}
	t.connect = func(context.Context) (*k8sAPI, error) { return newK8sAPI(near, "", "", nil) }
	t.server = u0
	return t, nil
}

func opsPortOf(server string) string {
	u, err := url.Parse(server)
	if err != nil {
		return ""
	}
	return u.Port()
}

// opsPlainKubeconfig writes a kubeconfig that holds one context and nothing that could be run or read
// from a file: an address, the authority, and a token or a certificate. What signs in any other way is
// refused in words (newK8sAPI). server and serverName replace the ones it has when not empty.
func opsPlainKubeconfig(doc k8sKubeconfigDoc, name, server, serverName string) ([]byte, error) {
	one, was, _, err := k8sOneContext(doc, name)
	if err != nil {
		return nil, err
	}
	if _, err := newK8sAPI(one, "", "", nil); err != nil {
		return nil, err
	}
	if doc, err = k8sReadKubeconfig(one); err != nil {
		return nil, err
	}
	cl, us := doc.Clusters[0].Cluster, doc.Users[0].User
	if us.Token == "" && us.CertData == "" {
		return nil, errors.New("this kubeconfig has no token and no client certificate, so nobody can sign in with it")
	}
	cluster, user := map[string]any{"server": orDefault(server, was)}, map[string]any{}
	set := func(m map[string]any, k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	if cl.Insecure {
		cluster["insecure-skip-tls-verify"] = true // and no authority: the collector refuses both together
	} else {
		set(cluster, "certificate-authority-data", cl.CAData)
		set(cluster, "tls-server-name", orDefault(cl.TLSServerName, serverName))
	}
	set(user, "client-certificate-data", us.CertData)
	set(user, "client-key-data", us.KeyData)
	set(user, "token", us.Token)
	return yaml.Marshal(map[string]any{"apiVersion": "v1", "kind": "Config", "current-context": "capture",
		"contexts": []any{map[string]any{"name": "capture", "context": map[string]any{"cluster": "capture", "user": "capture"}}},
		"clusters": []any{map[string]any{"name": "capture", "cluster": cluster}},
		"users":    []any{map[string]any{"name": "capture", "user": user}}})
}

// opsScrubber takes the sign-in of a kubeconfig out of a text, then every password.
func opsScrubber(conf []byte) func(string) string {
	var secrets []string
	if doc, err := k8sReadKubeconfig(conf); err == nil {
		for _, u := range doc.Users {
			for _, s := range []string{u.User.Token, u.User.KeyData, u.User.CertData, u.User.Username} {
				if len(s) >= 8 {
					secrets = append(secrets, s)
				}
			}
		}
	}
	return func(s string) string {
		for _, x := range secrets {
			s = strings.ReplaceAll(s, x, k8sMasked)
		}
		return k8sMaskLog(s)
	}
}

// ---------------------------------------------------------------- options and the command

// opsCollector is what the collector in the image can do.
type opsCollector struct {
	Version string `json:"version"`
	// Modern is 3.7 and later: it finds the operators by itself, whatever --resource names, and knows
	// Crunchy's; it writes the logs of every namespace even when it is told one.
	Modern  bool `json:"modern"`
	Skip    bool `json:"skip"`  // --skip-pod-summary
	Check   bool `json:"check"` // --version-check, which asks a server of Percona's
	guessed bool
}

var (
	opsCollector37 = opsCollector{Version: "3.7", Modern: true, Skip: true, Check: true, guessed: true}
	opsCollector36 = opsCollector{Version: "3.6", guessed: true}
	// opsCollectorSeen is the one that ran last, for the command shown before a capture.
	opsCollectorSeen atomic.Pointer[opsCollector]
)

var opsVersionLine = regexp.MustCompile(`(?m)^\s*Version:?\s+v?(\d+\.\d+[\w.\-]*)`)

// opsReadCollector reads what the tool says to --version and --help.
func opsReadCollector(out string) opsCollector {
	c := opsCollector{Skip: strings.Contains(out, "skip-pod-summary"), Check: strings.Contains(out, "version-check")}
	if m := opsVersionLine.FindStringSubmatch(out); m != nil {
		c.Version = m[1]
	}
	c.Modern = c.Skip
	return c
}

// opsResources are the collector's --resource values, with what each brings.
var opsResources = [][2]string{
	{"", "By the cluster's operator"}, {"auto", "Whatever operators are found"}, {"pxc", "Percona XtraDB Cluster"}, {"ps", "Percona Server for MySQL"},
	{"psmdb", "Percona Server for MongoDB"}, {"pgv2", "Percona PostgreSQL, operator 2 and later"}, {"pg", "Percona PostgreSQL, operator 1"},
	{"crunchy", "Crunchy PostgreSQL"}, {"none", "Only Kubernetes' own objects and the logs"},
}

// opsCheckOptions tidies the options, or says what is wrong with them.
func opsCheckOptions(o opsCaptureOptions) (opsCaptureOptions, error) {
	ns := []string{}
	for _, n := range o.Namespaces {
		if n = strings.TrimSpace(n); n == "" || slices.Contains(ns, n) {
			continue
		}
		if len(n) > 63 || !k3dDNSSubdomain.MatchString(n) || strings.Contains(n, ".") {
			return o, fmt.Errorf("%.80q is not a namespace's name", n)
		}
		ns = append(ns, n)
	}
	if len(ns) > opsNamespacesMax {
		return o, fmt.Errorf("that is more than %d namespaces. Leave the list empty to take them all", opsNamespacesMax)
	}
	slices.Sort(ns)
	o.Namespaces = ns
	if !slices.ContainsFunc(opsResources, func(r [2]string) bool { return r[0] == o.Resource }) {
		return o, fmt.Errorf("the collector knows no resource %.40q", o.Resource)
	}
	if o.LogLines < 0 || o.LogLines > opsLogLinesMax {
		return o, fmt.Errorf("the log lines are a number from 1 to %d, or 0 for all of them", opsLogLinesMax)
	}
	return o, nil
}

// opsResourceFor is the --resource a capture runs with.
func opsResourceFor(v opsCollector, o opsCaptureOptions, operator string) string {
	if o.Resource != "" {
		return o.Resource
	}
	r := k8sCollectResource(operator)
	if r == "none" && (v.Modern || operator == "") {
		return "auto" // 3.7 finds Crunchy's clusters and what OpenEverest runs beneath; "none" would leave them out
	}
	return r
}

// opsCollectArgs is the command, with the kubeconfig's path as given.
func opsCollectArgs(v opsCollector, o opsCaptureOptions, operator, conf string) []string {
	args := []string{"pt-k8s-debug-collector", "--kubeconfig", conf, "--resource", opsResourceFor(v, o, operator)}
	if len(o.Namespaces) == 1 {
		args = append(args, "--namespace", o.Namespaces[0])
	}
	if o.NoSummaries && v.Skip {
		args = append(args, "--skip-pod-summary")
	}
	if v.Check {
		args = append(args, "--no-version-check")
	}
	return args
}

// opsCollectLine is the command to copy. No part of it needs quoting: every value was checked.
func opsCollectLine(v opsCollector, o opsCaptureOptions, operator string) string {
	return strings.Join(opsCollectArgs(v, o, operator, opsShownConf), " ")
}

// opsAfterwards says what this collector has no flag for, and so is done to the archive afterwards.
func opsAfterwards(v opsCollector, o opsCaptureOptions) []string {
	out := []string{}
	switch n := len(o.Namespaces); {
	case n == 1 && v.Modern:
		out = append(out, "The collector takes the objects of "+o.Namespaces[0]+" only, but the pod logs of every namespace. DBCanvas takes the others out of the archive afterwards.")
	case n > 1:
		out = append(out, "The collector takes one namespace or all of them. DBCanvas lets it take all, and keeps "+k8sSomeOf(o.Namespaces, 4)+".")
	}
	if len(o.Namespaces) > 0 {
		out = append(out, "What belongs to no namespace stays in: nodes, volumes, storage classes, cluster roles and definitions.")
	}
	if o.NoSummaries && !v.Skip {
		out = append(out, "This collector has no option to leave out the database summaries. They are made, and taken out of the archive afterwards.")
	}
	if o.LogLines > 0 {
		out = append(out, fmt.Sprintf("The collector has no option for the length of a log. Each container's log is cut to its last %d lines afterwards. The database's own log files are kept whole.", o.LogLines))
	}
	return out
}

// ---------------------------------------------------------------- the capture

// opsCaptured is a finished capture, not kept yet.
type opsCaptured struct {
	Path     string
	Size     int64
	At       time.Time
	Operator string
	Info     opsCaptureInfo
}

const opsCollectScript = `cd ` + k8sCollectDir + ` && rm -f cluster-dump*.tar.gz; "$@" > collector.out 2>&1; code=$?
rm -f ` + opsShmKubeconfig + `
f=$(ls -t cluster-dump*.tar.gz 2>/dev/null | head -1)
[ -z "$f" ] || [ "$f" = cluster-dump.tar.gz ] || mv "$f" cluster-dump.tar.gz
tail -c 4000 collector.out
[ -s cluster-dump.tar.gz ] || exit 97
exit $code`

// opsRunCapture takes one capture and writes it into the captures' directory under a passing name.
// say gets what it is doing. Everything it makes is gone when it returns, but the file.
func (a *App) opsRunCapture(ctx context.Context, t *opsCaptureTarget, o opsCaptureOptions, say func(string)) (_ *opsCaptured, err error) {
	began := time.Now().UTC()
	info := opsCaptureInfo{Format: opsExtraFormat, TakenAt: began.Format(time.RFC3339), Kind: t.Kind, Cluster: t.Label, Options: o,
		Cut: []string{}, Warnings: []string{}, Steps: []opsExtraStep{}, Previous: []opsExtraLog{}}
	say("Getting the cluster's kubeconfig")
	conf, err := t.conf(ctx)
	if err != nil {
		return nil, fmt.Errorf("get the cluster's kubeconfig: %s", k8sMaskText(lastLines(err.Error(), 300)))
	}
	scrub := opsScrubber(conf)
	defer clear(conf)

	extra := map[string][]byte{}
	if t.ours && !o.NoExtra {
		say("Reading what the collector leaves out")
		extra = opsReadExtra(ctx, t.connect, t.kubectl, &info, scrub)
	}

	say("Starting the collector's container")
	eng := a.engCtx(ctx)
	if err := a.ensureImage(ctx, eng, k8sCollectorImage(), func(s string) { say(s) }); err != nil {
		return nil, fmt.Errorf("the collector image: %w", err)
	}
	cid, err := eng.ContainerCreate(ctx, ContainerSpec{
		Name:       helperName("k8scollect", time.Now().UnixNano()),
		Image:      k8sCollectorImage(),
		Cmd:        []string{"sleep", strconv.Itoa(int((k8sCollectTimeout + time.Minute).Seconds()))},
		Network:    t.network,
		ExtraHosts: t.hosts,
		NoRestart:  true,
		AutoRemove: true,
		Platform:   "linux/" + platformArch(),
	})
	if err != nil {
		return nil, fmt.Errorf("create the collector container: %w", err)
	}
	defer eng.ContainerRemove(context.WithoutCancel(ctx), cid)
	if err := eng.ContainerStart(ctx, cid); err != nil {
		return nil, fmt.Errorf("start the collector container: %w", err)
	}

	if len(t.hosts) > 0 {
		if _, err := eng.Exec(ctx, cid, []string{"bash", "-c", opsFindMachine}, nil); err != nil {
			return nil, fmt.Errorf("find this machine from the collector container: %w", err)
		}
	}

	v := opsCollector36
	if res, err := eng.Exec(ctx, cid, []string{"bash", "-c", "pt-k8s-debug-collector --version 2>&1; pt-k8s-debug-collector --help 2>&1; true"}, nil); err != nil {
		return nil, fmt.Errorf("ask the collector for its version: %w", err)
	} else if c := opsReadCollector(res.Stdout + res.Stderr); c.Version != "" || c.Skip {
		v = c
		opsCollectorSeen.Store(&c)
	}
	info.Collector, info.Command = v.Version, opsCollectLine(v, o, t.Operator)
	if b := extra[opsExtraDir+"versions.json"]; b != nil { // read before the collector said its own
		var x opsExtraVersions
		json.Unmarshal(b, &x)
		x.Collector = v.Version
		extra[opsExtraDir+"versions.json"] = opsExtraJSON(x)
	}

	if res, err := eng.ExecInput(ctx, cid, "", []string{"bash", "-c", "umask 077 && cat > " + opsShmKubeconfig}, nil, conf); err != nil {
		return nil, fmt.Errorf("give the collector its kubeconfig: %s", scrub(lastLines(err.Error(), 300)))
	} else if res.Code != 0 {
		return nil, fmt.Errorf("give the collector its kubeconfig: %s", scrub(lastLines(res.Stderr, 300)))
	}

	say("Collecting")
	stop := opsWatchSize(ctx, eng, cid, say)
	args := append([]string{"bash", "-c", opsCollectScript, "collect"}, opsCollectArgs(v, o, t.Operator, opsShmKubeconfig)...)
	res, err := eng.Exec(ctx, cid, args, nil)
	stop()
	ended := time.Now().UTC()
	info.EndedAt = ended.Format(time.RFC3339)
	said := strings.TrimSpace(scrub(res.Stdout + res.Stderr))
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("the collector did not finish in %s. Take fewer namespaces, or leave out the database summaries", opsMinutes(k8sCollectTimeout))
	case err != nil:
		return nil, fmt.Errorf("run the collector: %s", scrub(err.Error()))
	case res.Code == 97:
		return nil, fmt.Errorf("the collector wrote no archive. It said: %s", lastLines(orDefault(said, "nothing"), 600))
	case res.Code != 0:
		info.Warnings = append(info.Warnings, "The collector ended with an error, so the capture may not be whole. It said: "+lastLines(orDefault(said, "nothing"), 400))
	}

	say("Reading the archive back")
	out, err := a.opsFetchArchive(ctx, eng, cid, &info, v, extra, scrub)
	if err != nil {
		return nil, err
	}
	out.At, out.Operator = ended, orDefault(t.Operator, out.Operator)
	return out, nil
}

// opsFindMachine makes host.docker.internal lead to this machine. Docker Desktop, OrbStack and Colima
// resolve the name themselves, and only they know the right address: Docker's own gateway is the Linux
// machine they run in. A plain Docker Engine does not know the name, and there the gateway is right.
const (
	opsGatewayName = "dbcanvas-gateway.internal"
	opsFindMachine = `getent hosts host.docker.internal >/dev/null 2>&1 && exit 0
a=$(getent hosts ` + opsGatewayName + ` | awk '{print $1; exit}')
[ -n "$a" ] && echo "$a host.docker.internal" >>/etc/hosts`
)

func opsMinutes(d time.Duration) string { return fmt.Sprintf("%d minutes", int(d.Minutes())) }

// opsWatchSize tells how much the collector has written so far, until it is stopped.
var opsWatchEvery = 3 * time.Second

func opsWatchSize(ctx context.Context, eng Engine, cid string, say func(string)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	began := time.Now()
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(opsWatchEvery):
			}
			res, err := eng.Exec(ctx, cid, []string{"bash", "-c", "cat " + k8sCollectDir + "/cluster-dump*.tar.gz 2>/dev/null | wc -c"}, nil)
			if err != nil || ctx.Err() != nil {
				continue
			}
			s := int(time.Since(began).Seconds())
			text := fmt.Sprintf("Collecting, %d s", s)
			if s >= 60 {
				text = fmt.Sprintf("Collecting, %d min %d s", s/60, s%60)
			}
			if n, _ := strconv.ParseInt(strings.TrimSpace(res.Stdout), 10, 64); n > 0 {
				text += fmt.Sprintf(", %s written", humanBytes(float64(n)))
			}
			say(text)
		}
	}()
	return func() { cancel(); <-done }
}

// opsFetchArchive streams the archive out of the container, through the trimming, into a file.
func (a *App) opsFetchArchive(ctx context.Context, eng Engine, cid string, info *opsCaptureInfo, v opsCollector, extra map[string][]byte, scrub func(string) string) (*opsCaptured, error) {
	rc, err := eng.GetArchiveStream(ctx, cid, k8sDumpPath)
	if err != nil {
		return nil, fmt.Errorf("read the archive back: %w", err)
	}
	defer rc.Close()
	outer := tar.NewReader(rc)
	for {
		h, err := outer.Next()
		if err != nil {
			return nil, fmt.Errorf("read the archive back: %w", err)
		}
		if h.Typeflag == tar.TypeReg {
			break
		}
	}
	dir := k8sDumpDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".capture-*.tmp") // 0600
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	got, err := opsTrimArchive(f, outer, info, v, extra, scrub)
	if err != nil {
		return nil, err
	}
	if got.objects == 0 {
		return nil, fmt.Errorf("the collector could not read one object. It said: %s", lastLines(orDefault(got.firstError, "nothing"), 600))
	}
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("write the capture: %w", err)
	}
	ok = true
	return &opsCaptured{Path: f.Name(), Size: st.Size(), Operator: got.operator, Info: *info}, nil
}

// ---------------------------------------------------------------- keeping it, and the job

// opsKeepCapture gives a finished capture its name and its row.
func (a *App) opsKeepCapture(t *opsCaptureTarget, c *opsCaptured) (k8sDump, error) {
	base := fmt.Sprintf("clusterdump-%s-%s", sanitizeName(t.Cluster), c.At.Format("20060102-150405"))
	file := filepath.Join(k8sDumpDir(), base+".tar.gz")
	for i := 2; ; i++ { // two clusters of one name, in one second
		if _, err := os.Stat(file); err != nil {
			break
		}
		file = filepath.Join(k8sDumpDir(), fmt.Sprintf("%s-%d.tar.gz", base, i))
	}
	if err := os.Rename(c.Path, file); err != nil {
		os.Remove(c.Path)
		return k8sDump{}, err
	}
	d := k8sDump{StackID: t.StackID, FrameID: t.FrameID, Cluster: t.Cluster, Operator: c.Operator,
		CapturedAt: c.At.Format(time.RFC3339), SizeBytes: c.Size, Path: file}
	if strings.HasPrefix(t.ID, "kubeconfig:") {
		d.FrameID = "" // the job's number means nothing later
	}
	id, err := a.store.InsertK8sDump(d)
	if err != nil {
		os.Remove(file)
		return k8sDump{}, err
	}
	d.ID = id
	a.k8sMarkCapture(d)
	a.opsSeenFill()
	return d, nil
}

// opsClaim takes the cluster's place in App.captures: one capture of a cluster at a time.
func (a *App) opsClaim(t *opsCaptureTarget) (*captureState, bool) {
	st := &captureState{Status: captureRunning, Started: time.Now().UTC().Format(time.RFC3339), Message: "Starting"}
	for {
		was, there := a.captures.LoadOrStore(t.key, st)
		if !there {
			return st, true
		}
		if was.(*captureState).Status == captureRunning {
			return nil, false
		}
		if a.captures.CompareAndSwap(t.key, was, st) {
			return st, true
		}
	}
}

// opsCaptureNow takes a capture, keeps it, and tells how it went in App.captures as it goes.
func (a *App) opsCaptureNow(ctx context.Context, t *opsCaptureTarget, o opsCaptureOptions) (k8sDump, error) {
	o, err := opsCheckOptions(o)
	if err != nil {
		return k8sDump{}, err
	}
	st, ok := a.opsClaim(t)
	if !ok {
		return k8sDump{}, errOpsCapturing
	}
	return a.opsCaptureClaimed(ctx, t, o, st)
}

func (a *App) opsCaptureClaimed(ctx context.Context, t *opsCaptureTarget, o opsCaptureOptions, st *captureState) (d k8sDump, err error) {
	ctx, cancel := context.WithTimeout(ctx, k8sCollectTimeout)
	defer cancel()
	end := captureState{Name: "cluster-dump.tar.gz", Started: st.Started, Status: captureError}
	// A state is read by others while it is there: each is a new one, never changed.
	defer func() {
		if p := recover(); p != nil {
			d, err = k8sDump{}, errors.New("DBCanvas failed while taking it. The server's log says where")
			fmt.Fprintf(os.Stderr, "capture of %s: panic: %v\n", t.ID, p)
		}
		if err != nil {
			end.Status, end.Message = captureError, lastLines(err.Error(), 700)
		}
		end.Finished = time.Now().UTC().Format(time.RFC3339)
		a.captures.Store(t.key, &end)
	}()
	c, err := a.opsRunCapture(ctx, t, o, func(s string) {
		a.captures.Store(t.key, &captureState{Status: captureRunning, Started: st.Started, Message: s})
	})
	if err != nil {
		return k8sDump{}, err
	}
	if d, err = a.opsKeepCapture(t, c); err != nil {
		return k8sDump{}, fmt.Errorf("keep the capture: %w", err)
	}
	end.Status, end.Dump, end.Warnings = captureDone, d.ID, append(slices.Clone(c.Info.Warnings), c.Info.Cut...)
	end.Message = fmt.Sprintf("The archive is ready (%s)", humanBytes(float64(c.Size)))
	return d, nil
}

// opsStartCapture starts a capture in the background, and says no when one runs already. A capture is
// a job: it ends whether or not anybody kept its panel open, so the bell says how it ended.
func (a *App) opsStartCapture(ctx context.Context, t *opsCaptureTarget, o opsCaptureOptions) bool {
	st, ok := a.opsClaim(t)
	if !ok {
		return false
	}
	eng := a.engCtx(ctx)
	go func() {
		d, err := a.opsCaptureClaimed(withEngine(context.Background(), eng), t, o, st)
		if err != nil {
			a.notifyStack(t.StackID, "capture.error", "error", "Cluster dump failed", t.Label+": "+lastLines(err.Error(), 160), "")
			return
		}
		a.notify(Notification{Type: "capture.done", Severity: "success", Title: "Cluster dump ready", StackID: t.StackID, JobID: fmt.Sprintf("dump:%d", d.ID),
			Body: t.Label + ": cluster-dump.tar.gz ready (" + humanBytes(float64(d.SizeBytes)) + "). Open it in Diagnose, Operator Summary."})
	}()
	return true
}

// opsJob is the state of a cluster's capture since DBCanvas started.
func (a *App) opsJob(key string) *captureState {
	if v, ok := a.captures.Load(key); ok {
		return v.(*captureState)
	}
	return &captureState{Status: captureIdle}
}

// opsArchiveName cleans a member's name and drops the archive's own folder.
func opsArchiveName(name string) string {
	name = path.Clean(name)
	if i := strings.Index(name, "cluster-dump/"); i >= 0 {
		name = name[i+len("cluster-dump/"):]
	}
	return name
}
