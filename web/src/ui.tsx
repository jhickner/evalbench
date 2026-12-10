import { createContext, useContext, useEffect, useState, type ReactNode } from 'react'
import type { ProjectTree, RunSummary, SuiteYaml } from './api'
import type { Entry, Group, Shown } from './diff'
import type { suiteModel } from './yamlx'

export type Ctx = {
  p: string
  s: string
  tree: ProjectTree
  yaml: SuiteYaml
  model: ReturnType<typeof suiteModel>
  runs: (RunSummary & { exp: string })[]
  reload: () => Promise<void>
}
export const SuiteCtx = createContext<Ctx | null>(null)
export const useSuite = () => useContext(SuiteCtx)!

export function go(h: string) {
  location.hash = h
}

export function useHash() {
  const [hash, setHash] = useState(location.hash)
  useEffect(() => {
    const on = () => setHash(location.hash)
    addEventListener('hashchange', on)
    return () => removeEventListener('hashchange', on)
  }, [])
  return hash
}

export function route(hash: string) {
  const [path, q] = hash.replace(/^#\/?/, '').split('?')
  const parts = path.split('/').filter(Boolean).map(decodeURIComponent)
  return { parts, query: new URLSearchParams(q ?? '') }
}

export function link(...parts: (string | number)[]) {
  return '#/' + parts.map((x) => encodeURIComponent(String(x))).join('/')
}

export function testAt(p: string, s: string, key: string) {
  return link('p', p, 's', s, 'tests') + '?' + new URLSearchParams({ at: key })
}

export function TestLink({ k, className, title, children }: { k: string; className?: string; title?: string; children: ReactNode }) {
  const { p, s } = useSuite()
  return (
    <a className={'tlink' + (className ? ' ' + className : '')} href={testAt(p, s, k)} title={title ?? 'Show in Tests'} onClick={(e) => e.stopPropagation()}>
      {children}
    </a>
  )
}

export function useTitle(...parts: (string | undefined)[]) {
  const t = [...parts, 'evalbench'].filter((x, i, a) => x && a.indexOf(x) === i).join(' · ')
  useEffect(() => {
    document.title = t
  })
}

export function Header({ title, sub, actions, badge, doc }: { title: ReactNode; sub?: ReactNode; actions?: ReactNode; badge?: ReactNode; doc?: string }) {
  const ctx = useContext(SuiteCtx)
  useTitle(doc ?? (typeof title === 'string' ? title : undefined), ctx ? ctx.yaml.name || ctx.s : undefined)
  return (
    <div className="head">
      <div className="head-l">
        <div className="title-row">
          <h1>{title}</h1>
          {badge}
        </div>
        {sub && <div className="sub">{sub}</div>}
      </div>
      {actions && <div className="actions">{actions}</div>}
    </div>
  )
}

export function Level({ value, big }: { value?: string; big?: boolean }) {
  if (!value) return null
  return (
    <span className={'lvl' + (big ? ' big' : '')} title="difficulty">
      {value}
    </span>
  )
}

export type NavTab = 'tests' | 'variants' | 'runs'

export function TopNav({ p, s, counts, active }: { p: string; s: string; counts: Record<NavTab, number>; active: NavTab | null }) {
  const tabs: [NavTab, string][] = [
    ['tests', 'Tests'],
    ['variants', 'Variants'],
    ['runs', 'Runs'],
  ]
  return (
    <header className="topnav">
      <nav className="stabs" aria-label="Suite">
        {tabs.map(([k, label]) => (
          <a key={k} href={link('p', p, 's', s, k)} className={k === active ? 'on' : ''} aria-current={k === active ? 'page' : undefined}>
            <span>{label}</span>
            <span className="n">{counts[k]}</span>
          </a>
        ))}
      </nav>
    </header>
  )
}

function ShownView({ s }: { s: Shown }) {
  if (s.kind === 'chip') return <span className="chip">{s.text}</span>
  if (s.kind === 'plain') return <span className="plain">{s.text}</span>
  if (s.kind === 'removed') return <span className="del">{s.text}</span>
  return (
    <span className="segs">
      {s.segs.map((g, i) => (
        <span key={i} className={g.k === 'add' ? 'chip' : g.k === 'del' ? 'del' : 'faint'}>
          {g.t}
        </span>
      ))}
    </span>
  )
}

function Record({ e }: { e: Entry }) {
  const rec = e.record ?? []
  const missing = e.type === 'missing'
  return (
    <div className="rec">
      {rec.map(([k, v]) => (
        <span key={k} className="rec-f">
          <span className="faint">{k}: </span>
          <span className={missing ? 'del' : 'chip'}>{v}</span>
        </span>
      ))}
    </div>
  )
}

function EntryLine({ e }: { e: Entry }) {
  if (e.type === 'record' || (e.type === 'missing' && e.record)) return <Record e={e} />
  if (e.type === 'flag') {
    const t = e.shown.kind === 'chip' ? e.shown.text : null
    if (t !== null) return <span className="chip">{`${e.label} ${t}`}</span>
    if (e.shown.kind === 'removed') return <span className="del">{`${e.label} ${e.shown.text}`}</span>
    return (
      <div className="kv">
        <span className="faint">{e.label}</span>
        <ShownView s={e.shown} />
      </div>
    )
  }
  if (e.type === 'member' || e.type === 'missing') return <ShownView s={e.shown} />
  return (
    <div className="kv">
      <span className="k">{e.label}:</span>
      <ShownView s={e.shown} />
    </div>
  )
}

export function DiffTree({ groups, empty }: { groups: Group[]; empty?: ReactNode }) {
  if (!groups.length) return <div className="tree">{empty}</div>
  return (
    <div className="tree">
      {groups.map((g, i) => {
        if (g.path === '') return <EntryLine key={i} e={g.entries[0]} />
        if (g.inline && g.set)
          return (
            <div key={i} className="kv">
              <span className="k">{g.path}:</span>
              <span className="chips">
                {g.entries.map((e, j) => (
                  <EntryLine key={j} e={e} />
                ))}
              </span>
            </div>
          )
        if (g.inline)
          return (
            <div key={i} className="kv">
              <span className="k">{g.path}.{g.entries[0].label}:</span>
              <ShownView s={g.entries[0].shown} />
            </div>
          )
        return (
          <div key={i} className="grp">
            <div className="k">{g.path}</div>
            <div className="grp-b">
              {g.entries.map((e, j) => (
                <div key={j} className="grp-row">
                  <EntryLine e={e} />
                </div>
              ))}
            </div>
          </div>
        )
      })}
    </div>
  )
}

export function Loading() {
  return <div className="loading">Loading…</div>
}

export function ErrorBox({ err }: { err: string }) {
  return <div className="error">{err}</div>
}
