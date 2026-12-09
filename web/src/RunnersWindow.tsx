import { type CSSProperties } from 'react'
import { dur, type RunningRep, type RunView } from './stats'
import { TestLink } from './ui'

const SHOW_WAITING = 10

function uniform(xs: number[]) {
  return xs.length > 0 && xs.every((x) => x === xs[0]) ? xs[0] : 0
}

function Meter({ value, max }: { value: number; max: number }) {
  return (
    <span className="rw-bar">
      <i style={{ width: `${Math.max(0, Math.min(100, (value / max) * 100))}%` }} />
    </span>
  )
}

function shortTime(ms: number) {
  const m = Math.round(ms / 60e3)
  return ms >= 60e3 ? (m >= 60 && m % 60 === 0 ? `${m / 60}h` : `${m}m`) : `${Math.round(ms / 1000)}s`
}

function Step({ r }: { r: RunningRep }) {
  const detail = r.tool || r.check
  return (
    <span className="rw-s">
      <span>{r.step === 'Tool call' ? <>Tool<span className="rw-long"> call</span></> : r.step}</span>
      {detail && <span className="mono">{detail}</span>}
    </span>
  )
}

export function RunnersToggle({ v, runners, open, onToggle }: { v: RunView; runners: number; open: boolean; onToggle: () => void }) {
  return (
    <button className="rw-tog" aria-expanded={open} onClick={onToggle}>
      {v.running.length} of {runners}
      <span className="rw-long"> runner{runners === 1 ? '' : 's'}</span> busy
      <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden>
        <path d={open ? 'M3.5 8.75L7 5.25L10.5 8.75' : 'M3.5 5.25L7 8.75L10.5 5.25'} fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    </button>
  )
}

export default function RunnersWindow({ v, runners, desc }: { v: RunView; runners: number; desc: (k: string) => string }) {
  const armModel = Object.fromEntries((v.run.arms ?? []).map((a) => [a.name, a.model]))
  const model = (r: RunningRep) => r.model || armModel[r.arm] || '—'
  const work = v.running
  const turnOf = uniform(work.map((r) => r.maxTurns ?? 0))
  const limOf = uniform(work.map((r) => r.limit ?? 0))
  const waitN = Math.max(v.waitingTotal, v.waiting.length)
  const shown = v.waiting.slice(0, SHOW_WAITING)
  const idleModels = v.models.filter((m) => (m.idle ?? 0) > 0 && !(m.waiting ?? 0)).map((m) => m.id)
  const one = v.models.length === 1 ? v.models[0].id : ''
  const summary = [`${work.length} working`, ...(v.idle !== null ? [`${waitN} waiting`, `${v.idle} idle`] : []), 'longest active first']
  const vch = Math.max(3, ...(v.run.arms ?? []).map((a) => a.name.length), ...work.map((r) => r.arm.length))
  const vars = { '--rw-v': `${Math.min(120, Math.max(76, vch * 8 + 4))}px`, '--rw-vs': `${Math.min(88, Math.max(38, vch * 8 + 2))}px` } as CSSProperties
  const key = (r: RunningRep) => `${r.arm}\u0000${r.test}/${r.case_id}\u0000${r.rep}`
  const cells = (r: RunningRep, n: string) => {
    const k = `${r.test}/${r.case_id}`
    return (
      <>
        <span className="rw-n mono">{n}</span>
        <span className="rw-m" title={model(r)}>
          {model(r)}
        </span>
        <span className="rw-v" title={r.arm}>
          {r.arm}
        </span>
        <TestLink k={k} className="rw-t mono" title={desc(k) || k}>
          {r.case_id}
        </TestLink>
        <span className="rw-r mono">
          {r.rep + 1}/{v.reps}
        </span>
      </>
    )
  }
  return (
    <div className="rw">
      <div className="rw-head">
        <div className="rw-ht">
          <h3>Runners</h3>
          <span>
            {summary.map((s, i) => (
              <span key={i}>
                {i > 0 && ' · '}
                {s}
              </span>
            ))}
          </span>
        </div>
        {v.models.length > 0 && (
          <div className="rw-slots">
            {v.models.map((m) => (
              <span key={m.id}>
                {m.id} <span className="rw-long">model </span>slots <b className="mono">
                  {m.busy}/{m.limit}
                </b>
              </span>
            ))}
          </div>
        )}
      </div>
      <div className={'rw-tbl' + (turnOf ? ' rw-uni' : '')} style={vars}>
        <div className="rw-row rw-th">
          <span className="rw-n">#</span>
          <span className="rw-m">Model</span>
          <span className="rw-v">Variant</span>
          <span className="rw-t">Test</span>
          <span className="rw-r">Rep</span>
          <span className="rw-s">Step</span>
          <span className="rw-k">Turn{turnOf ? ` · of ${turnOf}` : ''}</span>
          <span className="rw-a">Active{limOf ? ` · of ${shortTime(limOf)}` : ''}</span>
        </div>
        {work.map((r) => {
          const act = v.at - r.since
          return (
            <div key={key(r)} className="rw-row">
              {cells(r, r.seq ? String(r.seq) : '')}
              <Step r={r} />
              <span className="rw-k">
                {r.maxTurns && r.turn !== undefined ? (
                  <>
                    <Meter value={r.turn} max={r.maxTurns} />
                    <span className="mono">
                      {r.turn}
                      <span className="rw-of">/{r.maxTurns}</span>
                    </span>
                  </>
                ) : (
                  <span className="mono muted">—</span>
                )}
              </span>
              <span className="rw-a">
                {r.limit ? <Meter value={act} max={r.limit} /> : <span className="rw-bar none" />}
                <span className="mono">{dur(act)}</span>
              </span>
            </div>
          )
        })}
        {!work.length && <div className="rw-empty">{v.done < v.total ? 'No rep holds a slot right now.' : 'Nothing running.'}</div>}
        {waitN > 0 && (
          <>
            <div className="rw-group">
              <b>
                Waiting for a model slot · <span className="mono">{waitN}</span>
              </b>
              <span>
                next<span className="rw-long"> in line</span> first
              </span>
            </div>
            {shown.map((r) => (
              <div key={key(r)} className="rw-row rw-wait">
                {cells(r, '–')}
                <span className="rw-s">
                  <span>{r.place ? 'Queue place' : r.step}</span>
                  {r.place && <span className="mono">{r.place}</span>}
                </span>
                <span className="rw-k mono">—</span>
                <span className="rw-a mono">—</span>
              </div>
            ))}
          </>
        )}
        {v.idle !== null && (
          <div className="rw-group rw-idle">
            <b>
              Idle · <span className="mono">{v.idle}</span>
            </b>
            <span>
              {v.idle === 0 ? (
                <>
                  all {runners}
                  {one && <span className="rw-long"> {one}</span>} slot{runners === 1 ? '' : 's'} in use
                </>
              ) : !waitN ? (
                'no reps left to start'
              ) : idleModels.length ? (
                `no reps left for ${idleModels.join(', ')}`
              ) : (
                ''
              )}
            </span>
          </div>
        )}
      </div>
    </div>
  )
}
