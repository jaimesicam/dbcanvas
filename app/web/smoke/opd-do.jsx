// Operator debugger: making it reconcile, recipes, by hand, reports, make debuggable, what is kept.
// The markers and names are those of a live PXC 1.20.0 cluster.
import { renderToString } from 'react-dom/server'
import * as D from '../src/lib/opdDo.js'
import DoMenu, { DoItems, DoOutcome, DoView } from '../src/pages/opdebug/DoMenu.jsx'
import RecipesTab, { MarkerSets, RecipeDetail, RecipesView, importSays } from '../src/pages/opdebug/RecipesTab.jsx'
import { RunView, endRecipe, startRecipe } from '../src/pages/opdebug/RecipeRun.jsx'
import ByHandTab, { ByHand } from '../src/pages/opdebug/ByHandTab.jsx'
import ReportMenu, { ReportItems, ReportView, subjectsOf } from '../src/pages/opdebug/ReportMenu.jsx'
import MakeDebuggable, { MakeView } from '../src/pages/opdebug/MakeDebuggable.jsx'
import KeptPanel, { KeptList } from '../src/pages/opdebug/KeptPanel.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1800)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1800)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const noop = () => {}

const T = Date.parse('2026-12-23T04:51:18Z')
const target = { src: 'live:3/f1', level: 'step', operator: 'pxc', operatorVer: '1.20.0', label: 'odpxc-1', cluster: 'odpxc', namespace: 'default', hostPort: 0, nodePort: 30400, buildDir: '/go/src/github.com/percona/percona-xtradb-cluster-operator' }
const RECONCILE = 'pxc.(*ReconcilePerconaXtraDBCluster).Reconcile'
const SMART = 'pxc.(*ReconcilePerconaXtraDBCluster).smartUpdate'
const SIZE = 'kubectl -n default patch pxc odpxc --type=merge -p \'{"spec":{"pxc":{"size":5}}}\''
const actions = D.actionsOf({ actions: [
  { id: 'force', label: 'Force a pass', says: 'Writes an annotation.', undo: 'Nothing to undo.' },
  { id: 'size', label: 'Change the size', says: 'Sets spec.pxc.size.', fields: [{ name: 'size', label: 'Nodes', type: 'number', value: 5, current: 3, min: 1, max: 9 }] },
  { id: 'password', label: 'Change a password', says: 'Writes the users Secret.', fields: [{ name: 'user', options: ['monitor', 'root'], value: 'monitor' }, { name: 'password', type: 'password' }] },
  { id: 'restore', label: 'Start a restore', says: 'Restores a backup.', danger: true },
  { id: 'certs', label: 'Renew certificates', says: 'Deletes the TLS Secret.', can: false, why: 'cert-manager is not installed' },
] })
const [force, size, password, restore] = actions
const pass = (id, s, more = {}) => ({ id, start: T + s * 1000, durMs: 420, object: 'default/odpxc', controller: 'pxc-controller', class: 'quiet', did: 'No change', why: { text: 'Resync', how: 'inferred' }, writes: 0, ...more })
const recipes = D.recipesOf({ recipes: [
  { id: 'restart', question: 'Why did the operator restart my pods?', level: 'trace', markers: [{ id: `fn:${SMART}`, kind: 'trace', func: SMART, file: 'pkg/controller/pxc/upgrade.go', line: 41, exprs: ['sfs.Name'] }], groups: ['api'],
    trigger: { action: 'size', args: { size: '5' }, says: 'adds two nodes' }, expect: ['One write whose diff names the field.'], unusual: ['A write on every pass.'], versions: '1.16 to 1.20', checked: '1.20.0' },
  { id: 'init', question: 'Why is the cluster stuck in initializing?', level: 'watch + snapshot', expect: ['A worker waiting on a pod.'] },
  { id: 'starting', question: 'The backup stays in Starting', level: 'step', markers: [{ kind: 'stop', func: 'pxcbackup.(*ReconcilePerconaXtraDBClusterBackup).Reconcile' }] },
] })
const [restart, init, starting] = recipes
const ctxOf = (more = {}) => ({ src: target.src, target, driving: true, state: { status: 'running', level: 'watch', markers: [], groups: { api: false } }, passes: [], errors: [], loops: [], log: [], api: {}, send: noop, notify: noop, ...more })

export default async function checks(check) {
  check('opd do: the fields, what is wrong with them, and what they are now', () => {
    same(D.startArgs(size), { size: '5' }); same(D.startArgs(size, { size: 7 }), { size: '7' })
    same([D.argsWrong(size, { size: '12' }), D.argsWrong(size, { size: 'x' }), D.argsWrong(size, { size: '' }), D.argsWrong(size, { size: '5' })], [{ size: 'At most 9.' }, { size: 'This has to be a number.' }, { size: 'Fill this in.' }, {}])
    same([D.sameAsNow(size, { size: '3' }), D.sameAsNow(size, { size: '5' }), D.sameAsNow(force, {})], [true, false, false], 'nothing would change')
    same([password.fields[0].type, password.can, actions[4].can], ['select', true, false])
    return 'ok'
  })
  check('opd do: a typed password is in no line that is shown or remembered', () => {
    const args = { user: 'monitor', password: 'S3cret!x' }
    same(D.hidePasswords(['patch S3cret!x', `data ${btoa('S3cret!x')} end`], password, args), ['patch ••••••', 'data •••••• end'])
    const s = html(<DoView action={password} args={args} plan={{ kubectl: ['kubectl x'], changes: [] }} ok onArg={noop} onRun={noop} />)
    has(s, 'type="password"', 'new-password')
    return s
  })
  check('opd do: the menu says what each changes and why one cannot be done', () => {
    const s = html(<DoItems actions={actions} onPick={noop} />)
    has(s, 'Change the size…', 'Sets spec.pxc.size.', 'Not possible: cert-manager is not installed', 'aria-disabled="true"', 'disrupts the cluster')
    has(html(<DoItems err="gone" />), 'role="alert"'); has(html(<DoItems />), 'Reading the cluster')
    has(html(<DoMenu ctx={ctxOf()} />), 'Make it reconcile', 'aria-haspopup="menu"')
    if (html(<DoMenu ctx={{}} />)) throw new Error('drawn with no operator')
    return s
  })
  check('opd do: the lines come before the run, and a danger has to be ticked', () => {
    const plan = { kubectl: [SIZE], changes: ['spec.pxc.size: 3 to 5'], says: 'Two pods are added.' }
    const s = html(<DoView action={size} args={{ size: '5' }} plan={plan} ok state={{ status: 'stopped' }} onArg={noop} onRun={noop} onClose={noop} />)
    has(s, SIZE, 'spec.pxc.size: 3 to 5', 'Now: 3.', 'Run it', 'The operator is stopped.')
    const runs = (el) => !/type="submit"[^>]*disabled/.test(html(el)) && !/disabled=""[^>]*type="submit"/.test(html(el))
    const view = (p) => <DoView action={restore} args={{}} plan={plan} ok onArg={noop} onRun={noop} setSure={noop} {...p} />
    same([runs(view({})), runs(view({ sure: true })), runs(view({ sure: true, plan: null })), runs(view({ sure: true, plan: { ...plan, stale: true } })), runs(view({ sure: true, plan: { err: 'no' } }))], [false, true, false, false, false], 'when it can be run')
    has(html(<DoView action={size} args={{ size: '3' }} plan={plan} ok onArg={noop} />), 'nothing would change')
    return s
  })
  check('opd do: the outcome names the pass it caused and how to undo it', () => {
    const ran = { ...D.resultOf({ says: 'The size is 5.', undo: { says: 'Set it back to 3.', action: 'size', args: { size: '3' }, kubectl: ['kubectl undo'] } }, size), at: T, kubectl: [SIZE] }
    const s = html(<DoOutcome ran={ran} passes={[pass('b', 9), pass('q', 0.5), pass('a', 1, { class: 'changes', did: 'Updated StatefulSet odpxc-pxc' }), pass('z', -60)]} />)
    has(s, 'The size is 5.', 'Updated StatefulSet odpxc-pxc', 'Open the pass', 'Set it back to 3.', 'kubectl undo', 'Undo it…')
    has(html(<DoOutcome ran={ran} passes={[]} now={T + 5000} />), 'Waiting for the operator'); has(html(<DoOutcome ran={ran} passes={[]} now={T + 90000} />), 'No pass has come in a minute')
    same(D.resultOf({ ok: true }, force).undo.says, 'Nothing to undo.', 'an action may know its own undo')
    return s
  })

  check('opd recipes: grouped by level, with what each sets and expects', () => {
    same(recipes.map((r) => [r.level, !!r.snapshot, D.levelText(r)]), [['trace', false, 'Trace'], ['watch', true, 'Watch + Snapshot'], ['step', false, 'Step']])
    const s = html(<RecipesView recipes={recipes} pick="restart" onPick={noop} ctx={ctxOf()} onRun={noop} onSets={noop} />)
    has(s, 'Why did the operator restart my pods?', 'aria-pressed="true"', 'smartUpdate', 'sfs.Name', 'its writes to Kubernetes', 'adds two nodes', 'One write whose diff names the field.', 'A write on every pass.', '1.16 to 1.20', 'Marker sets')
    if (s.indexOf('initializing') > s.indexOf('restart my pods')) throw new Error('Watch comes first')
    has(html(<RecipesView recipes={[]} ctx={ctxOf()} />), 'No recipes for this operator'); has(html(<RecipesView err="x" ctx={ctxOf()} />), 'Try again')
    html(<RecipesTab ctx={ctxOf()} />); if (html(<RecipesTab ctx={{}} />)) throw new Error('drawn with no operator')
    return s
  })
  check('opd recipes: one that cannot be run says why', () => {
    has(D.recipeBlocked(restart, { level: 'watch' }), 'make it debuggable'); has(D.recipeBlocked(init, { level: 'watch' }), 'make it debuggable')
    has(D.recipeBlocked(restart, { driving: false, driver: 'Ana' }), 'Ana is driving'); same(D.recipeBlocked(restart), '')
    same(D.recipeBlocked({ ...init, snapshot: false }, { level: 'watch', driving: false }), '', 'watching needs neither')
    has(html(<RecipeDetail r={starting} ctx={ctxOf({ driving: false })} onRun={noop} />), 'Take over', 'disabled')
    has(html(<RecipeDetail r={restart} live ctx={ctxOf()} onRun={noop} />), 'Another recipe is running')
    return 'ok'
  })
  {
    // The commands a run gives, and what its end puts back: a marker of the user's own on the same place.
    const said = []
    const own = { id: `fn:${SMART}`, kind: 'stop', func: SMART, verified: true, hits: 4 }
    const state = { status: 'detached', level: 'step', markers: [own, { id: 'src:a.go:1', kind: 'stop' }], groups: { api: false, db: true } }
    const ctx = ctxOf({ src: 'live:9/run', state, call: async (cmd, args) => { said.push([cmd, args]); return { id: 's1', verdict: 'It waits.' } } })
    await startRecipe(ctx, restart)
    const run = D.runOf(ctx.src)
    const begun = said.splice(0)
    const placed = { ...state, status: 'stopped', level: 'trace', markers: [{ ...run.recipe.markers[0], group: 'recipe:restart', verified: true, hits: 2 }, state.markers[1]], groups: { api: true, db: true } }
    await endRecipe({ ...ctx, state: placed }, run)
    const ended = said.splice(0)
    await startRecipe({ ...ctx, state: { ...state, status: 'running' } }, init)
    const snap = D.runOf(ctx.src)
    const third = said.splice(0)
    await startRecipe({ ...ctx, call: async () => { throw new Error('no debugger') } }, restart)
    const bad = D.runOf(ctx.src)
    D.setRun(ctx.src, null)
    check('opd recipes: a run sets only its own, and its end puts everything back', () => {
      same(begun.map(([c]) => c), ['level', 'groups', 'markers'], 'the level attaches'); same(begun[1][1], { groups: { api: true, db: true } })
      same(begun[2][1].set.map((m) => [m.id, m.kind, m.group]), [[`fn:${SMART}`, 'trace', 'recipe:restart']]); same(run.asking, 'run')
      same(ended, [['unmark', { ids: [`fn:${SMART}`] }], ['markers', { set: [{ id: `fn:${SMART}`, kind: 'stop', func: SMART }] }], ['groups', { groups: { api: false, db: true } }], ['continue', undefined], ['level', { level: 'step' }]], 'the end')
      same(third, [['snapshot', undefined]], 'a watch recipe takes a snapshot'); same(snap.snapshot.verdict, 'It waits.')
      same(bad.err, 'no debugger')
      return 'ok'
    })
  }
  check('opd recipes: what came of a run is read from its passes', () => {
    const run = { recipe: restart, at: T, back: { ids: [`fn:${SMART}`] }, phase: 'on' }
    const m = { ...restart.markers[0], verified: true, hits: 0, group: 'recipe:restart' }
    const read = (passes, state = { markers: [m] }, more = {}) => D.readRun(run, { passes, state, now: T + 40000, ...more })
    same([D.readRun(run, { now: T + 3000 }).title, read([]).title, read([pass('old', -30)]).title], ['Waiting for the first pass', 'No pass has come yet', 'No pass has come yet'])
    const quiet = read([pass('a', 1), pass('b', 2)])
    same(quiet.title, '2 passes, nothing changed'); has(quiet.lines[0].text, 'None of its markers was reached')
    const wrote = read([pass('a', 1), pass('b', 2, { class: 'changes', writes: 1, did: 'Updated StatefulSet odpxc-pxc' })])
    same([wrote.tone, wrote.title, wrote.lines[0].pass], ['ok', '2 passes, 1 with a change', 'b'])
    const bad = read([pass('b', 2, { class: 'errors', err: 'get primary: i/o timeout' })])
    same([bad.tone, bad.title], ['danger', 'The last pass failed']); has(bad.lines[0].text, 'i/o timeout')
    has(read([], { markers: [{ ...m, verified: false, message: 'no such function' }] }).lines[0].text, '1 marker could not be placed: smartUpdate (no such function)')
    has(read([pass('a', 1)], { markers: [m], trace: { tripped: true } }).lines[0].text, 'too much time')
    has(read([], { status: 'stopped', markers: [m], stop: { n: 4, marker: m.id, frames: [{ name: SMART }] } }).title, 'stopped in smartUpdate')
    return 'ok'
  })
  check('opd recipes: following one', () => {
    const run = { recipe: restart, at: T, back: { ids: [`fn:${SMART}`] }, phase: 'on', triggeredAt: T + 1000, triggered: 'The size is 5.', undo: { says: 'Set it back to 3.', action: 'size', args: {} } }
    const state = { markers: [{ ...restart.markers[0], verified: true, hits: 3 }] }
    const passes = Array.from({ length: 11 }, (_, i) => pass(`p${i}`, i + 2, i ? {} : { class: 'changes', did: 'Updated StatefulSet odpxc-pxc' }))
    const view = (r, more = {}) => html(<RunView run={r} state={state} got={D.readRun(r, { passes, state, now: T + 20000 })} now={T + 20000} driving onTrigger={noop} onEnd={noop} {...more} />)
    const s = view(run)
    has(s, '1 of 1 marker in place, reached 3 times.', 'The size is 5.', 'To undo it: Set it back to 3.', 'Trigger it again…', 'Stop and clean up its markers', 'Show all 11', 'What to expect', 'Running for 20 s')
    has(view({ ...run, phase: 'placing' }), 'Setting its markers'); has(view({ ...run, over: T + 20000 }), 'Its markers are off', 'Run it again', 'Close')
    has(view(run, { driving: false }), 'Take over the session first')
    has(view({ ...run, undoneAt: T + 9000, undone: 'The size is 3.', undo: null }), 'The size is 5.', 'Undone: The size is 3.')
    const v = D.verdictOf({ verdict: { tone: 'warn', says: 'The operator wrote StatefulSet odpxc-pxc.', rows: [{ tone: 'warn', text: 'Deleted Pod odpxc-pxc-2', pass: 'p0' }] } })
    has(view(run, { verdict: v, onPass: noop }), 'The operator wrote StatefulSet odpxc-pxc.', 'Read from 1 thing that happened', 'Deleted Pod odpxc-pxc-2'); same(D.verdictOf({}), null)
    return s
  })
  check('opd recipes: marker sets', () => {
    has(html(<MarkerSets ctx={ctxOf()} onClose={noop} />), 'No markers are set'); has(html(<MarkerSets start="load" ctx={ctxOf({ driving: false })} onClose={noop} />), 'Open a file', 'Take over')
    same([D.yamlOf('markers:\n- a'), D.yamlOf('{"yaml":"x: 1"}')], ['markers:\n- a', 'x: 1'])
    same(importSays({ added: 3, skipped: [{ func: SMART, why: 'not in 1.19' }] }), { tone: 'warn', text: '3 markers were loaded. Left out: smartUpdate: not in 1.19.' })
    return 'ok'
  })

  check('opd by hand: the markers as a Delve script', () => {
    const s = D.dlvScript([
      { kind: 'trace', func: SMART, label: 'Smart update', exprs: ['sfs.Name'] }, { kind: 'stop', func: RECONCILE, object: 'default/odpxc', cond: 'x > 1', hit: '== 3' },
      { kind: 'once', file: 'pkg/controller/pxc/controller.go', line: 236 }, { kind: 'stop', func: 'ps.(*PerconaServerMySQLReconciler).Reconcile', object: 'default/c' },
      { kind: 'stop', func: SMART, return: true }, { kind: 'stop', watch: 'cr.Status.State' }, { kind: 'stop', func: 'x.off', off: true }, { kind: 'stop', file: 'mod:sigs.k8s.io/a@v1/c.go', line: 5, hit: '3' },
    ], target)
    const lines = s.split('\n')
    for (const l of [`trace m1 ${SMART}`, 'on m1 print sfs.Name', `break m2 ${RECONCILE}`, 'condition m2 (x > 1) && (request.NamespacedName.Name == "odpxc") && (request.NamespacedName.Namespace == "default")', 'condition -hitcount m2 == 3',
      `break m3 ${target.buildDir}/pkg/controller/pxc/controller.go:236`, 'condition -hitcount m3 == 1', 'condition m4 (req.NamespacedName.Name == "c") && (req.NamespacedName.Namespace == "default")', '# watch -w cr.Status.State', 'break m7 /go/pkg/mod/sigs.k8s.io/a@v1/c.go:5', 'condition -hitcount m7 == 3', 'continue']) if (!lines.includes(l)) throw new Error(`no line "${l}" in\n${s}`)
    not(s, 'x.off', '_')
    has(D.dlvScript([], target), '# no markers are set')
    return s
  })
  check('opd by hand: connecting, watching, and what was done', () => {
    same(D.connectLines({ ...target, hostPort: 2345 }).map((l) => l.text.split('\n').at(-1)), ['dlv connect 127.0.0.1:2345 --init markers.dlv', 'dlv connect 127.0.0.1:30400 --init markers.dlv'])
    has(D.connectLines(target)[0].text, 'svc/percona-xtradb-cluster-operator-delve 30400:40000'); same(D.connectLines({ level: 'watch', operator: 'pxc' }), [])
    const done = D.kubectlDone([{ at: T, label: 'Change the size', kubectl: [SIZE] }], [{ at: T - 5000, text: 'forced a reconcile: kubectl annotate pxc odpxc a=b', by: 'Ana' }, { at: T, text: `ran ${SIZE}` }, { at: T, text: 'attached' }])
    same(done.map((d) => [d.label, d.lines[0]]), [['Ana', 'kubectl annotate pxc odpxc a=b'], ['Change the size', SIZE]], 'each once, in order')
    const s = html(<ByHand target={target} markers={[{ kind: 'trace', func: SMART }]} done={done} />)
    has(s, 'The markers as a Delve script', `trace m1 ${SMART}`, 'Connect to the same debugger', 'exit -c', 'What was done in this session', SIZE)
    const w = html(<ByHand target={{ level: 'watch', operator: 'pxc', namespace: 'default' }} markers={[]} done={[]} />)
    has(w, 'kubectl logs -n default deploy/percona-xtradb-cluster-operator', 'controller_runtime_reconcile', 'Nothing was changed yet'); not(w, 'dlv')
    has(html(<ByHand target={{ level: 'watch', operator: 'cnpg' }} markers={[]} done={[]} />), '/metrics')
    html(<ByHandTab ctx={ctxOf()} />); html(<ByHandTab ctx={{}} />)
    return s
  })

  check('opd report: read as a page or as Markdown, tables too', () => {
    const md = '# Pass\n\nIt *ran*.\n\n| Step | Took |\n| --- | ---: |\n| `Users` | 310 ms |\n| a \\| b | 2 ms |\n\n```\n| not | a table |\n| --- | --- |\n```\n'
    same(D.mdParts(md).map((p) => (p.head ? ['t', p.head, p.rows] : 'text')), ['text', ['t', ['Step', 'Took'], [['`Users`', '310 ms'], ['a | b', '2 ms']]], 'text'])
    const s = html(<ReportView text={md} onCopy={noop} onSave={noop} />)
    has(s, '<th scope="col"', '310 ms', '| not | a table |', 'Copy', 'Download'); has(html(<ReportView text={md} plain />), '| --- | ---: |')
    const signs = html(<ReportView text={'# In ps.(\\*R).Reconcile\n\n- **Of \\*x:** a\\_b &lt;none&gt; and *so*, `\\*`\n'} />)
    has(signs, 'In ps.(*R).Reconcile', '>Of *x:</strong>', 'a_b &lt;none> and <em>so</em>', '>\\*</code>'); if (signs.includes('(\\*')) throw new Error('a backslash is shown')
    has(html(<ReportView err="gone" />), 'role="alert"'); has(html(<ReportView />), 'Writing the report')
    same(subjectsOf({ pass: { id: 'p1' }, stop: { n: 3 } }).map((x) => x.kind), ['pass', 'stop', 'session'])
    has(html(<ReportItems subjects={subjectsOf({ snapshot: { id: 's' } })} act={{}} onAdd={noop} />), 'Of this snapshot', 'Copy as Markdown', 'Add to an investigation')
    same([D.reportName('pass', 'pxc/1', target), D.reportName('session', '', target)], ['operator-odpxc-pass-pxc-1.md', 'operator-odpxc-session.md'])
    has(html(<ReportMenu ctx={ctxOf()} />), 'Report'); if (html(<ReportMenu ctx={{}} />)) throw new Error('drawn with no operator')
    return s
  })

  check('opd make debuggable: what it does, how far it is, and why it failed', () => {
    const w = { ...target, level: 'watch', canMake: true }
    const s = html(<MakeView target={w} onGo={noop} onClose={noop} />)
    has(s, 'pod restarts', 'probes are turned off', 'Leader election is turned off', 'Build and restart the operator')
    const p = D.progressOf({ status: 'running', phase: 'Building the debug operator', pct: 40, startedAt: T, steps: [{ label: 'Source' }, { label: 'Build', state: 'running' }, { label: 'Restart' }], log: ['go build'] })
    same(p.steps.map((x) => x.state), ['done', 'running', 'waiting'])
    has(html(<MakeView target={w} p={p} now={T + 65000} />), 'Building the debug operator… 1 min 5 s', 'aria-valuenow="40"', 'It goes on if you close this')
    has(html(<MakeView target={w} p={D.progressOf({ status: 'failed', error: 'no space left', log: ['x'] })} />), 'no space left', 'Try again', 'put back to its release build')
    has(html(<MakeView target={w} p={D.progressOf({ done: true })} />), 'runs under Delve'); same(D.progressOf({}).state, 'idle')
    has(html(<MakeView target={target} back />), 'release build', 'Restart with the release build')
    has(html(<MakeDebuggable ctx={ctxOf()} />), 'back to the build it was released with'); has(html(<MakeDebuggable target={{ src: 'kc:1', level: 'watch', why: 'DBCanvas cannot reach its nodes.' }} />), 'cannot reach its nodes'); html(<MakeDebuggable ctx={{}} />)
    return s
  })

  check('opd kept: passes, stops and snapshots', () => {
    const data = { bytes: 5120, recent: { passes: 40, bytes: 3 << 20 }, limits: { bytes: 200 << 20, days: 14 }, kept: [
      { type: 'pass', id: 'p1', at: T, title: 'default/odpxc: Updated StatefulSet', by: 'jaime', sizeBytes: 2048, pass: pass('p1', 0, { did: 'Updated StatefulSet' }) },
      { type: 'stop', id: `stop:3@${T}`, at: T + 1, title: 'Stop 3', stop: { n: 3, at: T + 1, frames: [{ name: SMART, file: 'a.go', line: 4 }] } },
      { type: 'snapshot', id: 'snapshot:s1', at: T + 2, title: 'It waits', snapshot: { id: 's1', verdict: 'It waits' } }] }
    const rows = D.keptOf(data)
    same(rows.map((r) => [r.kind, r.id, r.n ?? 0, r.x.id || '']), [['snapshot', 'snapshot:s1', 0, 's1'], ['stop', `stop:3@${T}`, 3, ''], ['pass', 'p1', 0, 'p1']])
    has(D.keptSays(data), 'They take 5 kB.', '40 traced passes more are on disk (3.0 MB)', 'after 14 days or over 200.0 MB')
    const s = html(<KeptList rows={rows} onOpen={noop} onDrop={noop} onReport={noop} />)
    has(s, 'Passes (1)', 'Stops (1)', 'Snapshots (1)', 'kept by jaime', '2 kB', 'Delete the pass', 'Read the report of the stop')
    has(html(<KeptList rows={[]} />), 'Nothing is kept yet'); html(<KeptPanel ctx={ctxOf()} onClose={noop} />); html(<KeptPanel ctx={{}} />)
    return s
  })
}
