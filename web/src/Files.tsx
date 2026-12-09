import { Fragment, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, type DiffView, type FileDiff, type FileEntry, type FileView, type ResultKey } from './api'
import { useSuite } from './ui'

export type Atts = Record<string, FileEntry[] | null>
type FileMap = { from: string; to: string }
export type Setup = { file: string; starter: FileMap[]; artifacts: string[]; capture: string[]; fileKB: number }

const KINDS: [string, string][] = [
  ['work', 'Changes'],
  ['check', 'Checker'],
  ['log', 'Logs'],
  ['trace', 'Trace'],
  ['starter', 'Starter'],
]

export function filesCount(atts: Atts | null) {
  return atts ? Object.values(atts).reduce((n, fs) => n + (fs?.length ?? 0), 0) : 0
}

export function bytes(n: number) {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

export function cut(name: string, max: number) {
  if (name.length <= max) return name
  const dot = name.lastIndexOf('.')
  const ext = dot > 0 && name.length - dot <= 6 ? name.slice(dot) : ''
  const stem = ext ? name.slice(0, dot) : name
  const room = max - ext.length - 1
  const head = Math.ceil(room * 0.6)
  return stem.slice(0, head) + '…' + stem.slice(stem.length - (room - head)) + ext
}

export function cutDir(d: string, max: number) {
  if (d.length <= max) return d
  const parts = d.split('/').filter(Boolean)
  if (parts.length > 1) return parts[0] + '/…' + d.slice(d.length - (max - parts[0].length - 2))
  return cut(d, max)
}

export function globRe(p: string) {
  const re = p.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*\*\/?/g, '\u0000').replace(/\*/g, '[^/]*').replace(/\?/g, '[^/]').replace(/\u0000/g, '.*')
  return new RegExp('^' + re + '$')
}

export function missingArtifacts(atts: Atts | null, setup: Setup) {
  const work = (atts?.work ?? []).filter((f) => f.status !== 'deleted').map((f) => f.path)
  return setup.artifacts.filter((a) => !work.some((w) => globRe(a).test(w)))
}

type Hunk = { oldStart: number; oldLen: number; newStart: number; newLen: number; head: string; lines: [string, string][] }

export function parseDiff(d: string) {
  const hunks: Hunk[] = []
  let adds = 0
  let dels = 0
  for (const l of d.split('\n')) {
    const m = l.match(/^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@ ?(.*)$/)
    if (m) {
      hunks.push({ oldStart: +m[1], oldLen: m[2] === undefined ? 1 : +m[2], newStart: +m[3], newLen: m[4] === undefined ? 1 : +m[4], head: l, lines: [] })
      continue
    }
    const h = hunks[hunks.length - 1]
    if (!h || l.startsWith('--- ') || l.startsWith('+++ ') || l.startsWith('\\')) continue
    const c = l[0]
    if (c === '+') adds++
    if (c === '-') dels++
    if (c === '+' || c === '-' || c === ' ') h.lines.push([c, l.slice(1)])
  }
  return { hunks, adds, dels }
}

export function dirBase(p: string) {
  const i = p.lastIndexOf('/')
  return i < 0 ? ['', p] : [p.slice(0, i + 1), p.slice(i + 1)]
}

export function PathName({ path, max = 80 }: { path: string; max?: number }) {
  const [d, b] = dirBase(path)
  return (
    <span className="fp">
      {d && <span className="muted">{cutDir(d, Math.max(10, max - b.length))}</span>}
      <b>{b}</b>
    </span>
  )
}

export function Ext() {
  return (
    <svg width="10" height="10" viewBox="0 0 10 10">
      <path d="M3 2h5v5M8 2L2.5 7.5" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

export function Chev({ open }: { open: boolean }) {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12" style={{ transform: open ? undefined : 'rotate(-90deg)', flexShrink: 0 }}>
      <path d="M3 4.5l3 3 3-3" fill="none" stroke="#5E6269" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

function MissingIcon() {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12">
      <circle cx="6" cy="6" r="4.75" fill="none" stroke="#C8321E" strokeWidth="1.5" strokeDasharray="2 2" />
    </svg>
  )
}

const LETTER: Record<string, string> = { added: 'A', modified: 'M', deleted: 'D', too_large: 'A', skipped: 'A', symlink: 'L' }

type DirNode = { name: string; dirs: Map<string, DirNode>; files: FileEntry[] }

function buildTree(fs: FileEntry[]) {
  const root: DirNode = { name: '', dirs: new Map(), files: [] }
  for (const f of fs) {
    const parts = f.path.split('/')
    let n = root
    for (const d of parts.slice(0, -1)) {
      if (!n.dirs.has(d)) n.dirs.set(d, { name: d, dirs: new Map(), files: [] })
      n = n.dirs.get(d)!
    }
    n.files.push(f)
  }
  const squash = (n: DirNode): DirNode => {
    for (const [k, d] of n.dirs) {
      let x = d
      let name = x.name
      while (x.files.length === 0 && x.dirs.size === 1) {
        x = [...x.dirs.values()][0]
        name += '/' + x.name
      }
      n.dirs.set(k, squash({ ...x, name }))
    }
    return n
  }
  return squash(root)
}

function countFiles(n: DirNode): number {
  return n.files.length + [...n.dirs.values()].reduce((x, d) => x + countFiles(d), 0)
}

export type Sel = string
export type FilesExtra = { tree: (sel: Sel, onSel: (s: Sel) => void) => ReactNode; view: (sel: Sel) => ReactNode | null }

type DiffStat = Map<string, { adds: number; dels: number; note?: string }>

function TreeRows({ kind, atts, stats, sel, onSel }: { kind: string; atts: FileEntry[]; stats: DiffStat; sel: Sel; onSel: (s: Sel) => void }) {
  const [closed, setClosed] = useState<Set<string>>(() => new Set(kind === 'starter' && atts.length > 8 ? [...buildTree(atts).dirs.keys()] : []))
  const nested = kind === 'work' || kind === 'starter'
  const right = (f: FileEntry) => {
    const badges: ReactNode[] = []
    if (f.status === 'too_large' || f.status === 'skipped') badges.push(<span key="ns" className="fbadge">NOT STORED</span>)
    else if (f.binary) badges.push(<span key="b" className="fbadge">BIN</span>)
    else if (f.size > 1024 * 1024) badges.push(<span key="l" className="fbadge">LARGE</span>)
    const st = stats.get(f.path)
    let tail: ReactNode = f.size === 0 ? <span className="muted">empty</span> : bytes(f.size)
    if (kind === 'work' && st && !f.binary && f.status !== 'too_large' && f.status !== 'skipped' && !st.note)
      tail = (
        <>
          {st.adds > 0 && <span className="good">+{st.adds}</span>}
          {st.dels > 0 && <span className="bad">−{st.dels}</span>}
        </>
      )
    return (
      <>
        {badges}
        <span className="ft-r">{tail}</span>
      </>
    )
  }
  const fileRow = (f: FileEntry, depth: number, label: ReactNode) => {
    const id = `${kind}/${f.path}`
    const empty = f.size === 0 && kind === 'log'
    return (
      <button key={id} className={'ft-row' + (sel === id ? ' on' : '') + (empty ? ' empty' : '')} style={{ paddingLeft: 12 + depth * 12 }} onClick={() => onSel(id)} title={f.path}>
        {kind === 'work' && <span className={'ft-l st-' + f.status}>{LETTER[f.status] ?? 'M'}</span>}
        <span className="ft-n">{label}</span>
        {right(f)}
      </button>
    )
  }
  if (!nested) {
    const fs = kind === 'log' ? [...atts].sort((a, b) => Number(a.size === 0) - Number(b.size === 0)) : atts
    return <>{fs.map((f) => fileRow(f, kind === 'work' ? 0 : 1, <PathName path={f.path} max={26} />))}</>
  }
  const rows: ReactNode[] = []
  const walk = (n: DirNode, depth: number, path: string) => {
    const dirs = [...n.dirs.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    const files = [...n.files].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0))
    const emitDirs = () =>
      dirs.forEach(([k, d]) => {
        const id = path + k
        const open = !closed.has(id)
        rows.push(
          <button
            key={'d' + id}
            className="ft-row ft-dir"
            style={{ paddingLeft: 12 + depth * 12 }}
            onClick={() => setClosed((c) => (c.has(id) ? new Set([...c].filter((x) => x !== id)) : new Set([...c, id])))}
          >
            <Chev open={open} />
            <span className="ft-n muted">{cutDir(d.name + '/', 24 - depth)}</span>
            {!open && <span className="ft-r muted">{countFiles(d)}</span>}
          </button>,
        )
        if (open) walk(d, depth + 1, id + '/')
      })
    const emitFiles = () => files.forEach((f) => rows.push(fileRow(f, depth + (kind === 'starter' ? 1 : 0), cut(dirBase(f.path)[1], 22 - depth))))
    if (kind === 'starter') {
      emitFiles()
      emitDirs()
    } else {
      emitDirs()
      emitFiles()
    }
  }
  walk(buildTree(atts), 0, '')
  return <>{rows}</>
}

function Tree({ atts, stats, missing, sel, onSel, onTrace, totals, extra }: { atts: Atts; stats: DiffStat; missing: string[]; sel: Sel; onSel: (s: Sel) => void; onTrace: () => void; totals: { adds: number; dels: number }; extra?: FilesExtra }) {
  return (
    <div className="ftree">
      {KINDS.map(([kind, label]) => {
        const fs = atts[kind] ?? []
        if (kind !== 'work' && !fs.length) return null
        if (kind === 'work') {
          const changed = fs.filter((f) => f.status !== 'unchanged')
          return (
            <Fragment key={kind}>
              <div className="ft-g">
                <button className={'ft-h sel' + (sel === 'changes' ? ' on' : '')} onClick={() => onSel('changes')}>
                  <span className="ft-ht">CHANGES</span>
                  <span className="good mono">+{totals.adds}</span>
                  <span className="mono muted">−{totals.dels}</span>
                </button>
                <TreeRows kind={kind} atts={changed} stats={stats} sel={sel} onSel={onSel} />
                {missing.map((m) => (
                  <button key={m} className={'ft-row miss' + (sel === 'missing/' + m ? ' on' : '')} onClick={() => onSel('changes')}>
                    <span className="ft-l">
                      <MissingIcon />
                    </span>
                    <span className="ft-n">{m}</span>
                    <span className="ft-r">missing</span>
                  </button>
                ))}
                {!changed.length && !missing.length && <div className="ft-none">no changes</div>}
              </div>
              {extra?.tree(sel, onSel)}
            </Fragment>
          )
        }
        return (
          <div key={kind} className="ft-g">
            <div className="ft-h">
              <span className="ft-ht">{label.toUpperCase()}</span>
              {kind === 'trace' && (
                <button className="ft-link" onClick={onTrace}>
                  Trace tab <Ext />
                </button>
              )}
            </div>
            <TreeRows kind={kind} atts={fs} stats={stats} sel={sel} onSel={onSel} />
          </div>
        )
      })}
    </div>
  )
}

export function Lines({ text, wrap, start = 1 }: { text: string; wrap: boolean; start?: number }) {
  const all = text.replace(/\n$/, '').split('\n')
  return (
    <div className={'flines' + (wrap ? ' wrap' : '')}>
      {all.map((l, i) => (
        <div key={i} className="fl">
          <span className="fl-n">{start + i}</span>
          <span className="fl-c">{l || ' '}</span>
        </div>
      ))}
    </div>
  )
}

function useFile(rkey: ResultKey, exp: string, kind: string, path: string, on = true) {
  const { p, s } = useSuite()
  const [v, setV] = useState<FileView | null>(() => (on ? (api.peek.fileView(p, s, exp, rkey, kind, path) ?? null) : null))
  const [err, setErr] = useState('')
  useEffect(() => {
    if (!on) return
    setV(api.peek.fileView(p, s, exp, rkey, kind, path) ?? null)
    api.fileView(p, s, exp, rkey, kind, path).then(setV, (e) => setErr(String(e)))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [p, s, exp, rkey.run_id, rkey.variant_hash, rkey.case_hash, rkey.rep, kind, path, on])
  return { v, err }
}

function provenance(kind: string, path: string, setup: Setup, atts: Atts) {
  const src = [...setup.starter].reverse().find((m) => m.to === path)
  if (kind === 'starter') return src ? `from ${src.from} · ${setup.file} workdir.starter` : null
  if (kind === 'work') {
    if ((atts.starter ?? []).some((f) => f.path === path)) return src ? `vs starter from ${src.from} · ${setup.file} workdir.starter` : 'vs starter'
    const art = setup.artifacts.find((a) => globRe(a).test(path))
    return art ? `not in starter · matches ${setup.file} workdir.artifacts ${art}` : 'not in starter'
  }
  if (kind === 'check') return setup.capture.includes(path) ? `captured after grading · ${setup.file} assert capture` : 'written by the checker'
  return null
}

function TextBody({ v, rawHref, wrap }: { v: FileView; rawHref: string; wrap: boolean }) {
  return (
    <>
      {v.truncated && (
        <div className="fbanner">
          <span>
            first 1 MB shown · lines 1–{v.text.split('\n').length.toLocaleString()} of {(v.lines ?? 0).toLocaleString()}
          </span>
          <a className="btn sm" href={rawHref + '?download=1'}>
            <Down /> Download {bytes(v.size)}
          </a>
        </div>
      )}
      <Lines text={v.text} wrap={wrap} />
    </>
  )
}

export function Down() {
  return (
    <svg width="11" height="11" viewBox="0 0 12 12">
      <path d="M6 1.5v6.5M3 5.5L6 8.5 9 5.5M2 10.5h8" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

function FileBody({ v, entry, rawHref, wrap, fileKB }: { v: FileView | null; entry: FileEntry; rawHref: string; wrap: boolean; fileKB: number }) {
  if (entry.status === 'too_large' || entry.status === 'skipped')
    return <div className="fnote">content not stored · {bytes(entry.size)} {entry.status === 'too_large' ? `over workdir.limits.file_kb (${fileKB.toLocaleString()} KB)` : 'skipped (over workdir.limits)'}</div>
  if (entry.size === 0) return <div className="fnote muted">empty file</div>
  if (!v) return <div className="fnote muted">Loading…</div>
  if (v.binary)
    return (
      <div className="fbin">
        <div>{v.type}</div>
        <div className="muted">sha256 {v.sha256 ?? entry.sha256}</div>
        <pre>{v.hex}</pre>
      </div>
    )
  return <TextBody v={v} rawHref={rawHref} wrap={wrap} />
}

function FileCard({ exp, rkey, kind, entry, setup, atts, onTrace }: { exp: string; rkey: ResultKey; kind: string; entry: FileEntry; setup: Setup; atts: Atts; onTrace: () => void }) {
  const { p, s } = useSuite()
  const stored = entry.status !== 'too_large' && entry.status !== 'skipped' && entry.size > 0
  const { v } = useFile(rkey, exp, kind, entry.path, stored)
  const [wrap, setWrap] = useState(false)
  const raw = api.rawURL(p, s, exp, rkey, kind, entry.path)
  const prov = provenance(kind, entry.path, setup, atts)
  const label = KINDS.find((k) => k[0] === kind)?.[1] ?? kind
  const binary = entry.binary || v?.binary
  return (
    <div className="fcard">
      <div className="fc-h">
        <span className="fc-k">{kind === 'work' ? 'WORK' : label.toUpperCase()}</span>
        <PathName path={entry.path} />
        {binary && <span className="fbadge">BIN</span>}
        {!stored && entry.size > 0 && <span className="fbadge">NOT STORED</span>}
        <span className="muted mono fc-meta">
          {bytes(entry.size)}
          {v && !v.binary && v.lines ? ` · ${v.lines.toLocaleString()} lines` : ''}
        </span>
        <span className="fc-sp" />
        {kind === 'trace' && (
          <button className="btn sm primary" onClick={onTrace}>
            Open in Trace <Ext />
          </button>
        )}
        {stored && binary && (
          <a className="btn sm" href={raw + '?download=1'}>
            <Down /> Download
          </a>
        )}
        {stored && !binary && (
          <>
            <button className={'btn sm' + (wrap ? ' on' : '')} onClick={() => setWrap(!wrap)}>
              Wrap
            </button>
            <a className="fc-raw" href={raw} target="_blank" rel="noreferrer">
              Raw <Ext />
            </a>
          </>
        )}
      </div>
      {prov && <div className="fc-prov">{prov}</div>}
      <FileBody v={v} entry={entry} rawHref={raw} wrap={wrap} fileKB={setup.fileKB} />
    </div>
  )
}

export function DiffBody({ fd, workText, onLoad }: { fd: FileDiff; workText: string | null; onLoad: () => void }) {
  const { hunks } = useMemo(() => parseDiff(fd.diff), [fd.diff])
  const [open, setOpen] = useState<Set<number>>(new Set())
  const wl = workText?.replace(/\n$/, '').split('\n') ?? null
  const rows: ReactNode[] = []
  let prevNew = 0
  let prevOld = 0
  const gapRows = (hi: number, gap: number) => {
    const offset = prevOld - prevNew
    if (gap <= 0 || fd.status === 'deleted') return
    if (open.has(hi) && wl) wl.slice(prevNew, prevNew + gap).forEach((l, i) => rows.push(<DLine key={`g${hi}-${i}`} c=" " o={prevNew + i + 1 + offset} n={prevNew + i + 1} t={l} />))
    else
      rows.push(
        <button
          key={'x' + hi}
          className="d-gap"
          onClick={() => {
            onLoad()
            setOpen(new Set([...open, hi]))
          }}
        >
          <span className="d-gl">⇕</span>
          {gap} unchanged line{gap === 1 ? '' : 's'}
        </button>,
      )
  }
  hunks.forEach((h, hi) => {
    gapRows(hi, h.newStart - prevNew - 1)
    rows.push(
      <div key={'h' + hi} className="d-hunk">
        <span className="d-hn" />
        <span>{h.head}</span>
      </div>,
    )
    let o = h.oldStart
    let n = h.newStart
    h.lines.forEach(([c, t], li) => {
      rows.push(<DLine key={`${hi}-${li}`} c={c} o={c === '+' ? null : o} n={c === '-' ? null : n} t={t} />)
      if (c !== '+') o++
      if (c !== '-') n++
    })
    prevNew = h.newStart + h.newLen - 1
    prevOld = h.oldStart + h.oldLen - 1
  })
  if (hunks.length && fd.lines) gapRows(hunks.length, fd.lines - prevNew)
  return <div className="dlines">{rows}</div>
}

function DLine({ c, o, n, t }: { c: string; o: number | null; n: number | null; t: string }) {
  const cls = c === '+' ? ' add' : c === '-' ? ' del' : ''
  return (
    <div className={'dl' + cls}>
      <span className="dl-o">{o ?? ''}</span>
      <span className="dl-n">{n ?? ''}</span>
      <span className="dl-s">{c === ' ' ? '' : c === '-' ? '−' : '+'}</span>
      <span className="dl-c">{t || ' '}</span>
    </div>
  )
}

function DiffCard({ exp, rkey, fd, atts, setup, open, onOpen }: { exp: string; rkey: ResultKey; fd: FileDiff; atts: Atts; setup: Setup; open: boolean; onOpen: (o: boolean) => void }) {
  const { p, s } = useSuite()
  const [mode, setMode] = useState<'diff' | 'file'>('diff')
  const [wantWork, setWantWork] = useState(false)
  const st = useMemo(() => parseDiff(fd.diff), [fd.diff])
  const work = (atts.work ?? []).find((f) => f.path === fd.path)
  const start = (atts.starter ?? []).find((f) => f.path === fd.path)
  const { v: wv } = useFile(rkey, exp, fd.status === 'deleted' ? 'starter' : 'work', fd.path, open && (mode === 'file' || wantWork) && !fd.note)
  const raw = api.rawURL(p, s, exp, rkey, fd.status === 'deleted' ? 'starter' : 'work', fd.path)
  const prov = provenance('work', fd.path, setup, atts)
  const notStored = fd.status === 'too_large' || fd.status === 'skipped'
  const tooBig = fd.note === 'too large to diff'
  const sizes = start && work && fd.status !== 'deleted' ? `${bytes(start.size)} → ${bytes(work.size)}` : bytes((work ?? start)?.size ?? 0)
  let summary = ''
  if (notStored) summary = `${bytes(work?.size ?? 0)} · not stored, over workdir.limits.file_kb (${setup.fileKB.toLocaleString()} KB)`
  else if (fd.binary) summary = `binary · ${sizes}`
  else if (tooBig) summary = `too large to diff · ${bytes(work?.size ?? 0)}`
  else if (fd.status === 'deleted') summary = `deleted · ${st.dels} lines`
  else if (!start) summary = `new file · ${st.adds} lines`
  const plain = !notStored && !fd.binary && !tooBig && !fd.note
  return (
    <div className={'fcard' + (open ? '' : ' closed')}>
      <div className="fc-h">
        <button className="fc-tog" onClick={() => onOpen(!open)} aria-label={open ? 'Collapse' : 'Expand'}>
          <Chev open={open} />
        </button>
        <span className={'ft-l st-' + fd.status}>{LETTER[fd.status] ?? 'M'}</span>
        <PathName path={fd.path} />
        {fd.binary && <span className="fbadge">BIN</span>}
        {notStored && <span className="fbadge">NOT STORED</span>}
        {plain && st.adds > 0 && <span className="good mono">+{st.adds}</span>}
        {plain && st.dels > 0 && <span className="bad mono">−{st.dels}</span>}
        <span className="fc-sp" />
        {(!open || !plain) && summary && <span className="muted mono fc-meta">{summary}</span>}
        {open && plain && (
          <>
            <span className="muted mono fc-meta">{sizes}</span>
            <span className="fseg">
              <button className={mode === 'diff' ? 'on' : ''} onClick={() => setMode('diff')}>
                Diff
              </button>
              <button className={mode === 'file' ? 'on' : ''} onClick={() => setMode('file')}>
                File
              </button>
            </span>
            <a className="fc-raw" href={raw} target="_blank" rel="noreferrer">
              Raw <Ext />
            </a>
          </>
        )}
      </div>
      {open && prov && <div className="fc-prov">{prov}</div>}
      {open && notStored && <div className="fnote">content not stored · {bytes(work?.size ?? 0)} over workdir.limits.file_kb ({setup.fileKB.toLocaleString()} KB)</div>}
      {open && fd.binary && !notStored && (
        <div className="fnote">
          binary file · {sizes}
          <span className="fc-sp" />
          {start && (
            <a className="btn sm" href={api.rawURL(p, s, exp, rkey, 'starter', fd.path, true)}>
              <Down /> Starter
            </a>
          )}
          {work && fd.status !== 'deleted' && (
            <a className="btn sm" href={api.rawURL(p, s, exp, rkey, 'work', fd.path, true)}>
              <Down /> Work
            </a>
          )}
        </div>
      )}
      {open && tooBig && (
        <TooBig exp={exp} rkey={rkey} path={fd.path} hasStarter={!!start} />
      )}
      {open && fd.note && !notStored && !fd.binary && !tooBig && <div className="fnote">{fd.note}</div>}
      {open && plain && mode === 'diff' && <DiffBody fd={fd} workText={wv?.text ?? null} onLoad={() => setWantWork(true)} />}
      {open && plain && mode === 'file' && (wv ? <TextBody v={wv} rawHref={raw} wrap={false} /> : <div className="fnote muted">Loading…</div>)}
    </div>
  )
}

function TooBig({ exp, rkey, path, hasStarter }: { exp: string; rkey: ResultKey; path: string; hasStarter: boolean }) {
  const { p, s } = useSuite()
  const [show, setShow] = useState(false)
  const { v } = useFile(rkey, exp, 'work', path, show)
  return (
    <>
      <div className="fnote">
        too large to diff · over the 2 MB diff limit
        <span className="fc-sp" />
        <button className="btn sm" onClick={() => setShow(true)}>
          View file · first 1 MB
        </button>
        {hasStarter && (
          <a className="btn sm" href={api.rawURL(p, s, exp, rkey, 'starter', path, true)}>
            <Down /> Starter
          </a>
        )}
        <a className="btn sm" href={api.rawURL(p, s, exp, rkey, 'work', path, true)}>
          <Down /> Work
        </a>
      </div>
      {show && (v ? <TextBody v={v} rawHref={api.rawURL(p, s, exp, rkey, 'work', path)} wrap={false} /> : <div className="fnote muted">Loading…</div>)}
    </>
  )
}

function Missing({ name, setup }: { name: string; setup: Setup }) {
  return (
    <div className="fmiss">
      <MissingIcon />
      <b className="mono">{name}</b>
      <span>declared, not produced</span>
      <span className="fc-sp" />
      <span className="mono muted">workdir.artifacts: [{setup.artifacts.join(', ')}]</span>
    </div>
  )
}

function Changes({ exp, rkey, diff, atts, setup, missing, only }: { exp: string; rkey: ResultKey; diff: DiffView; atts: Atts; setup: Setup; missing: string[]; only?: string }) {
  const files = only ? diff.files.filter((f) => f.path === only) : diff.files
  const many = !only && files.length > 8
  const [open, setOpen] = useState<Set<string>>(() => new Set(many ? [] : files.map((f) => f.path)))
  const tot = files.reduce(
    (x, f) => {
      const st = parseDiff(f.diff)
      return { adds: x.adds + st.adds, dels: x.dels + st.dels }
    },
    { adds: 0, dels: 0 },
  )
  return (
    <div className="fstack">
      {many && (
        <div className="fsum">
          <span>{files.length} files</span>
          <span className="good mono">+{tot.adds.toLocaleString()}</span>
          <span className="bad mono">−{tot.dels.toLocaleString()}</span>
          {missing.length > 0 && <span className="bad">{missing.length} missing</span>}
          <span className="fc-sp" />
          <button className="btn sm" onClick={() => setOpen(open.size === files.length ? new Set() : new Set(files.map((f) => f.path)))}>
            {open.size === files.length ? 'Collapse all' : 'Expand all'}
          </button>
        </div>
      )}
      {files.map((f) => (
        <DiffCard
          key={f.path}
          exp={exp}
          rkey={rkey}
          fd={f}
          atts={atts}
          setup={setup}
          open={open.has(f.path)}
          onOpen={(o) => setOpen(o ? new Set([...open, f.path]) : new Set([...open].filter((x) => x !== f.path)))}
        />
      ))}
      {!only && !files.length && !missing.length && <div className="fnote muted">No changes</div>}
      {!only && missing.map((m) => <Missing key={m} name={m} setup={setup} />)}
    </div>
  )
}

function selLabel(sel: Sel) {
  if (sel === 'changes') return 'CHANGES'
  const i = sel.indexOf('/')
  return sel.slice(i + 1)
}

export function FilesPane({ exp, rkey, atts, setup, sel, onSel, onTrace, extra }: { exp: string; rkey: ResultKey; atts: Atts; setup: Setup; sel: Sel; onSel: (s: Sel) => void; onTrace: () => void; extra?: FilesExtra }) {
  const { p, s } = useSuite()
  const [diff, setDiff] = useState<DiffView | null>(() => api.peek.diff(p, s, exp, rkey) ?? null)
  const [pick, setPick] = useState(false)
  useEffect(() => {
    setDiff(api.peek.diff(p, s, exp, rkey) ?? null)
    api.diff(p, s, exp, rkey).then(setDiff, () => setDiff({ files: [], text: '' }))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [p, s, exp, rkey.run_id, rkey.variant_hash, rkey.case_hash, rkey.rep])
  const stats: DiffStat = useMemo(() => new Map((diff?.files ?? []).map((f) => [f.path, { ...parseDiff(f.diff), note: f.note }])), [diff])
  const totals = useMemo(() => [...stats.values()].reduce((x, v) => ({ adds: x.adds + v.adds, dels: x.dels + v.dels }), { adds: 0, dels: 0 }), [stats])
  const missing = missingArtifacts(atts, setup)
  const choose = (x: Sel) => {
    setPick(false)
    onSel(x)
  }
  const kind = sel === 'changes' ? 'changes' : sel.slice(0, sel.indexOf('/'))
  const path = sel === 'changes' ? '' : sel.slice(sel.indexOf('/') + 1)
  const entry = (atts[kind] ?? []).find((f) => f.path === path)
  let viewer: ReactNode = extra?.view(sel) ?? null
  if (viewer) viewer = <>{viewer}</>
  else if (!diff) viewer = <div className="fnote muted">Loading…</div>
  else if (sel === 'changes' || !entry) viewer = <Changes exp={exp} rkey={rkey} diff={diff} atts={atts} setup={setup} missing={missing} />
  else if (kind === 'work' && diff.files.some((f) => f.path === path)) viewer = <Changes key={path} exp={exp} rkey={rkey} diff={diff} atts={atts} setup={setup} missing={missing} only={path} />
  else viewer = <FileCard key={sel} exp={exp} rkey={rkey} kind={kind} entry={entry} setup={setup} atts={atts} onTrace={onTrace} />
  const tree = <Tree atts={atts} stats={stats} missing={missing} sel={sel} onSel={choose} onTrace={onTrace} totals={totals} extra={extra} />
  return (
    <div className="files">
      <div className="files-tree">{tree}</div>
      <div className="files-pick">
        <button className={'fpick' + (pick ? ' open' : '')} onClick={() => setPick(!pick)}>
          <span className="ft-ht">{selLabel(sel)}</span>
          {sel === 'changes' && (
            <>
              <span className="good mono">+{totals.adds}</span>
              <span className="mono muted">−{totals.dels}</span>
            </>
          )}
          <span className="fc-sp" />
          {missing.length > 0 && <span className="bad">{missing.length} missing</span>}
          <svg width="12" height="12" viewBox="0 0 12 12" style={{ transform: pick ? 'rotate(180deg)' : undefined }}>
            <path d="M3 4.5l3 3 3-3" fill="none" stroke="#5E6269" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        </button>
        {pick && <div className="fpick-list">{tree}</div>}
      </div>
      <div className="files-view">{viewer}</div>
    </div>
  )
}
