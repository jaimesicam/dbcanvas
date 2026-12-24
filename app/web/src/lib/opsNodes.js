import { memText, cpuText, pctText } from '../pages/k8s/Bars.jsx'

// opsNodes.js: what the node board draws, worked out from opsNodeCol (app/opstypes.go).

// asked is one measure of a node: what its pods asked for against what it can give, in words too.
export function asked(n, measure) {
  const text = measure === 'cpu' ? cpuText : memText
  const [ask, has, limit] = measure === 'cpu' ? [n.cpuAsk || 0, n.cpuHas || 0, n.cpuLimit || 0] : [n.memAsk || 0, n.memHas || 0, n.memLimit || 0]
  const word = measure === 'cpu' ? 'CPU' : 'Memory'
  if (!has) return { word, ask, has, share: 0, near: false, figure: ask ? `${text(ask)} asked for` : 'none asked for', limits: limit ? `limits ${text(limit)}` : '' }
  const share = ask / has
  return { word, ask, has, share, near: share >= 0.9, figure: `${text(ask)} of ${text(has)} asked, ${pctText(share)}`, limits: limit ? `limits ${text(limit)}${limit > has ? ', more than it has' : ''}` : 'no limits' }
}

// halves: a column's pods as they are shown: the ones on top, what is folded, and why.
export function halves(n) {
  const pods = n.pods || []
  return { own: pods.filter((p) => !p.system && p.tone !== 'done'), done: pods.filter((p) => !p.system && p.tone === 'done'), system: pods.filter((p) => p.system) }
}

export const podTitle = (p) => [`${p.obj.ns ? `${p.obj.ns}/` : ''}${p.obj.name}: ${p.state}`, p.role, p.part && p.part !== p.obj.name ? `part of ${p.part}` : '',
  p.memAsk ? `asks ${memText(p.memAsk)} of memory` : '', p.memLimit ? `memory limit ${memText(p.memLimit)}` : p.tone === 'done' ? '' : 'no memory limit on every container',
  p.cpuAsk ? `asks ${cpuText(p.cpuAsk)}` : '', p.cpuLimit ? `limit ${cpuText(p.cpuLimit)}` : ''].filter(Boolean).join(' · ')
