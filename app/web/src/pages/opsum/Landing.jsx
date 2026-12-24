import { CaptureList, CapturePanel, CaptureWhen } from './parts.jsx'

// Landing: no capture is open. The ones that are kept, a place to drop one, and taking one now or when
// something happens.
export default function Landing({ ctx }) {
  return (
    <div className="space-y-4">
      <div>
        <h1 className="text-xl font-semibold leading-tight">Operator Summary</h1>
        <p className="max-w-3xl text-sm text-muted">Says what is wrong with a database cluster on Kubernetes, what caused it and what to do, from a cluster-dump: the archive that pt-k8s-debug-collector writes. Take one here, or drop one from any cluster.</p>
      </div>
      <CaptureList ctx={ctx} onOpen={(d) => ctx.openCapture(d?.id ?? d)} onCompare={(a, b) => ctx.openCapture(a?.id ?? a, { vs: `dump:${b?.id ?? b}` })} />
      <CapturePanel ctx={ctx} onDone={(d) => ctx.openCapture(d?.id ?? d)} />
      <CaptureWhen ctx={ctx} />
    </div>
  )
}
