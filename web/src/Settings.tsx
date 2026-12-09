import { useEffect, useMemo, useState } from 'react'
import { api } from './api'
import Editor, { yamlError } from './Editor'
import { suiteRel } from './Tests'
import { Header, Loading, useSuite } from './ui'

function YamlPage({ title, sub, load, save, line, to }: { title: string; sub: string; load: () => Promise<string>; save: (t: string) => Promise<unknown>; line?: number; to?: number }) {
  const [orig, setOrig] = useState<string | null>(null)
  const marks = useMemo(() => (line ? { lines: Array.from({ length: Math.max(1, (to ?? line) - line + 1) }, (_, i) => line + i), ranges: [] } : undefined), [line, to])
  const [text, setText] = useState('')
  const [err, setErr] = useState('')
  const [saving, setSaving] = useState(false)
  useEffect(() => {
    load().then(
      (t) => {
        setOrig(t)
        setText(t)
      },
      (e) => setErr(String(e)),
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  if (orig === null) return <div className="page">{err ? <div className="error">{err}</div> : <Loading />}</div>
  const yerr = yamlError(text)
  const dirty = text !== orig
  return (
    <div className="page yfile">
      <Header
        title={title}
        sub={sub}
        actions={
          <>
            <button className="btn" disabled={!dirty} onClick={() => setText(orig)}>
              Discard
            </button>
            <button
              className="btn primary"
              disabled={!dirty || !!yerr || saving}
              onClick={async () => {
                setSaving(true)
                setErr('')
                try {
                  await save(text)
                  setOrig(text)
                } catch (e) {
                  setErr(e instanceof Error ? e.message : String(e))
                }
                setSaving(false)
              }}
            >
              {saving ? 'Saving…' : 'Save'}
            </button>
          </>
        }
      />
      <div className="edwrap">
        <Editor value={text} onChange={setText} marks={marks} scrollLine={line} fill />
        <div className="edfoot">
          <span className={yerr || err ? 'bad' : 'ok'}>
            <i className="dot" />
            {err || yerr || 'Valid YAML'}
          </span>
          <span>{dirty ? 'modified' : 'unchanged'}</span>
        </div>
      </div>
    </div>
  )
}

export default function Settings({ p }: { p: string }) {
  return (
    <YamlPage
      title="Settings"
      sub="evalbench.yaml"
      load={async () => (await api.projectYaml(p)).text}
      save={(t) => api.saveProjectYaml(p, t)}
    />
  )
}

export function FilePage({ rel, line, to }: { rel: string; line?: number; to?: number }) {
  const { p, s, yaml, reload } = useSuite()
  const f = [yaml.suite, ...yaml.tests, ...yaml.experiments].find((x) => suiteRel(yaml.suite.path, x.path) === rel)
  return (
    <YamlPage
      key={rel}
      line={line}
      to={to}
      title={rel.split('/').pop()!}
      sub={f?.path ?? rel}
      load={async () => {
        if (!f) throw new Error(`${rel} not found`)
        return f.text
      }}
      save={async (t) => {
        await api.saveSuiteYaml(p, s, rel, t)
        await reload()
      }}
    />
  )
}
