# assh

[![CI](https://github.com/izzzzzi/agent-assh/actions/workflows/ci.yml/badge.svg)](https://github.com/izzzzzi/agent-assh/actions/workflows/ci.yml)
[![GitHub Release](https://img.shields.io/github/v/release/izzzzzi/agent-assh)](https://github.com/izzzzzi/agent-assh/releases)
[![npm](https://img.shields.io/npm/v/agent-assh)](https://www.npmjs.com/package/agent-assh)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Language: English | [Русский](README.md)

`assh` lets AI agents run commands over SSH and read just the output lines they need. An agent checks the exit code in JSON, then retrieves the result by ID.

## Quick start

Use Node.js 18+, the system OpenSSH client and an authorized test host with working key authentication. Replace `HOST`, `USER` and `KEY` with the host, a regular account and the path to its existing private key. Specify the user explicitly because the CLI defaults to `root`.

```bash
npm i -g agent-assh
assh version
assh exec --batch -H HOST -u USER -i KEY -- 'pwd'
```

If npm reports a blocked `postinstall` and `assh version` prints `assh binary not found`, verify the package source. With npm 12.2.3 we restored the binary by allowing just this package with `npm i -g agent-assh --allow-scripts=agent-assh`. Verify the version again before connecting.

Check for `ok:true` and `exit_code:0` in the `exec` response. Replace `OUTPUT_ID` with its `output_id`. Expect the absolute remote working directory in `content`. If reading fails, check the ID and retry only the read. One-off commands open no `tmux` session.

```bash
assh read --id OUTPUT_ID
```

**Versions.** npm installs the published release. The quick start and `session open` example were tested on v1.4.0 and a source build. Changes for v1.5.0 are marked below. Check flags with `assh session --help` and `assh session exec --help`.

<details>
<summary>Platforms, manual installation and source builds</summary>

| Platform | x64 | arm64 |
| --- | --- | --- |
| macOS | ✓ | ✓ |
| Linux | ✓ | ✓ |
| Windows | ✓ | — |

The installer downloads the native CLI from [GitHub Releases](https://github.com/izzzzzi/agent-assh/releases) and checks SHA-256 against `checksums.txt`. For manual installation, verify the archive the same way, extract `assh` or `assh.exe` to a directory on `PATH` and run `assh version`. Both files come from the same release, so the check detects download corruption but cannot authenticate the release.

After an npm install, run `assh` from `PATH`. On macOS and Linux the installer can replace `bin/assh.js` inside the installed package with a link to the native executable. In that case `node bin/assh.js` will fail. Run `npm pack` from a source checkout.

Build from the repository root with Go 1.22 or later. Substitute `./assh-dev` for `assh` below. Add `.exe` on Windows. Without release metadata, `version` reads `dev`.

```bash
go build -o assh-dev ./cmd/assh
./assh-dev version
```

</details>

## CLI performance in 1.4.1-dev.20261216

Reading 50 lines from the middle of a 32 MiB file took **57.4% less time** and used **91.4% less peak memory**. `assh read` now streams the file to count lines and keeps only the requested page in memory.

| Metric | v1.4.0 | 1.4.1-dev.20261216 | Reduction |
| --- | ---: | ---: | ---: |
| `read` time, 1 MiB file | 21.94 ms | 20.15 ms | 8.2% |
| `read` time, 32 MiB file | 98.40 ms | 41.93 ms | 57.4% |
| Peak memory (RSS), 1 MiB | 8.41 MiB | 6.24 MiB | 25.8% |
| Peak memory (RSS), 32 MiB | 71.29 MiB | 6.11 MiB | 91.4% |
| `assh prompt` size | 4,603 B | 3,522 B | 23.5% |
| `assh --help` size | 6,426 B | 5,603 B | 12.8% |

These measurements cover the development snapshot before v1.5.0. They measure local reads of identical pages and CLI output size.

<details>
<summary>Benchmark method</summary>

We compared native builds of tag `v1.4.0` and the local development snapshot on macOS x86-64 (Intel Core i7-8850H) with Go 1.26.2 and `GOMAXPROCS=2`. Each local fixture at `$ASSH_STATE_DIR/outputs/abcdef12` contained numbered 64-byte lines including LF. We ran `assh read --id abcdef12 --offset N --limit 50` with `N=8192` and `N=262144` respectively, verifying the page contents and total line count in both versions.

After two warm-up runs per version, we alternated the execution order. The table shows median wall time including process startup over 20 runs and median peak RSS from 7 separate runs using `/usr/bin/time -l`. Prompt and help sizes count stdout bytes. Reductions use unrounded values. Results vary with machine and load. This benchmark excludes network latency and remote command execution.

</details>

## Connect an agent

The CLI runs commands. The [skill](skills/assh/SKILL.md) tells the agent which command to choose and how to verify the result. Copy the entire `skills/assh` directory including `references/` from the matching repository version. The v1.4.0 npm package includes `AGENT_INSTRUCTIONS.md` and `SYSTEM_PROMPT_snippet.md` but omits the skill directory. A global v1.5.0 installation includes it at `$(npm root -g)/agent-assh/skills/assh`.

- Codex — `~/.codex/skills/assh/SKILL.md`
- Claude Code — `~/.claude/skills/assh/SKILL.md`

In a new chat, check that the agent sees the skill and can run `assh version`. For clients without skill support, supply the [short instructions](SYSTEM_PROMPT_snippet.md) or the output of `assh prompt`.

> Use assh on the approved test server. Run pwd and report the directory and exit code. If you open a session, close it and verify cleanup.

## Choosing a command

These are alternatives. Commands using `-s SID` require an open session. In v1.5.0 `transfer` can use connection settings from the registry. Explicit flags take precedence. Transfers do not inherit the session shell’s working directory.

| Task | Example | What to check |
| --- | --- | --- |
| Run once | `assh exec --batch -H HOST -u USER -i KEY -- 'pwd'` | `exit_code` and `output_id` |
| Use the shared shell | `assh session exec -s SID -- 'pwd'` | `rc` and `seq` |
| Read a text file (v1.5.0) | `assh transfer read -s SID --path FILE` | Pass `output_id` to `assh read` |
| Find remote sessions (v1.5.0) | `assh session discover -s SID` | `sessions` and `registered` |
| Preview cleanup (v1.5.0) | `assh session gc -s SID --older-than 24h` | `dry_run:true` and `candidates` |
| Check multiple hosts | `assh fleet exec -H HOST1 -H HOST2 -u USER -i KEY -- 'pwd'` | `failed` and per-host `results` |

## Working in a session

The test host needs an existing `tmux` installation. This creates a shell and a remote `~/.assh/sessions/SID` directory. The example requires no key deployment or package installation.

```bash
assh session open --batch -H HOST -u USER -i KEY -n docs
```

Replace `SID` with the returned `sid`. Run commands one at a time. Changes from `cd` and `export` persist. Put flags before `--` and pass a single-quoted command string.

```bash
assh session exec -s SID -- 'pwd'
```

Check for `rc:0`. Replace `SEQ` with the `seq` from this response. Failed attempts also consume numbers, so avoid guessing. Verify the path in `content`.

```bash
assh session read -s SID --seq SEQ
```

Close the session you opened even if the read failed. Check that its `sid` disappears from `sessions`. If the connection fails, retry closure after recovery.

```bash
assh session close -s SID
assh session list
```

## Background jobs and recovery

In an open session, `session exec` waits 300 seconds by default (`-t SECONDS`). For unpredictable durations, start a background job. Try a short command to check the workflow.

```bash
assh session exec-async -s SID -- 'uname -s'
```

Replace `JOB_ID` with the returned `job_id`. For `status:completed`, check `rc` and `output`. While the status is `running`, repeat only the status check. Use `assh session job-cancel -s SID --job-id JOB_ID` only when cancellation is intended.

```bash
assh session job-status -s SID --job-id JOB_ID -n 50
```

**In v1.5.0**, after a `session exec` timeout or `command_status_unknown`, use the returned `sid` and `seq` with `session read`. A numeric `rc` confirms completion. Without it the outcome is unknown even when `has_more:false`. After a background launch timeout, check the returned `job_id`. Verify server state before retrying any command with side effects.

## Access and session ownership

Unlike `session open`, `assh connect -H HOST -u USER -n TASK` can create a local key pair (default `~/.ssh/id_agent_ed25519`) and install `tmux` remotely. Use `--no-install-tmux` to prevent installation. With `-E PASSWORD_ENV`, the CLI reads the named variable only after key login fails, deploys the public key and verifies access. Unset the variable after login.

For a provider credentials block, use `assh connect-info --file FILE -n TASK`. Create the temporary file with mode `0600` and remove it even on failure. See [connection options](skills/assh/references/connect.md).

### Session lifecycle in v1.5.0

- `connect --reuse` checks owner, task label, host, user, port, key, jump host, host key policy, PTY and profile. Give each task a unique name (`-n TASK`). Set distinct `ASSH_CLIENT_ID` values for concurrent agents. The Codex thread ID is the default when available.
- `session close` returns `closed:true` on confirmed closure. `closed:false` with `not_registered` means there is no local entry. `assh session discover -s SID` lists remote sessions through a registered SID.
- The default idle TTL (`--ttl`) is 12 hours for reuse and manual `session gc`. Connection-time cleanup separately checks sessions of the same owner after 24 idle hours (`--gc-older-than`, disabled with `--no-gc`). No background timer runs.
- Before closing, `assh session export -s SID --fetch` downloads numbered streams. Gaps or unfinished commands interrupt the download. Local export without `--fetch` remains available after closing. Local history persists until removed manually.

## Output and troubleshooting

The CLI normally writes JSON to stdout and exits with code 0. CLI errors produce exit code 1 and JSON with `ok:false` on stderr. A remote command can fail even with `ok:true`. For `fleet exec` check `failed` and each entry in `results`. The response includes up to the last 8 KiB per stream per host. `assh prompt`, subcommand help and `--raw` reads print text.

Reads default to 50 lines of stdout. Add `--stream stderr` for diagnostics. When `has_more:true`, request the next page with `--offset 50 --limit 50`. A single line can be very long. `assh audit --savings` counts the entire output length on every read, so it cannot provide exact token savings.

| Error or symptom | Action |
| --- | --- |
| `output_not_found` | Verify `output_id` and the state directory or the `sid` and `seq` pair. Retry the read. |
| `tmux_missing` | Check the remote PATH for tmux. For a one-off check use `exec`. |
| `stdin_pipe_unsupported` | For scripts up to 4 MiB, run `assh session exec -s SID --stdin -- 'bash -s' < script.sh`. |
| `output_too_large` (v1.5.0) | SSH buffers are limited to 32 MiB per stream. Reduce page size or line length. |
| `file_too_large` | `transfer read` defaults to 1 MiB (`--max-bytes`). Use `transfer get` for larger files. |
| `opening:true` (v1.5.0) | Connection lost before confirmation. Check remote state before opening another session. |

## Security

- Pass the variable name with `-E`. Keep secrets out of commands. The audit log stores command hashes, while the local session transcript stores command text. Masking with `[REDACTED:type]` can miss secrets. `redacted:true` says nothing about command success.
- The default `--host-key-policy accept-new` trusts a host on first use and rejects changed keys. Use `strict` for preverified hosts. With `--batch`, one-off `exec` fails when interactive authentication is required.
- `connect --profile readonly` allows inspection commands. `ops` adds selected actions such as `systemctl restart`. The default `admin` profile adds no restrictions. Rules live in `~/.config/assh/profiles.json`. Profiles apply to `session exec`, `exec-async`, `service` and `kill`. Standalone `exec`, `transfer` and `fleet` run outside the session profile.
- The classifier blocks some dangerous commands. Only `session exec` accepts `--confirm-danger`. The agent must ask the user first. Add extra denials to `~/.config/assh/safety.rules`, one command name per line. The file must be owned by the current user with mode `0600`.
- Checks do not inspect uploaded scripts and can miss destructive actions. Limit the remote account’s privileges. [Report a vulnerability](SECURITY.md).
- SSH encrypts traffic. `assh` does not encrypt local history, remote output files or exported archives at rest. Closing a session removes its remote directory. Protect and delete local copies separately.

## Environment

| Variable | Purpose and priority |
| --- | --- |
| `ASSH_STATE_DIR` | Overrides the default state directory for the registry, cached pages and audit log. Keep it consistent throughout the task. |
| `ASSH_CLIENT_ID` (v1.5.0) | Session owner ID. Takes priority over `CODEX_THREAD_ID`. With neither set, `owned` is `false`. |
| `XDG_CONFIG_HOME` | Base directory for `assh/profiles.json` and `assh/safety.rules` in place of `~/.config`. |
| `AGENT_ASSH_SKIP_DOWNLOAD=1` | Installs a test stub. Unset it before a normal installation. |

Default paths are `~/Library/Application Support/assh` on macOS, `$XDG_STATE_HOME/assh` (otherwise `~/.local/state/assh`) on Linux and `%LOCALAPPDATA%\assh` on Windows.

## Reference

[Connections](skills/assh/references/connect.md) · [Sessions](skills/assh/references/session.md) · [Files](skills/assh/references/transfer.md) · [Servers](skills/assh/references/server.md) · [Security](skills/assh/references/security.md) · [Agent instructions](AGENT_INSTRUCTIONS.md)

Other tools in the series include [aget](https://github.com/izzzzzi/agent-aget) for browsers, [asearch](https://github.com/izzzzzi/agent-asearch) for search and [aadb](https://github.com/izzzzzi/agent-aadb) for Android.

[MIT](LICENSE)
