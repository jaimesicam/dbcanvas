import { Button, Card } from '../ui.jsx'
import { CopyButton } from '../Secret.jsx'
import { kitUrl } from '../../lib/coreApi.js'
import { podCoreSteps } from '../../lib/k8sHandoff.js'

// PodCore: a core of a database that runs in a Kubernetes pod. "Take a core" works on the database
// nodes of a stack; a pod's database is taken with the same writer from the collector's kit, by
// commands that run where kubectl does, and comes back through Upload a core.
export function PodCore({ pod, onUpload, onClose }) {
  return (
    <Card title={`Take a core of ${pod.name}`} subtitle={`The ${pod.process} server in the ${pod.container} container, namespace ${pod.namespace}. DBCanvas takes cores of its own database nodes; for a pod, run these where kubectl works.`}
      action={onClose && <Button size="sm" variant="ghost" onClick={onClose}>Close</Button>}>
      <ol className="space-y-2.5 text-xs">
        <li>
          <div className="font-medium text-fg">1. Download the kit</div>
          <a className="text-primary hover:underline" href={kitUrl(pod.engine)} download>{`dbcanvas-core-kit-${pod.engine}.tar.gz`}</a>
        </li>
        {podCoreSteps(pod).map((s, i) => (
          <li key={s.title}>
            <div className="font-medium text-fg">{`${i + 2}. ${s.title}`}</div>
            <div className="mt-0.5 flex items-start gap-1.5">
              <code className="min-w-0 flex-1 break-all rounded bg-surface2 px-2 py-1 font-mono text-[11px] text-fg">{s.text}</code>
              <CopyButton text={s.text} />
            </div>
            {s.note && <p className="mt-0.5 text-muted">{s.note}</p>}
          </li>
        ))}
        <li>
          <div className="font-medium text-fg">{`${podCoreSteps(pod).length + 2}. Open it here`}</div>
          <p className="text-muted">{`Upload a core, Core and binary: the files core, ${pod.process} and libs.tar.gz from core-${pod.name}. The core holds what the server had in memory, data and passwords too.`}</p>
          {onUpload && <Button size="sm" variant="outline" className="mt-1" onClick={onUpload}>Upload a core</Button>}
        </li>
      </ol>
    </Card>
  )
}
