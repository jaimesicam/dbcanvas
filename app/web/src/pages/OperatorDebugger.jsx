import Shell from './opdebug/Shell.jsx'

// Operator debugger: what a Kubernetes operator does with a cluster, pass by pass (one run of a
// controller's Reconcile for one object), and why. Watch reads it from outside, Trace from inside
// without stopping it, Step stops it. docs/OPERATOR_DEBUGGER.md describes it.
//
// This file is the entry. The frame is opdebug/Shell.jsx, the live session opdebug/useSession.js,
// and every tab and pane a file of opdebug/ given one object, `ctx`, described in Shell.jsx.
export default function OperatorDebugger() {
  return <Shell />
}
