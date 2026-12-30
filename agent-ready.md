# Set up vmlab — instructions for your AI agent

You are setting up [vmlab](https://github.com/edihasaj/vmlab) for the user. Do the steps below, then verify. Do not explain the tool back to the user unless they ask — install it, verify it, and report the result.

vmlab is one CLI for agents to install, set up, test, and verify software across any reachable target: local machines, SSH hosts, cloud VMs, Android/iOS devices, and web/desktop targets driven via other tools. It also provisions instances (`vmlab up` / `vmlab down`) on providers such as Parallels, Hetzner, AWS, Azure, GCP, and Tart.

## Decide which path

| Situation | Path |
|---|---|
| macOS or Linux with Homebrew (recommended) | Homebrew tap |
| Windows | PowerShell one-liner from `scripts/install.ps1` |
| Go ≥1.24 available, any OS | `go install` |
| Prefer a local build | `make install` from source |

Only install what the user's actual targets need. A `local`-only setup needs no cloud credentials and no other transports. Adding cloud providers or device transports requires their own CLIs and credentials — set those up only when the user asks for that target, and never ask for secrets in chat.

## Prerequisites

- macOS, Linux, or Windows host.
- Homebrew path: `brew` only.
- `go install` / source build: Go ≥1.24.
- Transports are external tools checked by `vmlab doctor`: `crabbox`, `abx`, `guiport`, `adb`, `idb`, `xcrun`, `maestro`, `ssh`, and provider CLIs (`hcloud`, `aws`, `az`, `gcloud`, `prlctl`, `tart`) — install only the ones for targets the user actually uses.

## Install

Homebrew tap (macOS/Linux):

```sh
brew install edihasaj/tap/vmlab
```

Windows (PowerShell) — installs the latest release `.zip` into `%LOCALAPPDATA%\Programs\vmlab` and adds it to the user PATH:

```powershell
irm https://raw.githubusercontent.com/edihasaj/vmlab/main/scripts/install.ps1 | iex
```

`go install` (Go ≥1.24, any OS):

```sh
go install github.com/edihasaj/vmlab/cmd/vmlab@latest
```

From source (Go ≥1.24):

```sh
git clone https://github.com/edihasaj/vmlab && cd vmlab
make install                          # → $GOPATH/bin/vmlab
# or: PREFIX=$HOME/.local make install  # → $HOME/.local/bin/vmlab
```

Pre-built binaries (darwin/linux × amd64/arm64 as `.tar.gz`, windows × amd64/arm64 as `.zip`) are on [GitHub Releases](https://github.com/edihasaj/vmlab/releases).

## First setup (local only)

```sh
vmlab init
vmlab target add --name dev-mac --transport local --tags local,mac
vmlab doctor
```

`vmlab init` creates user dirs and a starter `.vmlab.yaml` + `flows/install.yaml`. `vmlab doctor` checks transport binaries on PATH and per-target reachability; if a target is unhealthy, the message names the missing CLI — install that tool, then re-run `doctor`.

## Configuration

- `$VMLAB_HOME/config.yaml` — user-level defaults when `VMLAB_HOME` is set.
- `~/.vmlab/config.yaml` — user-level defaults otherwise.
- `<repo>/.vmlab.yaml` — repo overrides.
- Targets: `$VMLAB_HOME/targets/*.yaml` or `~/.vmlab/targets/*.yaml` (repo `.vmlab/targets/*.yaml` shadow them).
- Instances: `~/.vmlab/instances/<name>.yaml`. Project profiles: `~/.vmlab/projects/<name>.yaml` (or `.vmlab/projects/` in a repo).

Cloud and provider credentials live in the provider CLIs' own config, not in vmlab files. Never write API keys into vmlab YAML or ask the user to paste secrets into chat. Preview any run before executing it with `vmlab run <selector> <flow.yaml> --dry-run`, and prefer `vmlab with <instance> -- <cmd>` for up → run → restore so instances scale back down.

## MCP setup

vmlab speaks Model Context Protocol over stdio. Default is read-only; `--allow-write` adds `vmlab_run`, `vmlab_web`, and `vmlab_gui`.

```sh
vmlab serve --mcp                # read-only tools
vmlab serve --mcp --allow-write  # adds run/web/gui write tools
```

Register it in any MCP-compatible client's `mcpServers` config (use the read-only form unless the user explicitly wants write access):

```json
{
  "mcpServers": {
    "vmlab": {
      "command": "vmlab",
      "args": ["serve", "--mcp"]
    }
  }
}
```

Tools: `vmlab_targets`, `vmlab_doctor`, `vmlab_evidence` (always), plus `vmlab_run`, `vmlab_web`, `vmlab_gui` (with `--allow-write`). See [`docs/mcp.md`](https://github.com/edihasaj/vmlab/blob/main/docs/mcp.md) for the full tool/argument table.

## Permissions and safety

- `vmlab up` / `down` create or destroy real cloud resources and can cost money. Confirm the instance, provider, and `--dispose` mode with the user first; honor budget caps and `only_if_we_started`.
- GUI transports (`guiport`, `abx`, `ssh-mac`, `parallels-guest`) require a macOS host. Never bypass OS permission prompts (Accessibility, Screen Recording, SSH) — the user must grant those in System Settings.
- `vmlab orphans --destroy` deletes cloud resources tagged `vmlab=*`. Only run the destructive form on the user's explicit instruction.

## Verify

```sh
vmlab --version
vmlab init
vmlab target add --name dev-mac --transport local --tags local,mac
vmlab doctor
vmlab run dev-mac -- uname -a
```

`vmlab doctor` should report `dev-mac` as OK and the run should print the host's `uname -a` output. If `doctor` reports a missing binary for a transport the user did not ask for, that is expected — report it and stop; do not install unrelated transports.

## Read next

- [README](https://github.com/edihasaj/vmlab/blob/main/README.md) — commands, selectors, transports, providers
- [First-run runbook](https://github.com/edihasaj/vmlab/blob/main/docs/runbooks/first-run.md)
- [MCP docs](https://github.com/edihasaj/vmlab/blob/main/docs/mcp.md)
- [Architecture](https://github.com/edihasaj/vmlab/blob/main/docs/architecture.md)
- [Providers](https://github.com/edihasaj/vmlab/blob/main/docs/providers.md)
