// Operator debugger: find. The colours, the names under the pointer and the finding, on real code: smoke/opd-find-upgrade.go.txt
// is the head, smartUpdate, applyNWait and retry of pkg/controller/pxc/upgrade.go of the PXC operator 1.20.0. Run by render.jsx.
import { renderToString } from 'react-dom/server'
import code from './opd-find-upgrade.go.txt?raw'
import { goFile, goTokens, exprAt, importName, GO_CLS } from '../src/lib/opdGo.js'
import * as F from '../src/lib/opdFind.js'
import { diffLines } from '../src/lib/scratch/diff.js'
import SourceTree, { Pins } from '../src/pages/opdebug/SourceTree.jsx'
import SearchPane from '../src/pages/opdebug/SearchPane.jsx'
import Outline, { CallList } from '../src/pages/opdebug/Outline.jsx'
import QuickOpen from '../src/pages/opdebug/QuickOpen.jsx'
import FromLog, { Matches, passOf } from '../src/pages/opdebug/FromLog.jsx'
import Versions, { Compared, Verdict } from '../src/pages/opdebug/Versions.jsx'

const same = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, not ${JSON.stringify(want)}`) }
const has = (html, ...texts) => { const t = html.replace(/<!-- -->/g, ''); for (const x of texts) if (!t.includes(x)) throw new Error(`"${x}" is not drawn`); return html }
const rows = code.split('\n')
const lineOf = (text, nth = 1) => { let i = -1; for (let k = 0; k < nth; k++) i = rows.findIndex((l, n) => n > i && l.includes(text)); if (i < 0) throw new Error(`no line has ${text}`); return i + 1 }

const UPGRADE = 'pkg/controller/pxc/upgrade.go'
const FILES = ['cmd/manager/main.go', 'pkg/apis/pxc/v1/pxc_types.go', 'pkg/controller/pxc/backup.go', 'pkg/controller/pxc/controller.go', UPGRADE, 'pkg/controller/pxc/upgrade_test.go', 'pkg/pxc/users/users.go', 'version/version.go']
const DEPS = ['mod:sigs.k8s.io/controller-runtime@v0.22.4/pkg/client/client.go', 'mod:sigs.k8s.io/controller-runtime@v0.22.4/pkg/log/log.go', 'std:sort/slice.go']
const SPEC = 'pxc.(*ReconcilePerconaXtraDBCluster).'
const FUNCS = ['updatePod', 'smartUpdate', 'applyNWait', 'waitPXCSynced'].map((name, i) => ({ spec: SPEC + name, name, recv: '*ReconcilePerconaXtraDBCluster', pkg: 'pxc', file: UPGRADE, line: 42 + i * 100, end: 130 + i * 100 }))
const ctx = {
  src: 'live:1/f1', target: { operatorVer: '1.20.0', level: 'step' }, driving: true, level: 'watch', files: FILES, passes: [{ id: 'p7', reconcileID: '26f6aaaa-1111-4222-8333-444455556666' }],
  state: { level: 'watch', markers: [{ id: 'a', kind: 'stop', file: UPGRADE, line: 209 }, { id: 'b', kind: 'trace', file: UPGRADE, line: 215 }], stop: { frames: [{ i: 0, name: 'x', file: DEPS[0], line: 9, hasSource: true, own: false }, { i: 1, name: 'y', file: UPGRADE, line: 212, hasSource: true, own: true }] } },
  api: null, goto() {}, openPass() {}, notify() {}, call: async () => ({}),
}

export default async function checks(check) {
  const t = (name, fn) => check(`opd find: ${name}`, () => fn() || 'ok')
  const file = goFile(code)
  const at = (line, word, nth = 1) => { let c = -1; for (let k = 0; k < nth; k++) c = rows[line - 1].indexOf(word, c + 1); return file.exprAt(line, c) }
  const cls = (line, word, nth = 1) => { let k = 0; for (const [c, x] of file.lines[line - 1]) if (x === word && ++k === nth) return c; throw new Error(`${word} is no token of its own on line ${line}`) }

  t('the colours keep every character, and know every class', () => {
    if (file.lines.map((l) => l.map((x) => x[1]).join('')).join('\n') !== code) throw new Error('the text changed')
    for (const l of file.lines) { let c = 0; for (const [k, x, col] of l) { if (GO_CLS[k] === undefined) throw new Error(`no colour for ${k}`); if (col !== c) throw new Error('a token is not where it says'); c += x.length } }
    for (const odd of ['', '\n', '"open', '`raw\nstill raw', '/* never closed\n x', 'a := `x`\r\nb', 'func (', 'if x {{{', ')))', "'\\''", 'é := "ü"']) if (goFile(odd).lines.map((l) => l.map((x) => x[1]).join('')).join('\n') !== odd) throw new Error(`changed ${JSON.stringify(odd)}`)
  })
  t('types, functions, the receiver, constants and packages', () => {
    const f = lineOf(') smartUpdate(ctx')
    same(['r', 'ReconcilePerconaXtraDBCluster', 'smartUpdate', 'context', 'Context', 'StatefulApp', 'error'].map((w) => cls(f, w)), ['r', 't', 'f', 'q', 't', 't', 't'], 'the head of smartUpdate')
    same([cls(lineOf('r.client.Get('), 'r'), cls(lineOf('r.client.Get('), 'Get'), cls(lineOf('configHashAnnotation '), 'configHashAnnotation')], ['r', 'f', 'o'], 'uses')
    same([cls(lineOf('api.AppStateReady'), 'AppStateReady'), cls(lineOf('corev1.PodList{}'), 'PodList'), cls(lineOf('&client.ListOptions{'), 'ListOptions')], ['o', 't', 't'], 'members of packages')
    same(goTokens('x<<=1 // c').map((k) => k.k), ['id', 'op', 'num', 'com'], 'tokens')
    same(['github.com/x/go-yaml/v3', 'gopkg.in/yaml.v3', 'k8s.io/api/core/v1', 'sort'].map(importName), ['yaml', 'yaml', 'core', 'sort'], 'names of imports')
  })
  t('a variable hides the package of the same name, only where it lives', () => {
    const g = goFile('package a\nimport "x/labels"\nfunc f() {\n\tif labels := g(); labels.Ok() {\n\t\tlabels.Do()\n\t} else {\n\t\tlabels.No()\n\t}\n\tlabels.Everything()\n}\nfunc h(labels labels.Set) { labels.Has() }')
    const kind = (l, c) => g.exprAt(l, c).kind
    same([kind(4, 4), kind(4, 19), kind(5, 2), kind(7, 2), kind(9, 1), kind(11, 7), kind(11, 14), kind(11, 28)], ['local', 'local', 'local', 'local', 'package', 'local', 'package', 'local'], 'kinds')
  })
  t('the name under the pointer, with all that leads to it', () => {
    const l = lineOf('cr.Spec.PXC.LivenessProbes.InitialDelaySeconds !=')
    same([at(l, 'PXC').expr, at(l, 'InitialDelaySeconds').expr, at(l, 'cr').expr, at(l, 'PXC').value], ['cr.Spec.PXC', 'cr.Spec.PXC.LivenessProbes.InitialDelaySeconds', 'cr', true], 'selectors')
    const idx = lineOf('list.Items[i].Name >')
    same([at(idx, 'Name').expr, at(idx, 'Name', 2).expr, at(idx, 'Items').expr], ['list.Items[i].Name', 'list.Items[j].Name', 'list.Items'], 'an index in it')
    const call = at(lineOf('r.applyNWait('), 'applyNWait')
    same([call.expr, call.call, call.value, call.kind], ['r.applyNWait', true, false, 'method'], 'a call')
    const key = at(lineOf('LabelSelector:'), 'LabelSelector')
    same([key.kind, key.value], ['key', false], 'a field of a literal')
    const pkg = at(lineOf('labels.SelectorFromSet'), 'SelectorFromSet')
    same([pkg.expr, pkg.path], ['labels.SelectorFromSet', 'k8s.io/apimachinery/pkg/labels'], 'a package')
    // The column a compiler counts, and the place a name of the function was declared.
    const p = at(lineOf('primary = pxc.PodFQDN'), 'primary')
    same([p.byteCol, p.decl.line], [4, lineOf('primary, err := pxc.GetPrimaryPod')], 'primary')
    const u = exprAt('x := "é"; y.z', 1, 12)
    same([u.expr, u.col, u.byteCol], ['y.z', 12, 14], 'bytes and characters')
    const c = lineOf('// sleep to get')
    if (at(c, 'sleep') || file.exprAt(c, 0) || file.exprAt(0, 0) || file.exprAt(9999, 0) || at(lineOf('"get pod list"'), 'pod') || file.exprAt(l, 500)) throw new Error('a name where there is none')
    same(exprAt('a.b(c).d', 1, 7).value, false, 'behind a call')
    same(exprAt('a.(*T).d', 1, 7).expr, 'a.(*T).d', 'behind an assertion')
  })
  t('the fuzzy match puts what was meant first', () => {
    same(F.rankFiles('pxcup', FILES)[0].item, UPGRADE, 'pxcup')
    same(F.rankFiles('upgrade', FILES, []).map((r) => r.item), [UPGRADE, 'pkg/controller/pxc/upgrade_test.go'], 'upgrade')
    same(F.rankFuncs('smup', FUNCS)[0].item.name, 'smartUpdate', 'smup')
    same(F.rankFuncs('anw', FUNCS)[0].item.name, 'applyNWait', 'anw')
    same(F.fuzzy('sU', 'smartUpdate').hits, [0, 5], 'letters lit')
    if (F.fuzzy('xyz', UPGRADE) || F.fuzzy('edargpu', 'upgrade')) throw new Error('matched what is not there')
    same([F.lineAsk('upgrade.go:209'), F.lineAsk(':12'), F.lineAsk('a b')], [{ q: 'upgrade.go', line: 209 }, { q: '', line: 12 }, { q: 'a b', line: 0 }], 'lines')
    const many = Array.from({ length: 12000 }, (_, i) => `mod:k8s.io/client-go@v0.34.1/kubernetes/typed/core/v1/dir${i % 90}/file_${i}.go`)
    const t0 = performance.now(); F.rankFiles('corefile11', many); const ms = performance.now() - t0
    if (ms > 1500) throw new Error(`12,000 files took ${ms.toFixed(0)} ms`)
  })
  t('files as a tree', () => {
    const tree = F.buildTree(FILES)
    same(tree.kids.map((k) => k.name), ['cmd/manager', 'pkg', 'version'], 'the first level')
    const all = F.flatten(tree, () => true)
    same(all.filter((r) => r.path).map((r) => r.path).sort(), [...FILES].sort(), 'every file once')
    same(F.foldersOf(tree, UPGRADE).length, 2, 'the folders of a file')
    const deps = F.flatten(F.buildTree(DEPS), () => true)
    same(deps.filter((r) => !r.depth).map((r) => r.name), ['Go library/sort', 'sigs.k8s.io/controller-runtime@v0.22.4/pkg'], 'a module and the Go library')
    if (new Set([...all, ...deps].map((r) => r.id)).size !== all.length + deps.length) throw new Error('two rows with one id')
    same(F.filterFiles(FILES, 'PXC upgrade').length, 2, 'filter by words')
    same(F.buildTree([]).kids, [], 'nothing')
    same(F.windowOf(1000, 2400, 240, 24), { from: 92, to: 118 }, 'rows in view')
  })
  t('pinned: where it stopped, markers, recent, each file once', () => {
    const p = F.pinned({ stop: ctx.state.stop, markers: [...ctx.state.markers, { kind: 'trace', atFile: FILES[3], atLine: 4 }], recent: [UPGRADE, FILES[0]] })
    same(p.map((x) => [x.section, x.file]), [['stop', UPGRADE], ['markers', FILES[3]], ['recent', FILES[0]]], 'pins')
    same(p[0].line, 212, 'the operator’s own frame, not the library’s')
    has(renderToString(<Pins list={p} file={UPGRADE} onOpen={() => {}} />), 'Stopped here', 'With markers', 'Recent', 'upgrade.go:212', '1 trace')
    same(F.withRecent(['a', 'b'], 'b'), ['b', 'a'], 'recent')
  })
  t('answers of the server, in one shape', () => {
    same(F.filesOf({ files: ['a', { path: 'b' }] }), ['a', 'b'], 'files')
    const s = F.hitsOf({ files: [{ path: 'a', hits: [{ line: 1, text: 'x' }] }], total: 9 })
    same([s.shown, s.total, s.cut, s.files[0].hits[0].line], [1, 9, true, 1], 'a cut search')
    same(F.hitsOf({ hits: [{ file: 'a', line: 1 }, { file: 'a', line: 2 }] }).files[0].hits.length, 2, 'a flat search')
    same(F.hitsOf({}).files, [], 'no hits')
    same(F.funcOf(FUNCS[0].spec).name, 'updatePod', 'a function by its name')
    if (!F.searchRe('a(', true).why || F.searchRe('a(', false).why) throw new Error('a broken expression is not told apart')
    same('AbAB'.replace(F.searchRe('(?i)ab', true).re, '-'), '--', 'Go’s flags')
  })
  t('a log line: what it says, its object and its pass', () => {
    const id = '26f6aaaa-1111-4222-8333-444455556666'
    const pxc = `2026-12-23T04:51:18.138Z\tINFO\tPassword expiration policy updated\t{"controller": "pxc-controller", "controllerKind": "PerconaXtraDBCluster", "PerconaXtraDBCluster": {"name":"odpxc","namespace":"default"}, "namespace": "default", "name": "odpxc", "reconcileID": "${id}", "user": "operator", "name": "other"}`
    const a = F.readLine(pxc)
    same([a.level, a.msg, a.object, a.id, a.controller], ['info', 'Password expiration policy updated', 'default/odpxc', id, 'pxc-controller'], 'PXC')
    const b = F.readLine(`2026-12-23T04:51:18Z\tERROR\tcontrollers.x\tReconciler error\t{"controller": "c", "error": "get pod list: gone"}\nmain.x\n\t/go/src`)
    same([b.level, b.msg, b.err], ['error', 'Reconciler error', 'get pod list: gone'], 'with a logger and a stack')
    const c = F.readLine('{"level":"warn","msg":"slow","reconcileID":"q"}')
    same([c.level, c.msg, c.id], ['warn', 'slow', 'q'], 'JSON')
    const d = F.readLine(`time="2026-12-23T04:51:18Z" level=info msg="patched \\"x\\"" reconcileID=${id} name=hippo namespace=pg controller=postgrescluster`)
    same([d.level, d.id, d.object], ['info', id, 'pg/hippo'], 'text pairs')
    same(F.readLine('smart update finished').msg, 'smart update finished', 'only a message')
    same(F.readLine(pxc.slice(0, 200)).msg, 'Password expiration policy updated', 'cut off')
    same([passOf(ctx, null, a.id)?.id, passOf(ctx, { id: 'z' }, '')?.id, passOf(ctx, null, 'no')], ['p7', 'z', null], 'its pass')
    has(renderToString(<Matches ctx={ctx} msg={a.msg} onOpen={() => {}} matches={[{ file: UPGRADE, line: 246, func: `${SPEC}smartUpdate`, text: '\tlog.Info("statefulSet was changed")', score: 0.97 }]} />), 'upgrade.go:246', 'exact text, 97%', 'Trace here', 'Stop here', 'log.Info')
  })
  t('the outline: methods under their type', () => {
    const o = F.outlineOf({ funcs: [...FUNCS, { spec: 'pxc.retry', name: 'retry', line: 434, end: 460 }], types: [{ name: 'config', line: 10 }], consts: ['x'] }, UPGRADE)
    const r = F.outlineRows(o)
    same(r.map((x) => [x.kind, x.name, x.depth]).slice(0, 3), [['type', 'config', 0], ['type', 'ReconcilePerconaXtraDBCluster', 0], ['method', 'updatePod', 1]], 'rows')
    same([r[1].elsewhere, r[r.length - 1].name], [true, 'retry'], 'a type of another file, a plain function')
    same(F.outlineRows(o, 'smart').map((x) => x.name), ['ReconcilePerconaXtraDBCluster', 'smartUpdate'], 'filtered')
    same([F.funcAt(o.funcs, 150)?.name, F.funcAt(o.funcs, 440)?.name, F.funcAt(o.funcs, 2)], ['smartUpdate', 'retry', null], 'the function of a line')
    has(renderToString(<CallList title="Called by" none="-" onGo={() => {}} list={[{ ...FUNCS[0], approx: true }]} />), 'Called by (1)', 'updatePod', 'ReconcilePerconaXtraDBCluster', 'may be')
  })
  const sent = []
  const session = (level) => ({ state: { level, status: level === 'watch' ? 'watching' : 'running' }, call: async (cmd, a) => { sent.push(cmd === 'attach' ? cmd : cmd === 'level' ? a.level : `${a.set[0].kind} ${a.set[0].id}`) }, notify() {} })
  await F.placeMarker(session('watch'), F.funcMarker('stop', FUNCS[1]))
  await F.placeMarker(session('step'), F.lineMarker('trace', UPGRADE, 5))
  const refused = await F.placeMarker({ state: { level: 'step' }, call: async () => { throw new Error('no') } }, F.lineMarker('stop', UPGRADE, 5))
  t('markers from here raise the level first', () => {
    same([sent, refused], [['attach', 'step', `stop fn:${SPEC}smartUpdate`, `trace src:${UPGRADE}:5`], false], 'commands')
  })
  t('releases side by side', () => {
    const from = lineOf(') smartUpdate(ctx')
    const now = rows.slice(from - 1, lineOf('smart update finished') + 3).join('\n')
    const old = now.replace('waitLimit := 2 * 60 * 60 // 2 hours', 'waitLimit := 120').replace('\t// sleep to get new sfs revision\n', '')
    const all = F.sideBySide(diffLines(old, now))
    same([all.filter((r) => r.kind === 'changed').length, all.filter((r) => r.kind === 'new').length, all.filter((r) => r.kind === 'gone').length], [1, 1, 0], 'what changed')
    same(all.filter((r) => r.b !== undefined).map((r) => r.b).join('\n'), now, 'nothing is lost')
    const folded = F.foldSame(all)
    same(folded.reduce((n, r) => n + (r.kind === 'fold' ? r.count : 1), 0), all.length, 'folded lines are counted')
    same(F.wordDiff('a := 1', 'a := 22').b, [{ text: 'a := ', hit: false }, { text: '22', hit: true }], 'words')
    same(['1.9.0', '1.20.0', '1.19.1'].sort(F.byVersion), ['1.20.0', '1.19.1', '1.9.0'], 'order')
    has(renderToString(<Compared old={{ file: UPGRADE, line: 180, text: old }} now={{ file: UPGRADE, line: 193, text: now }} oldName="1.19.0" nowName="1.20.0" />), '1.19.0', '1.20.0, running', 'lines are the same', 'What changed', '2 lines added, 1 removed')
    has(renderToString(<Verdict version="1.18.0" current="1.20.0" data={{ a: { text: 'x' }, b: { text: 'y' }, changedIn: ['1.19.0'] }} />), 'This changed in 1.19.0.')
    const vs = [{ version: '1.18.0', have: true }, { version: '1.19.0', have: false }, { version: '1.19.1', have: false }, { version: '1.20.0', have: true }]
    has(renderToString(<Verdict version="1.18.0" current="1.20.0" versions={vs} data={{ a: { text: 'x' }, b: { text: 'y' }, changedIn: ['1.20.0'] }} />), 'after 1.18.0, in 1.20.0 at the latest', 'not here yet')
    return has(renderToString(<Verdict version="1.18.0" current="1.20.0" data={{ a: { text: 'x' }, b: null, changedIn: [] }} />), 'not in 1.18.0')
  })
  t('the panes draw before anything is read', () => {
    has(renderToString(<SourceTree ctx={ctx} file={UPGRADE} />), 'Operator 1.20.0', 'Dependencies and the Go library', 'cmd/manager', 'role="tree"', 'upgrade.go:212')
    has(renderToString(<SearchPane ctx={ctx} />), 'Regular expression', 'Dependencies')
    has(renderToString(<Outline ctx={ctx} />), 'Open a file')
    has(renderToString(<QuickOpen ctx={ctx} mode="func" onClose={() => {}} />), 'role="dialog"', 'trace it', 'Function')
    has(renderToString(<QuickOpen ctx={{ ...ctx, target: { level: 'watch' } }} mode="func" onClose={() => {}} />), 'can only be watched')
    has(renderToString(<QuickOpen ctx={ctx} mode="text" onClose={() => {}} />), 'Regular expression', 'Text in the source')
    has(renderToString(<QuickOpen ctx={ctx} mode="line" onClose={() => {}} />), 'value=":"')
    has(renderToString(<FromLog ctx={ctx} />), 'Paste a line', 'Find the code')
    return has(renderToString(<Versions ctx={ctx} func={`${SPEC}smartUpdate`} onClose={() => {}} />), 'In another release', 'smartUpdate')
  })
}
