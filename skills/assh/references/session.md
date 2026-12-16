# assh session

## exec

```bash
assh session exec -s SID -- "pwd"
# {"ok":true,"rc":0,"seq":1,"stdout_lines":1,"stderr_lines":0,"sid":"SID","session":"deploy"}
```

| Flag | Use |
| --- | --- |
| `-t SECONDS` | how long to wait for the command (default 300) |
| `--stdin` | forward piped stdin (4 MiB max) |
| `--before CMD`, `--after CMD` | failed before skips main, after preserves the primary exit code |
| `--confirm-danger` | run a command the safety classifier blocked, after the user agreed |

The command runs in the session's tmux shell, so `cd`, `export` and shell
functions persist. Commands containing an explicit `exit` run in a subshell. Commands run strictly one after another.

## read

```bash
assh session read -s SID --seq 1                         # stdout, lines 1-50
assh session read -s SID --seq 1 --offset 50 --limit 100 # lines 51-150
assh session read -s SID --seq 1 --stream stderr
assh session read -s SID --seq 1 --raw                   # content only
```

JSON form: `content`, `total_lines`, `has_more`, `offset`, `limit`, `redacted`,
`redaction_count`. Use JSON when you need `has_more`; use `--raw` when you just
want the text.

`seq` counts attempts. It is allocated before the command runs, so a timed-out
or failed exec still owns its number and reading a number that produced nothing
returns `output_not_found`.

## Timeouts

A `timeout` means assh stopped waiting. The command may still block the shell.
Use the returned `sid` and `seq` with `session read`. A numeric `rc` confirms
completion, including nonzero exits. Missing `rc` leaves the outcome unknown
even if `has_more` is false. Never resubmit blindly. If an asynchronous launch
times out, inspect the returned `job_id` with `session job-status`.

## Jobs

```bash
assh session exec-async -s SID -- "make build"
# {"ok":true,"job_id":"JOB","status_cmd":"...","cancel_cmd":"..."}
assh session job-status -s SID --job-id JOB -n 50
# {"ok":true,"status":"completed","rc":0,"output":"...last 50 lines...","redacted":false}
assh session job-status -s SID --job-id JOB --raw
assh session job-cancel -s SID --job-id JOB
```

`status` is `running`, `completed` (then `rc` is present), `cancelled` or
`not_found`. `output` is the tail of the job's combined stdout and stderr; `-n`
sets how many lines. A job runs in its own tmux window under `bash` (`sh` if
bash is absent): it does not share `cd` or variables with `session exec`.
`exec-async` has no `--confirm-danger` and no `--stdin`.

## Processes

```bash
assh session ps -s SID --top 20
assh session ps -s SID --filter nginx
assh session kill -s SID --pid 1234 --signal KILL
```

## Lifecycle

```bash
assh session list                           # sid, host, seq, expired
assh session discover -s SID                # remote tmux inventory via this target
assh session export -s SID --fetch          # before close, fetch completed numbered streams
assh session close -s SID                   # kills tmux, removes remote files
assh session gc -s SID --older-than 24h     # preview one idle candidate
assh session gc -s SID --older-than 24h --execute  # after checking ownership and backups
```

Export without `--fetch` works offline even after close. It contains available
transcript, audit events and cached pages. Sequence gaps or unfinished commands
stop `--fetch`. Review archives for secrets before sharing. Local history remains
until manually removed. Review closed history after 30 days and archive what
you need. Remote cleanup never prunes local history.

`opening:true` means that remote creation was not confirmed. A lost connection
can leave a live session. Inspect the target before retrying. `owned` matches
`ASSH_CLIENT_ID` or the Codex thread ID. GC checks remote activity and skips
attached clients, extra panes and outstanding commands. Review `errors` even on success.
Automatic GC runs on connect for the same owner and target after 24h of inactivity.

`expired:false` in `session list` reflects the TTL only. A session can still be
dead on the server; then exec returns `session_unreachable` or `session_stale`
and you reconnect.

## Errors

| Error | Meaning | Fix |
| --- | --- | --- |
| `session_not_found` | unknown or closed sid | reconnect |
| `session_unreachable`, `session_stale` | tmux session or host is gone | reconnect, stop retrying the sid |
| `timeout` | wait window exceeded | check completion; see Timeouts |
| `command_status_unknown` | exec ended without a result | read the `seq` named in the hint before retrying |
| `stdin_pipe_unsupported` | input was piped without `--stdin` | add `--stdin` or upload with `transfer put` |
| `stdin_too_large` | more than 4 MiB piped | upload with `transfer put` |
| `job_not_found` | wrong `job_id` for this session | use the id `exec-async` returned |
| `dangerous_command_requires_confirmation` | destructive pattern | ask the user, then `--confirm-danger` |
| `command_not_allowed` | blocked by the session profile | report it |
