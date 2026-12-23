import { useMemo, useRef, useState } from 'react'
import { opdApi } from '../../lib/opdApi.js'
import { touchedKeys } from '../../lib/opdLink.js'
import { usePolling } from '../../lib/usePolling.jsx'

// useTouched: while the Operator debugger is attached to the operator of the cluster on the board, the
// objects it has just read or written. Asked seldom until somebody attaches; asking starts nothing.
export default function useTouched(src, objects, on) {
  const [got, setGot] = useState(null) // { src, stopped, objects }
  const skip = useRef(0)
  usePolling(() => {
    if (skip.current > 0) { skip.current--; return }
    opdApi(src).touched().then((r) => {
      skip.current = r?.attached ? 0 : 4
      const next = r?.attached && r.objects?.length ? { src, stopped: r.stopped, objects: r.objects } : null
      setGot((was) => (JSON.stringify(was) === JSON.stringify(next) ? was : next))
    }, () => { skip.current = 9; setGot(null) })
  }, 3000, { enabled: !!(on && src) })
  const mine = on && got?.src === src ? got : null
  const keys = useMemo(() => touchedKeys(objects, mine?.objects), [objects, mine])
  return keys ? { keys, stopped: mine.stopped } : null
}
