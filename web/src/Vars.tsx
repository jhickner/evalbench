import { useMemo, useState, type CSSProperties } from 'react'
import { bytes } from './Files'
import { LineLink, useSrcText, type Nav, type Src } from './SetupTabs'
import type { Loc } from './testsetup'

const fileRef = (v: string) => (v.startsWith('file://') ? v.slice(7) : null)

export type VarItem = { k: string; value: string; ref: string | null; loc?: Loc }

export function orderVars(vars: Record<string, unknown> | undefined): [string, string][] {
  const es = Object.entries(vars ?? {}).map(([k, v]): [string, string] => [k, typeof v === 'string' ? v : v == null ? '' : typeof v === 'object' ? JSON.stringify(v) : String(v)])
  return [...es.filter(([k]) => k === 'expected'), ...es.filter(([k]) => k !== 'expected')]
}

export function useVars(src: Src, vars: [string, string][], locs?: Record<string, Loc>): VarItem[] {
  const refs = useMemo(() => [...new Set(vars.map(([, v]) => fileRef(v)).filter((x): x is string => !!x))], [vars])
  const texts = useSrcText(src, refs)
  return vars.map(([k, v]) => {
    const ref = fileRef(v)
    const got = ref ? texts.get(ref) : undefined
    return { k, ref, loc: locs?.[k], value: ref ? (got ? (got.missing ? '' : (got.text ?? '')) : 'Loading…') : v }
  })
}

export function VarValue({ value, n = 12, full }: { value: string; n?: number; full?: boolean }) {
  const [open, setOpen] = useState(false)
  const text = value.replace(/\n$/, '')
  const nl = text.split('\n').length
  const long = !full && (nl > n + 2 || text.length > n * 120)
  return (
    <div className={'tf vv' + (long && !open ? ' cut' : '')} style={{ '--n': n } as CSSProperties}>
      <pre>{text}</pre>
      {long && (
        <button className="tf-more" onClick={() => setOpen(!open)}>
          {open ? 'Show less' : `Show all${nl > 1 ? ` ${nl} lines` : ''} · ${bytes(text.length)}`}
        </button>
      )}
    </div>
  )
}

function lineCount(s: string) {
  return s.replace(/\n$/, '').split('\n').length
}

function VarRow({ it }: { it: VarItem }) {
  const nl = lineCount(it.value)
  return (
    <div className={'ts-pr vr' + (it.k === 'expected' ? ' exp' : '')} data-var={it.k}>
      <div className="ts-pg">
        <span>{it.k}</span>
        {nl > 1 && <small>{nl} lines</small>}
      </div>
      <div className="ts-blk">
        {it.ref && <div className="vr-ref mono">{it.ref}</div>}
        <VarValue value={it.value} full={it.k === 'expected'} />
      </div>
    </div>
  )
}

function caseVars(nav: Nav): [string, string][] {
  const { t } = nav
  return orderVars(Object.fromEntries(Object.entries(t.vars).filter(([k]) => (k !== 'id' && k !== 'description') || k in t.varLocs)))
}

export function varCount(nav: Nav) {
  return caseVars(nav).length
}

export function VarsTab({ nav }: { nav: Nav }) {
  const { t } = nav
  const list = useMemo(() => caseVars(nav), [nav])
  const items = useVars(nav.src, list, t.varLocs)
  if (!items.length) return <div className="card empty">No vars</div>
  const first = Object.values(t.varLocs).sort((a, b) => a.line - b.line)[0]
  return (
    <div className="card ts-pc">
      <div className="ts-ph">
        <span className="ts-pt1">Vars</span>
        <span className="mono muted sm">{items.length}</span>
        <span className="fc-sp" />
        {first && <LineLink nav={nav} loc={first} arrow />}
      </div>
      <div className="ts-pbody vars" style={{ '--kw': Math.max(...items.map((it) => it.k.length)) + 'ch' } as CSSProperties}>
        {items.map((it) => (
          <VarRow key={it.k} it={it} />
        ))}
      </div>
    </div>
  )
}

export function ExpectedCard({ nav }: { nav: Nav }) {
  const { t } = nav
  const list = useMemo((): [string, string][] => (t.vars.expected != null ? [['expected', t.vars.expected]] : []), [t])
  const [it] = useVars(nav.src, list, t.varLocs)
  if (!it) return null
  return (
    <div className="card ts-pc exp-card">
      <div className="ts-ph">
        <span className="ts-pt1">Expected</span>
        <span className="mono muted">{it.ref ?? 'vars.expected'}</span>
        <span className="fc-sp" />
        {it.loc && <LineLink nav={nav} loc={it.loc} arrow />}
      </div>
      <div className="exp-b">
        <VarValue value={it.value} full />
      </div>
    </div>
  )
}

export function Compare({ expected, output }: { expected: string; output: string }) {
  return (
    <div className="cmp">
      <div className="cmp-c" data-col="expected">
        <div className="cmp-h">Expected</div>
        <div className="out">
          <VarValue value={expected} full />
        </div>
      </div>
      <div className="cmp-c" data-col="output">
        <div className="cmp-h">Output</div>
        <div className="out">
          <VarValue value={output} n={40} />
        </div>
      </div>
    </div>
  )
}
