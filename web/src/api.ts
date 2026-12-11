export type ProjectInfo = { id: string; name: string; code: string; models: number }
export type SuiteSummary = { slug: string; name: string }
export type ProjectTree = { id: string; name: string; code: string; suites: SuiteSummary[] | null }
export type YamlFile = { slug: string; path: string; text: string }
export type SuiteYaml = { suite: YamlFile; name: string; tests: YamlFile[]; experiments: YamlFile[] }

export type RunVariant = {
  name: string; label: string; model: string; hash: string; description?: string
  jobs: number; cached: number; pass: number; errors: number; turns: number
  latency_ms: number; latency_all: number; mean_ms?: number; p50_ms: number
  cost_usd: number; cost_all: number; priced: boolean
  k?: number; timeouts?: number; cost_per_pass?: number; labels?: Record<string, number>
  tool_calls?: number; runtime?: string; peak_rss_mb?: number; peak_rss_max_mb?: number; concurrency?: number
  metrics?: Record<string, number>; metric_n?: Record<string, number>
}
export type RunSummary = {
  id: number; experiment: string; started: string; finished: string; status: 'running' | 'done' | 'stopped'
  limit: number; fresh: boolean; arms: RunVariant[] | null
  tags?: string[]; sample?: number; failures?: boolean; cases?: string[]; ref?: string; commit?: string; label?: string
}
export type CaseChange = { key: string; from: string; to: string; kind: 'regression' | 'degraded' | 'fixed' | 'improved' | 'errored'; from_errored_left_out?: number; to_errored_left_out?: number }
export type ArmCheck = { name: string; jobs: number; bad: number; rate: number; base_rate?: number; changes: CaseChange[] | null }
export type Try = { error: string; status?: string; turns: number; latency_ms: number; cost_usd: number; at: string }
export type RunResult = {
  run_id: number; variant_hash: string; case_hash: string; rep: number; cached: boolean; test: string; case_id: string
  output: string; grades: string; pass: boolean; score: number; error: string
  in_tok: number; out_tok: number; turns: number; latency_ms: number; arm: string; cost_usd: number
  at?: string; timed_out?: boolean; status?: string; labels?: string[]; subject_ms?: number; tool_call_count?: number; mcp_call_count?: number
  setup_ms?: number; capture_ms?: number; check_ms?: number; src?: ResultKey; grader_hash?: string
  tries?: number; retries?: Try[]
  runtime?: string; peak_rss_mb?: number; concurrency?: number; metrics?: Record<string, number>
}
export type RunDetail = { run: RunSummary; results: RunResult[]; descriptions: Record<string, string>; graders?: Record<string, string> }
export type CheckResult = { name: string; pass: boolean; detail?: string; score?: number; weight?: number }
export type Grade = { type: string; path?: string; metric?: string; pass: boolean; score: number; weight: number; detail?: string; checks?: CheckResult[]; labels?: string[]; metrics?: Record<string, number> }
export type ResultRow = RunResult & { transcript?: string; job_dir?: string; exit_code?: number }
export type FileEntry = { path: string; status: string; size: number; sha256?: string; mode?: number; binary?: boolean; link?: string }
export type ResultView = { result: ResultRow; arm: string; description: string; attachments: Record<string, FileEntry[] | null> | null; stored: boolean }
export type FileView = { kind: string; path: string; status: string; size: number; binary: boolean; truncated: boolean; link?: string; text: string; lines?: number; sha256?: string; hex?: string; type?: string }
export type SrcView = { path: string; dir?: boolean; missing?: boolean; size: number; binary?: boolean; lines?: number; sha256?: string; text?: string; truncated?: boolean; hex?: string; type?: string; files?: { path: string; size: number; binary?: boolean }[] }
export type FileDiff = { path: string; status: string; binary: boolean; note?: string; diff: string; lines?: number }
export type DiffView = { files: FileDiff[]; text: string }
export type TraceTool = { id: string; name: string; input: unknown; result: string; result_size: number; truncated?: boolean; is_error?: boolean; denied?: boolean; elapsed_ms?: number; done: boolean; bridge?: boolean }
export type TraceEvent = { kind: 'text' | 'thinking' | 'user' | 'tool' | 'bridge'; turn: number; text?: string; tool?: TraceTool }
export type Transcript = { source: string; file?: string; truncated?: boolean; bridge?: number; turns: number; final?: string; events: TraceEvent[] | null }
export type LiveRunner = {
  seq?: number; place?: number; state?: 'working' | 'grading' | 'waiting'; model?: string
  arm: string; test: string; case: string; rep: number; step: string; tool?: string; check?: string
  turn: number; max_turns: number; timeout?: number; tokens?: number; queued_at?: string; slot_at?: string; since?: string
}
export type LiveEvent = { at: string; arm: string; test: string; case: string; rep: number; kind: 'pass' | 'fail' | 'error'; detail: string }
export type Live = {
  run_id: number; started: string; completed: number; runner_limit: number; idle?: number; waiting_total?: number
  arms: { name: string; total: number; cached: number; pass: number; fail: number; err: number; running: number; cost: number }[] | null
  models: { id: string; busy: number; limit: number; waiting?: number; idle?: number }[] | null
  runners: Record<string, LiveRunner> | null
  waiting?: LiveRunner[] | null
  events: LiveEvent[] | null
  cases: string[] | null
  redo?: { arm: string; test: string; case: string; rep: number }[] | null
}
export type ExperimentState = { running: boolean; live: Live | null }
export type ResultKey = { run_id: number; variant_hash: string; case_hash: string; rep: number }
export type RefCheck = { test: string; case_id: string; hash: string; at: string; pass: boolean; error?: string; grades: Grade[]; skipped?: string[]; files: FileEntry[]; check_ms: number }
export type RefStatus = { test: string; case_id: string; files: string[]; hash: string; check: RefCheck | null; stale?: boolean; error?: string }
export type RefFile = { path: string; source: string; size: number; lines: number; binary?: boolean; sha256: string; text: string }
export type RefDiff = RefFile & { work: string; same: boolean; diff: string; note?: string; work_size: number }

async function req<T>(method: string, url: string, body?: unknown): Promise<T> {
  const r = await fetch(url, { method, body: body === undefined ? undefined : JSON.stringify(body) })
  const j = await r.json().catch(() => ({}))
  if (!r.ok) throw new Error(j.error ?? r.statusText)
  return j
}

const memo = new Map<string, { p: Promise<unknown>; v?: unknown }>()
function once<T>(url: string): Promise<T> {
  let m = memo.get(url)
  if (!m) {
    const e: { p: Promise<unknown>; v?: unknown } = { p: req<T>('GET', url) }
    e.p.then(
      (v) => (e.v = v),
      () => memo.delete(url),
    )
    memo.set(url, e)
    if (memo.size > 80) memo.delete(memo.keys().next().value!)
    m = e
  }
  return m.p as Promise<T>
}
function peek<T>(url: string) {
  return memo.get(url)?.v as T | undefined
}

const enc = encodeURIComponent
const P = (p: string) => `/api/p/${enc(p)}`
const S = (p: string, s: string) => `${P(p)}/suites/${enc(s)}`
const E = (p: string, s: string, e: string) => `${S(p, s)}/experiments/${enc(e)}`
const R = (p: string, s: string, e: string, k: ResultKey) => `${E(p, s, e)}/runs/${k.run_id}/results/${enc(k.variant_hash)}/${enc(k.case_hash)}/${k.rep}`

export const api = {
  projects: () => req<ProjectInfo[] | null>('GET', '/api/projects'),
  project: (p: string) => req<ProjectTree>('GET', P(p)),
  projectYaml: (p: string) => req<YamlFile>('GET', `${P(p)}/yaml`),
  saveProjectYaml: (p: string, text: string) => req('PUT', `${P(p)}/yaml`, { text }),
  suiteYaml: (p: string, s: string) => req<SuiteYaml>('GET', `${S(p, s)}/yaml`),
  saveSuiteYaml: (p: string, s: string, rel: string, text: string) =>
    req('PUT', `${S(p, s)}/yaml/${rel.split('/').map(enc).join('/')}`, { text }),
  runs: (p: string, s: string, e: string) => req<RunSummary[] | null>('GET', `${E(p, s, e)}/runs`),
  run: (p: string, s: string, e: string, id: number) => req<RunDetail>("GET", `${E(p, s, e)}/runs/${id}?lite=1`),
  live: (p: string, s: string, e: string) => req<ExperimentState>('GET', `${E(p, s, e)}/live`),
  start: (p: string, s: string, e: string) => req('POST', `${E(p, s, e)}/run`, {}),
  rerun: (p: string, s: string, e: string, variant: string, key: string) =>
    req<{ started: boolean; run_id?: number }>('POST', `${E(p, s, e)}/run`, { variants: [variant], cases: [key], fresh: true }),
  retry: (p: string, s: string, e: string, run: number) => req<{ started: boolean; run_id?: number }>('POST', `${E(p, s, e)}/run`, { retry: run }),
  stop: (p: string, s: string, e: string) => req('POST', `${E(p, s, e)}/stop`),
  concurrency: (p: string, s: string, e: string, model: string, limit: number) => req('POST', `${E(p, s, e)}/concurrency`, { model, limit }),
  result: (p: string, s: string, e: string, k: ResultKey) => once<ResultView>(R(p, s, e, k)),
  fileView: (p: string, s: string, e: string, k: ResultKey, kind: string, path: string) =>
    once<FileView>(`${R(p, s, e, k)}/files/${enc(kind)}/${path.split('/').map(enc).join('/')}`),
  diff: (p: string, s: string, e: string, k: ResultKey) => once<DiffView>(`${R(p, s, e, k)}/diff`),
  rawURL: (p: string, s: string, e: string, k: ResultKey, kind: string, path: string, download = false) =>
    `${R(p, s, e, k)}/raw/${enc(kind)}/${path.split('/').map(enc).join('/')}${download ? '?download=1' : ''}`,
  srcStat: (p: string, s: string, paths: string[]) => req<SrcView[]>('GET', `${S(p, s)}/src/stat?${paths.map((x) => 'path=' + enc(x)).join('&')}`),
  srcFile: (p: string, s: string, path: string, all = false) => req<SrcView>('GET', `${S(p, s)}/src/file?path=${enc(path)}${all ? '&all=1' : ''}`),
  srcRawURL: (p: string, s: string, path: string, download = false) => `${S(p, s)}/src/raw?path=${enc(path)}${download ? '&download=1' : ''}`,
  transcript: (p: string, s: string, e: string, k: ResultKey) => once<Transcript>(`${R(p, s, e, k)}/transcript`),
  references: (p: string, s: string) => req<RefStatus[]>('GET', `${S(p, s)}/references`),
  checkReferences: (p: string, s: string, cases: string[] = []) => req<RefStatus[]>('POST', `${S(p, s)}/references/check`, { cases }),
  reference: (p: string, s: string, t: string, id: string) => req<{ status: RefStatus; files: RefFile[] }>('GET', `${S(p, s)}/references/${enc(t)}/${enc(id)}`),
  repReference: (p: string, s: string, e: string, k: ResultKey) => req<{ status: RefStatus | null; files: RefDiff[] }>('GET', `${R(p, s, e, k)}/reference`),
  peek: {
    result: (p: string, s: string, e: string, k: ResultKey) => peek<ResultView>(R(p, s, e, k)),
    fileView: (p: string, s: string, e: string, k: ResultKey, kind: string, path: string) => peek<FileView>(`${R(p, s, e, k)}/files/${enc(kind)}/${path.split('/').map(enc).join('/')}`),
    diff: (p: string, s: string, e: string, k: ResultKey) => peek<DiffView>(`${R(p, s, e, k)}/diff`),
    transcript: (p: string, s: string, e: string, k: ResultKey) => peek<Transcript>(`${R(p, s, e, k)}/transcript`),
  },
}

export function parseJSON<T>(s: string | undefined, fallback: T): T {
  try {
    return s ? (JSON.parse(s) as T) : fallback
  } catch {
    return fallback
  }
}
