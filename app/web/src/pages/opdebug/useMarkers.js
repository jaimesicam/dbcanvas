import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { bare, loadSaved, saveMarkers, toggleStop, worthSaving } from '../../lib/opdMarkers.js'

// useMarkers is the session's markers with what is done to them. The session holds them; the browser
// keeps those placed by hand per operator and version, so that they are there the next time.
//
// While nothing is attached the kept ones are shown and can be changed; attaching arms them. A session
// that was running before this page came, with no markers, is somebody else's choice: then they wait for
// "Arm them".
export default function useMarkers(ctx) {
  const { state, target, driving, call, notify } = ctx
  const attached = state?.status === 'running' || state?.status === 'stopped'
  const live = state?.markers
  const [kept, setKept] = useState(() => loadSaved(target))
  const key = `${target?.operator}@${target?.operatorVer}@${ctx.src}`
  const was = useRef({ key, attached: false, any: false, fresh: true })
  useEffect(() => { setKept(loadSaved(target)); was.current = { key, attached: false, any: false, fresh: true } }, [key]) // eslint-disable-line react-hooks/exhaustive-deps

  const tell = useCallback((cmd, args) => call(cmd, args).then(() => true, (e) => { notify?.(e.message, 'danger'); return false }), [call, notify])
  const markers = useMemo(() => (attached || live?.length ? live || [] : kept), [attached, live, kept])
  // Those kept here that the session does not have.
  const waiting = useMemo(() => (attached && !live?.length ? kept : []), [attached, live, kept])

  useEffect(() => {
    const w = was.current
    if (!state) return
    if (attached && live?.length) w.any = true
    // Attached while the page looked on: arm what is kept.
    if (attached && !w.attached && !w.fresh && !live?.length && kept.length && driving) tell('markers', { set: kept })
    else if (attached && w.any && driving) setKept(saveMarkers(target, live || []))
    w.attached = attached
    w.fresh = false
  }, [attached, live, driving]) // eslint-disable-line react-hooks/exhaustive-deps

  const act = useMemo(() => {
    const here = (list) => { setKept(saveMarkers(target, list)) }
    return {
      put(list) {
        const set = list.map(bare)
        if (attached) { was.current.any = true; return tell('markers', { set }) }
        const all = [...markers.filter((m) => !set.some((s) => s.id === m.id)), ...set]
        here(all)
        // The session keeps them too, for whoever attaches it.
        return tell('markers', { set: live?.length ? set : all.map(bare) })
      },
      remove(ids) {
        if (attached) { was.current.any = true; return tell('unmark', { ids }) }
        here(markers.filter((m) => !ids.includes(m.id)))
        return live?.length ? tell('unmark', { ids }) : Promise.resolve(true)
      },
      clear() {
        if (attached) { was.current.any = true; return tell('clearMarkers') }
        here([])
        return live?.length ? tell('clearMarkers') : Promise.resolve(true)
      },
    }
  }, [attached, live, markers, target, tell])

  const toggle = useCallback((file, line) => {
    const r = toggleStop(markers, file, line)
    return r.unmark ? act.remove(r.unmark) : act.put(r.set)
  }, [markers, act])
  const save = useCallback(async (m, oldId) => {
    if (oldId && oldId !== m.id && markers.some((x) => x.id === oldId)) await act.remove([oldId])
    return act.put([m])
  }, [act, markers])
  const arm = useCallback(() => act.put(waiting.filter(worthSaving)), [act, waiting])

  return { markers, waiting, attached, toggle, save, arm, ...act }
}
