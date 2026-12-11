import { useEffect, useMemo, useState, type ReactNode } from 'react'
import YAML from 'yaml'
import { api, type CheckResult, type ResultView, type RunResult, type Transcript } from './api'
import { heatScale, passHeat } from './heat'
import { bytes, FilesPane, filesCount, type Setup } from './Files'
import { Fold, TraceView, callSummary } from './Trace'
import { RefAlert, RefRow, refExtra, useRepReference } from './Reference'
import { useRunView } from './Runs'
import { RuntimeTag } from './ArmMetrics'
import { cellKey, dur, errNote, graded, grades, money, outcome, retriesOf, type Cell } from './stats'
import { render } from './testsetup'
import { realSrc } from './SetupTabs'
import { Compare, useVars } from './Vars'
import { go, Header, link, Loading, TestLink, useSuite } from './ui'

function checksOf(r: RunResult): CheckResult[] | null {
  const gs = grades(r)
  const cs = gs.flatMap((g) => g.checks ?? [])
  return cs.length ? cs : null
}

function failedChecks(r: RunResult) {
  return (checksOf(r) ?? []).filter((c) => !c.pass).map((c) => c.name)
}

function Every({ order, cells, all, descs, variant, onPick }: { order: string[]; cells: (Cell | undefined)[]; all: Cell[]; descs: Record<string, string>; variant: string; onPick: (v: string) => void }) {
  const done = all.filter((c) => c.done)
  const ms = heatScale(done.map((c) => c.ms / c.done))
  const cost = heatScale(done.map((c) => c.cost))
  const textW = Math.max(0, ...cells.map((c) => (c && c.done ? Math.max(dur(c.ms / c.done).length, money(c.cost).length) * 7.8 : 0)))
  const minW = Math.ceil(Math.max(52, 9 + Math.max(...order.map((n) => n.length)) * 8, 18 + textW))
  const cols = `minmax(96px, 140px) minmax(0, 1fr) repeat(${order.length}, minmax(${minW}px, ${Math.max(minW, 112)}px))`
  return (
    <div className="card runs">
      <div className="card-t">
        <h2>All variants</h2>
      </div>
      <div className="mx-scroll">
        <div className="mx every" style={{ gridTemplateColumns: cols }}>
          <div className="mx-h mx-l">Variant</div>
          {order.map((n) => (
            <div key={n} className={'mx-h' + (n === variant ? ' sel' : '')} title={descs[n] || undefined}>
              {n}
            </div>
          ))}
          <div className="ev-l">Passed</div>
          {cells.map((c, i) => (
            <button
              key={order[i]}
              className={'mx-c' + (order[i] === variant ? ' sel' : '')}
              style={c ? (passHeat(c.pass, graded(c)) ?? undefined) : undefined}
              onClick={() => onPick(order[i])}
            >
              {c && c.done ? (graded(c) ? `${c.pass}/${graded(c)}` + (c.err ? ` +${c.err}e` : '') : 'error') : '–'}
            </button>
          ))}
          <div className="ev-l">Mean time</div>
          {cells.map((c, i) => (
            <div key={order[i]} className={'ev-v' + (c && c.done && ms ? ' h' : '')} style={c && c.done ? ms?.style(c.ms / c.done) : undefined}>
              {c && c.done ? dur(c.ms / c.done) : '–'}
            </div>
          ))}
          <div className="ev-l">Cost</div>
          {cells.map((c, i) => (
            <div key={order[i]} className={'ev-v' + (c && c.done && cost ? ' h' : '')} style={c && c.done ? cost?.style(c.cost) : undefined}>
              {c && c.done ? money(c.cost) : '–'}
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}

function Checks({ cell, reps, grader }: { cell: Cell; reps: number; grader: string }) {
  const [open, setOpen] = useState(false)
  const byRep = new Map(cell.reps.map((r) => [r.rep, r]))
  const names: string[] = []
  for (const r of [...cell.reps].sort((a, b) => a.rep - b.rep)) for (const c of checksOf(r) ?? []) if (!names.includes(c.name)) names.push(c.name)
  const named = names.length > 0
  const rows = (named ? names : ['grader']).map((n) => {
    const marks = Array.from({ length: reps }, (_, i) => {
      const r = byRep.get(i)
      if (!r) return 'q'
      const o = outcome(r)
      if (o === 'error') return 'e'
      if (!named) return o === 'pass' ? 'p' : 'f'
      const c = (checksOf(r) ?? []).find((x) => x.name === n)
      return c ? (c.pass ? 'p' : 'f') : 'n'
    })
    const ran = marks.filter((m) => m === 'p' || m === 'f').length
    const pass = marks.filter((m) => m === 'p').length
    const score = !named && cell.reps.length ? cell.reps.reduce((x, r) => x + (r.score ?? 0), 0) / cell.reps.length : null
    return { n, marks, ran, pass, score }
  })
  const failing = rows.filter((r) => r.pass < r.ran).sort((a, b) => a.pass / a.ran - b.pass / b.ran)
  const clean = rows.filter((r) => r.ran > 0 && r.pass === r.ran)
  const shown = open ? [...failing, ...clean] : failing
  return (
    <div className="rep-sec">
      <div className="card-t">
        <h2>Checks across reps</h2>
        <span>{grader} · failing checks first</span>
      </div>
      {(shown.length > 0 || !clean.length) && <div className="tbl">
        <div className="tr th">
          <span className="w-ck">Check</span>
          <span className="w-ckp">Passed</span>
          <span className="w-by">By rep</span>
        </div>
        {shown.map((r) => (
          <div key={r.n} className="tr ck">
            <span className="w-ck mono">{r.n}</span>
            <span className="w-ckp">
              <span className="ckp" style={passHeat(r.pass, r.ran) ?? undefined}>
                {r.pass}/{r.ran}
              </span>
              {r.score !== null && <span className="muted mono"> mean {r.score.toFixed(2)}</span>}
            </span>
            <span className="w-by">
              {r.marks.map((m, i) => (
                <i key={i} className={'bym ' + m} title={`rep ${i + 1}: ${m === 'p' ? 'pass' : m === 'f' ? 'fail' : m === 'e' ? 'error' : m === 'n' ? 'not run' : 'pending'}`} />
              ))}
            </span>
          </div>
        ))}
        {!shown.length && <div className="empty">{cell.err && cell.err === cell.done ? 'No graded reps' : 'No finished reps yet.'}</div>}
      </div>}
      {clean.length > 0 && failing.length > 0 && (
        <button className="fold" onClick={() => setOpen(!open)}>
          <svg width="12" height="12" viewBox="0 0 12 12" style={{ transform: open ? 'rotate(90deg)' : undefined }}>
            <path d="M4.5 3L7.5 6L4.5 9" fill="none" stroke="currentColor" strokeWidth="1.5" />
          </svg>
          <span className="fold-t">
            {clean.length} check{clean.length === 1 ? '' : 's'} passed on every rep
          </span>
          <span className="fold-s">{clean.map((r) => r.n).join(' · ')}</span>
        </button>
      )}
      {clean.length > 0 && !failing.length && (
        <div className="muted fold-s">All {clean.length} checks passed on every rep: {clean.map((r) => r.n).join(' · ')}</div>
      )}
    </div>
  )
}

type Tab = 'grade' | 'output' | 'files' | 'trace' | 'input' | 'raw'

function repTitle(i: number, r: RunResult | undefined, pending: string) {
  if (!r) return `rep ${i + 1}: ${pending}`
  const fc = failedChecks(r)
  const n = retriesOf(r).length
  return [`rep ${i + 1}: ${outcome(r) === 'error' ? errNote(r) : outcome(r)}`, n ? `try ${n + 1} of ${n + 1}` : '', fc.length ? `failed ${fc.join(', ')}` : '', dur(r.latency_ms), money(r.cost_usd), `${r.turns} turn${r.turns === 1 ? '' : 's'}`, callSummary(r.tool_call_count ?? 0, r.mcp_call_count ?? 0)].filter(Boolean).join(' · ')
}

function RepSwitch({ reps, cell, sel, onSel }: { reps: number; cell: Cell; sel: number; onSel: (n: number) => void }) {
  const by = new Map(cell.reps.map((r) => [r.rep, r]))
  let run = cell.running
  return (
    <div className="repsw" role="tablist" aria-label="Reps">
      {Array.from({ length: reps }, (_, i) => {
        const r = by.get(i)
        const v = r ? outcome(r) : 'q'
        const pending = r ? '' : run-- > 0 ? 'running' : 'queued'
        return (
          <button key={i} role="tab" aria-selected={!!r && i === sel} className={'rs ' + (v === 'error' ? 'err' : v) + (r && i === sel ? ' on' : '') + (pending === 'running' ? ' run' : '')} disabled={!r} onClick={() => onSel(i)} title={repTitle(i, r, pending)}>
            {i + 1}
          </button>
        )
      })}
    </div>
  )
}

function Detail({ text }: { text: string }) {
  const items = text
    .split('\n')
    .map((x) => x.trim())
    .filter(Boolean)
  if (items.length < 2) return <div className="mono fbox-d">{text}</div>
  return (
    <div className="fd">
      <ul className="mono">
        {items.map((m, j) => (
          <li key={j}>{m}</li>
        ))}
      </ul>
    </div>
  )
}

function Rerun({ exp, variant, test, caseId, reps, disabled }: { exp: string; variant: string; test: string; caseId: string; reps: number; disabled: boolean }) {
  const { p, s, reload } = useSuite()
  const [busy, setBusy] = useState('')
  const go2 = async () => {
    if (!confirm(`Re-run ${caseId} × ${variant}: ${reps} fresh rep${reps === 1 ? '' : 's'} in a new run?`)) return
    setBusy('Starting…')
    try {
      const r = await api.rerun(p, s, exp, variant, `${test}/${caseId}`)
      await reload()
      if (r.run_id) go(link('p', p, 's', s, 'runs', exp, r.run_id, variant, test, caseId))
    } catch (e) {
      alert(`Re-run failed: ${e instanceof Error ? e.message : String(e)}`)
    }
    setBusy('')
  }
  return (
    <button className="btn primary" disabled={disabled || !!busy} onClick={go2}>
      {busy || 'Re-run cell'}
    </button>
  )
}

function Out({ text }: { text: string }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="out">
      <Fold text={text} n={40} open={open} onToggle={() => setOpen(!open)} />
    </div>
  )
}

function RepPane({ exp, r, input, tab, onTab, setup, fileSel, onFile, switcher, across, grader, expected }: { exp: string; r: RunResult; input: string; tab: Tab; onTab: (t: Tab) => void; setup: Setup; fileSel: string; onFile: (f: string) => void; switcher: ReactNode; across: ReactNode; grader?: string; expected?: string }) {
  const { p, s } = useSuite()
  const key = r.src ?? { run_id: r.run_id, variant_hash: r.variant_hash, case_hash: r.case_hash, rep: r.rep }
  const [full, setFull] = useState<ResultView | null>(() => api.peek.result(p, s, exp, key) ?? null)
  const [trace, setTrace] = useState<Transcript | null>(() => api.peek.transcript(p, s, exp, key) ?? null)
  useEffect(() => {
    setFull(api.peek.result(p, s, exp, key) ?? null)
    setTrace(api.peek.transcript(p, s, exp, key) ?? null)
    api.result(p, s, exp, key).then(setFull, () => setFull({ result: r as ResultView['result'], arm: r.arm, description: '', attachments: null, stored: false }))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [p, s, exp, r.run_id, r.variant_hash, r.case_hash, r.rep])
  useEffect(() => {
    if (tab === 'trace' && !trace) api.transcript(p, s, exp, key).then(setTrace, () => setTrace({ source: '', turns: 0, events: [] }))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tab, trace])
  const ref = useRepReference(exp, key)
  const gs = grades(r)
  const checks = checksOf(r)
  const failedC = (checks ?? []).filter((c) => !c.pass)
  const passedC = (checks ?? []).filter((c) => c.pass)
  const metrics = Object.assign({}, ...gs.map((g) => g.metrics ?? {}))
  const v = outcome(r)
  return (
    <div className="card runs rep">
      <div className="rep-h">
        <div className="rep-ht">
          <h2>
            Rep {r.rep + 1} <span className={v === 'error' ? 'err' : v}>{v === 'error' ? errNote(r) : v}</span>
          </h2>
          <RuntimeTag rt={r.runtime} />
          {switcher}
        </div>
        <span className="mono muted">
          {dur(r.latency_ms)} · {money(r.cost_usd)} · {r.turns} turn{r.turns === 1 ? '' : 's'}{callSummary(r.tool_call_count ?? 0, r.mcp_call_count ?? 0) && ` · ${callSummary(r.tool_call_count ?? 0, r.mcp_call_count ?? 0)}`}
          {!!r.peak_rss_mb && ` · ${Math.round(r.peak_rss_mb)} MB peak`}
          {!!r.concurrency && ` · concurrency ${r.concurrency}`}
          {retriesOf(r).length > 0 && ` · try ${retriesOf(r).length + 1}`}
        </span>
      </div>
      {retriesOf(r).length > 0 && (
        <div className="rep-tries">
          <span className="b">Earlier tries</span>
          {retriesOf(r).map((t, i) => (
            <div key={i} className="mono">
              {i + 1}. {t.status === 'refused' ? 'refused' : 'error'} · {dur(t.latency_ms)} · {money(t.cost_usd)} · <span className="muted">{t.error}</span>
            </div>
          ))}
        </div>
      )}
      <div className="seg rep-tabs">
        {(['grade', 'input', 'output', 'files', 'trace', 'raw'] as const).map((t) => (
          <button key={t} className={t === tab ? 'on' : ''} onClick={() => onTab(t)}>
            {t[0].toUpperCase() + t.slice(1)}
            {t === 'files' && full && <span className="n">{filesCount(full.attachments)}</span>}
          </button>
        ))}
      </div>
      {tab === 'files' &&
        (full ? (
          full.attachments ? (
            <FilesPane exp={exp} rkey={key} atts={full.attachments} setup={setup} sel={fileSel} onSel={onFile} onTrace={() => onTab('trace')} extra={refExtra(ref, setup.file)} />
          ) : (
            <div className="muted">No files stored for this rep.</div>
          )
        ) : (
          <div className="muted">Loading…</div>
        ))}
      {tab === 'grade' && (
        <div className="grade">
          {grader && r.grader_hash && r.grader_hash !== grader && (
            <div className="gstale">
              <b>Older grader</b> <span className="mono">grader {r.grader_hash.slice(0, 8)}, now {grader.slice(0, 8)}</span>
            </div>
          )}
          <RefAlert data={ref} />
          {checks ? (
            <div className="muted">
              {passedC.length} of {checks.length} checks passed
            </div>
          ) : (
            <div className="muted">{gs.length ? `${gs[0].type} · score ${(gs[0].score ?? 0).toFixed(2)}` : r.error ? (r.error.startsWith('grading') ? 'grader error' : 'not graded · the rep errored') : 'no grade recorded'}</div>
          )}
          {failedC.map((c) => (
            <div key={c.name} className="fbox">
              <div className="mono b">
                <span className="x">×</span> {c.name}
              </div>
              {c.detail && <Detail text={c.detail} />}
            </div>
          ))}
          {!checks && !r.pass && (gs[0]?.detail || r.error) && (
            <div className="fbox">
              <Detail text={gs[0]?.detail || r.error} />
            </div>
          )}
          {passedC.length > 0 && (
            <div className="plist">
              {passedC.map((c) => (
                <div key={c.name} className="mono">
                  <span className="ok">✓</span> {c.name}
                </div>
              ))}
            </div>
          )}
          {Object.keys(metrics).length > 0 && (
            <div className="plist">
              {Object.entries(metrics).map(([k, x]) => (
                <div key={k} className="mono muted">
                  {k}: {String(x)}
                </div>
              ))}
            </div>
          )}
          {(full?.attachments?.check?.length ?? 0) > 0 && (
            <div className="gcap">
              <span className="muted">Captured</span>
              {full!.attachments!.check!.map((f) => (
                <button key={f.path} className="gcap-f mono" onClick={() => onFile('check/' + f.path)}>
                  {f.path} <span className="muted">{bytes(f.size)}</span>
                </button>
              ))}
            </div>
          )}
          <RefRow data={ref} onFile={onFile} />
          {full?.result.job_dir && <div className="jobdir mono">{full.result.job_dir}</div>}
          {across}
        </div>
      )}
      {tab === 'output' && (full ? expected != null ? <Compare expected={expected} output={full.result.output || '(no output)'} /> : <Out text={full.result.output || '(no output)'} /> : <div className="muted">Loading…</div>)}
      {tab === 'trace' && (trace ? <TraceView t={trace} onFile={onFile} /> : <div className="muted">Loading…</div>)}
      {tab === 'input' && <Out text={input} />}
      {tab === 'raw' && (full ? <Out text={JSON.stringify({ ...full.result, output: undefined, transcript: undefined, calls: undefined, answer: undefined, grades: grades(r) }, null, 2)} /> : <div className="muted">Loading…</div>)}
    </div>
  )
}

export default function CellPage({ exp, id, variant, test, caseId, query }: { exp: string; id: number; variant: string; test: string; caseId: string; query: URLSearchParams }) {
  const { p, s, yaml, runs, model } = useSuite()
  const summary = runs.find((r) => r.exp === exp && r.id === id)
  const { view, detail, err } = useRunView(exp, id, summary?.status)
  const key = `${test}/${caseId}`
  const expReps = useMemo(() => Number((YAML.parse(model.experiments.find((e) => e.slug === exp)?.file.text ?? '') ?? {}).repeats ?? 0) || 0, [model, exp])
  const running = !!view && (view.live || view.run.status === 'running')
  const nreps = view ? (running ? Math.max(view.reps, expReps) : view.reps) : 0
  const cell = view?.cells.get(cellKey(variant, key)) ?? (running ? { variant, key, total: nreps, done: 0, pass: 0, err: 0, retries: 0, running: view.running.filter((x) => x.arm === variant && `${x.test}/${x.case_id}` === key).length, ms: 0, cost: 0, reps: [] } : undefined)
  const caseItem = model.cases.find((c) => c.test === test && c.id === caseId)
  const src = useMemo(() => realSrc(p, s), [p, s])
  const expVar = useMemo((): [string, string][] => {
    const v = ((caseItem?.value.vars ?? {}) as Record<string, unknown>).expected
    return v == null ? [] : [['expected', typeof v === 'string' ? v : JSON.stringify(v)]]
  }, [caseItem])
  const expected = useVars(src, expVar)[0]?.value
  const grader = useMemo(() => {
    const f = yaml.tests.find((t) => t.slug === test)
    const js = f ? YAML.parse(f.text) : null
    const a = (caseItem?.value.assert as { type: string; value?: unknown }[] | undefined) ?? js?.assert ?? []
    return a.map((x: { type: string; value?: unknown }) => [x.type, typeof x.value === 'string' ? x.value.replace(/^file:\/\//, '') : ''].filter(Boolean).join(' · ')).join(', ') || 'grader'
  }, [yaml, test, caseItem])
  const setup = useMemo((): Setup => {
    const f = yaml.tests.find((t) => t.slug === test)
    const js = (f ? YAML.parse(f.text) : null) ?? {}
    const tw = js.workdir ?? {}
    const cw = (caseItem?.value.workdir as typeof tw | undefined) ?? {}
    const asserts = [...(js.assert ?? []), ...((caseItem?.value.assert as unknown[]) ?? [])] as { capture?: string[] }[]
    const vars = { id: caseId, description: caseItem?.description ?? '', ...Object.fromEntries(Object.entries((caseItem?.value.vars ?? {}) as Record<string, unknown>).map(([k, v]) => [k, String(v)])) }
    const r = (x: unknown) => render(String(x ?? ''), vars)
    return {
      file: f?.path.split('/').pop() ?? 'tests.yaml',
      starter: [...(tw.starter ?? []), ...(cw.starter ?? [])].map((m: string | { from: string; to?: string }) => (typeof m === 'string' ? { from: r(m), to: r(m.split('/').pop()) } : { from: r(m.from), to: r(m.to || m.from.split('/').pop()) })),
      artifacts: ((cw.artifacts ?? tw.artifacts ?? []) as string[]).map(r),
      capture: asserts.flatMap((a) => a.capture ?? []).map(r),
      fileKB: Number((cw.limits ?? tw.limits)?.file_kb) || 1024,
    }
  }, [yaml, test, caseId, caseItem])
  if (err) return <div className="page"><div className="error">{err}</div></div>
  if (!view) return <Loading />
  if (!cell) return <div className="page"><div className="error">No results for {caseId} × {variant} in run #{id}.</div></div>
  const qs = (extra: Record<string, string | number>) => {
    const u = new URLSearchParams()
    if (query.get('stress')) u.set('stress', query.get('stress')!)
    for (const [k, v] of Object.entries(extra)) u.set(k, String(v))
    const t = u.toString()
    return t ? `?${t}` : ''
  }
  const base = (v: string) => link('p', p, 's', s, 'runs', exp, id, v, test, caseId)
  const sorted = [...cell.reps].sort((a, b) => a.rep - b.rep)
  const qrep = query.get('rep')
  const sel = qrep ? Number(qrep) - 1 : (sorted.find((r) => !r.pass) ?? sorted[0])?.rep ?? 0
  const selRep = sorted.find((r) => r.rep === sel)
  const tab = ((query.get('tab') as Tab | null) ?? 'grade') as Tab
  const fileSel = query.get('file') ?? 'changes'
  const desc = view.cases.find((c) => c.key === key)?.description || caseItem?.description || caseId
  const order = view.order
  return (
    <div className="page">
      <Header
        title={<><TestLink k={key}>{desc}</TestLink> × {variant}</>}
        doc={`${desc} × ${variant} · Run #${id}`}
        badge={query.get('stress') ? <span className="fake-tag">Fake data · layout test</span> : undefined}
        sub={
          <span className="sans">
            <a className="runlink" href={link('p', p, 's', s, 'runs', exp, id) + qs({})}>
              Run #{id}{view.run.label ? ` · ${view.run.label}` : ''}
            </a>{' '}
            · {caseId} · {nreps} rep{nreps === 1 ? '' : 's'} · {cell.pass}/{graded(cell)} passed{cell.err ? ` · ${cell.err} errored` : ''}{cell.done ? ` · mean ${dur(cell.ms / cell.done)} · ${money(cell.cost)}` : ''}
          </span>
        }
        actions={
          <>
            {caseItem && (
              <a className="btn" href={link('p', p, 's', s, 'tests', test, caseId)}>
                Open test
              </a>
            )}
            <Rerun exp={exp} variant={variant} test={test} caseId={caseId} reps={expReps || view.reps} disabled={!!query.get('stress') || running || !caseItem} />
          </>
        }
      />
      <Every order={order} cells={order.map((n) => view.cells.get(cellKey(n, key)))} all={[...view.cells.values()]} descs={Object.fromEntries((view.run.arms ?? []).map((a) => [a.name, a.description ?? '']))} variant={variant} onPick={(v) => go(base(v) + qs({ ...(tab !== 'grade' ? { tab } : {}) }))} />
      {(() => {
        const pick = (n: number) => go(base(variant) + qs({ rep: n + 1, ...(tab !== 'grade' ? { tab } : {}), ...(tab === 'files' && fileSel !== 'changes' ? { file: fileSel } : {}) }))
        const pane = selRep ? (
          <RepPane
            key={selRep.variant_hash + '/' + selRep.rep}
            exp={exp}
            r={selRep}
            input={caseItem?.block.text ?? ''}
            tab={tab}
            onTab={(t) => go(base(variant) + qs({ rep: sel + 1, ...(t !== 'grade' ? { tab: t } : {}) }))}
            setup={setup}
            fileSel={fileSel}
            onFile={(f) => go(base(variant) + qs({ rep: sel + 1, tab: 'files', ...(f !== 'changes' ? { file: f } : {}) }))}
            switcher={<RepSwitch reps={nreps} cell={cell} sel={sel} onSel={pick} />}
            grader={detail?.graders?.[key]}
            expected={expected}
            across={
              <>
                <Checks cell={cell} reps={nreps} grader={grader} />
              </>
            }
          />
        ) : (
          <div className="card runs">
            <div className="rep-ht">
              <h2 className="muted">No finished rep yet</h2>
              <RepSwitch reps={nreps} cell={cell} sel={sel} onSel={pick} />
            </div>
            <div className="muted">
              {cell.running} running · {nreps - cell.reps.length - cell.running} queued
            </div>
          </div>
        )
        return pane
      })()}
    </div>
  )
}
