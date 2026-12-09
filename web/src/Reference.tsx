import { useEffect, useMemo, useState, useSyncExternalStore } from 'react'
import { api, type RefDiff, type RefFile, type RefStatus, type ResultKey } from './api'
import { bytes, DiffBody, Ext, Lines, parseDiff, PathName, type FilesExtra, type Sel } from './Files'
import { link, useSuite } from './ui'

type Verdict = 'pass' | 'fail' | 'none' | 'error'

function refVerdict(st: RefStatus | null | undefined): Verdict {
  if (!st) return 'none'
  if (st.error) return 'error'
  if (!st.check) return 'none'
  return st.check.pass ? 'pass' : 'fail'
}

function failedChecks(st: RefStatus) {
  const c = st.check
  if (!c) return ''
  const names = c.grades.flatMap((g) => (g.checks ?? []).filter((x) => !x.pass).map((x) => x.name))
  if (names.length) return names.join(', ')
  if (c.error) return c.error.length > 120 ? c.error.slice(0, 120) + '…' : c.error
  return c.grades.find((g) => !g.pass)?.detail ?? ''
}

function ago(at: string) {
  const s = Math.max(0, (Date.now() - Date.parse(at)) / 1000)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)}m ago`
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`
  return `${Math.floor(s / 86400)}d ago`
}

const STALE = 'The reference, starter files or grader changed after this check'

export function RefVerdict({ st, short }: { st: RefStatus | null | undefined; short?: boolean }) {
  const v = refVerdict(st)
  const why = st && v === 'fail' ? failedChecks(st) : ''
  const text = v === 'pass' ? 'passes the grader' : v === 'fail' ? 'fails the grader' : v === 'error' ? 'reference files missing' : 'not checked'
  return (
    <span className={'rv rv-' + v} title={st?.error || (st?.stale ? STALE : undefined)}>
      <i />
      <span>
        {short ? (v === 'pass' ? 'reference passes' : v === 'fail' ? 'reference fails' : v === 'error' ? 'reference missing' : 'reference not checked') : text}
        {why && <span className="mono">{short ? ' · ' : ': '}{why}</span>}
        {st?.stale && v !== 'none' && <span className="muted"> · out of date</span>}
      </span>
    </span>
  )
}

type Store = { data: Map<string, RefStatus[]>; busy: Set<string>; subs: Set<() => void>; ver: number }
const store: Store = { data: new Map(), busy: new Set(), subs: new Set(), ver: 0 }
const loading = new Set<string>()

function bump() {
  store.ver++
  store.subs.forEach((f) => f())
}

function load(p: string, s: string) {
  const key = p + '/' + s
  if (loading.has(key)) return
  loading.add(key)
  api.references(p, s).then(
    (x) => {
      store.data.set(key, x ?? [])
      loading.delete(key)
      bump()
    },
    () => {
      store.data.set(key, [])
      loading.delete(key)
      bump()
    },
  )
}

export function useRefs() {
  const { p, s } = useSuite()
  const key = p + '/' + s
  useSyncExternalStore(
    (f) => {
      store.subs.add(f)
      return () => store.subs.delete(f)
    },
    () => store.ver,
  )
  useEffect(() => {
    if (!store.data.has(key)) load(p, s)
  }, [key, p, s])
  const list = store.data.get(key) ?? null
  const byKey = useMemo(() => new Map((list ?? []).map((x) => [x.test + '/' + x.case_id, x])), [list])
  const check = async (cases: string[] = []) => {
    const b = cases.length ? cases.map((c) => key + ':' + c) : [key]
    b.forEach((x) => store.busy.add(x))
    bump()
    try {
      store.data.set(key, (await api.checkReferences(p, s, cases)) ?? [])
    } catch (e) {
      alert(`Reference check failed: ${e instanceof Error ? e.message : String(e)}`)
    }
    b.forEach((x) => store.busy.delete(x))
    bump()
  }
  const busy = (c?: string) => store.busy.has(key) || (!!c && store.busy.has(key + ':' + c))
  return { list, byKey, check, busy }
}

export function RefBadge({ test, id }: { test: string; id: string }) {
  const { byKey } = useRefs()
  const st = byKey.get(test + '/' + id)
  if (!st) return null
  return (
    <div className="refb">
      <RefVerdict st={st} short />
    </div>
  )
}

export function RefSummary({ test }: { test: string }) {
  const { list, check, busy } = useRefs()
  const mine = (list ?? []).filter((x) => x.test === test)
  if (!mine.length) return null
  const fail = mine.filter((x) => refVerdict(x) === 'fail' || refVerdict(x) === 'error').length
  const none = mine.filter((x) => refVerdict(x) === 'none').length
  const stale = mine.filter((x) => x.stale && refVerdict(x) !== 'none').length
  const last = mine.map((x) => x.check?.at ?? '').sort().pop()
  return (
    <div className="refsum">
      <div className={'refsum-t' + (fail ? ' bad' : '')}>
        {fail ? `${fail} of ${mine.length} references fail` : none === mine.length ? `${mine.length} references, not checked` : `${mine.length - none} of ${mine.length} references pass`}
      </div>
      {(last || stale > 0) && (
        <div className="muted">
          {last ? `checked ${ago(last)}` : ''}
          {stale > 0 ? `${last ? ' · ' : ''}${stale} out of date` : ''}
        </div>
      )}
      <button className="btn sm" disabled={busy()} onClick={() => check()}>
        {busy() ? 'Checking…' : 'Check references'}
      </button>
    </div>
  )
}

function Checks({ st }: { st: RefStatus }) {
  const c = st.check
  if (!c) return null
  const checks = c.grades.flatMap((g) => g.checks ?? [])
  const failed = checks.filter((x) => !x.pass)
  const passed = checks.filter((x) => x.pass)
  return (
    <>
      {c.error && (
        <div className="fbox">
          <div className="mono fbox-d">{c.error}</div>
        </div>
      )}
      {failed.map((x) => (
        <div key={x.name} className="fbox">
          <div className="mono b">
            <span className="x">×</span> {x.name}
          </div>
          {x.detail && <div className="mono fbox-d">{x.detail}</div>}
        </div>
      ))}
      {!checks.length && !c.pass && c.grades.find((g) => !g.pass)?.detail && (
        <div className="fbox">
          <div className="mono fbox-d">{c.grades.find((g) => !g.pass)?.detail}</div>
        </div>
      )}
      {passed.length > 0 && (
        <div className="plist">
          {passed.map((x) => (
            <div key={x.name} className="mono">
              <span className="ok">✓</span> {x.name}
            </div>
          ))}
        </div>
      )}
    </>
  )
}

function FileText({ f }: { f: RefFile }) {
  const [wrap, setWrap] = useState(false)
  return (
    <div className="fcard">
      <div className="fc-h">
        <span className="fc-k">REFERENCE</span>
        <PathName path={f.path} />
        <span className="muted mono fc-meta">
          {bytes(f.size)}
          {f.lines ? ` · ${f.lines.toLocaleString()} lines` : ''}
        </span>
        <span className="fc-sp" />
        {!f.binary && (
          <button className={'btn sm' + (wrap ? ' on' : '')} onClick={() => setWrap(!wrap)}>
            Wrap
          </button>
        )}
      </div>
      <div className="fc-prov">{f.source} · workdir.reference</div>
      {f.binary ? <div className="fnote muted">binary file · sha256 {f.sha256}</div> : <Lines text={f.text} wrap={wrap} />}
    </div>
  )
}

export function ReferenceTab({ test, id }: { test: string; id: string }) {
  const { p, s } = useSuite()
  const { byKey, check, busy } = useRefs()
  const st = byKey.get(test + '/' + id)
  const [files, setFiles] = useState<RefFile[] | null>(null)
  const ver = st?.hash
  useEffect(() => {
    api.reference(p, s, test, id).then(
      (x) => setFiles(x.files),
      () => setFiles([]),
    )
  }, [p, s, test, id, ver])
  if (!st) return <div className="card empty">No reference</div>
  const c = st.check
  return (
    <div className="refpane">
      <div className="card refcard">
        <div className="card-h">
          <div className="card-t">
            <h2>Reference</h2>
            <RefVerdict st={st} />
          </div>
          <button className="btn sm" disabled={busy(test + '/' + id)} onClick={() => check([test + '/' + id])}>
            {busy(test + '/' + id) ? 'Checking…' : c ? 'Check again' : 'Check reference'}
          </button>
        </div>
        <div className="muted refmeta">
          {c ? `${[...new Set(c.grades.map((g) => g.type))].join(', ') || 'grader'} · checked ${ago(c.at)} · ${(c.check_ms / 1000).toFixed(1)}s` : 'Not checked yet'}
          {c?.skipped?.length ? ` · not run on references: ${c.skipped.join(', ')}` : ''}
          {st.stale && c ? ` · ${STALE.toLowerCase()}` : ''}
        </div>
        {st.error && (
          <div className="fbox">
            <div className="mono fbox-d">{st.error}</div>
          </div>
        )}
        <div className="grade">
          <Checks st={st} />
        </div>
      </div>
      {files === null ? <div className="muted">Loading…</div> : files.map((f) => <FileText key={f.path} f={f} />)}
    </div>
  )
}

export function useRepReference(exp: string, key: ResultKey) {
  const { p, s } = useSuite()
  const { byKey } = useRefs()
  const [v, setV] = useState<{ status: RefStatus | null; files: RefDiff[] } | null>(null)
  useEffect(() => {
    setV(null)
    api.repReference(p, s, exp, key).then(setV, () => setV({ status: null, files: [] }))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [p, s, exp, key.run_id, key.variant_hash, key.case_hash, key.rep])
  if (!v || !v.status) return v
  return { ...v, status: byKey.get(v.status.test + '/' + v.status.case_id) ?? v.status }
}

function stat(f: RefDiff) {
  return parseDiff(f.diff)
}

function Delta({ f }: { f: RefDiff }) {
  if (f.note) return <span className="muted">{f.note === 'binary file' ? 'binary' : 'not stored'}</span>
  if (f.same) return <span className="muted">same</span>
  const st = stat(f)
  return (
    <>
      {st.adds > 0 && <span className="good">+{st.adds}</span>}
      {st.dels > 0 && <span className="bad">−{st.dels}</span>}
    </>
  )
}

export function RefRow({ data, onFile }: { data: ReturnType<typeof useRepReference>; onFile: (f: string) => void }) {
  if (!data || !data.status) return null
  return (
    <div className="gcap gref">
      <span className="muted">Reference</span>
      <RefVerdict st={data.status} />
      {data.files.map((f) => (
        <button key={f.path} className="gcap-f mono" onClick={() => onFile('reference/' + f.path)}>
          {f.path}
          <span className="gref-d">
            <Delta f={f} />
          </span>
        </button>
      ))}
    </div>
  )
}

function workLabel(f: RefDiff) {
  if (f.work === 'missing') return 'not written'
  if (f.work === 'deleted') return 'deleted'
  if (f.work === 'unchanged') return 'unchanged'
  return ''
}

function RefCard({ f, file }: { f: RefDiff; file: string }) {
  const { p, s } = useSuite()
  const [mode, setMode] = useState<'diff' | 'file'>(f.same ? 'file' : 'diff')
  const d = stat(f)
  const plain = !f.note && !f.binary
  const lab = workLabel(f)
  return (
    <div className="fcard refc">
      <div className="fc-h">
        <span className="fc-k">REFERENCE</span>
        <PathName path={f.path} />
        {plain && !f.same && d.adds > 0 && <span className="good mono">+{d.adds}</span>}
        {plain && !f.same && d.dels > 0 && <span className="bad mono">−{d.dels}</span>}
        <span className="fc-sp" />
        <span className="muted mono fc-meta">{f.work_size || f.work === 'added' || f.work === 'modified' ? `${bytes(f.work_size)} → ${bytes(f.size)}` : bytes(f.size)}</span>
        {plain && (
          <span className="fseg">
            <button className={mode === 'diff' ? 'on' : ''} onClick={() => setMode('diff')}>
              Diff
            </button>
            <button className={mode === 'file' ? 'on' : ''} onClick={() => setMode('file')}>
              File
            </button>
          </span>
        )}
        <a className="fc-raw" href={api.srcRawURL(p, s, f.source)} target="_blank" rel="noreferrer">
          Raw <Ext />
        </a>
      </div>
      <div className="fc-prov">
        {mode === 'diff' && plain ? `vs this rep${lab ? ` (${lab})` : ''} · ` : ''}{f.source} · {file} workdir.reference
      </div>
      {f.note && <div className="fnote">{f.note}</div>}
      {plain && mode === 'diff' && (f.same ? <div className="fnote muted">Identical to this rep's {f.path}.</div> : <DiffBody fd={{ path: f.path, status: f.work === 'missing' || f.work === 'deleted' ? 'added' : 'modified', binary: false, diff: f.diff, lines: f.lines }} workText={f.text} onLoad={() => {}} />)}
      {plain && mode === 'file' && <Lines text={f.text} wrap={false} />}
    </div>
  )
}

export function refExtra(data: ReturnType<typeof useRepReference>, file: string): FilesExtra | undefined {
  if (!data || !data.status || !data.files.length) return undefined
  const st = data.status
  return {
    tree: (sel: Sel, onSel: (s: Sel) => void) => (
      <div className="ft-g">
        <div className="ft-h">
          <span className="ft-ht">REFERENCE</span>
          <span className={'ft-rv rv-' + refVerdict(st)} title={st.error || (st.stale ? STALE : undefined)}>
            {{ pass: 'passes', fail: 'fails', error: 'missing', none: 'not checked' }[refVerdict(st)]}
            {st.stale && refVerdict(st) !== 'none' ? ' · out of date' : ''}
          </span>
        </div>
        {data.files.map((f) => {
          const id = 'reference/' + f.path
          return (
            <button key={id} className={'ft-row' + (sel === id ? ' on' : '')} style={{ paddingLeft: 24 }} onClick={() => onSel(id)} title={f.path}>
              <span className="ft-n">
                <PathName path={f.path} max={26} />
              </span>
              <span className="ft-r">
                <Delta f={f} />
              </span>
            </button>
          )
        })}
      </div>
    ),
    view: (sel: Sel) => {
      if (!sel.startsWith('reference/')) return null
      const f = data.files.find((x) => 'reference/' + x.path === sel)
      return f ? <RefCard key={sel} f={f} file={file} /> : null
    },
  }
}

export function RefTabDot({ test, id }: { test: string; id: string }) {
  const { byKey } = useRefs()
  const st = byKey.get(test + '/' + id)
  return (
    <span className={'rv rv-' + refVerdict(st)} title={st?.stale ? STALE : undefined}>
      <i />
    </span>
  )
}

export function RefAlert({ data }: { data: ReturnType<typeof useRepReference> }) {
  const { p, s } = useSuite()
  const st = data?.status
  const v = refVerdict(st)
  if (!st || (v !== 'fail' && v !== 'error')) return null
  return (
    <div className="gstale gref-bad">
      <b>{v === 'error' ? 'The reference files are missing.' : 'The reference fails this grader.'}</b> <span className="mono">{v === 'error' ? st.error : failedChecks(st)}</span> ·{' '}
      <a href={link('p', p, 's', s, 'tests', st.test, st.case_id) + '?tab=reference'}>Open reference</a>
    </div>
  )
}
