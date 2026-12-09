import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from 'react'
import YAML from 'yaml'
import { api, type YamlFile } from './api'
import { diffItems } from './diff'
import Editor, { yamlError } from './Editor'
import { DiffTree, go, Header, Level, link, route, useHash, useSuite } from './ui'
import { buildSetup } from './testsetup'
import { AlsoApplies, GraderTab, PromptTab, realSrc, useWorkdir, WorkdirTab, type Nav } from './SetupTabs'
import { EMPTY_NAV, fakeSetup, fakeSrc } from './setupfake'
import { caseTitle, defaultLines, splice, type CaseItem } from './yamlx'
import { RefBadge, ReferenceTab, RefSummary, RefTabDot, useRefs } from './Reference'
import { ExpectedCard, orderVars, varCount, VarsTab } from './Vars'

export function suiteRel(suitePath: string, path: string) {
  const dir = suitePath.replace(/suite\.yaml$/, '')
  return path.startsWith(dir) ? path.slice(dir.length) : path
}

const noCase = { id: '', description: '', summary: '', tags: [] as string[], difficulty: '', value: {}, block: { lines: [-1, -1] as [number, number], col: 0, prefix: '', text: '' } }

function fileAt(p: string, s: string, suitePath: string, path: string, lines: [number, number]) {
  return link('p', p, 's', s, 'file', suiteRel(suitePath, path)) + '?' + new URLSearchParams({ line: String(lines[0] + 1), to: String(lines[1] + 1) })
}

function CaseName({ c }: { c: CaseItem }) {
  const title = caseTitle(c)
  const ttl = title !== c.id && (c.summary || title !== c.description)
  return (
    <div className={'c-name' + (ttl ? '' : ' nottl')}>
      <div className="id-l">
        <span className="id">{c.id}</span>
        <Level value={c.difficulty} />
        {c.tags
          .filter((t) => t !== c.id)
          .map((t) => (
            <span key={t} className="tchip" title={t}>
              {t}
            </span>
          ))}
      </div>
      {ttl && <div className="ttl">{title}</div>}
      {(c.summary || c.description) && <div className={c.summary ? 'desc sum' : 'desc'}>{c.summary || c.description}</div>}
      <RefBadge test={c.test} id={c.id} />
    </div>
  )
}

function useTagFilter(cases: CaseItem[]) {
  const { query } = route(useHash())
  const tag = query.get('tag') ?? ''
  const counts = useMemo(() => {
    const m = new Map<string, number>()
    for (const c of cases) for (const t of c.tags) m.set(t, (m.get(t) ?? 0) + 1)
    return [...m].sort((a, b) => a[0].localeCompare(b[0]))
  }, [cases])
  const keep = useCallback((c: CaseItem) => !tag || c.tags.includes(tag), [tag])
  return { tag, counts, has: counts.length > 0, keep }
}

function TagFilter({ counts, tag, total, shown, href }: { counts: [string, number][]; tag: string; total: number; shown: number; href: (tag: string) => string }) {
  return (
    <label className="tagf">
      <select value={tag} onChange={(e) => go(href(e.target.value))} aria-label="Tag">
        <option value="">All tags · {total}</option>
        {tag && !counts.some(([t]) => t === tag) && <option value={tag}>{tag} · 0</option>}
        {counts.map(([t, n]) => (
          <option key={t} value={t}>
            {t} · {n}
          </option>
        ))}
      </select>
      {tag && (
        <span className="tagf-n">
          {shown} of {total}
        </span>
      )}
    </label>
  )
}

const PAGE = 100

function useCaseSearch(cases: CaseItem[]) {
  const { query } = route(useHash())
  const q = query.get('q') ?? ''
  const hay = useMemo(() => new Map(cases.map((c) => [c, [c.id, caseTitle(c), c.description, c.summary, ...c.tags, ...orderVars(c.value.vars as Record<string, unknown>).map(([, v]) => v)].join('\n').toLowerCase()])), [cases])
  const terms = useMemo(() => q.toLowerCase().split(/\s+/).filter(Boolean), [q])
  const keep = useCallback((c: CaseItem) => !terms.length || terms.every((t) => hay.get(c)?.includes(t)), [terms, hay])
  return { q, keep }
}

function setQuery(k: string, v: string) {
  const { parts, query } = route(location.hash)
  if (v) query.set(k, v)
  else query.delete(k)
  query.delete('at')
  const qs = query.toString()
  location.replace(link(...parts) + (qs ? '?' + qs : ''))
}

function CaseSearch({ q, total, shown }: { q: string; total: number; shown: number }) {
  const [text, setText] = useState(q)
  const [prev, setPrev] = useState(q)
  if (q !== prev) {
    setPrev(q)
    setText(q)
  }
  return (
    <label className="tsearch">
      <svg width="12" height="12" viewBox="0 0 12 12">
        <circle cx="5" cy="5" r="3.5" fill="none" stroke="#5E6269" strokeWidth="1.3" />
        <path d="M7.7 7.7L10.5 10.5" stroke="#5E6269" strokeWidth="1.3" strokeLinecap="round" />
      </svg>
      <input
        type="search"
        aria-label="Search tests"
        value={text}
        placeholder={`Search ${total.toLocaleString('en-US')} tests`}
        onChange={(e) => {
          setText(e.target.value)
          setQuery('q', e.target.value)
        }}
      />
      {q && <span className="tagf-n">{shown.toLocaleString('en-US')} of {total.toLocaleString('en-US')}</span>}
    </label>
  )
}

function usePaged<T>(items: T[], reset: string, atIndex: number) {
  const key = reset + '\n' + atIndex
  const init = atIndex >= 0 ? Math.floor(atIndex / PAGE) : 0
  const [st, setSt] = useState({ key, page: init })
  const page = st.key === key ? st.page : init
  const setPage = (n: number) => setSt({ key, page: n })
  const pages = Math.max(1, Math.ceil(items.length / PAGE))
  const pg = Math.min(page, pages - 1)
  const from = pg * PAGE
  const shown = items.slice(from, from + PAGE)
  const pager =
    items.length > PAGE ? (
      <div className="pager">
        <span className="pager-n">
          {(from + 1).toLocaleString('en-US')}–{(from + shown.length).toLocaleString('en-US')} of {items.length.toLocaleString('en-US')}
        </span>
        <button className="btn sm" disabled={pg === 0} onClick={() => setPage(pg - 1)}>
          Prev
        </button>
        <button className="btn sm" disabled={pg >= pages - 1} onClick={() => setPage(pg + 1)}>
          Next
        </button>
      </div>
    ) : null
  return { shown, pager }
}

function ExpectedPeek({ c }: { c: CaseItem }) {
  const v = ((c.value.vars ?? {}) as Record<string, unknown>).expected
  const s = v == null ? '' : (typeof v === 'string' ? v : JSON.stringify(v)).replace(/\n$/, '')
  const ref = s.startsWith('file://') ? s.slice(7) : null
  const [open, setOpen] = useState(false)
  const [over, setOver] = useState(false)
  const el = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    const e = el.current
    if (!e || open) return
    const fit = () => setOver(e.scrollHeight > e.clientHeight + 1)
    fit()
    const ro = new ResizeObserver(fit)
    ro.observe(e)
    return () => ro.disconnect()
  }, [s, open])
  if (v == null) return null
  const nl = s.split('\n').length
  const toggle = (e: MouseEvent) => {
    e.preventDefault()
    e.stopPropagation()
    setOpen(!open)
  }
  return (
    <div className={'c-exp' + (open ? ' open' : '')}>
      <span className="c-exp-k">expected</span>
      <span className="c-exp-b">
        <span ref={el} className={'c-exp-v' + (ref ? ' ref' : '')}>{ref ?? s}</span>
        {!ref && (open || over) && (
          <button className="c-exp-more" aria-expanded={open} onClick={toggle}>
            {open ? 'Show less' : `Show all${nl > 1 ? ` ${nl} lines` : ''}`}
          </button>
        )}
      </span>
    </div>
  )
}

const META_FREE = (v: Record<string, unknown>) => Object.fromEntries(Object.entries(v).filter(([k]) => k !== 'summary' && k !== 'tags'))

function useFileWorkdir(file: YamlFile) {
  const { p, s, yaml, model } = useSuite()
  const { query } = route(useHash())
  const open = query.get('wd') === file.slug
  const t = useMemo(() => ({ ...buildSetup(yaml, { ...noCase, file, test: file.slug }, model.experiments, (x) => suiteRel(yaml.suite.path, x)), vars: {} }), [yaml, file, model])
  const src = useMemo(() => realSrc(p, s), [p, s])
  const base = link('p', p, 's', s, 'tests')
  const nav = useMemo((): Nav => ({ t, src, href: (q) => base + '?' + new URLSearchParams({ wd: file.slug, ...(q.file ? { file: String(q.file) } : {}) }) }), [t, src, base, file.slug])
  const wd = useWorkdir(nav)
  if (!t.starter.length) return { btn: null, panel: null }
  const nf = wd?.files.length
  return {
    btn: (
      <a className={'btn sm fy-wdbtn' + (open ? ' on' : '')} href={open ? base : nav.href({})}>
        {open ? 'Hide workdir' : `Workdir${nf != null ? ` · ${nf} file${nf === 1 ? '' : 's'}` : ''}`}
      </a>
    ),
    panel: open && (
      <div className="fy-wd">
        <WorkdirTab nav={nav} wd={wd} sel={query.get('file') ?? ''} onSel={(f) => go(nav.href({ file: f }))} stack />
      </div>
    ),
  }
}

function FullFile({ file, at, keep, reset }: { file: YamlFile; at: string; keep: (c: CaseItem) => boolean; reset: string }) {
  const { p, s, yaml, model } = useSuite()
  const wdv = useFileWorkdir(file)
  const doc = useMemo(() => (YAML.parse(file.text) ?? {}) as Record<string, unknown>, [file.text])
  const dl = useMemo(() => defaultLines(file), [file])
  const all = useMemo(() => model.cases.filter((c) => c.test === file.slug), [model, file.slug])
  const cases = useMemo(() => all.filter(keep), [all, keep])
  const pg = usePaged(cases, reset, cases.findIndex((c) => at === c.test + '/' + c.id))
  const keys = Object.keys(doc).filter((k) => !['name', 'description', 'cases'].includes(k))
  return (
    <>
      {keys.length > 0 && (
        <div
          className={'card fy-defaults' + (dl ? ' click' : '')}
          onClick={(e) => {
            if (dl && !(e.target as HTMLElement).closest('a, button, input, select, textarea, .fy-wd')) go(fileAt(p, s, yaml.suite.path, file.path, dl))
          }}
        >
          <div className="fy-dmain">
            <div className="fy-dname">Suite defaults</div>
            <div className="fy-dkeys mono">{keys.join(' · ')}</div>
            {wdv.btn && <div className="fy-dacts">{wdv.btn}</div>}
          </div>
          <RefSummary test={file.slug} />
          {wdv.panel}
        </div>
      )}
      <div className={'card list tlist' + (all.some((c) => c.summary) ? ' sumw' : '')}>
        {pg.shown.map((c) => (
          <a key={c.id} className={'lrow fy-row' + (at === c.test + '/' + c.id ? ' at' : '')} href={link('p', p, 's', s, 'tests', c.test, c.id)}>
            <CaseName c={c} />
            <ExpectedPeek c={c} />
          </a>
        ))}
        {!cases.length && <div className="empty">{all.length ? 'No matching tests.' : 'No tests in this file yet.'}</div>}
        {pg.pager}
      </div>
    </>
  )
}

export function TestList() {
  const { p, s, yaml, model } = useSuite()
  const { query } = route(useHash())
  const view = query.get('view') === 'diff' ? 'diff' : 'full'
  const at = query.get('at') ?? ''
  const tf = useTagFilter(model.cases)
  const sr = useCaseSearch(model.cases)
  const tagKeep = tf.keep
  const qKeep = sr.keep
  const keep = useCallback((c: CaseItem) => tagKeep(c) && qKeep(c), [tagKeep, qKeep])
  const cases = useMemo(() => model.cases.filter(keep), [model, keep])
  const reset = tf.tag + '\n' + sr.q
  const diffAt = view === 'diff' ? cases.findIndex((c) => at === c.test + '/' + c.id) : -1
  const dpg = usePaged(cases, reset, diffAt)
  const diff = useMemo(() => diffItems(cases.map((c) => ({ key: c.id, desc: caseTitle(c), value: META_FREE(c.value) }))), [cases])
  const drows = useMemo(() => new Map(cases.map((c, i) => [c, diff.rows[i]])), [cases, diff])
  const qs = (q: Record<string, string>) => {
    const u = new URLSearchParams(Object.entries(q).filter(([, v]) => v))
    return u.size ? base + '?' + u : base
  }
  const tagHref = (t: string) => qs({ view: view === 'diff' ? 'diff' : '', tag: t, q: sr.q })
  const one = yaml.tests.length === 1 ? yaml.tests[0] : null
  const oneDoc = one ? ((YAML.parse(one.text) ?? {}) as { name?: string; description?: string }) : null
  const base = link('p', p, 's', s, 'tests')
  useEffect(() => {
    if (at) document.querySelector('.lrow.at')?.scrollIntoView({ block: 'center' })
  }, [at, view])
  return (
    <div className="page">
      <Header
        title={oneDoc?.name || 'Tests'}
        sub={
          <>
            {oneDoc?.description && <span className="hdesc">{oneDoc.description}</span>}
            <span>{yaml.tests.map((t) => t.path).join(' · ')}</span>
          </>
        }
        actions={
          <>
            <CaseSearch q={sr.q} total={model.cases.length} shown={cases.length} />
            {tf.has && <TagFilter counts={tf.counts} tag={tf.tag} total={model.cases.length} shown={cases.length} href={tagHref} />}
            <div className="seg-btn">
              <a className={view === 'full' ? 'on' : ''} href={qs({ at, tag: tf.tag, q: sr.q })}>
                Overview
              </a>
              <a className={view === 'diff' ? 'on' : ''} href={qs({ view: 'diff', at, tag: tf.tag, q: sr.q })}>
                Differences
              </a>
            </div>
            {yaml.tests[0] && (
              <a className="btn" href={link('p', p, 's', s, 'file', suiteRel(yaml.suite.path, yaml.tests[0].path))}>
                Open yaml
              </a>
            )}
            {yaml.tests[0] && (
              <a className="btn primary" href={link('p', p, 's', s, 'tests', yaml.tests[0].slug, '+new')}>
                New test
              </a>
            )}
          </>
        }
      />
      {view === 'full' ? (
        yaml.tests.map((f) =>
          yaml.tests.length > 1 ? (
            <section key={f.slug} className="sect">
              <h2 className="sect-h">{f.path}</h2>
              <FullFile file={f} at={at} keep={keep} reset={reset} />
            </section>
          ) : (
            <FullFile key={f.slug} file={f} at={at} keep={keep} reset={reset} />
          ),
        )
      ) : (
        <div className={'card list dlist' + (model.cases.some((c) => c.summary) ? ' sumw' : '')}>
          <div className="lrow lhead">
            <div className="c-name">Test</div>
            <div className="c-diff">Differs from most tests</div>
          </div>
          {dpg.shown.map((c) => (
            <a key={c.test + c.id} className={'lrow' + (at === c.test + '/' + c.id ? ' at' : '')} href={link('p', p, 's', s, 'tests', c.test, c.id)}>
              <CaseName c={c} />
              <div className="c-diff">
                <DiffTree groups={drows.get(c) ?? []} />
              </div>
            </a>
          ))}
          {!cases.length && <div className="empty">{model.cases.length ? 'No matching tests.' : 'No tests in this suite yet.'}</div>}
          {dpg.pager}
        </div>
      )}
      {!yaml.tests.length && <div className="card empty">No test files in this suite.</div>}
    </div>
  )
}

export function TestDetail({ test, id }: { test: string; id: string }) {
  const { p, s, yaml, model, reload } = useSuite()
  const { query } = route(useHash())
  const stress = query.get('stress')
  const tab = (['yaml', 'workdir', 'prompt', 'vars', 'grader', 'reference'].includes(query.get('tab') ?? '') ? query.get('tab') : 'yaml') as 'yaml' | 'workdir' | 'prompt' | 'vars' | 'grader' | 'reference'
  const line = Number(query.get('line')) || undefined
  const isNew = id === '+new'
  const c = model.cases.find((x) => x.test === test && x.id === id)
  const file = yaml.tests.find((t) => t.slug === test)
  const original = isNew ? `id: new_test\ndescription: ''\nvars: {}\n` : (c?.block.text ?? '')
  const [text, setText] = useState(original)
  const [err, setErr] = useState('')
  const [saving, setSaving] = useState(false)
  const setup = useMemo(() => (stress ? fakeSetup() : c ? buildSetup(yaml, c, model.experiments, (x) => suiteRel(yaml.suite.path, x)) : null), [stress, c, yaml, model])
  const src = useMemo(() => (stress ? fakeSrc() : realSrc(p, s)), [stress, p, s])
  const base = link('p', p, 's', s, 'tests', test, id)
  const nav: Nav | null = setup
    ? {
        t: setup,
        src,
        href: (q) => {
          const u = new URLSearchParams()
          const m: Record<string, string | number | undefined> = { tab, ...q }
          for (const [k, v] of Object.entries(m)) if (v != null && v !== '' && !(k === 'tab' && v === 'yaml')) u.set(k, String(v))
          if (stress) u.set('stress', stress)
          const qs = u.toString()
          return base + (qs ? '?' + qs : '')
        },
      }
    : null
  const wd = useWorkdirOpt(nav)
  const refs = useRefs()
  const hasRef = refs.byKey.has(test + '/' + id)
  const yerr = yamlError(text)
  const dirty = text !== original
  if (!file || (!c && !isNew)) return <div className="page"><div className="error">Test {id} not found.</div></div>
  const save = async () => {
    setSaving(true)
    setErr('')
    try {
      const v = YAML.parse(text)
      if (!v || typeof v !== 'object' || !v.id) throw new Error('the test needs an id')
      let next: string
      if (c) next = splice(file.text, c.block, text)
      else {
        const last = model.cases.filter((x) => x.test === test).pop()
        const body = text.replace(/\s+$/, '').split('\n')
        if (last) {
          const pad = ' '.repeat(last.block.col)
          const lines = file.text.split('\n')
          lines.splice(last.block.lines[1] + 1, 0, ...body.map((l, i) => (i === 0 ? last.block.prefix + l : l ? pad + l : l)))
          next = lines.join('\n')
        } else next = file.text.replace(/\s+$/, '') + '\ncases:\n' + body.map((l, i) => (i === 0 ? '- ' + l : '  ' + l)).join('\n') + '\n'
      }
      await api.saveSuiteYaml(p, s, suiteRel(yaml.suite.path, file.path), next)
      await reload()
      if (String(v.id) !== id) go(link('p', p, 's', s, 'tests', test, String(v.id)))
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    }
    setSaving(false)
  }
  const t = setup
  const tags = t ? t.tags.filter((x) => x !== t.id) : []
  const fileLine = t ? `${t.path}:${t.caseLine}` : file.path
  const hasWd = !!t && (!!t.setup || (wd ? wd.files.length > 0 : t.starter.length > 0))
  const tabs: [typeof tab, string, number | null][] = [
    ['yaml', 'YAML', null],
    ...(hasWd ? [['workdir', 'Workdir', wd?.files.length || null] as [typeof tab, string, number | null]] : []),
    ['prompt', 'Prompt', null],
    ...(nav && varCount(nav) ? [['vars', 'Vars', varCount(nav)] as [typeof tab, string, number | null]] : []),
    ['grader', 'Grader', t ? t.asserts.length : null],
    ...(hasRef ? [['reference', 'Reference', null] as [typeof tab, string, number | null]] : []),
  ]
  return (
    <div className="page">
      <Header
        title={isNew ? 'New test' : (t?.title ?? id)}
        badge={
          stress || t?.difficulty ? (
            <>
              <Level value={t?.difficulty} big />
              {stress && <span className="fake-tag">Fake data · layout test</span>}
            </>
          ) : undefined
        }
        sub={
          t ? (
            <>
              {c?.summary ? <span className="hdesc">{c.summary}</span> : t.description && t.description !== t.title && <span className="hdesc">{t.description}</span>}
              {tags.length ? (
                <>
                  <span className="ts-idl">
                    <span className="ts-id">{t.id}</span>
                    {tags.map((x) => (
                      <span key={x} className="ts-tag">
                        {x}
                      </span>
                    ))}
                  </span>
                  <span className="ts-idl">{fileLine}</span>
                </>
              ) : (
                <span className="ts-idl">
                  <span className="ts-id">{t.id}</span>
                  <i className="ts-div" />
                  {fileLine}
                </span>
              )}
            </>
          ) : (
            file.path
          )
        }
        actions={
          <>
            <button className="btn" disabled={!dirty} onClick={() => setText(original)}>
              Discard
            </button>
            <button className="btn primary" disabled={!dirty || !!yerr || saving} onClick={save}>
              {saving ? 'Saving…' : 'Save'}
            </button>
          </>
        }
      />
      {nav && !isNew && (
        <nav className="tabs">
          {tabs.map(([k, label, num]) => (
            <a key={k} href={nav.href({ tab: k, line: undefined, file: undefined })} className={k === tab ? 'on' : ''} ref={k === tab ? (el) => el?.scrollIntoView({ block: 'nearest', inline: 'nearest' }) : undefined}>
              <span>{label}</span>
              {num != null && <span className="n">{num}</span>}
              {k === 'reference' && <RefTabDot test={test} id={id} />}
            </a>
          ))}
        </nav>
      )}
      {(tab === 'yaml' || !nav || (tab === 'workdir' && !hasWd)) && (
        <div className="ts-yaml">
          <div className="edwrap">
            <Editor value={text} onChange={setText} marks={line ? { lines: [line], ranges: [] } : undefined} scrollLine={line} />
            <div className="edfoot">
              <span className={yerr || err ? 'bad' : 'ok'}>
                <i className="dot" />
                {err || yerr || 'Valid YAML'}
              </span>
              <span>{dirty ? 'modified' : 'unchanged'}</span>
            </div>
          </div>
          {nav && <AlsoApplies nav={nav} wd={wd} />}
        </div>
      )}
      {nav && tab === 'workdir' && hasWd && <WorkdirTab nav={nav} wd={wd} sel={query.get('file') ?? ''} onSel={(f) => go(nav.href({ file: f, line: undefined }))} />}
      {nav && tab === 'prompt' && <PromptTab key={stress ?? ''} nav={nav} />}
      {nav && tab === 'vars' && <VarsTab nav={nav} />}
      {nav && tab === 'grader' && (
        <div className="ts-stack">
          <ExpectedCard nav={nav} />
          <GraderTab nav={nav} wd={wd} />
        </div>
      )}
      {nav && tab === 'reference' && <ReferenceTab test={test} id={id} />}
    </div>
  )
}

function useWorkdirOpt(nav: Nav | null) {
  return useWorkdir(nav ?? EMPTY_NAV)
}
