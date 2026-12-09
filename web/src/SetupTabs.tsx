import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, type SrcView } from './api'
import { Chev, cut, dirBase, Down, Ext } from './Files'
import { isArtifact, isGlob, mergeStarter, placeholders, render, varEnv, type AssertItem, type Loc, type TestSetup, type WFile } from './testsetup'
import { link, useSuite } from './ui'

export type Src = {
  stat: (paths: string[]) => Promise<SrcView[]>
  file: (path: string, all?: boolean) => Promise<SrcView>
  raw: (path: string, download?: boolean) => string
}

export function realSrc(p: string, s: string): Src {
  return {
    stat: (paths) => (paths.length ? api.srcStat(p, s, paths) : Promise.resolve([])),
    file: (path, all) => api.srcFile(p, s, path, all),
    raw: (path, download) => api.srcRawURL(p, s, path, download),
  }
}

export type Nav = { href: (q: Record<string, string | number | undefined>) => string; t: TestSetup; src: Src }

function bytes(x: number) {
  if (x < 1024) return `${x} B`
  if (x < 100 * 1024) return `${(x / 1024).toFixed(1)} KB`
  if (x < 1024 * 1024) return `${Math.round(x / 1024)} KB`
  return `${(x / 1024 / 1024).toFixed(1)} MB`
}

function PathName({ path }: { path: string }) {
  const [d, b] = dirBase(path)
  return (
    <span className="fp ts-fp">
      {d && <span className="muted">{d}</span>}
      <b>{b}</b>
    </span>
  )
}

const enc = new TextEncoder()
const blen = (s: string) => enc.encode(s).length
const fileRef = (v: unknown) => (typeof v === 'string' && v.startsWith('file://') ? v.slice(7) : null)
const n = (x: number) => x.toLocaleString('en-US')

export function useStats(src: Src, paths: string[]) {
  const [m, setM] = useState<Map<string, SrcView> | null>(null)
  const key = paths.join('\n')
  useEffect(() => {
    let live = true
    src.stat(paths).then((vs) => live && setM(new Map(paths.map((p, i) => [p, vs[i]]))), () => live && setM(new Map()))
    return () => {
      live = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [src, key])
  return m
}

export function useSrcText(src: Src, paths: string[]) {
  const [m, setM] = useState<Map<string, SrcView>>(new Map())
  const key = paths.join('\n')
  useEffect(() => {
    let live = true
    Promise.all(paths.map((p) => src.file(p).catch(() => ({ path: p, size: 0, missing: true }) as SrcView))).then((vs) => live && setM(new Map(paths.map((p, i) => [p, vs[i]]))))
    return () => {
      live = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [src, key])
  return m
}

export function LineLink({ nav, loc, arrow }: { nav: Nav; loc: Loc; arrow?: boolean }) {
  const { p, s } = useSuite()
  const { t } = nav
  const inCase = loc.rel === t.rel && loc.line >= t.caseLine && loc.line <= t.caseEnd
  const href = inCase ? nav.href({ tab: 'yaml', line: loc.line - t.caseLine + 1, file: undefined }) : link('p', p, 's', s, 'file', ...loc.rel.split('/')) + '?line=' + loc.line
  return (
    <a className="ts-ll" href={href}>
      {loc.file}:{loc.line}
      {arrow && <Ext />}
    </a>
  )
}

export function Chip({ k, children }: { k: 'own' | 'art' | 'rule'; children: ReactNode }) {
  return <span className={'ts-chip ' + k}>{children}</span>
}

function DashIcon() {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12">
      <circle cx="6" cy="6" r="4.75" fill="none" stroke="#8A8E95" strokeWidth="1.3" strokeDasharray="2 2" />
    </svg>
  )
}

type Seg = { t: string; k?: string; unset?: boolean }

function segments(text: string, vars: Record<string, string>, rendered: boolean): Seg[] {
  const out: Seg[] = []
  let last = 0
  for (const m of text.matchAll(/\{\{\s*([\w.-]+)\s*\}\}/g)) {
    if (m.index! > last) out.push({ t: text.slice(last, m.index) })
    const k = m[1]
    const set = k in vars
    out.push({ t: rendered && set ? vars[k] : m[0], k, unset: !set })
    last = m.index! + m[0].length
  }
  if (last < text.length) out.push({ t: text.slice(last) })
  return out
}

function splitLines(segs: Seg[]) {
  const lines: Seg[][] = [[]]
  for (const g of segs) {
    const parts = g.t.split('\n')
    parts.forEach((t, i) => {
      if (i > 0) lines.push([])
      if (t) lines[lines.length - 1].push({ ...g, t })
    })
  }
  if (lines.length > 1 && lines[lines.length - 1].length === 0) lines.pop()
  return lines
}

function SegView({ g }: { g: Seg }) {
  if (!g.k) return <>{g.t}</>
  return <span className={'ts-v' + (g.unset ? ' unset' : '')}>{g.t}</span>
}

function SrcLines({ lines, wrap, cap, notes }: { lines: Seg[][]; wrap: boolean; cap: number; notes?: boolean }) {
  return (
    <div className={'flines ts-lines' + (wrap ? ' wrap' : '')}>
      {lines.slice(0, cap).map((l, i) => {
        const ks = notes ? [...new Set(l.filter((g) => g.k).map((g) => g.k!))] : []
        return (
          <div key={i} className="fl">
            <span className="fl-n">{i + 1}</span>
            <span className="fl-c">
              {l.length ? l.map((g, j) => <SegView key={j} g={g} />) : ' '}
              {ks.length > 0 && <span className="ts-note">← {ks.map((k) => 'vars.' + k).join(', ')}</span>}
            </span>
          </div>
        )
      })}
    </div>
  )
}

function TextView({ nav, v, path, rendered, wrap }: { nav: Nav; v: SrcView; path: string; rendered: boolean | null; wrap: boolean }) {
  const [all, setAll] = useState<SrcView | null>(null)
  const full = all ?? v
  const text = full.text ?? ''
  const lines = useMemo(() => splitLines(rendered === null ? [{ t: text }] : segments(text, nav.t.vars, rendered)), [text, rendered, nav.t.vars])
  const total = full.lines ?? lines.length
  return (
    <>
      {full.truncated && (
        <div className="fbanner ts-banner">
          <span>
            lines 1–{n(lines.length)} of {n(total)}
          </span>
          <button className="ts-lnk" onClick={() => nav.src.file(path, true).then(setAll)}>
            Load all {bytes(v.size)}
          </button>
        </div>
      )}
      <div className="ts-scroll">
        <SrcLines lines={lines} wrap={wrap} cap={Infinity} notes={!!rendered} />
      </div>
    </>
  )
}

function BinView({ v }: { v: SrcView }) {
  return (
    <div className="fbin">
      <div>{v.type}</div>
      <div className="muted">sha256 {v.sha256}</div>
      <pre>{(v.hex ?? '').split('\n').slice(0, 8).join('\n')}</pre>
    </div>
  )
}

function fileChips(f: WFile, arts: string[]) {
  const out: ReactNode[] = []
  if (f.override) out.push(<Chip key="o" k="own">override</Chip>)
  else if (f.entry.own) out.push(<Chip key="t" k="own">this test</Chip>)
  if (isArtifact(arts, f.path)) out.push(<Chip key="a" k="art">artifact</Chip>)
  if (f.entry.render) out.push(<Chip key="r" k="rule">rendered</Chip>)
  if (f.binary) out.push(<Chip key="b" k="rule">BIN</Chip>)
  return out
}

function Prov({ nav, f, dirCount, shared }: { nav: Nav; f: WFile; dirCount: number; shared?: WFile['entry'] }) {
  const e = f.entry
  return (
    <div className="fc-prov ts-prov">
      <span>from</span>
      <span className="ts-pv">{e.from}</span>
      {f.dirEntry && (
        <span className="ts-pv">
          → {e.to.replace(/\/+$/, '')}/ directory, {dirCount} files
        </span>
      )}
      <span>·</span>
      <LineLink nav={nav} loc={e.loc} />
      <span>workdir.starter</span>
      {shared && (
        <>
          <span>· replaces</span>
          <LineLink nav={nav} loc={shared.loc} />
        </>
      )}
    </div>
  )
}

function FileViewer({ nav, f, arts, dirCount, shared }: { nav: Nav; f: WFile; arts: string[]; dirCount: number; shared?: WFile['entry'] }) {
  const [v, setV] = useState<SrcView | null>(null)
  const [err, setErr] = useState('')
  const [mode, setMode] = useState<'rendered' | 'source'>('rendered')
  const [wrap, setWrap] = useState(false)
  useEffect(() => {
    setV(null)
    setErr('')
    nav.src.file(f.src).then(setV, (e) => setErr(String(e)))
  }, [nav.src, f.src])
  const text = v?.text ?? ''
  const shownText = f.entry.render && mode === 'rendered' ? render(text, nav.t.vars) : text
  const long = useMemo(() => text.split('\n', 4000).some((l) => l.length > 100), [text])
  const lines = v && !v.binary ? (f.entry.render && mode === 'rendered' ? shownText.replace(/\n$/, '').split('\n').length : (v.lines ?? 0)) : 0
  const size = v && f.entry.render && mode === 'rendered' ? blen(shownText) : f.size
  return (
    <div className="fcard ts-file">
      <div className="fc-h">
        <PathName path={f.path} />
        {fileChips(f, arts)}
        <span className="muted mono fc-meta">
          {bytes(size)}
          {lines ? ` · ${n(lines)} lines` : ''}
        </span>
        <span className="fc-sp" />
        {f.entry.render && (
          <span className="fseg">
            <button className={mode === 'rendered' ? 'on' : ''} onClick={() => setMode('rendered')}>
              Rendered
            </button>
            <button className={mode === 'source' ? 'on' : ''} onClick={() => setMode('source')}>
              Source
            </button>
          </span>
        )}
        {v?.binary ? (
          <a className="btn sm" href={nav.src.raw(f.src, true)}>
            <Down /> Download
          </a>
        ) : (
          <>
            {long && (
              <button className={'btn sm' + (wrap ? ' on' : '')} onClick={() => setWrap(!wrap)}>
                Wrap
              </button>
            )}
            <a className="fc-raw" href={nav.src.raw(f.src)} target="_blank" rel="noreferrer">
              Raw <Ext />
            </a>
          </>
        )}
      </div>
      <Prov nav={nav} f={f} dirCount={dirCount} shared={shared} />
      {err ? (
        <div className="fnote bad">{err}</div>
      ) : !v ? (
        <div className="fnote muted">Loading…</div>
      ) : v.missing ? (
        <div className="fnote bad">{f.src} is missing</div>
      ) : v.binary ? (
        <BinView v={v} />
      ) : v.size === 0 ? (
        <div className="fnote muted">empty file</div>
      ) : (
        <TextView key={f.src + mode} nav={nav} v={v} path={f.src} rendered={f.entry.render ? mode === 'rendered' : null} wrap={wrap} />
      )}
    </div>
  )
}

function ArtifactCard({ nav, a }: { nav: Nav; a: string }) {
  const { t } = nav
  const glob = isGlob(a)
  return (
    <div className="fcard ts-file">
      <div className="fc-h">
        <DashIcon />
        <span className="fp ts-miss">
          <b>{a}</b>
        </span>
        <Chip k="art">artifact</Chip>
        {glob && <span className="muted">glob</span>}
      </div>
      <div className="ts-abody">
        <div className="ts-kv">
          {t.artifacts && (
            <div className="ts-kvr">
              <span className="ts-k">workdir.artifacts</span>
              <span className="ts-vv">[{t.artifacts.list.join(', ')}]</span>
              <LineLink nav={nav} loc={t.artifacts.loc} />
            </div>
          )}
          {t.vars.deliverables != null && t.varLocs.deliverables && (
            <div className="ts-kvr">
              <span className="ts-k">vars.deliverables</span>
              <span className="ts-vv">{t.vars.deliverables}</span>
              <LineLink nav={nav} loc={t.varLocs.deliverables} />
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

type TNode = { name: string; dirs: Map<string, TNode>; files: WFile[] }

function tree(files: WFile[]) {
  const root: TNode = { name: '', dirs: new Map(), files: [] }
  for (const f of files) {
    const parts = f.path.split('/')
    let x = root
    for (const d of parts.slice(0, -1)) {
      if (!x.dirs.has(d)) x.dirs.set(d, { name: d, dirs: new Map(), files: [] })
      x = x.dirs.get(d)!
    }
    x.files.push(f)
  }
  const squash = (x: TNode): TNode => {
    const dirs = new Map<string, TNode>()
    for (const [k, d] of x.dirs) {
      let y = d
      let name = y.name
      while (y.files.length === 0 && y.dirs.size === 1) {
        y = [...y.dirs.values()][0]
        name += '/' + y.name
      }
      dirs.set(k, squash({ ...y, name }))
    }
    return { ...x, dirs }
  }
  return squash(root)
}

function cutPath(d: string, max: number) {
  if (d.length <= max) return d
  const segs = d.split('/').filter(Boolean)
  const first = segs[0]
  let tail = ''
  for (let i = segs.length - 1; i > 0; i--) {
    const next = segs[i] + '/' + tail
    if (first.length + 3 + next.length > max && tail) break
    tail = next
  }
  if (first.length + 3 + tail.length <= max) return first + '/…/' + tail
  return first.slice(0, Math.max(3, max - tail.length - 2)) + '…/' + tail
}

const count = (x: TNode): number => x.files.length + [...x.dirs.values()].reduce((a, d) => a + count(d), 0)
const has = (x: TNode, pred: (f: WFile) => boolean): boolean => x.files.some(pred) || [...x.dirs.values()].some((d) => has(d, pred))
const ci = (a: string, b: string) => a.localeCompare(b, 'en', { sensitivity: 'base' })

function WorkTree({ files, arts, sel, onSel, big }: { files: WFile[]; arts: string[]; sel: string; onSel: (s: string) => void; big: boolean }) {
  const [q, setQ] = useState('')
  const root = useMemo(() => tree(files), [files])
  const [closed, setClosed] = useState<Set<string>>(() => {
    const c = new Set<string>()
    if (!big) return c
    const walk = (x: TNode, path: string) =>
      x.dirs.forEach((d, k) => {
        const id = path + k
        if (!has(d, (f) => f.path === sel || f.entry.own)) c.add(id)
        walk(d, id + '/')
      })
    walk(root, '')
    return c
  })
  const ql = q.trim().toLowerCase()
  const match = (p: string) => !ql || p.toLowerCase().includes(ql)
  const pseudo = arts.filter((a) => isGlob(a) || !files.some((f) => f.path === a)).filter(match)
  const rows: ReactNode[] = []
  const fileRow = (f: WFile, depth: number) => {
    const id = 'f:' + f.path
    rows.push(
      <button key={id} className={'ft-row ts-row' + (sel === f.path ? ' on' : '')} style={{ paddingLeft: 12 + depth * 22 }} onClick={() => onSel(f.path)} title={f.path}>
        <span className="ts-ic" />
        <span className="ft-n">{cut(dirBase(f.path)[1], Math.max(12, 25 - depth * 3 - fileChips(f, arts).length * 5))}</span>
        {fileChips(f, arts)}
        <span className="ft-r ts-sz">{bytes(f.size)}</span>
      </button>,
    )
  }
  const walk = (x: TNode, depth: number, path: string, root: boolean) => {
    ;[...x.dirs.entries()]
      .sort(([a], [b]) => ci(a, b))
      .forEach(([k, d]) => {
        if (ql && !has(d, (f) => match(f.path))) return
        const id = path + k
        const open = !!ql || !closed.has(id)
        rows.push(
          <button
            key={'d:' + id}
            className="ft-row ft-dir ts-row"
            style={{ paddingLeft: 12 + depth * 22 }}
            onClick={() => setClosed((c) => (c.has(id) ? new Set([...c].filter((y) => y !== id)) : new Set([...c, id])))}
          >
            <span className="ts-ic">
              <Chev open={open} />
            </span>
            <span className="ft-n muted">{cutPath(d.name + '/', Math.max(12, (open ? 26 : 20) - depth * 3))}</span>
            {!open && <span className="ft-r">{count(d)} files</span>}
          </button>,
        )
        if (open) walk(d, depth + 1, id + '/', false)
      })
    const items: { k: string; f?: WFile; a?: string }[] = x.files.filter((f) => match(f.path)).map((f) => ({ k: dirBase(f.path)[1], f }))
    if (root) items.push(...pseudo.map((a) => ({ k: a, a })))
    items
      .sort((a, b) => ci(a.k, b.k))
      .forEach((it) => {
        if (it.f) return fileRow(it.f, depth)
        const a = it.a!
        rows.push(
          <button key={'a:' + a} className={'ft-row ts-row ts-pseudo' + (sel === 'artifact:' + a ? ' on' : '')} style={{ paddingLeft: 12 }} onClick={() => onSel('artifact:' + a)} title={a}>
            <span className="ts-ic">
              <DashIcon />
            </span>
            <span className="ft-n">{cut(a, 22)}</span>
            <Chip k="art">artifact</Chip>
            {isGlob(a) && <span className="ft-r sans">glob</span>}
          </button>,
        )
      })
  }
  walk(root, 0, '', true)
  return (
    <>
      {big && (
        <label className="ts-filter">
          <svg width="12" height="12" viewBox="0 0 12 12">
            <circle cx="5" cy="5" r="3.5" fill="none" stroke="#5E6269" strokeWidth="1.3" />
            <path d="M7.7 7.7L10.5 10.5" stroke="#5E6269" strokeWidth="1.3" strokeLinecap="round" />
          </svg>
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={`Filter ${n(files.length)} files`} />
        </label>
      )}
      {rows}
      {ql && rows.length === 0 && <div className="ft-none">no files match</div>}
    </>
  )
}

export function useWorkdir(nav: Nav) {
  const { t, src } = nav
  const froms = useMemo(() => [...new Set(t.starter.map((e) => e.from))], [t])
  const stats = useStats(src, froms)
  const rendered = useSrcText(src, useMemo(() => [...new Set(t.starter.filter((e) => e.render).map((e) => e.from))], [t]))
  return useMemo(() => {
    if (!stats) return null
    const m = mergeStarter(t.starter, stats, (e, s, size) => {
      const v = e.render ? rendered.get(s) : undefined
      return v?.text != null ? blen(render(v.text, t.vars)) : size
    })
    const files = [...m.values()].sort((a, b) => ci(a.path, b.path))
    const missing = t.starter.filter((e) => stats.get(e.from)?.missing)
    return { files, stats, missing }
  }, [stats, rendered, t])
}

export function WorkdirTab({ nav, sel, onSel, wd, stack }: { nav: Nav; sel: string; onSel: (s: string) => void; wd: ReturnType<typeof useWorkdir>; stack?: boolean }) {
  const { t } = nav
  if (!wd) return <div className="card empty">Loading…</div>
  const { files, stats, missing } = wd
  const arts = t.artifacts?.list ?? []
  const total = files.reduce((a, f) => a + f.size, 0)
  const pick = sel || t.defaultSel || files.find((f) => f.entry.own)?.path || files[0]?.path || ''
  const cur = files.find((f) => f.path === pick)
  const art = pick.startsWith('artifact:') ? pick.slice(9) : null
  const big = files.length > 30
  const shared = cur?.override ? t.starter.filter((e) => !e.own && e.to === cur.path).pop() : undefined
  return (
    <div className={'ts-wd' + (stack ? ' stack' : '')}>
      <div className="ts-tree">
        <div className="ft-h">
          <span className="ft-ht">WORKDIR</span>
          {files.length > 0 && (
            <span className="mono">
              {n(files.length)} files · {bytes(total)}
            </span>
          )}
        </div>
        {missing.map((e) => (
          <div key={e.from} className="ts-missing">
            missing {e.from} · <LineLink nav={nav} loc={e.loc} />
          </div>
        ))}
        <WorkTree files={files} arts={arts} sel={pick} onSel={onSel} big={big} />
        {t.setup && (
          <div className="ts-limits">
            <span className="muted">Setup</span>
            <span className="mono">
              {t.setup.run} · <LineLink nav={nav} loc={t.setup.loc} />
            </span>
          </div>
        )}
        {t.limits && (
          <div className="ts-limits">
            <span className="muted">Limits</span>
            <span className="mono">
              {t.limits.file_kb} KB/file · {t.limits.files} files · {t.limits.total_mb} MB
            </span>
          </div>
        )}
      </div>
      {(files.length > 0 || arts.length > 0) && <div className="ts-pick">
        <select value={pick} onChange={(e) => onSel(e.target.value)}>
          {files.map((f) => (
            <option key={f.path} value={f.path}>
              {f.path}
            </option>
          ))}
          {arts
            .filter((a) => isGlob(a) || !files.some((f) => f.path === a))
            .map((a) => (
              <option key={a} value={'artifact:' + a}>
                {a} (artifact)
              </option>
            ))}
        </select>
      </div>}
      <div className="ts-view">
        {cur ? (
          <FileViewer key={cur.path} nav={nav} f={cur} arts={arts} dirCount={cur.dirEntry ? (stats.get(cur.entry.from)?.files?.length ?? 0) : 0} shared={shared} />
        ) : art ? (
          <ArtifactCard nav={nav} a={art} />
        ) : t.setup && fileRef(t.setup.run) ? (
          <ScriptCard nav={nav} path={fileRef(t.setup.run)!.split(/\s+/)[0]} />
        ) : null}
      </div>
    </div>
  )
}

type Row = { kind: 'gap' } | { kind: 'text'; segs: Seg[]; ks: string[] } | { kind: 'block'; k: string; value: string; unset: boolean }

function promptRows(tmpl: string, vars: Record<string, string>, rendered: boolean): Row[] {
  const rows: Row[] = []
  for (const line of tmpl.replace(/\n+$/, '').split('\n')) {
    if (!line.trim()) {
      if (rows.length && rows[rows.length - 1].kind !== 'gap') rows.push({ kind: 'gap' })
      continue
    }
    const one = line.match(/^\s*\{\{\s*([\w.-]+)\s*\}\}\s*$/)
    if (one && rendered && one[1] in vars) {
      rows.push({ kind: 'block', k: one[1], value: vars[one[1]], unset: false })
      continue
    }
    const segs = segments(line, vars, rendered)
    rows.push({ kind: 'text', segs, ks: [...new Set(segs.filter((g) => g.k).map((g) => g.k!))] })
  }
  return rows
}

function Block({ k, value }: { k: string; value: string }) {
  const lines = value.replace(/\n$/, '').split('\n')
  return (
    <div className="ts-pr">
      <div className="ts-pg">
        <span>{k}</span>
        {lines.length > 12 ? <small>{lines.length} lines</small> : value.length > 1000 ? <small>{n(value.length)} chars</small> : null}
      </div>
      <div className="ts-blk">
        <div className="ts-bt">{value.replace(/\n$/, '')}</div>
      </div>
    </div>
  )
}

function PromptBody({ tmpl, vars, rendered }: { tmpl: string; vars: Record<string, string>; rendered: boolean }) {
  const rows = promptRows(tmpl, vars, rendered)
  const paras: Row[][] = [[]]
  for (const r of rows) {
    if (r.kind === 'gap') paras.push([])
    else paras[paras.length - 1].push(r)
  }
  return (
    <div className="ts-pbody">
      {paras
        .filter((p) => p.length)
        .map((p, i) => (
          <div key={i} className="ts-para">
            {p.map((r, j) =>
              r.kind === 'block' ? (
                <Block key={j} k={r.k} value={r.value} />
              ) : r.kind === 'text' ? (
                <div key={j} className="ts-pr">
                  <div className="ts-pg">
                    <span>
                      {r.ks.map((k, x) => (
                        <span key={k}>
                          <span className={k in vars ? '' : 'bad'}>{k}</span>
                          {x < r.ks.length - 1 ? ', ' : ''}
                        </span>
                      ))}
                    </span>
                  </div>
                  <div className="ts-pt">
                    {r.segs.map((g, x) => (
                      <SegView key={x} g={g} />
                    ))}
                  </div>
                </div>
              ) : null,
            )}
          </div>
        ))}
    </div>
  )
}

export function PromptTab({ nav }: { nav: Nav }) {
  const { t, src } = nav
  const [pick, setPick] = useState<string | null>(t.variants.find((v) => v.name === t.defaultVariant)?.name ?? null)
  const [mode, setMode] = useState<'rendered' | 'template'>('rendered')
  const chosen = t.variants.find((v) => v.name === pick)?.sys
  const sys = chosen ?? t.system
  const fileVars = Object.entries(t.vars).filter(([, v]) => fileRef(v))
  const refs = useMemo(
    () => [...new Set([fileRef(t.prompt?.value), fileRef(sys?.value), ...fileVars.map(([, v]) => fileRef(v))].filter((x): x is string => !!x))],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [t, sys],
  )
  const texts = useSrcText(src, refs)
  const textOf = (v: unknown) => {
    const r = fileRef(v)
    if (r) return texts.get(r)?.text ?? null
    return typeof v === 'string' ? v : null
  }
  const vars = { ...t.vars }
  for (const [k, v] of fileVars) vars[k] = textOf(v) ?? v
  const setters = t.variants.filter((v) => v.sys)
  const sysText = sys ? textOf(sys.value) : null
  const sysRef = sys ? fileRef(sys.value) : null
  const pv = t.prompt?.value
  const msgs = Array.isArray(pv) ? (pv as { role?: string; content?: string }[]) : null
  const tmpl = msgs ? msgs.map((m) => `${m.role ?? 'user'}:\n${m.content ?? ''}`).join('\n\n') : textOf(pv)
  const tref = fileRef(pv)
  const unset = tmpl ? placeholders(tmpl).filter((k) => !(k in vars)) : []
  const renderedText = tmpl ? render(tmpl, vars) : ''
  return (
    <div className="ts-stack">
      <div className="card ts-pc">
        <div className="ts-ph">
          <span className="ts-pt1">System</span>
          {sys ? (
            <>
              <span className="mono muted">{sysRef ?? 'inline'}</span>
              {sysRef && texts.get(sysRef) && <span className="mono muted sm">{bytes(texts.get(sysRef)!.size)}</span>}
              <span className="fc-sp" />
              <span className="mono muted sm">{sys.key}</span>
              <LineLink nav={nav} loc={sys.loc} arrow />
            </>
          ) : (
            <span className="muted">not set</span>
          )}
        </div>
        {t.variants.length > 0 && (
          <div className="ts-vrow">
            <span className="ts-vl">Variants</span>
            <div className="ts-vchips">
              {t.variants.map((v) => (
                <button key={v.name} className={'ts-vc' + (v.sys ? ' sets' : '') + (pick === v.name ? ' on' : '')} onClick={() => setPick(pick === v.name ? null : v.name)}>
                  {v.sys && <i />}
                  {v.name}
                </button>
              ))}
            </div>
            {setters.length > 0 && (
              <span className="ts-vn">
                <i /> sets system · {setters.length} of {t.variants.length}
              </span>
            )}
          </div>
        )}
        {sys && <div className="ts-sys">{sysText ?? 'Loading…'}</div>}
      </div>
      <div className="card ts-pc">
        <div className="ts-ph">
          <span className="ts-pt1">Task</span>
          <span className="mono muted">{tref ?? (msgs ? 'messages' : 'inline')}</span>
          {tmpl != null && (
            <span className="mono muted sm">
              {bytes(blen(tmpl))} template · {n(blen(renderedText))} B rendered · {placeholders(tmpl).length} vars
            </span>
          )}
          <span className="fc-sp" />
          <span className="fseg">
            <button className={mode === 'rendered' ? 'on' : ''} onClick={() => setMode('rendered')}>
              Rendered
            </button>
            <button className={mode === 'template' ? 'on' : ''} onClick={() => setMode('template')}>
              Template
            </button>
          </span>
          {t.prompt && (
            <>
              <span className="mono muted sm">prompt</span>
              <LineLink nav={nav} loc={t.prompt.loc} arrow />
            </>
          )}
        </div>
        {unset.length > 0 && (
          <div className="ts-warn">
            Not set in vars: <b>{unset.map((k) => `{{${k}}}`).join('  ')}</b>
          </div>
        )}
        {tmpl == null ? <div className="fnote muted">{t.prompt ? 'Loading…' : 'not set'}</div> : <PromptBody tmpl={tmpl} vars={vars} rendered={mode === 'rendered'} />}
      </div>
    </div>
  )
}

function KV({ k, children, dim, top }: { k: string; children: ReactNode; dim?: boolean; top?: boolean }) {
  return (
    <div className={'ts-f' + (dim ? ' dim' : '') + (top ? ' top' : '')}>
      <span className="ts-fk">{k}</span>
      <div className="ts-fv">{children}</div>
    </div>
  )
}

function jsonPathLabel(p: unknown) {
  return p ? `in output:${String(p)}` : 'in output'
}

const DEFAULT_FORMAT = 'json · stdout {pass, checks, labels, metrics, detail}'

function ScriptCard({ nav, path }: { nav: Nav; path: string }) {
  const [v, setV] = useState<SrcView | null>(null)
  const [wrap, setWrap] = useState(false)
  useEffect(() => {
    nav.src.file(path).then(setV, () => setV({ path, size: 0, missing: true }))
  }, [nav.src, path])
  const { yaml } = useSuite()
  const dir = yaml.suite.path.replace(/suite\.yaml$/, '')
  const shown = normPath(dir + path)
  const lines = v?.lines ?? 0
  const body = v?.text != null
  return (
    <div className="ts-script">
      <div className="ts-sh">
        <span className="ts-sec">SCRIPT</span>
        <PathName path={shown} />
        {v && !v.missing && (
          <span className="mono muted sm">
            {bytes(v.size)} · {n(lines)} lines
          </span>
        )}
        <span className="fc-sp" />
        {v?.missing && <span className="bad">missing</span>}
        {v?.text != null && (
          <button className={'btn sm' + (wrap ? ' on' : '')} onClick={() => setWrap(!wrap)}>
            Wrap
          </button>
        )}
        <a className="fc-raw" href={nav.src.raw(path)} target="_blank" rel="noreferrer">
          Raw <Ext />
        </a>
      </div>
      {body && <SrcLines lines={splitLines([{ t: v!.text! }])} wrap={wrap} cap={Infinity} />}
    </div>
  )
}

function normPath(p: string) {
  const out: string[] = []
  for (const s of p.split('/')) {
    if (s === '..' && out.length && out[out.length - 1] !== '..') out.pop()
    else if (s && s !== '.') out.push(s)
  }
  return out.join('/')
}

function Hidden({ nav, list, stats }: { nav: Nav; list: { from: string; to: string }[]; stats: Map<string, SrcView> | null }) {
  void nav
  return (
    <div className="ts-hid">
      {list.map((h) => {
        const st = stats?.get(h.from)
        const to = h.to || h.from.replace(/\/+$/, '').split('/').pop()!
        const long = to.length + h.from.length > 70
        return (
          <div key={h.from} className={'ts-hr' + (long ? ' long' : '')}>
            <span className="mono">{st?.dir ? to.replace(/\/+$/, '') + '/' : to}</span>
            <span className="ts-from">
              ← {h.from}
              {st?.dir && (
                <span>
                  {' '}
                  directory · {st.files?.length ?? 0} files · {bytes(st.size)}
                </span>
              )}
            </span>
            {st && !st.dir && !st.missing && (
              <>
                {st.binary && <Chip k="rule">BIN</Chip>}
                <span className="mono muted sm">{bytes(st.size)}</span>
              </>
            )}
            {st?.missing && <span className="bad sm">missing</span>}
          </div>
        )
      })}
    </div>
  )
}

function CheckerBody({ nav, a, stats, wd }: { nav: Nav; a: Record<string, unknown>; stats: Map<string, SrcView> | null; wd: ReturnType<typeof useWorkdir> }) {
  const { t } = nav
  const hidden = ((a.hidden ?? []) as (string | { from: string; to?: string })[]).map((h) => (typeof h === 'string' ? { from: h, to: '' } : { from: h.from, to: h.to ?? '' }))
  const capture = ((a.capture ?? []) as string[]).map(String)
  const spec = String(a.value ?? '')
  const script = fileRef(spec)?.split(/\s+/)[0] ?? null
  const tmpl = usePromptTemplate(nav)
  const ph = tmpl ? placeholders(tmpl) : []
  const order = [...ph, ...Object.keys(t.vars).filter((k) => !ph.includes(k))].filter((k) => k in t.vars)
  const short = (v: string) => v.length <= 24 && !/\s/.test(v)
  const arts = t.artifacts?.list ?? []
  const files = wd?.files ?? []
  const isChecker = a.type === 'checker'
  return (
    <>
      <div className="ts-sect">
        <KV k="timeout" dim={a.timeout == null}>
          <span className="mono">{a.timeout != null ? `${a.timeout} s` : `${isChecker ? 300 : 60} s`}</span>
          {a.timeout == null && <span className="sm">default</span>}
        </KV>
        {capture.length > 0 && (
          <KV k="capture">
            <span className="mono ts-list">{capture.join('  ')}</span>
            {capture.filter(isGlob).length > 1 && <span className="sm muted ts-right">{capture.filter(isGlob).length} globs</span>}
          </KV>
        )}
        {hidden.length > 0 && (
          <KV k="hidden" top>
            <Hidden nav={nav} list={hidden} stats={stats} />
          </KV>
        )}
        {a.in != null && (
          <KV k="in">
            <span className="mono">{String(a.in)}</span>
          </KV>
        )}
        <KV k="format" dim={a.format == null}>
          <span className="mono">{a.format != null ? String(a.format) : DEFAULT_FORMAT}</span>
          {a.format == null && <span className="sm">default</span>}
        </KV>
        <KV k="weight" dim={a.weight == null && a.metric == null}>
          <span className="mono">
            {a.weight != null ? String(a.weight) : '1'}
            {a.metric != null && `  metric ${a.metric}`}
          </span>
          {a.weight == null && <span className="sm">default</span>}
        </KV>
        {a.threshold != null && (
          <KV k="threshold">
            <span className="mono">{String(a.threshold)}</span>
          </KV>
        )}
      </div>
      {isChecker && a.in !== 'workdir' && (
        <div className="ts-sect">
          <div className="ts-sech">
            <span className="ts-sec">CHECK DIR</span>
          </div>
          <KV k="1 starter" top>
            {files.length > 30 ? (
              <span className="mono">
                {n(files.length)} files of the workdir (<a href={nav.href({ tab: 'workdir', line: undefined })}>Workdir tab</a>)
              </span>
            ) : (
              <span className="mono ts-list">{files.map((f) => f.path).sort().join(' ')}</span>
            )}
          </KV>
          <KV k="2 agent" top>
            <span className="mono ts-list">{arts.join('  ') || 'no artifacts'}</span>
            {arts.length > 0 && <Chip k="art">artifact</Chip>}
          </KV>
          {hidden.length > 0 && (
            <KV k="3 hidden" top>
              <span className="mono ts-list">
                {hidden
                  .map((h) => {
                    const st = stats?.get(h.from)
                    const to = h.to || h.from.replace(/\/+$/, '').split('/').pop()!
                    return st?.dir ? `${to.replace(/\/+$/, '')}/ (${st.files?.length ?? 0} files)` : to
                  })
                  .join('  ')}
              </span>
            </KV>
          )}
          {capture.length > 0 && (
            <KV k="captured" top>
              <span className="mono ts-list">{capture.join('  ')}</span>
            </KV>
          )}
        </div>
      )}
      <div className="ts-sect">
        <div className="ts-sech">
          <span className="ts-sec">INPUT</span>
        </div>
        <KV k="stdin" top>
          <span className="mono">{isChecker ? '{case_id, test, vars, output, tool_calls, usage, status, artifacts, suite_dir}' : '{output, vars, tool_calls, case_id}'}</span>
        </KV>
        {isChecker && (
          <KV k="env" top>
            <span className="mono ts-env">
              {[
                `EVALBENCH_CASE_ID=${t.id}`,
                ...(order.length > 8 ? [`EVALBENCH_VAR_* (${order.length} vars)`] : order.map((k) => (short(t.vars[k]) ? `${varEnv(k)}=${t.vars[k]}` : varEnv(k)))),
                'EVALBENCH_CHECK_DIR',
                'EVALBENCH_SUITE_DIR',
              ].join('  ')}
            </span>
          </KV>
        )}
      </div>
      {script ? (
        <ScriptCard nav={nav} path={script} />
      ) : (
        <div className="ts-sect">
          <KV k="command">
            <span className="mono">{spec}</span>
          </KV>
        </div>
      )}
    </>
  )
}

function usePromptTemplate(nav: Nav) {
  const pv = nav.t.prompt?.value
  const r = fileRef(pv)
  const m = useSrcText(nav.src, useMemo(() => (r ? [r] : []), [r]))
  if (r) return m.get(r)?.text ?? null
  return typeof pv === 'string' ? pv : null
}

function AssertCard({ nav, it, i, stats, wd, scope }: { nav: Nav; it: AssertItem; i: number; stats: Map<string, SrcView> | null; wd: ReturnType<typeof useWorkdir>; scope?: string }) {
  const a = it.a
  const type = String(a.type ?? '')
  const value = a.value
  const vs = typeof value === 'string' ? value : value == null ? '' : JSON.stringify(value)
  const weight0 = a.weight === 0
  const script = type === 'checker' || type === 'script' || type === 'webhook'
  let main: ReactNode = vs && <span className="ts-am">{type === 'contains' || type === 'equals' ? JSON.stringify(vs) : vs}</span>
  let meta: ReactNode = null
  let right: ReactNode = null
  let body: ReactNode = null
  if (script) body = <CheckerBody nav={nav} a={a} stats={stats} wd={wd} />
  else if (type === 'llm-rubric') {
    main = null
    meta = [a.metric != null && `metric ${a.metric}`, a.threshold != null && `threshold ${a.threshold}`, `weight ${a.weight ?? 1}`].filter(Boolean).join(' · ')
    right = <span className="muted">judge: project default</span>
    body = <div className="ts-sect ts-text">{vs}</div>
  } else if (type === 'jev') {
    main = null
    const opts = (a.options ?? []) as string[]
    const levels = (a.levels ?? []) as string[]
    meta = [opts.length ? 'choice' : levels.length ? 'scale' : null, a.path ? `in output:${a.path}` : 'in output'].filter(Boolean).join(' · ')
    body = (
      <div className="ts-sect">
        <div className="ts-q">{vs}</div>
        <div className="ts-opts">
          {(opts.length ? opts : levels).map((o, x) => {
            const letter = String.fromCharCode(65 + x)
            const hit = a.expect != null && (String(a.expect) === letter || String(a.expect) === o)
            return (
              <div key={x} className={'ts-opt' + (hit ? ' hit' : '')}>
                <span className="ts-ol">{opts.length ? letter : x + 1}</span>
                <span>{o}</span>
                {hit && <span className="ts-exp">expect</span>}
              </div>
            )
          })}
        </div>
      </div>
    )
  } else if (type === 'tool_called' || type === 'tool_not_called') {
    const args = (a.args ?? {}) as Record<string, string>
    if (Object.keys(args).length)
      body = (
        <div className="ts-sect">
          <KV k="args">
            <span className="mono">
              {Object.entries(args)
                .map(([k, v]) => `${k} ∋ ${JSON.stringify(v)}`)
                .join('  ')}
            </span>
          </KV>
        </div>
      )
  } else {
    meta = a.path ? jsonPathLabel(a.path) : null
    if (!a.path && (type === 'regex' || type === 'contains' || type === 'equals')) right = <span className="mono muted">in output</span>
    const rest = Object.entries(a).filter(([k]) => !['type', 'value', 'path', 'weight'].includes(k))
    if (rest.length)
      body = (
        <div className="ts-sect">
          {rest.map(([k, v]) => (
            <KV key={k} k={k}>
              <span className="mono">{typeof v === 'string' ? v : JSON.stringify(v)}</span>
            </KV>
          ))}
        </div>
      )
  }
  return (
    <div className="card ts-ac">
      <div className="ts-ah">
        <span className={'ts-ai' + (it.own ? ' own' : '')}>{i + 1}</span>
        <span className="ts-at">{type}</span>
        {main}
        {meta && <span className="mono muted sm">{meta}</span>}
        {weight0 && !script && <span className="ts-chip rule">weight 0 · report only</span>}
        <span className="fc-sp" />
        {right}
        {scope && <span className="muted">{scope}</span>}
        <LineLink nav={nav} loc={it.loc} arrow={script} />
      </div>
      {body}
    </div>
  )
}

export function GraderTab({ nav, wd }: { nav: Nav; wd: ReturnType<typeof useWorkdir> }) {
  const { t } = nav
  const hiddenFroms = useMemo(
    () => [...new Set(t.asserts.flatMap((x) => ((x.a.hidden ?? []) as (string | { from: string })[]).map((h) => (typeof h === 'string' ? h : h.from))))],
    [t],
  )
  const stats = useStats(nav.src, hiddenFroms)
  const shared = t.asserts.filter((x) => !x.own)
  const own = t.asserts.filter((x) => x.own)
  const sections = own.length > 0
  const scope = `${t.file} assert · all ${t.testsInFile} tests`
  if (!t.asserts.length) return <div className="card empty">No asserts</div>
  return (
    <div className="ts-stack">
      {t.threshold && (
        <div className="card ts-pass">
          <b>Pass</b>
          <span className="mono">weighted score ≥ {t.threshold.value}</span>
          <span className="fc-sp" />
          <LineLink nav={nav} loc={t.threshold.loc} />
        </div>
      )}
      {sections && shared.length > 0 && (
        <div className="ts-gh">
          <b>FROM {t.file.toUpperCase()}</b> assert · all {t.testsInFile} tests
        </div>
      )}
      {shared.map((it, i) => (
        <AssertCard key={'s' + i} nav={nav} it={it} i={i} stats={stats} wd={wd} scope={sections ? (i === 0 ? `all ${t.testsInFile} tests` : undefined) : scope} />
      ))}
      {sections && (
        <div className="ts-gh own">
          <b>THIS TEST</b>
        </div>
      )}
      {own.map((it, i) => (
        <AssertCard key={'o' + i} nav={nav} it={it} i={shared.length + i} stats={stats} wd={wd} />
      ))}
    </div>
  )
}

export function AlsoApplies({ nav, wd }: { nav: Nav; wd: ReturnType<typeof useWorkdir> }) {
  const { t } = nav
  const items: [string, string, string][] = []
  if (t.system) items.push(['suite.yaml system', 'prompt', 'Prompt'])
  const setters = t.variants.filter((v) => v.sys)
  if (setters.length) items.push([`${setters[0].sys!.loc.file} system (${setters.length} variant${setters.length > 1 ? 's' : ''})`, 'prompt', 'Prompt'])
  if (t.prompt) items.push([`${t.file} prompt`, 'prompt', 'Prompt'])
  const sh = t.starter.filter((e) => !e.own)
  const shFiles = wd ? wd.files.filter((f) => !f.entry.own || f.override).length : sh.length
  const wparts = [sh.length ? `${shFiles} files` : '', t.artifacts && !t.artifacts.own ? 'artifacts' : '', t.limits ? 'limits' : ''].filter(Boolean)
  if (wparts.length) items.push([`${t.file} workdir (${wparts.join(', ')})`, 'workdir', 'Workdir'])
  const sa = t.asserts.filter((x) => !x.own).length
  if (sa) items.push([`${t.file} assert (${sa})`, 'grader', 'Grader'])
  if (t.threshold) items.push([`${t.file} threshold`, 'grader', 'Grader'])
  if (!items.length) return null
  return (
    <div className="ts-also">
      <span className="ts-sec">ALSO APPLIES</span>
      {items.map(([label, tab, name]) => (
        <span key={label} className="ts-ai2">
          <span className="mono">{label}</span>
          <a href={nav.href({ tab, line: undefined })}>{name}</a>
        </span>
      ))}
    </div>
  )
}
