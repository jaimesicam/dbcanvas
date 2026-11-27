// k8sMembers.js — a Kubernetes cluster's database, as members of its frame. A K3D frame's own
// members are the k3s nodes; what runs on them is the operator's database cluster, as pods. With
// Live on, those pods are drawn under the frame (components/PodStrip.jsx), each coloured by its
// health, so the canvas shows the database the way it shows a VM cluster's members — and a click
// opens the cluster in Kubernetes States for the rest.

// dbPods picks the database cluster's pods from every pod in the cluster (app/k3dpods.go): the
// ones in the operator's namespace, without the operator's own pod and without finished jobs
// (backups, restores), which come and go and are not members. Each gets a health: 'ok' when it
// runs with every container ready, 'warn' while it starts or is not ready, 'down' when it failed.
export function dbPods(pods, namespace = 'default') {
  return (pods || [])
    .filter((p) => p.namespace === namespace && !/operator/i.test(p.name) && p.phase !== 'Succeeded')
    .map((p) => {
      const main = (p.containers || []).filter((c) => !c.init)
      const ready = main.filter((c) => c.ready).length
      const health = p.phase === 'Failed' || p.phase === 'Unknown' ? 'down'
        : p.phase === 'Running' && main.length > 0 && ready === main.length ? 'ok'
        : main.some((c) => c.state === 'terminated' || c.state === 'waiting') && p.phase === 'Running' ? 'down'
        : 'warn'
      return { name: p.name, phase: p.phase || 'Unknown', ready: `${ready}/${main.length}`, health }
    })
}

// The strip's size on the canvas, so the lanes leave room for it (StackEditor unitsOf).
export const POD_HEAD = 24
export const POD_ROW = 26
export const POD_W = 150
export const podCols = (w) => Math.max(1, Math.floor((Math.max(w, POD_W) - 8) / POD_W))
export const podsHeight = (n, w) => (n > 0 ? POD_HEAD + Math.ceil(n / podCols(w)) * POD_ROW + 6 : 0)
