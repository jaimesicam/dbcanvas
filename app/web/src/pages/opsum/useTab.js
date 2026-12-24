import { useCallback, useEffect, useRef, useState } from 'react'

// useTab(ctx, name, params) reads a tab's endpoint, GET /api/opsummary/<name>, for the capture and the cluster on
// screen: { data, error, loading, again }. A capture does not change, so an answer is kept and a
// tab that is come back to is there at once; again() asks anew, and so does ctx.reload().
const kept = new Map() // address → answer, the last 60
const keep = (k, v) => { kept.delete(k); kept.set(k, v); if (kept.size > 60) kept.delete(kept.keys().next().value) }
export const forgetTabs = () => kept.clear()

export default function useTab(ctx, name, params = {}) {
  const { api, reads = 0 } = ctx
  const key = ctx.src && name ? api.url(name, params) : ''
  const [got, setGot] = useState(() => ({ key, data: kept.get(key) ?? null, error: '' }))
  const [n, setN] = useState(0)
  const args = useRef(params)
  args.current = params
  useEffect(() => {
    if (!key) return undefined
    if (kept.has(key)) { setGot({ key, data: kept.get(key), error: '' }); return undefined }
    const stop = new AbortController()
    api.get(name, args.current, stop.signal)
      .then((data) => { keep(key, data); if (!stop.signal.aborted) setGot({ key, data, error: '' }) })
      .catch((e) => { if (!stop.signal.aborted) setGot((g) => ({ key, data: g.key === key ? g.data : null, error: e.message })) })
    return () => stop.abort()
  }, [key, n, reads]) // eslint-disable-line react-hooks/exhaustive-deps
  const again = useCallback(() => { kept.delete(key); setN((x) => x + 1) }, [key])
  // While other parameters load, what was there stays, so that a table does not blink.
  const mine = got.key === key
  return { data: mine ? got.data : kept.get(key) ?? got.data, error: mine ? got.error : '', loading: !!key && (!mine || (!got.data && !got.error)), again }
}
