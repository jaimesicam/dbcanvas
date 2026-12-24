import { useEffect, useState } from 'react'
import { Button, inputCls } from '../../components/ui.jsx'
import { count, opsKeepApi as api, retentionText, sizeText } from '../../lib/opsKeep.js'
import { Time } from '../../lib/time.js'

// Retention: how long captures stay. What a new setting would remove is said before it is taken.
const field = `${inputCls} w-20 py-1 text-xs`

export default function Retention({ setting, bytes = 0, free, n = 0, onDone, start = {} }) {
  const [open, setOpen] = useState(!!start.open)
  const [f, setF] = useState(() => formOf(setting))
  const [would, setWould] = useState(start.would || null)
  const [last, setLast] = useState(start.last || null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => { setF(formOf(setting)); setWould(null) }, [setting?.mode, setting?.days, setting?.bytes]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { api.retention().then((r) => setLast(r.last)).catch(() => { /* the setting says enough */ }) }, [n])
  const set = (more) => { setF((x) => ({ ...x, ...more })); setWould(null); setError('') }
  const send = async (sure) => {
    setBusy(true); setError('')
    try {
      if (!sure) {
        const w = (await api.setRetention(settingOf(f), true)).would || []
        if (w.length) { setWould(w); return }
      }
      setLast((await api.setRetention(settingOf(f))).last)
      setWould(null); setOpen(false); onDone?.()
    } catch (e) { setError(e.message) } finally { setBusy(false) }
  }
  return (
    <div className="text-xs text-muted">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span>{retentionText(setting)}</span>
        <span>{count(n, 'capture')}, {sizeText(bytes)}{free > 0 && `; ${sizeText(free)} free`}.</span>
        <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="font-medium text-primary hover:underline">{open ? 'Close' : 'Change how long they are kept'}</button>
      </div>
      {last?.removed?.length > 0 && <p className="mt-0.5"><Time at={last.at} format="short" />: {last.text}.</p>}
      {open && (
        <form onSubmit={(e) => { e.preventDefault(); send(false) }} className="mt-2 space-y-2 rounded-lg border p-3 text-fg">
          <fieldset className="space-y-1.5">
            <legend className="mb-1 font-medium">Keep captures</legend>
            <label className="flex items-center gap-2"><input type="radio" name="ops-retention" checked={f.mode === 'all'} onChange={() => set({ mode: 'all' })} />until somebody deletes them</label>
            <label className="flex items-center gap-2"><input type="radio" name="ops-retention" checked={f.mode === 'days'} onChange={() => set({ mode: 'days' })} />for <input type="number" min="1" max="3650" aria-label="Days" className={field} value={f.days} onChange={(e) => set({ mode: 'days', days: e.target.value })} /> days</label>
            <label className="flex items-center gap-2"><input type="radio" name="ops-retention" checked={f.mode === 'size'} onChange={() => set({ mode: 'size' })} />while all together take less than <input type="number" min="0.1" step="any" aria-label="Gigabytes" className={field} value={f.gb} onChange={(e) => set({ mode: 'size', gb: e.target.value })} /> GB, the oldest go first</label>
          </fieldset>
          <p className="text-muted">It is applied now, once a day and when DBCanvas starts. Captures that are kept for good stay, and what goes can be brought back for a day.</p>
          {would && (
            <div role="alert" className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2">
              <p className="font-medium">This removes {count(would.length, 'capture')} now, {sizeText(would.reduce((s, w) => s + w.bytes, 0))}:</p>
              <ul className="mt-1 list-disc pl-4">{would.slice(0, 8).map((w) => <li key={w.id}>{w.label}</li>)}{would.length > 8 && <li>and {would.length - 8} more</li>}</ul>
            </div>
          )}
          {error && <p role="alert" className="text-danger">{error}</p>}
          <div className="flex gap-2">
            {would ? <Button size="sm" type="button" variant="danger" disabled={busy} onClick={() => send(true)}>Remove them and keep the setting</Button> : <Button size="sm" type="submit" disabled={busy}>Save</Button>}
            <Button size="sm" type="button" variant="outline" onClick={() => { setF(formOf(setting)); setWould(null); setOpen(false) }}>Cancel</Button>
          </div>
        </form>
      )}
    </div>
  )
}

export const formOf = (s) => ({ mode: s?.mode || 'all', days: s?.days || 90, gb: s?.bytes ? +(s.bytes / 1024 ** 3).toFixed(2) : 20 })
export const settingOf = (f) => (f.mode === 'days' ? { mode: 'days', days: Math.round(+f.days) || 0 } : f.mode === 'size' ? { mode: 'size', bytes: Math.round(+f.gb * 1024 ** 3) || 0 } : { mode: 'all' })
