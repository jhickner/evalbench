import { useState } from 'react'
import { dur, money, pct, type RunView, type VStat } from './stats'

type Kind = 'pass' | 'ms' | 'cost'
type Delta = { text: string; tone: 'g' | 'r' | 'n' }

const KINDS: [Kind, string][] = [
  ['pass', 'Pass'],
  ['ms', 'Time / rep'],
  ['cost', 'Cost / rep'],
]

const val = (v: VStat, k: Kind) => (k === 'pass' ? v.pass_rate : k === 'ms' ? v.ms_rep : v.cost_rep)

const show = (v: VStat, k: Kind) => (k === 'pass' ? pct(v.pass_rate) : k === 'ms' ? dur(v.ms_rep) : money(v.cost_rep))

function delta(a: VStat, b: VStat, k: Kind): Delta {
  const x = val(a, k)
  const y = val(b, k)
  if (k === 'pass') {
    const d = Math.round((x - y) * 100)
    return d === 0 ? { text: 'same', tone: 'n' } : { text: `${d > 0 ? '+' : '−'}${Math.abs(d)} pts`, tone: d > 0 ? 'g' : 'r' }
  }
  const [up, down] = k === 'ms' ? ['slower', 'faster'] : ['pricier', 'cheaper']
  if (!y && !x) return { text: 'same', tone: 'n' }
  if (!y) return { text: k === 'ms' ? `+${dur(x)}` : `+${money(x)}`, tone: 'r' }
  const r = (x - y) / y
  if (Math.abs(r) < 0.005) return { text: 'same', tone: 'n' }
  const n = r >= 1 ? `${(r + 1).toFixed(1)}×` : pct(Math.abs(r))
  return { text: `${n} ${r > 0 ? up : down}`, tone: r > 0 ? 'r' : 'g' }
}

function step(a: VStat, b: VStat, k: Kind) {
  const d = delta(a, b, k)
  if (d.tone === 'n') return d
  const x = val(a, k)
  const y = val(b, k)
  if (k === 'pass') return { ...d, text: d.text.replace(' pts', '') }
  if (!y) return d
  const r = (x - y) / y
  return { ...d, text: r >= 1 ? `${(r + 1).toFixed(1)}×` : `${r > 0 ? '+' : '−'}${pct(Math.abs(r))}` }
}

function Steps({ vs, k, label }: { vs: VStat[]; k: Kind; label: string }) {
  const best = vs[vs.length - 1]
  const top = k === 'pass' ? 1 : Math.max(...vs.map((v) => val(v, k))) || 1
  return (
    <div className="vcmp-chart" data-k={k}>
      <div className="vcmp-ch">
        <span className="vcmp-l">{label}</span>
        <span className="vcmp-bv mono">{show(best, k)}</span>
      </div>
      <div className={'vcmp-bars' + (vs.length > 8 ? ' dense' : '')} style={{ gridTemplateColumns: `repeat(${vs.length}, minmax(0, 1fr))` }}>
        {vs.map((v, i) => {
          const d = i ? step(v, vs[i - 1], k) : null
          return (
            <div key={v.name} className={'vcmp-col' + (i === vs.length - 1 ? ' best' : '')} data-v={v.name} title={`${v.name} · ${show(v, k)}`}>
              <span className={'vcmp-step ' + (d?.tone ?? 'n')}>{d && d.tone !== 'n' ? d.text : ''}</span>
              <span className="vcmp-track">
                <i className={'vcmp-bar ' + (d?.tone ?? 'n')} style={{ height: `${Math.max(2, (val(v, k) / top) * 100)}%` }} />
              </span>
              <span className="vcmp-name">{v.name}</span>
            </div>
          )
        })}
      </div>
    </div>
  )
}

export default function CompareCard({ v }: { v: RunView }) {
  const [open, setOpen] = useState(() => localStorage.getItem('eb.compare') !== '0')
  const vs = v.order.map((n) => v.variants.find((x) => x.name === n)!).filter((x) => x.done > 0)
  if (vs.length < 2) return null
  const best = vs[vs.length - 1]
  const others = vs.slice(0, -1)
  const toggle = () => {
    localStorage.setItem('eb.compare', open ? '0' : '1')
    setOpen(!open)
  }
  return (
    <div className={'card runs vcmp' + (open ? '' : ' shut')}>
      <div className="card-h vcmp-h">
        <div className="card-t">
          <h2>Best vs others</h2>
          <span className="vcmp-best mono">{best.name}</span>
        </div>
        <button className="vcmp-x" aria-label={open ? 'Hide comparison' : 'Show comparison'} aria-expanded={open} onClick={toggle}>
          {open ? (
            <svg width="16" height="16" viewBox="0 0 16 16">
              <path d="M1.5 8C3 5 5.3 3.5 8 3.5S13 5 14.5 8C13 11 10.7 12.5 8 12.5S3 11 1.5 8Z" fill="none" stroke="currentColor" strokeWidth="1.3" />
              <circle cx="8" cy="8" r="2" fill="none" stroke="currentColor" strokeWidth="1.3" />
            </svg>
          ) : (
            <svg width="16" height="16" viewBox="0 0 16 16">
              <path d="M1.5 8C3 5 5.3 3.5 8 3.5S13 5 14.5 8C13 11 10.7 12.5 8 12.5S3 11 1.5 8Z" fill="none" stroke="currentColor" strokeWidth="1.3" />
              <circle cx="8" cy="8" r="2" fill="none" stroke="currentColor" strokeWidth="1.3" />
              <path d="M2.5 13.5L13.5 2.5" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
            </svg>
          )}
        </button>
      </div>
      {open && (
        <>
          <div className="vcmp-charts vcmp-grid">
            <span className="vcmp-pad" aria-hidden="true" />
            {KINDS.map(([k, l]) => (
              <Steps key={k} vs={vs} k={k} label={l} />
            ))}
          </div>
          <div className="vcmp-tbl" role="table">
            <div className="vcmp-r vcmp-grid vcmp-th" role="row">
              <span role="columnheader">{best.name} vs</span>
              {KINDS.map(([k, l]) => (
                <span key={k} role="columnheader">
                  {l}
                </span>
              ))}
            </div>
            {others.map((o) => (
              <div key={o.name} className="vcmp-r vcmp-grid" role="row" data-v={o.name}>
                <span className="vcmp-n" role="cell" title={o.name}>
                  {o.name}
                </span>
                {KINDS.map(([k]) => {
                  const d = delta(best, o, k)
                  return (
                    <span key={k} className="vcmp-c" role="cell" data-k={k}>
                      <b className={'vcmp-d ' + d.tone}>{d.text}</b>
                      <span className="vcmp-v mono">{show(o, k)}</span>
                    </span>
                  )
                })}
              </div>
            ))}
          </div>
        </>
      )}
    </div>
  )
}
