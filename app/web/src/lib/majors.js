// Major series as the version catalogue lists them ("8.0", "10.11", "19").
//
// The catalogue's versions map reaches the browser with its keys in string order, so the
// first key is not the newest series ("10.11" sorts before "10.6", "13" before "19").
// A picker that has to choose a series for the node picks the newest one.

// cmpMajor orders two series numerically, part by part.
export function cmpMajor(a, b) {
  const pa = String(a).split('.').map(Number)
  const pb = String(b).split('.').map(Number)
  for (let i = 0; i < Math.max(pa.length, pb.length); i++) {
    const d = (pa[i] || 0) - (pb[i] || 0)
    if (d) return d
  }
  return 0
}

// newestMajor is the newest series in list, or undefined when the list is empty.
export function newestMajor(list) {
  if (!list || !list.length) return undefined
  return list.reduce((best, m) => (cmpMajor(m, best) > 0 ? m : best))
}
