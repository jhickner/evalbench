# evalbench

A tool for running evaluation suites against AI models and agents and reporting pass rates, cost, and latency.

## Screenshots

<p>
<a href="docs/screenshots/run.jpg"><img src="docs/screenshots/run.jpg" alt="Run results" width="520"></a>
<a href="docs/screenshots/runs.jpg"><img src="docs/screenshots/runs.jpg" alt="Runs" width="520"></a>
<a href="docs/screenshots/diff.jpg"><img src="docs/screenshots/diff.jpg" alt="Changed files" width="520"></a>
<a href="docs/screenshots/trace.jpg"><img src="docs/screenshots/trace.jpg" alt="Trace" width="520"></a>
<a href="docs/screenshots/tests.jpg"><img src="docs/screenshots/tests.jpg" alt="Tests" width="520"></a>
</p>

## Requirements

- Go 1.27.1+
- Node.js 20+ and npm
- Git
- Python 3 for Python agents and checkers. The demo uses both.
- An API key in the environment variable specified by each model's `api_key_env`. The default is `ANTHROPIC_API_KEY` or `OPENAI_API_KEY`.
- The `claude` CLI on PATH for variants with `agent: claude-code`
- Git for Windows on Windows. It provides the `bash` that evalbench uses to run `.sh` agents, checkers and hooks.

## macOS

### Install dependencies

If you do not have [Homebrew](https://brew.sh), install it before running these commands.

```sh
brew install go node git python
npm install -g @anthropic-ai/claude-code
```

### Build

```sh
git clone https://github.com/Hickner-Jason_bcgprod/evalbench.git
cd evalbench
make
```

`make` builds the web UI and writes `./evalbench`.

### Install

```sh
sudo install -m 755 evalbench /usr/local/bin/evalbench
```

### API keys

Add these lines to `~/.zshrc`.

```sh
export ANTHROPIC_API_KEY=...
export OPENAI_API_KEY=...
```

## Windows

### Install dependencies

Run these commands in PowerShell.

```powershell
winget install --id GoLang.Go -e
winget install --id OpenJS.NodeJS.LTS -e
winget install --id Git.Git -e
winget install --id Python.Python.3.13 -e
```

Open a new PowerShell window to load the updated PATH, then run this command.

```powershell
npm install -g @anthropic-ai/claude-code
```

### Build

```powershell
git clone https://github.com/Hickner-Jason_bcgprod/evalbench.git
cd evalbench
cd web
npm install
npm run build
cd ..
go build -o evalbench.exe ./cmd/evalbench
```

To build `evalbench.exe` on a Mac, run `make windows` and copy the file to the Windows machine.

### Install

```powershell
New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\Programs\evalbench" | Out-Null
Copy-Item evalbench.exe "$env:LOCALAPPDATA\Programs\evalbench\"
[Environment]::SetEnvironmentVariable("Path", [Environment]::GetEnvironmentVariable("Path", "User") + ";$env:LOCALAPPDATA\Programs\evalbench", "User")
```

### API keys

```powershell
setx ANTHROPIC_API_KEY "..."
setx OPENAI_API_KEY "..."
```

Open a new PowerShell window after running `setx`.

### Interpreters

evalbench runs `.sh` files with Git Bash, `.py` files with `python3`, `python` or `py -3`, and `.ps1` files with `pwsh` or `powershell`. If Git Bash or Python is installed elsewhere, set `EVALBENCH_BASH` or `EVALBENCH_PYTHON` to the full path to the corresponding executable.

## Run

```sh
evalbench run <project>/suites/<suite>/experiments/<experiment>.yaml
evalbench serve <workspace>
```

`serve` makes the web UI available at http://localhost:7740.

## Pilot

The pilot requires Playwright's headless Chrome.

```sh
npx playwright install chromium-headless-shell
node pilot.mjs
```

`node pilot.mjs --only exec` runs only the process and interpreter checks.

## Other tools for working with ontologies

- [flow](https://github.com/Hickner-Jason_bcgprod/flow)
- [sqlite-vkg](https://github.com/Hickner-Jason_bcgprod/sqlite-vkg)
- [vkg-mcp](https://github.com/Hickner-Jason_bcgprod/vkg-mcp)
- [datalog](https://github.com/Hickner-Jason_bcgprod/datalog)
