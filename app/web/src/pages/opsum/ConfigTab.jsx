import { useState } from 'react'
import { inputCls } from '../../components/ui.jsx'
import { Loaded, Nothing, ObjLink, Panel } from './bits.jsx'
import { LintPanel, MatrixPanel } from './ConfigLint.jsx'
import ConfigMaps from './ConfigMaps.jsx'
import ConfigRows from './ConfigRows.jsx'
import ConfigSettings from './ConfigSettings.jsx'
import useTab from './useTab.js'

// ConfigTab: the configuration of the picked cluster. First what is judged, then what the custom resource
// sets beside the release's own cr.yaml, the ConfigMaps with their text, and what the database reported.

export default function ConfigTab({ ctx }) {
  const lint = useTab(ctx, 'lint')
  const config = useTab(ctx, 'config')
  return (
    <div className="space-y-4">
      <Loaded tab={lint} what="the rules">{(l) => <LintPanel ctx={ctx} data={l} />}</Loaded>
      <Loaded tab={config} what="the custom resource">{(c) => <ConfigBody ctx={ctx} data={c} lints={lint.data?.lints || []} />}</Loaded>
      {lint.data && <MatrixPanel ctx={ctx} data={lint.data} />}
    </div>
  )
}

export function ConfigBody({ ctx, data, lints = [], start = '' }) {
  const [find, setFind] = useState(start)
  if (!data.clusters.length) return <Panel title="What is set"><Nothing>No custom resource of a database is in this capture, so there is no configuration to show.</Nothing></Panel>
  return (
    <>
      <label className="flex flex-wrap items-center gap-2 text-xs text-muted">Find a setting
        <input type="search" value={find} onChange={(e) => setFind(e.target.value)} placeholder="A field, a value, or text in a ConfigMap" className={`${inputCls} w-full max-w-sm px-3 py-1.5 text-xs`} />
      </label>
      {data.clusters.map((one) => (
        <section key={one.cluster} aria-label={`Configuration of ${one.label}`} className="space-y-4">
          {data.clusters.length > 1 && <h2 className="flex items-center gap-2 pt-2 text-sm font-semibold">{one.label}<ObjLink ctx={ctx} obj={one.obj} className="text-xs">Open the resource</ObjLink></h2>}
          <ConfigRows ctx={ctx} one={one} lints={lints.filter((l) => l.cluster === one.cluster)} find={find} />
          <ConfigSettings ctx={ctx} one={one} find={find} />
          <ConfigMaps ctx={ctx} one={one} find={find} />
        </section>
      ))}
    </>
  )
}
