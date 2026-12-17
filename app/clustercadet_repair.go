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

// Cluster Cadet repairs its cluster in place, in two steps, and never creates, destroys or
// redeploys a stack or a cluster:
//
//   - Reset to base puts back what the cluster looked like when Cluster Cadet first found it
//     healthy: the static Pod manifests, the kubelet config and the admin kubeconfig on every
//     node (a baseline kept on each node in /root/.clustercadet/baseline), the node taints,
//     uncordoned nodes, no lab namespaces.
//   - Re-initialize runs kubeadm reset on every node, then the same init, joins and pod network
//     DBCanvas deployed the cluster with, and takes a new baseline.
//
// When neither brings the cluster back, the app asks the learner to destroy and deploy the
// stack again; their progress is in the data folder and is kept.

const ccBaselineDir = "/root/.clustercadet/baseline"

// ccBaselineScript records a node's baseline: once, and again when the node's kubelet release
// has changed since (the learner upgraded the cluster; Reset to base must not take it back to
// the old release's manifests). On the control plane it also records each node's taints.
const ccBaselineScript = `set -e
B=` + ccBaselineDir + `
V="$(kubelet --version 2>/dev/null)"
[ -f "$B/.complete" ] && [ "$(cat "$B/version" 2>/dev/null)" = "$V" ] && exit 0
rm -rf "$B" && mkdir -p "$B/manifests" "$B/removed"
cp -a /etc/kubernetes/manifests/. "$B/manifests/" 2>/dev/null || true
[ -f /var/lib/kubelet/config.yaml ] && cp -a /var/lib/kubelet/config.yaml "$B/kubelet-config.yaml"
[ -f /etc/kubernetes/admin.conf ] && cp -a /etc/kubernetes/admin.conf "$B/admin.conf"
if [ -f /etc/kubernetes/admin.conf ]; then
  KUBECONFIG=/etc/kubernetes/admin.conf kubectl get nodes -o jsonpath='{range .items[*]}{.metadata.name}{"="}{range .spec.taints[*]}{.key}:{.effect},{end}{"\n"}{end}' > "$B/taints.txt"
fi
echo "$V" > "$B/version"
touch "$B/.complete"
echo baseline recorded
`

// ccRestoreNodeScript puts a node's baseline back: manifests not in it are moved aside (kept
// in the baseline's removed/ folder), changed ones restored, the kubelet config restored, and
// the kubelet and containerd running again.
const ccRestoreNodeScript = `B=` + ccBaselineDir + `
[ -f "$B/.complete" ] || { echo "PROBLEM $(hostname) has no baseline to reset to"; exit 0; }
changed=0
for f in /etc/kubernetes/manifests/*; do
  [ -e "$f" ] || continue
  if [ ! -f "$B/manifests/$(basename "$f")" ]; then mv "$f" "$B/removed/$(date +%s)-$(basename "$f")"; changed=1; fi
done
for b in "$B"/manifests/*; do
  [ -e "$b" ] || continue
  f=/etc/kubernetes/manifests/$(basename "$b")
  cmp -s "$b" "$f" || { cp -a "$b" "$f"; changed=1; }
done
if [ -f "$B/kubelet-config.yaml" ] && ! cmp -s "$B/kubelet-config.yaml" /var/lib/kubelet/config.yaml; then
  cp -a "$B/kubelet-config.yaml" /var/lib/kubelet/config.yaml; changed=1
fi
if [ -f "$B/admin.conf" ] && ! cmp -s "$B/admin.conf" /etc/kubernetes/admin.conf; then
  cp -a "$B/admin.conf" /etc/kubernetes/admin.conf
fi
[ -f "$B/admin.conf" ] && { mkdir -p /root/.kube; cp -f "$B/admin.conf" /root/.kube/config; chmod 600 /root/.kube/config; }
systemctl is-active -q containerd || systemctl restart containerd
systemctl daemon-reload
systemctl enable kubelet >/dev/null 2>&1
if [ "$changed" = 1 ] || ! systemctl is-active -q kubelet; then systemctl restart kubelet; fi
echo "restored $(hostname)"
`

// ccRestoreClusterScript runs on the control plane once the nodes are restored: it waits for
// the API server, uncordons every node, removes taints the baseline does not have, and
// deletes every lab namespace.
const ccRestoreClusterScript = `export KUBECONFIG=/etc/kubernetes/admin.conf
B=` + ccBaselineDir + `
for i in $(seq 1 60); do kubectl get nodes >/dev/null 2>&1 && break; sleep 3; done
kubectl get nodes >/dev/null 2>&1 || { echo "PROBLEM the API server did not come back"; exit 0; }
for n in $(kubectl get nodes -o jsonpath='{.items[*].metadata.name}'); do kubectl uncordon "$n" >/dev/null 2>&1; done
if [ -f "$B/taints.txt" ]; then
  while IFS= read -r line; do
    node=${line%%=*}; want=",${line#*=}"
    for t in $(kubectl get node "$node" -o jsonpath='{range .spec.taints[*]}{.key}:{.effect}{" "}{end}' 2>/dev/null); do
      case "$want" in *",$t,"*) ;; *) kubectl taint node "$node" "$t-" >/dev/null 2>&1 ;; esac
    done
  done < "$B/taints.txt"
fi
kubectl delete ns -l ` + clustercadet.LabLabel + ` --wait=false >/dev/null 2>&1 || true
echo cluster restored
`

// ccResetNodeScript wipes a node for a re-initialize: kubeadm reset, the pod network's config
// and rules, and the old baseline.
const ccResetNodeScript = `kubeadm reset -f >/dev/null 2>&1 || true
rm -rf /etc/cni/net.d/* /root/.kube/config ` + ccBaselineDir + `
iptables -F 2>/dev/null; iptables -t nat -F 2>/dev/null; iptables -t mangle -F 2>/dev/null; iptables -X 2>/dev/null
ip link delete vxlan.calico 2>/dev/null; ip link delete flannel.1 2>/dev/null; ip link delete cni0 2>/dev/null
for l in cilium_host cilium_net cilium_vxlan; do ip link delete $l 2>/dev/null; done; rm -rf /var/run/cilium /sys/fs/bpf/tc 2>/dev/null
systemctl restart containerd
echo "reset $(hostname)"
`

// clusterCadetBaseline records every node's baseline the first time the cluster is healthy, and
// a node's again when its release changed (only with no lab on the cluster).
func (a *App) clusterCadetBaseline(ctx context.Context, st Stack, nodeID string, nodes []clusterCadetNode) {
	dep, err := a.store.GetDeployment(st.ID, nodeID)
	if err != nil {
		return
	}
	var cfg clusterCadetConfig
	json.Unmarshal(dep.Config, &cfg)
	if cfg.BaselineAt != "" && len(cfg.Active) > 0 {
		return
	}
	for _, n := range nodes {
		if _, err := a.ccExec(ctx, n, ccBaselineScript, nil, 60*time.Second); err != nil {
			return
		}
	}
	if cfg.BaselineAt == "" {
		a.clusterCadetUpdateConfig(st.ID, nodeID, func(c *clusterCadetConfig) { c.BaselineAt = time.Now().Format(time.RFC3339) })
	}
}

// clusterCadetHealth runs the preflight; it reports the problems it found.
func (a *App) clusterCadetHealth(ctx context.Context, cp clusterCadetNode, active []string) *ccHealth {
	out, err := a.ccExec(ctx, cp, clustercadet.HealthScript(active), nil, 60*time.Second)
	h := &ccHealth{Problems: clustercadet.ParseHealth(out)}
	if err != nil {
		h.Problems = append(h.Problems, "the health check could not run on "+cp.Host+": "+err.Error())
	}
	h.OK = len(h.Problems) == 0
	return h
}

// clusterCadetWaitHealthy repeats the preflight until it passes or the time is up.
func (a *App) clusterCadetWaitHealthy(ctx context.Context, cp clusterCadetNode, timeout time.Duration) *ccHealth {
	deadline := time.Now().Add(timeout)
	for {
		h := a.clusterCadetHealth(ctx, cp, nil)
		if h.OK || time.Now().After(deadline) {
			return h
		}
		select {
		case <-ctx.Done():
			return h
		case <-time.After(5 * time.Second):
		}
	}
}

// clusterCadetResetBase resets every lab on the cluster and puts the baseline back.
func (a *App) clusterCadetResetBase(ctx context.Context, st Stack, nodeID string, nodes []clusterCadetNode, set *clustercadet.Set) *ccHealth {
	run := ccRunnerFor(st.ID, nodeID)
	dep, _ := a.store.GetDeployment(st.ID, nodeID)
	var cfg clusterCadetConfig
	json.Unmarshal(dep.Config, &cfg)
	for _, inst := range cfg.Active {
		a.clusterCadetReset(st, nodeID, nodes, set, inst.ID)
	}
	cp, ok := ccNode(nodes, "")
	if !ok {
		return &ccHealth{Problems: []string{"the cluster has no control plane"}}
	}
	run.labMu.Lock()
	defer run.labMu.Unlock()
	var probs []string
	for _, n := range nodes {
		out, err := a.ccExec(ctx, n, ccRestoreNodeScript, nil, 2*time.Minute)
		if err != nil {
			probs = append(probs, n.Host+": "+err.Error())
		}
		probs = append(probs, clustercadet.ParseHealth(out)...)
	}
	out, err := a.ccExec(ctx, cp, ccRestoreClusterScript, nil, 4*time.Minute)
	if err != nil {
		probs = append(probs, cp.Host+": "+err.Error())
	}
	probs = append(probs, clustercadet.ParseHealth(out)...)
	if len(probs) > 0 {
		return &ccHealth{Problems: probs}
	}
	return a.clusterCadetWaitHealthy(ctx, cp, 3*time.Minute)
}

// clusterCadetReinit rebuilds the cluster in place with kubeadm, the way DBCanvas deployed it.
func (a *App) clusterCadetReinit(ctx context.Context, st Stack, nodeID string, nodes []clusterCadetNode, set *clustercadet.Set) *ccHealth {
	fail := func(f string, args ...any) *ccHealth {
		return &ccHealth{Problems: []string{fmt.Sprintf(f, args...)}}
	}
	doc := buildDoc(st)
	f, linked := clusterCadetLink(doc, nodeID)
	if !linked {
		return fail("Cluster Cadet is not linked to a Kubeadm Cluster")
	}
	cp, ok := ccNode(nodes, "")
	if !ok {
		return fail("the cluster has no control plane")
	}
	run := ccRunnerFor(st.ID, nodeID)
	run.labMu.Lock()
	defer run.labMu.Unlock()
	// Every lab instance goes with the cluster.
	a.clusterCadetUpdateConfig(st.ID, nodeID, func(c *clusterCadetConfig) { c.Active = nil; c.BaselineAt = "" })
	for _, n := range nodes {
		if _, err := a.ccExec(ctx, n, ccResetNodeScript, nil, 3*time.Minute); err != nil {
			return fail("kubeadm reset on %s: %v", n.Host, err)
		}
	}
	if out, err := a.ccExec(ctx, cp, kubeadmInitScript, nil, 6*time.Minute); err != nil {
		return fail("kubeadm init on %s: %v %s", cp.Host, err, kubeadmTail(out, 5))
	}
	join, err := a.ccExec(ctx, cp, `kubeadm token create --print-join-command`, nil, time.Minute)
	if err != nil {
		return fail("join command from %s: %v", cp.Host, err)
	}
	join = strings.TrimSpace(kubeadmTail(join, 1))
	for _, n := range nodes {
		if n.Role == "control-plane" {
			continue
		}
		if _, err := a.ccExec(ctx, n, kubeadmJoinScript, []string{"JOIN=" + join}, 4*time.Minute); err != nil {
			return fail("kubeadm join on %s: %v", n.Host, err)
		}
	}
	cni := kubeadmCNI(f)
	cniVer := kubeadmCNIVersion(cni)
	_, reach, _ := a.intranetEndpoint(ctx, st.ID)
	env := []string{"CNI=" + cni, "VER=" + cniVer, "CLI=" + kubeadmCiliumCLIVersion, "POD_CIDR=" + kubeadmPodCIDR, "REACH=" + reach}
	if kubeadmHasVM(st, f, doc) {
		env = append(env, "ENCAP=VXLAN")
	}
	if _, err := a.ccExec(ctx, cp, kubeadmCNIScript, env, 12*time.Minute); err != nil {
		return fail("installing %s: %v", cni, err)
	}
	if len(nodes) == 1 {
		a.ccExec(ctx, cp, `KUBECONFIG=/etc/kubernetes/admin.conf kubectl taint nodes --all node-role.kubernetes.io/control-plane- >/dev/null 2>&1 || true`, nil, time.Minute)
	}
	if _, err := a.ccExec(ctx, cp, kubeadmWaitReadyScript, []string{"NODES=" + strconv.Itoa(len(nodes)), "TIMEOUT=600"}, 12*time.Minute); err != nil {
		return fail("the nodes are not Ready after re-initializing: %v", err)
	}
	h := a.clusterCadetWaitHealthy(ctx, cp, 3*time.Minute)
	if h.OK {
		a.clusterCadetBaseline(ctx, st, nodeID, nodes)
	}
	return h
}
