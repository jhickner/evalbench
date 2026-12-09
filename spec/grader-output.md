# Grader contract

A grader is a program a test supplies to judge one rep. evalbench runs it after the subject finishes,
passes it the rep on stdin, and reads one JSON object back. Every grader-backed assert follows this contract:

| assert type | what runs | working directory |
|-------------|-----------|-------------------|
| `script`    | a command | the suite dir |
| `webhook`   | an HTTP POST to a URL | - |
| `checker`   | a command, for tests with a `workdir` | a check dir holding the subject's files |

```yaml
assert:
  - type: script
    value: file://grade.py   # relative to the suite dir; .py runs with python3, .sh with sh, .js/.mjs with node.
                             # Windows: .py with python3, python or py -3; .sh and sh/bash shebangs with Git Bash; .ps1 with PowerShell.
                             # Or a command line. webhook: a URL.
    timeout: 300             # seconds, default 300; the process group is killed at the limit
    weight: 1                # how this grade counts toward the case; 0 reports without counting
  - type: checker
    value: file://check.sh
    hidden: [{from: secret/expected.txt, to: expected.txt}]   # suite files copied into the check dir
    capture: [out/*.json]    # check-dir files stored with the rep
    in: workdir              # run in the live workdir instead of a check dir; cannot be regraded
    format: exit             # grade by exit code instead of JSON (see below)
```

`threshold` is rejected on these asserts. The grader's `pass` is the verdict.

## Input

### stdin (webhook: the request body)

| field        | meaning |
|--------------|---------|
| `test`       | test name |
| `case_id`    | case id |
| `vars`       | the case's vars, `file://` values loaded; a grader that checks an answer reads it from `vars.expected` |
| `output`     | the subject's final text |
| `tool_calls` | `[{name, args, result, error, elapsed_ms}]`, the tool calls the subject made |
| `usage`      | `{in_tok, out_tok, cost_usd, turns, tool_calls}` |
| `latency_ms` | subject wall time |
| `status`     | status the subject reported, `""` when none (e.g. `turn_limit`) |
| `suite_dir`  | absolute path of the suite dir |
| `artifacts`  | workdir tests only: `[{path, status, size, sha256}]` for the files the subject left; status is `added`, `modified`, `unchanged`, `deleted`, `symlink`, `too_large` or `skipped` |

### Environment

Only the project's `work.pass_env` variables (default `PATH`, `LANG` and the models' key variables), plus:

| variable | value |
|----------|-------|
| `HOME`, `TMPDIR` | a private empty directory for this grader run |
| `EVALBENCH_SUITE_DIR` | the suite dir |
| `EVALBENCH_TEST`, `EVALBENCH_CASE_ID` | test name, case id |
| `EVALBENCH_VAR_<NAME>` | each case var; the name upper-cased, other characters replaced by `_` |
| `EVALBENCH_CHECK_DIR` | checker only: the check dir, which is also the working directory |

### Check dir (checker)

Built fresh for each grader run: the test's starter files, then the subject's captured artifacts
(added, modified and unchanged files written, deleted files removed), then the assert's `hidden` files.
Only captured artifacts reach the grader, so regrading a stored rep sees the same files.

## Output

Exit 0 and print exactly one JSON object on stdout (webhook: a 2xx response whose body is the object).
stderr is free for diagnostics; evalbench keeps its tail.

```json
{
  "pass": false,
  "score": 0.5,
  "detail": "1 of 2 checks failed",
  "checks": [
    {"name": "format", "pass": true},
    {"name": "answer", "pass": false, "detail": "got 41, want 42"}
  ],
  "labels": ["answer"],
  "metrics": {"answer_chars": 2}
}
```

| field     | type | required | meaning |
|-----------|------|----------|---------|
| `pass`    | bool | yes | The rep's verdict. evalbench never derives it from `score` or `checks`. |
| `score`   | number 0–1 | no | Partial credit, shown beside the verdict. |
| `detail`  | string | no | Why it failed, or a short summary. Shown when there are no `checks`. |
| `checks`  | list of `{name, pass, detail?, score?, weight?}` | no | Named sub-checks in a fixed order. |
| `labels`  | list of strings | no | Tags for grouping failed reps. When absent, the names of failing checks are used. |
| `metrics` | map of string to number | no | Measurements, compared across variants. |

No other keys are allowed, at the top level or in `checks`.

- `checks[].name` is non-empty and unique within one reply. Use the same names in the same order on every
  rep of a test, so reps line up by name; a check missing from a rep shows as not run.
- A grader that stops early reports the checks it reached plus one failing check named for where it stopped,
  with `pass: false`.
- `checks[].detail` may have several lines; each line is shown as one bullet.
- `checks[].weight` (number ≥ 0, default 1) weights the check in the run grid's Checks mode.
- A case passes when every weighted grade passes. A test-level `threshold` instead passes the case on the
  weighted mean `score` across its asserts.

## Fail or error

- **Fail**: the grader printed a valid object with `pass: false`. Counts against the variant.
- **Error**: the grader exited non-zero, timed out, printed nothing, printed more than one JSON value,
  printed something that is not JSON, broke the schema, repeated a check name, or (webhook) answered non-2xx.
  The rep is marked `grading: grader output: <reason>` and is excluded from pass rates.

## `format: exit` (checker)

The exit code is the verdict: 0 pass, 1 fail, anything else an error. The tail of stdout and stderr is the detail.

## Schema

`spec/grader-output.schema.json` (JSON Schema 2020-12) is what evalbench validates against.
`evalbench help grader` prints this document.
