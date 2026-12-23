// k8sKinds.js: which kinds start folded on the Kubernetes States board, and the kinds of other
// APIs a reader can switch on.
//
// A capture holds every resource the API server serves, and a cluster is watched for nearly as
// much. A real cluster has 468 ClusterRoles and two StatefulSets, so what is not about the
// databases starts folded: its chip shows the count, one click from being there.

export const SECONDARY_KINDS = new Set([
  'ReplicaSet', 'ControllerRevision', 'Endpoints', 'EndpointSlice', 'Lease', 'Event',
  'ConfigMap', 'Secret', 'ServiceAccount', 'StorageClass', 'Namespace', 'PodTemplate',
  'Role', 'RoleBinding', 'ClusterRole', 'ClusterRoleBinding', 'NetworkPolicy', 'Ingress',
  'HorizontalPodAutoscaler', 'Certificate', 'CertificateRequest', 'Issuer', 'ClusterIssuer',
  'Order', 'Challenge', 'VolumeSnapshot', 'VolumeSnapshotContent', 'VolumeSnapshotClass',
  'PriorityClass', 'RuntimeClass', 'IngressClass', 'LimitRange', 'ResourceQuota',
  'CustomResourceDefinition', 'APIService', 'ComponentStatus', 'VolumeAttachment',
  'CSIDriver', 'CSINode', 'MutatingWebhookConfiguration', 'ValidatingWebhookConfiguration',
  'ValidatingAdmissionPolicy', 'ValidatingAdmissionPolicyBinding', 'FlowSchema', 'PriorityLevelConfiguration', 'IPAddress', 'ServiceCIDR', 'ClusterTrustBundle',
  'Addon', 'HelmChart', 'HelmChartConfig', 'ServiceL2Status', 'L2Advertisement', 'IPAddressPool',
])

// hiddenByDefault keeps whatever the reader has already decided and hides only kinds this
// board has not seen before, so a kind that was turned on stays on when the board reloads, and one
// that appears later still arrives folded.
export function hiddenByDefault(kinds, seen = null, hidden = null) {
  const nextSeen = new Set(seen || [])
  const nextHidden = new Set(hidden || [])
  for (const k of kinds || []) {
    if (nextSeen.has(k)) continue
    nextSeen.add(k)
    if (SECONDARY_KINDS.has(k)) nextHidden.add(k)
  }
  return { seen: nextSeen, hidden: nextHidden }
}

// NOT_FOLLOWED is what the journal says when an object leaves the board because its kind was
// switched off (app/k8swatch.go), not because it went.
export const NOT_FOLLOWED = 'not followed any more'

// otherKey names a kind of another API the way the server does: "certificates.cert-manager.io".
export const otherKey = (o) => `${o.plural}.${o.group}`

// groupOthers lists the kinds that can be switched on by their API group, narrowed by a search.
export function groupOthers(others, query = '') {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const groups = new Map()
  for (const o of others || []) {
    const text = `${o.kind} ${o.plural} ${o.group}`.toLowerCase()
    if (!words.every((w) => text.includes(w))) continue
    if (!groups.has(o.group)) groups.set(o.group, [])
    groups.get(o.group).push(o)
  }
  return [...groups].sort((a, b) => a[0].localeCompare(b[0]))
    .map(([group, kinds]) => ({ group, kinds: kinds.slice().sort((a, b) => a.kind.localeCompare(b.kind)) }))
}
