import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button, Field, inputCls } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { k8sSourcesApi } from '../../lib/k8sApi.js'
import { accessText, sentence } from '../../lib/k8sSources.js'

// AddCluster: watch a cluster by its kubeconfig. The kubeconfig goes to the server once, is tried
// there, and is stored encrypted; it never comes back to the page.
//
// Props: { onAdded(src), onClose, cluster }. With cluster it replaces that one's kubeconfig.
export default function AddCluster({ onAdded, onClose, cluster = null, initial = null }) {
  const [name, setName] = useState(cluster?.name || '')
  const [text, setText] = useState(initial?.text || '')
  const [contexts, setContexts] = useState(initial?.contexts || null)
  const [context, setContext] = useState(initial?.context || '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [added, setAdded] = useState(initial?.added || null)
  const file = useRef(null)
  const box = useRef(null)

  // Which contexts it holds, once it has stopped changing.
  useEffect(() => {
    if (!text.trim()) { setContexts(null); setError(''); return undefined }
    let over = false
    const t = setTimeout(() => {
      k8sSourcesApi.contexts(text).then((r) => {
        if (over) return
        setContexts(r.contexts)
        setContext((c) => (r.contexts.some((x) => x.name === c) ? c : r.current))
        setError('')
      }).catch((e) => { if (!over) { setContexts(null); setError(e.message) } })
    }, 350)
    return () => { over = true; clearTimeout(t) }
  }, [text])

  useEffect(() => {
    const key = (e) => {
      if (e.key === 'Escape') { e.stopPropagation(); onClose() }
      if (e.key !== 'Tab') return
      const all = [...(box.current?.querySelectorAll('button:not(:disabled), input:not([type="file"]), textarea, select, a[href]') || [])]
      const edge = e.shiftKey ? all[0] : all.at(-1)
      if (all.length && (document.activeElement === edge || !box.current.contains(document.activeElement))) { e.preventDefault(); (e.shiftKey ? all.at(-1) : all[0]).focus() }
    }
    addEventListener('keydown', key, true)
    return () => removeEventListener('keydown', key, true)
  }, [onClose])

  const read = async (f) => {
    if (!f) return
    if (f.size > 1 << 20) { setError('That file is too large to be a kubeconfig.'); return }
    setText(await f.text())
  }
  const chosen = contexts?.find((c) => c.name === context) || null
  const submit = async (e) => {
    e.preventDefault()
    if (added) { onAdded(added.src); return }
    setBusy(true); setError('')
    try {
      const body = { name: name.trim(), kubeconfig: text, context }
      const r = cluster ? await k8sSourcesApi.updateCluster(cluster.id, body) : await k8sSourcesApi.addCluster(body)
      setText('')
      if (r.cluster.cannot.length) setAdded(r.cluster)
      else onAdded(r.src)
    } catch (err) { setError(err.message) } finally { setBusy(false) }
  }
  const title = cluster ? `New kubeconfig for ${cluster.name}` : 'Add a cluster'

  const page = (
    <div className="fixed inset-0 z-[90] flex items-center justify-center bg-black/40 p-4 animate-fade-in" onMouseDown={onClose}>
      <form ref={box} role="dialog" aria-modal="true" aria-label={title} onSubmit={submit} onMouseDown={(e) => e.stopPropagation()}
        className="flex max-h-[90vh] w-full max-w-xl flex-col overflow-auto rounded-2xl border bg-surface p-5 shadow-xl">
        <div className="flex items-start gap-3">
          <h2 className="flex-1 text-base font-semibold">{title}</h2>
          <button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={15} /></button>
        </div>
        {added ? (
          <div className="mt-3 space-y-2 text-sm">
            <p>{`${added.name} is connected, running Kubernetes ${added.version}.`}</p>
            <p className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-warning">{accessText(added)}</p>
          </div>
        ) : (
          <div className="mt-1 space-y-3">
            <p className="text-sm text-muted">Any cluster this computer can reach. DBCanvas only reads from it. The kubeconfig is tried now, stored encrypted, and not shown again.</p>
            {!cluster && <Field label="Name"><input className={inputCls} value={name} maxLength={80} placeholder={context || 'As in its context'} onChange={(e) => setName(e.target.value)} /></Field>}
            <Field label="Kubeconfig" hint="Export one that has everything in it: kubectl config view --raw --flatten --minify">
              <textarea autoFocus spellCheck={false} autoComplete="off" rows={8} value={text} onChange={(e) => setText(e.target.value)}
                onDragOver={(e) => e.preventDefault()} onDrop={(e) => { const f = e.dataTransfer.files?.[0]; if (f) { e.preventDefault(); read(f) } }}
                placeholder="Paste it here, or drop its file" className={`${inputCls} font-mono text-xs`} />
            </Field>
            <input ref={file} type="file" aria-label="A kubeconfig file" className="hidden" onChange={(e) => { read(e.target.files?.[0]); e.target.value = '' }} />
            <Button type="button" size="sm" variant="outline" onClick={() => file.current?.click()}><Icon.Upload size={13} /> Choose a file</Button>
            {contexts?.length > 1 && (
              <Field label="Context" hint="Only this one is stored.">
                <select className={inputCls} value={context} onChange={(e) => setContext(e.target.value)}>
                  {contexts.map((c) => <option key={c.name} value={c.name}>{`${c.name}${c.problem ? ' (cannot be used)' : ''}`}</option>)}
                </select>
              </Field>
            )}
            {chosen && !chosen.problem && <p className="text-xs text-muted">{`Connects to ${chosen.server} as ${chosen.user}.`}</p>}
            {chosen?.problem && <p className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-warning">{sentence(chosen.problem)}</p>}
          </div>
        )}
        {error && <div role="alert" className="mt-3 rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{sentence(error)}</div>}
        <div className="mt-5 flex items-center justify-end gap-2">
          {!added && <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>}
          <Button type="submit" disabled={!added && (busy || !chosen || !!chosen.problem)} why={busy ? 'Connecting' : 'Paste a kubeconfig that can be used first'}>
            {added ? 'Open it' : busy ? 'Connecting…' : cluster ? 'Connect and replace' : 'Connect and add'}
          </Button>
        </div>
      </form>
    </div>
  )
  return typeof document === 'undefined' ? page : createPortal(page, document.body)
}
