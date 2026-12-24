// Checks of single pages that need no browser. `checks` is [name, fn], fn throws.
import { firstErrorSecond } from '../src/components/queryrun/model.js'

const need = (ok, what) => { if (!ok) throw new Error(what) }

export const checks = [
  // The last answer of a polled run carries only its newest seconds, here none that failed.
  ['Query Runner: the drawer opens on the second of the first error', () => {
    const card = { seconds: [{ t: 8, failed: 0 }], errors: [{ class: 'duplicate key', firstMs: 5100 }, { class: 'lock wait timeout', firstMs: 3312 }] }
    need(firstErrorSecond(card) === 3, `second ${firstErrorSecond(card)}`)
  }],
]
