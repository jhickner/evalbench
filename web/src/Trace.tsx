import { useState, type CSSProperties } from 'react'
import type { TraceEvent, TraceTool, Transcript } from './api'
import { bytes } from './Files'
import { dur } from './stats'

const MAIN = ['command', 'program', 'sparql', 'query', 'file_path', 'path', 'pattern', 'url', 'description', 'prompt']

function lines(s: string) {
  let n = 1
  for (let i = 0; i < s.length; i++) if (s.charCodeAt(i) === 10) n++
  return n
}

function preview(s: string, n: number) {
  let at = -1
  for (let i = 0; i < n; i++) {
    at = s.indexOf('\n', at + 1)
    if (at < 0) break
  }
  const cut = at < 0 ? s : s.slice(0, at)
  return cut.length > n * 140 ? cut.slice(0, n * 140) : cut
}

export function Fold({ text, n, open, onToggle, cls }: { text: string; n: number; open: boolean; onToggle: () => void; cls?: string }) {
  const total = lines(text)
  const short = preview(text, n)
  const long = short.length < text.length && (total > n + 2 || text.length - short.length > 400)
  return (
    <div className={'tf' + (cls ? ' ' + cls : '') + (long && !open ? ' cut' : '')} style={{ '--n': n } as CSSProperties}>
      <pre>{long && !open ? short : text}</pre>
      {long && (
        <button className="tf-more" onClick={onToggle}>
          {open ? 'Show less' : `Show all ${total} line${total === 1 ? '' : 's'} · ${bytes(text.length)}`}
        </button>
      )}
    </div>
  )
}

function toolName(n: string) {
  const m = /^mcp__(.+?)__(.+)$/.exec(n)
  return m ? { pre: m[1], name: m[2] } : { pre: '', name: n }
}

function fields(input: unknown): [string, unknown][] {
  if (input && typeof input === 'object' && !Array.isArray(input)) return Object.entries(input as Record<string, unknown>)
  return input === undefined || input === null ? [] : [['input', input]]
}

function summary(input: unknown) {
  const fs = fields(input)
  if (!fs.length) return { text: '', more: false }
  const main = fs.find(([k, v]) => MAIN.includes(k) && typeof v === 'string') ?? fs.find(([, v]) => typeof v === 'string')
  if (!main) {
    const j = JSON.stringify(input)
    return { text: j, more: j.length > 120 }
  }
  const v = String(main[1])
  const first = v.split('\n').find((l) => l.trim()) ?? ''
  const rest = fs.filter((f) => f !== main)
  const extra = rest.map(([k, x]) => `${k}=${typeof x === 'string' ? (x.length > 40 || x.includes('\n') ? bytes(x.length) : x) : JSON.stringify(x)}`).join(' ')
  return { text: first + (lines(v) > 1 ? ' …' : '') + (extra ? '  ' + extra : ''), more: lines(v) > 1 || first.length > 120 || rest.some(([, x]) => typeof x !== 'string' || x.length > 40 || x.includes('\n')) }
}

function Tool({ t, open, onToggle, file, onFile }: { t: TraceTool; open: boolean; onToggle: () => void; file?: string; onFile: (f: string) => void }) {
  const { pre, name } = toolName(t.name)
  const sum = summary(t.input)
  const res = t.result ?? ''
  const cut = t.truncated || t.result_size > res.length
  return (
    <div className={'tt' + (t.is_error ? ' err' : '') + (open ? ' open' : '')}>
      <button className="tt-h" onClick={onToggle} aria-expanded={open}>
        <svg width="12" height="12" viewBox="0 0 12 12" className="tt-c">
          <path d="M4.5 3L7.5 6L4.5 9" fill="none" stroke="currentColor" strokeWidth="1.5" />
        </svg>
        <span className="tt-n">
          {pre && <span className="tt-p">{pre} · </span>}
          {name}
        </span>
        <span className="tt-s">{sum.text}</span>
        <span className="tt-m">
          {t.is_error && <span className="tt-e">{t.denied ? 'denied' : 'error'}</span>}
          {!t.done && <span className="tt-e">no result</span>}
          {t.elapsed_ms !== undefined && t.elapsed_ms > 0 && <span>{t.elapsed_ms < 1000 ? `${t.elapsed_ms} ms` : dur(t.elapsed_ms)}</span>}
          <span>{bytes(t.result_size)}</span>
        </span>
      </button>
      {open && sum.more && (
        <div className="tt-args">
          {fields(t.input).map(([k, v]) => (
            <div key={k} className="tt-arg">
              <span className="tt-k">{k}</span>
              <pre>{typeof v === 'string' ? v : JSON.stringify(v, null, 2)}</pre>
            </div>
          ))}
        </div>
      )}
      {t.done && res && <Fold text={res} n={6} open={open} onToggle={onToggle} cls="tt-r" />}
      {open && cut && (
        <div className="tt-cut">
          Stored {bytes(res.length)} of {bytes(t.result_size)}.
          {file && (
            <>
              {' '}
              Full result in <button onClick={() => onFile(file)}>{file.slice(file.indexOf('/') + 1)}</button>
            </>
          )}
        </div>
      )}
    </div>
  )
}

function Text({ e, open, onToggle }: { e: TraceEvent; open: boolean; onToggle: () => void }) {
  const label = e.kind === 'thinking' ? 'Thinking' : e.kind === 'user' ? 'User' : 'Assistant'
  return (
    <div className={'tx ' + e.kind}>
      <span className="tx-l">{label}</span>
      <Fold text={(e.text ?? '').trim()} n={e.kind === 'thinking' ? 3 : 16} open={open} onToggle={onToggle} />
    </div>
  )
}

export function TraceView({ t, onFile }: { t: Transcript; onFile: (f: string) => void }) {
  const ev = t.events ?? []
  const [open, setOpen] = useState<Set<number>>(new Set())
  if (!ev.length) return <div className="muted">No trace recorded for this rep.</div>
  const toggle = (i: number) => {
    const n = new Set(open)
    if (n.has(i)) n.delete(i)
    else n.add(i)
    setOpen(n)
  }
  const groups: { turn: number; items: [TraceEvent, number][] }[] = []
  ev.forEach((e, i) => {
    const g = groups[groups.length - 1]
    if (g && g.turn === e.turn) g.items.push([e, i])
    else groups.push({ turn: e.turn, items: [[e, i]] })
  })
  const turned = ev.some((e) => e.turn > 0)
  const tools = ev.filter((e) => e.tool)
  const denied = tools.filter((e) => e.tool!.denied).length
  const errs = tools.filter((e) => e.tool!.is_error).length - denied
  const mcp = t.bridge ?? 0
  const last = [...ev].reverse().find((e) => e.kind === 'text')
  const final = t.final?.trim() && t.final.trim() !== last?.text?.trim() ? t.final.trim() : ''
  const all = open.size === ev.length + (final ? 1 : 0)
  return (
    <div className="trc">
      <div className="trc-bar">
        <span className="trc-sum">
          {t.turns} turn{t.turns === 1 ? '' : 's'}
          {callSummary(tools.length, mcp) && ` · ${callSummary(tools.length, mcp)}`}
          {denied > 0 && <span className="bad"> · {denied} denied</span>}
          {errs > 0 && <span className="bad"> · {errs} error{errs === 1 ? '' : 's'}</span>}
          {t.truncated && ' · trace file truncated'}
        </span>
        <span className="trc-acts">
          <button onClick={() => setOpen(new Set([...ev.keys(), ...(final ? [ev.length] : [])]))} disabled={all}>
            Expand all
          </button>
          <button onClick={() => setOpen(new Set())} disabled={!open.size}>
            Collapse all
          </button>
        </span>
      </div>
      {groups.map((g, gi) => (
        <section key={gi} className="trc-turn">
          {turned && <div className="trc-tn">{g.turn > 0 ? `Turn ${g.turn}` : 'Calls'}</div>}
          <div className="trc-evs">
            {g.items.map(([e, i]) =>
              e.tool ? (
                <Tool key={i} t={e.tool} open={open.has(i)} onToggle={() => toggle(i)} file={t.file} onFile={onFile} />
              ) : (
                <Text key={i} e={e} open={open.has(i)} onToggle={() => toggle(i)} />
              ),
            )}
          </div>
        </section>
      ))}
      {final && (
        <section className="trc-turn">
          {turned && <div className="trc-tn">Final</div>}
          <div className="trc-evs">
            <Text e={{ kind: 'text', turn: 0, text: final }} open={open.has(ev.length)} onToggle={() => toggle(ev.length)} />
          </div>
        </section>
      )}
    </div>
  )
}

export function callSummary(tools: number, mcp: number) {
  if (mcp === tools) return mcp > 0 ? `${mcp} MCP call${mcp === 1 ? '' : 's'}` : ''
  return `${tools} tool call${tools === 1 ? '' : 's'}${mcp > 0 ? ` (${mcp} MCP)` : ''}`
}
