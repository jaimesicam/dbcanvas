import { q } from './k8sHandoff.js'

// opdOut.js: the Operator debugger's ways out to other pages. Pure functions.

const POD = {
  pxc: /percona-xtradb-cluster-operator/, ps: /percona-server-mysql-operator/, psmdb: /percona-server-mongodb-operator/, pg: /percona-postgresql-operator|postgres-operator/,
  cnpg: /cloudnative-pg|cnpg-controller/, pgo: /^pgo-|postgres-operator/, everest: /everest-operator/,
}
// The process each runs, as the kernel names it: fifteen characters.
const PROCESS = { pxc: 'percona-xtradb-', ps: 'percona-server-', psmdb: 'percona-server-', pg: 'postgres-operat', cnpg: 'manager', pgo: 'postgres-operat', everest: 'manager' }

// operatorPod finds the operator's own pod on a board of Kubernetes States: a running one first.
export function operatorPod(board, target) {
  const re = POD[target?.operator]
  if (!re) return null
  return (board?.objects || []).filter((o) => o.kind === 'Pod' && !o.gone && re.test(o.name))
    .sort((a, b) => (a.tone === 'done') - (b.tone === 'done') || (b.tone === 'ok') - (a.tone === 'ok') || a.name.localeCompare(b.name))[0] || null
}

// operatorCore is what Core dump needs to say how a core of the operator is taken. Under the
// debugger the debugger takes it: no second tracer can attach to the process.
export function operatorCore(pod, target) {
  const c = (pod?.containers || []).filter((x) => !x.init && x.name !== 'dbcanvas-debug-watchdog')
  if (!pod || !target) return null
  const container = c[0]?.name || 'manager'
  return { namespace: pod.namespace, name: pod.name, container, engine: 'any', process: PROCESS[target.operator] || 'manager', ...(target.level === 'step' ? { delve: true } : {}) }
}

// delveCoreSteps is how the debugger takes the core of the operator it runs.
export function delveCoreSteps({ namespace, name, container }) {
  const pod = `kubectl exec -n ${q(namespace)} ${q(name)} -c ${q(container)} --`
  const program = String(name).replace(/-[a-z0-9]+-[a-z0-9]{5}$/, '')
  // With a marker set, "exit -c" asks whether to leave: unanswered, the operator would stay halted.
  const script = "printf 'dump /tmp/operator.core\\nexit -c\\n' > /tmp/core.dlv; echo y | /dbcanvas-debug/dlv connect 127.0.0.1:40000 --init /tmp/core.dlv"
  return [
    { title: 'Have the debugger write the core', text: `${pod} sh -c ${q(script)}`,
      note: 'The operator is paused while its memory is written, a second or a few, and then runs on. Markers stay. Nobody should be stepping it meanwhile.' },
    { title: 'Bring the core here', text: `${pod} cat /tmp/operator.core > core` },
    { title: 'And the program it is of', text: `${pod} cat ${q(`/dbcanvas-debug/${program}`)} > operator`,
      note: 'Go\u2019s own debugger reads the two everywhere: dlv core operator core. Core dump reads the threads of a core from an amd64 node only.' },
    { title: 'Free the space in the pod', text: `${pod} rm /tmp/operator.core /tmp/core.dlv` },
  ]
}

// caseBody is what goes into an investigation from where the page stands: the pass, the stop or the
// snapshot on screen. null when there is none.
export function caseBody({ tab, pass, stopN, state, snapshotId }) {
  if (tab === 'goroutines' && snapshotId) return { what: 'this snapshot', body: { snapshot: snapshotId } }
  if (tab === 'passes' && pass) return { what: 'this pass', body: { ids: [pass] } }
  const n = stopN || state?.stop?.n
  if (tab === 'step' && n) return { what: `stop ${n}`, body: { stop: n } }
  if (pass) return { what: 'the open pass', body: { ids: [pass] } }
  return null
}
