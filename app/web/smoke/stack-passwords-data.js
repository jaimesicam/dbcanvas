// The Passwords panel's sample stack: made-up passwords, one group of each kind the server
// answers with (app/stackpasswords.go).
const acc = (user, password, use, more = {}) => ({ user, password, use, ...more })
const mysql = (user, host) => ({ command: `docker exec -it ${host} mysql -u${user} -p` })

export const passwordGroups = [
  { id: 'n-pxc', name: 'pxc-cluster-01', kind: 'PXC · 3 nodes', type: 'pxc', nodeIds: ['n-pg-01'], nodes: ['pxc-01', 'pxc-02', 'pxc-03'], frameId: 'f-pxc', state: 'ready', accounts: [
    acc('root', 'sample-root-41', 'on the node only', mysql('root', 'pxc-01')),
    acc('app', 'sample-app-93', 'applications', mysql('app', 'pxc-01')),
    acc('monitor', 'sample-mon-58', 'health checks', { internal: true, ...mysql('monitor', 'pxc-01') }),
    acc('repl', 'sample-repl-16', 'replication', { internal: true, ...mysql('repl', 'pxc-01') })] },
  { id: 'n-pmm', name: 'pmm-01', kind: 'PMM server', type: 'pmm', nodeIds: ['n-pg-01'], nodes: ['pmm-01'], state: 'ready', accounts: [
    acc('admin', 'sample-pmm-35!', 'web sign-in', { initial: true, link: 'https://localhost:8443/' })] },
  { id: 'n-intranet', name: 'intranet-01', kind: 'DNS, LDAP, mail', type: 'intranet', nodeIds: ['n-intranet-01'], nodes: ['intranet-01'], state: 'ready', accounts: [
    acc('cn=admin,dc=example,dc=net', 'sample-ldap-82-with-a-longer-value-than-most', 'LDAP directory', { command: 'ldapwhoami -x -D cn=admin,dc=example,dc=net -W' }),
    acc('postmaster@example.net', 'sample-mail-64', 'webmail', { link: 'http://localhost:8025/' })] },
  { id: 'k-ok', name: 'k3d-00', kind: 'Kubernetes · 3 nodes', type: 'k3d', nodeIds: ['n-pg-01'], nodes: ['k3d-00'], frameId: 'f-ok', state: 'cluster', accounts: [] },
  { id: 'k-off', name: 'k3d-01', kind: 'Kubernetes · 1 node', type: 'k3d', nodeIds: [], nodes: ['k3d-01'], frameId: 'f-off', state: 'cluster', accounts: [] },
  { id: 'n-bao', name: 'openbao-01', kind: 'OpenBao', type: 'openbao', nodeIds: [], nodes: ['openbao-01'], state: 'ready', accounts: [
    acc('unseal key 1', 'sample-unseal-51', 'opening the vault after a restart (from the settings, not recorded)')] },
  { id: 'k-adm', name: 'kubeadm-01', kind: 'kubeadm', type: 'k3d', nodeIds: ['n-pg-01'], nodes: ['kubeadm-01'], frameId: 'f-adm', state: 'ready', note: 'Databases installed by hand are not known here: see the cluster\u2019s own page.', accounts: [] },
  { id: 'n-vk', name: 'valkey-01', kind: 'Valkey', type: 'valkey', nodeIds: [], nodes: ['valkey-01'], state: 'undeployed', note: 'Its passwords appear after deploy.', accounts: [] },
]

// An OpenEverest cluster: what was recorded at deploy, and a database of its own that did not answer.
export const everestGroups = [
  { id: 'k8s:f-off', name: 'k3d-01', kind: 'Kubernetes · OpenEverest', type: 'k3d', nodeIds: [], nodes: ['k3d-01'], frameId: 'f-off', state: 'error', note: 'The cluster is stopped.', accounts: [
    acc('admin', 'sample-everest-29', 'OpenEverest sign-in', { initial: true, link: 'http://localhost:8080/' })] },
  { id: 'k8s:f-off:everest/db1', name: 'db1', kind: 'PostgreSQL · OpenEverest', type: 'pg', nodeIds: [], nodes: [], frameId: 'f-off', state: 'error', note: 'Its Secret could not be read.', accounts: [] },
]

export const clusterGroups = [
  { id: 'k-ok/pxc/cluster1', name: 'cluster1', kind: 'PXC operator · k3d-00', type: 'pxc', nodeIds: [], nodes: [], frameId: 'f-ok', state: 'ready', accounts: [
    acc('root', 'sample-k8s-root-12', 'administration', { from: 'pxc/cluster1-secrets', command: 'kubectl -n pxc exec -it cluster1-pxc-0 -c pxc -- mysql -uroot -p' }),
    acc('operator', 'sample-k8s-op-77', 'the operator', { internal: true, from: 'pxc/cluster1-secrets' })] },
]
