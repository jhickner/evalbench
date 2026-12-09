# AGENTS.md

evalbench runs evaluation suites against AI models and coding agents and reports pass rates, pass@k, cost and latency per variant. A suite defines test cases, prompts and graders. An experiment compares variants (model, system prompt, context, MCP servers, agent settings) on those cases. Results are stored in a SQLite database. `evalbench serve` shows runs, per-case traces, changed files and diffs between runs in a web UI.

## Prerequisites

- Go 1.27.1+ (see `go.mod`)
- Node.js and npm, to build the web UI in `web/`
- python3, for the example project's stub agent and checker
- An API key in the environment variable each model's `api_key_env` names (default `ANTHROPIC_API_KEY` or `OPENAI_API_KEY`), for models with an API provider
- The `claude` CLI on PATH for variants with `agent: claude-code`
- For the pilot: a Playwright headless Chromium shell in `~/Library/Caches/ms-playwright` (`npx playwright install --only-shell chromium`), or any headless Chrome passed with `--chrome`

## Build

```sh
make
```

`make` runs `npm install && npm run build` in `web/` when the UI sources change, then `go build -o evalbench ./cmd/evalbench`. The UI build in `web/dist` is embedded in the binary.

## Run

`evalbench` with no arguments prints every subcommand and flag. `evalbench help grader` prints the grader contract (also in `spec/grader-output.md`).

The example project in `examples/demo` uses an `exec` provider that runs a local stub agent (`agents/agent.py`), so its runs make no API calls. Copy it into a workspace before running so its results database stays out of the repo:

```sh
mkdir -p /tmp/ws && cp -r examples/demo /tmp/ws/demo && cd /tmp/ws/demo
EB=~/path/to/evalbench/evalbench
$EB run -n 1 -v base -repeats 1 suites/bugfix/experiments/agents.yaml
$EB report suites/bugfix/experiments/agents.yaml
$EB show suites/bugfix/experiments/agents.yaml base paginate
$EB files suites/bugfix/experiments/agents.yaml base paginate
$EB refcheck suites/bugfix
$EB serve -addr 127.0.0.1:7740 /tmp/ws
```

Common commands:

| Command | Use |
|---|---|
| `evalbench run [flags] EXPERIMENT.yaml` | Run an experiment. Runs resume, and cached results are skipped. Limit the run with `-n`, `-sample`, `-tag`, `-v`, `-cases`. Rerun with `-failures`, `-fresh` or `-retry RUN`. Write results with `-out f.json\|f.xml\|f.md`. |
| `evalbench regrade EXPERIMENT.yaml` | Regrade stored outputs with the current graders, with no model calls |
| `evalbench report EXPERIMENT.yaml` | Summary table, pass@k, pass^k, and cases whose results changed compared with the first variant. Add `-json` for JSON output. |
| `evalbench show EXPERIMENT.yaml VARIANT CASE_ID` | Output, tool calls and grades for one case |
| `evalbench files EXPERIMENT.yaml VARIANT CASE_ID [PATH]` | Stored files of a task case. Add `-diff` to diff against the starter. |
| `evalbench refcheck SUITE_DIR` | Grade each case's `workdir.reference` with the test's graders, with no model calls |
| `evalbench gen TEST.yaml -- COMMAND...` | Merge JSONL cases printed by COMMAND into a test |
| `evalbench serve [-addr :7740] WORKSPACE` | Web UI for every project in WORKSPACE |
| `evalbench stub FIXTURE.yaml`, `evalbench sqlite DATA.db`, `evalbench mcp-tap` | Stub MCP server, read-only SQL MCP server, and logging MCP passthrough for use in experiments |

## Config, inputs and outputs

A workspace is a directory with one subdirectory per project.

| File | Holds |
|---|---|
| `<project>/evalbench.yaml` | Project name, `defaults`, `work` settings, and `models` (`id`, `provider`: anthropic, bedrock, vertex, openai, openai-compatible, exec or http; `api_model`, `api_key_env`, `price`, `concurrency`, `use: [subject, judge]`) |
| `<project>/suites/<suite>/suite.yaml` | Suite name, purpose, judge, and default variant fields (system prompt, timeout) |
| `<project>/suites/<suite>/<test>.yaml` | One test: prompt, optional `workdir` (starter, reference, artifacts), `assert` graders, and `cases` with `id`, `vars` (the expected answer in `vars.expected`), `tags`, `summary`, `difficulty` |
| `<project>/suites/<suite>/experiments/<name>.yaml` | `tests`, `repeats`, `k`, and `variants` (each a model plus overrides) |

Assert types include `equals`, `contains`, `regex`, `is-json`, `contains-json`, `tool_called`, `tool_not_called`, `tool_sequence`, `tool_args_valid`, `latency`, `cost`, `similar` (embeddings), the judge-model asserts `llm-rubric`, `jev` and `context-*`, and the program-backed asserts `script`, `webhook` and `checker` described by `evalbench help grader`.

Results are stored in `<project>/evalbench.db`, or in the path given by the project's `db` setting or `-db`. `-out` writes JSON, JUnit XML or a Markdown PR summary.

## Repo layout

| Path | Contents |
|---|---|
| `cmd/evalbench/` | CLI, runner, providers, agent drivers, graders, results store, HTTP API for the UI |
| `internal/sqlitemcp/` | Read-only SQLite MCP server used by `evalbench sqlite` |
| `web/` | React and Vite UI (`web/src`), built into `web/dist` and embedded with `web/embed.go` |
| `spec/` | Grader output contract and JSON schema, embedded in the binary |
| `examples/demo/` | Sample project with a stub agent, a bug-fix suite and one experiment |
| `docs/screenshots/` | README screenshots, regenerated by the pilot's `shots` group |
| `pilot.mjs` | Headless UI pilot |

## Verify changes

`pilot.mjs` drives the UI in headless Chrome over the DevTools protocol. It prints each check, the run time and its budget, and exits 1 when a check fails or the run goes over budget (60s, or 150s with `shots`).

The default groups (`tags`, `stress`, `suite`) check the tests view, tag filters, question pages, setup tabs, suite tabs, YAML links and file editing at 1440, 768 and 390 px against a running server that has the demo project:

```sh
mkdir -p /tmp/ws && cp -r examples/demo /tmp/ws/demo
./evalbench serve -addr 127.0.0.1:7750 /tmp/ws &
node pilot.mjs
```

The `shots` group runs only with `--only shots`. It copies `examples/demo` to a temp workspace, seeds three runs with the stub agent, starts its own server on a free port, and writes the README screenshots to `docs/screenshots` (or `--shots-out DIR`).

Flags: `--base URL` (default `http://127.0.0.1:7750`), `--only a,b`, `--budget S`, `--out DIR` (default `$TMPDIR/evalbench-pilot`), `--project ID`, `--suite ID`, `--chrome PATH`.

## Contributing

- Work on a branch and merge into `main`.
- Commit under your own name and email.
- Write code without comments.
- Write no tests.
- Add a pilot check for every new feature, and keep the pilot within its run-time budget.
- Rebuild with `make` and run the pilot groups your change affects before merging. Run `node pilot.mjs --only shots` when a UI change alters what the README screenshots show.
