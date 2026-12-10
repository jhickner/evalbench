import { useCallback, useEffect, useLayoutEffect, useMemo, useState } from 'react'
import { api, type ProjectInfo, type ProjectTree, type RunSummary, type SuiteYaml } from './api'
import Settings, { FilePage } from './Settings'
import { TestDetail, TestList } from './Tests'
import { VariantDetail, VariantList } from './Variants'
import { RunList } from './Runs'
import RunPage from './Run'
import CellPage from './Cell'
import { ErrorBox, go, link, Loading, route, SuiteCtx, TopNav, useHash, type Ctx, type NavTab } from './ui'
import { suiteModel } from './yamlx'

function initials(s: string) {
  const w = s.split(/[\s_-]+/).filter(Boolean)
  return ((w[0]?.[0] ?? '') + (w[1]?.[0] ?? w[0]?.[1] ?? '')).toUpperCase()
}

function Sidebar({ projects, tree, suite, p, settings }: { projects: ProjectInfo[]; tree: ProjectTree | null; suite: string; p: string; settings: boolean }) {
  const cur = settings ? 'Settings' : (tree?.suites ?? []).find((x) => x.slug === suite)?.name || suite
  const [open, setOpen] = useState(false)
  const [menu, setMenu] = useState(false)
  const name = tree?.name || p
  return (
    <aside className={'side' + (menu ? ' menu-open' : '')}>
      <div className="side-in">
      <div className="side-top">
        <a className="wordmark" href={link('p', p)}>
          evalbench
        </a>
        {cur && <span className="side-cur">{cur}</span>}
        <button className="menu-btn" onClick={() => setMenu(!menu)} aria-label="Menu">
          <svg width="18" height="18" viewBox="0 0 18 18">
            <path d="M3 5h12M3 9h12M3 13h12" stroke="currentColor" strokeWidth="1.5" />
          </svg>
        </button>
      </div>
      <div className="side-body">
        <div className="switcher" onClick={() => setOpen(!open)}>
          <div className="avatar">{tree?.code || initials(name)}</div>
          <div className="sw-t">
            <div className="sw-l">Project</div>
            <div className="sw-n">{name}</div>
          </div>
          <svg width="12" height="12" viewBox="0 0 12 12">
            <path d="M3 4.5L6 7.5L9 4.5" fill="none" stroke="#5E6269" strokeWidth="1.5" />
          </svg>
          {open && (
            <div className="sw-menu">
              {projects.map((x) => (
                <a key={x.id} href={link('p', x.id)} className={x.id === p ? 'on' : ''}>
                  {x.name || x.id}
                </a>
              ))}
            </div>
          )}
        </div>
        <div className="suites">
          <div className="side-h">Suites</div>
          {(tree?.suites ?? []).map((s) => (
            <a key={s.slug} href={link('p', p, 's', s.slug, 'tests')} className={'side-i' + (s.slug === suite && !settings ? ' on' : '')} onClick={() => setMenu(false)}>
              {s.name || s.slug}
            </a>
          ))}
        </div>
        <div className="side-nav">
          <a href={link('p', p, 'settings')} className={'side-i' + (settings ? ' on' : '')} onClick={() => setMenu(false)}>
            Settings
          </a>
        </div>
      </div>
      </div>
    </aside>
  )
}

export default function App() {
  const hash = useHash()
  const { parts, query } = route(hash)
  const p = parts[0] === 'p' ? (parts[1] ?? '') : ''
  const isSettings = parts[2] === 'settings'
  const s = parts[2] === 's' ? (parts[3] ?? '') : ''
  const [projects, setProjects] = useState<ProjectInfo[]>([])
  const [tree, setTree] = useState<ProjectTree | null>(null)
  const [suite, setSuite] = useState<{ key: string; yaml: SuiteYaml; runs: (RunSummary & { exp: string })[] } | null>(null)
  const [err, setErr] = useState('')

  useLayoutEffect(() => {
    document.title = 'evalbench'
  }, [hash])
  useEffect(() => {
    api.projects().then((ps) => setProjects(ps ?? []), (e) => setErr(String(e)))
  }, [])
  useEffect(() => {
    if (!p && projects.length) go(link('p', projects[0].id))
  }, [p, projects])
  useEffect(() => {
    if (!p) return
    setTree(null)
    setErr('')
    api.project(p).then(setTree, (e) => setErr(String(e)))
  }, [p])
  useEffect(() => {
    if (tree && tree.id === p && !s && !isSettings && tree.suites?.length) go(link('p', p, 's', tree.suites[0].slug, 'tests'))
  }, [tree, s, p, isSettings])

  const loadSuite = useCallback(async () => {
    if (!p || !s) return
    try {
      const y = await api.suiteYaml(p, s)
      const runs = (
        await Promise.all(y.experiments.map(async (e) => ((await api.runs(p, s, e.slug)) ?? []).map((r) => ({ ...r, exp: e.slug }))))
      )
        .flat()
        .sort((a, b) => b.started.localeCompare(a.started))
      setSuite({ key: `${p}/${s}`, yaml: y, runs })
      setErr('')
    } catch (e) {
      setErr(String(e))
    }
  }, [p, s])
  useEffect(() => {
    loadSuite()
  }, [loadSuite])
  const hasLive = suite?.runs.some((r) => r.status === 'running')
  const exps = suite?.key === `${p}/${s}` ? suite.yaml.experiments.map((e) => e.slug).join('\n') : ''
  useEffect(() => {
    if (!exps) return
    const t = setInterval(async () => {
      if (!hasLive) {
        const st = await Promise.all(exps.split('\n').map((e) => api.live(p, s, e).catch(() => null)))
        if (!st.some((x) => x?.running)) return
      }
      loadSuite()
    }, 5000)
    return () => clearInterval(t)
  }, [hasLive, loadSuite, exps, p, s])

  const model = useMemo(() => (suite ? suiteModel(suite.yaml) : null), [suite])
  const navS = s || (isSettings && suite?.key.startsWith(`${p}/`) ? suite.key.slice(p.length + 1) : '')
  const navOn = (): NavTab | null => {
    const t = parts[4]
    if (isSettings) return null
    if (t === 'variants' || t === 'runs') return t
    if (t === 'file') return suite?.yaml.experiments.some((e) => e.path.endsWith('/' + parts.slice(5).join('/'))) ? 'variants' : 'tests'
    return 'tests'
  }
  const nav =
    navS && model && suite?.key === `${p}/${navS}` ? (
      <TopNav p={p} s={navS} active={navOn()} counts={{ tests: model.cases.length, variants: model.experiments.reduce((n, e) => n + e.variants.length, 0), runs: suite.runs.length }} />
    ) : null
  const ctx: Ctx | null = tree && suite && model && suite.key === `${p}/${s}` ? { p, s, tree, yaml: suite.yaml, model, runs: suite.runs, reload: loadSuite } : null

  let page = <Loading />
  if (err) page = <ErrorBox err={err} />
  else if (isSettings && tree) page = <Settings p={p} />
  else if (ctx) {
    const [, , , , tab, a, b, c, d, e] = parts
    if (tab === 'file') page = <FilePage key={hash} rel={parts.slice(5).join('/')} line={Number(query.get('line')) || undefined} to={Number(query.get('to')) || undefined} />
    else if (tab === 'tests' && a && b) page = <TestDetail key={a + b} test={a} id={b} />
    else if (tab === 'tests' || !tab) page = <TestList />
    else if (tab === 'variants' && a && b) page = <VariantDetail key={a + b} exp={a} name={b} />
    else if (tab === 'variants') page = <VariantList />
    else if (tab === 'runs' && a && b && c && d && e) page = <CellPage key={a + '/' + b} exp={a} id={Number(b)} variant={c} test={d} caseId={e} query={query} />
    else if (tab === 'runs' && a && b) page = <RunPage key={a + b} exp={a} id={Number(b)} query={query} />
    else if (tab === 'runs') page = <RunList />
  }

  return (
    <div className="app">
      <Sidebar projects={projects} tree={tree} suite={s} p={p} settings={isSettings} />
      <main className="main">
        {nav}
        {ctx || isSettings || err ? <SuiteCtx.Provider value={ctx}>{page}</SuiteCtx.Provider> : <Loading />}</main>
    </div>
  )
}
