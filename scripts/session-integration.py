"""Exercise the real CLI and tmux on an isolated socket without network access."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import tarfile
import time

with tempfile.TemporaryDirectory() as root:
    home = Path(root)
    binary = home / "assh"
    subprocess.run(["go", "build", "-o", binary, "./cmd/assh"], check=True)
    tmux = shutil.which("tmux")
    assert tmux
    env = dict(PATH=root + ":" + os.environ["PATH"], HOME=root, SHELL="/bin/bash",
               ASSH_STATE_DIR=root + "/state", ASSH_CLIENT_ID="first")
    for name, body in {
        "tmux": '[[ "$1" = kill-window && -e "$HOME/refuse" ]] && exit 1; exec "' + tmux + '" -f /dev/null -S "$HOME/socket" "$@"',
        "ssh": '''echo "$*" >> "$HOME/args"
[[ -e "$HOME/offline" ]] && exit 255
if [[ "$1" = -tt ]]; then exec bash -s; fi
bash -c "${!#}" || exit $?
if [[ -e "$HOME/drop" && "$*" = *"tmux new-session"* ]]; then exit 255; fi''',
        "sudo": "exit 1",
    }.items():
        script = home / name
        script.write_text("#!/bin/bash\n" + body + "\n")
        script.chmod(0o700)
    for path in ["key", "key.pub"]:
        (home / path).touch()

    def call(*args, fail=False):
        proc = subprocess.run([binary, *args], env=env, cwd=root, text=True,
                              stdin=subprocess.DEVNULL, capture_output=True, timeout=90)
        assert bool(proc.returncode) == fail, (args, proc)
        return json.loads(proc.stdout or proc.stderr)

    def connect(*args, **kwargs):
        return call("connect", "-H", "demo.invalid", "-u", "test", "-i", str(home / "key"),
                    "--reuse", "-n", "task", *args, **kwargs)

    def sessions():
        return call("session", "list")["sessions"]

    def close(sid, **kwargs):
        return call("session", "close", "-s", sid, **kwargs)

    def live():
        return subprocess.run(["tmux", "list-sessions", "-F", "#S"], env=env,
                              capture_output=True, text=True).stdout.splitlines()

    try:
        sid = connect()["sid"]
        reused = connect()
        assert reused["sid"] == sid and "--seq SEQ" in reused["next_commands"]["read"]
        typo = call("session", "reed", "-s", sid, fail=True)
        assert "assh session read" in typo["hint"], typo
        single = call("exec", "--batch", "-H", "demo.invalid", "-u", "test", "--", "echo one; false")
        assert single["exit_code"] == 1 and call("read", "--id", single["output_id"])["content"].strip() == "one"
        assert len(live()) == 1
        env["ASSH_CLIENT_ID"] = "second"
        other = connect()["sid"]
        assert other != sid
        close(other)
        env["ASSH_CLIENT_ID"] = "first"
        meta = home / ".assh/sessions" / sid / "meta.json"
        assert meta.parent.stat().st_mode & 0o077 == 0
        meta.rename(home / "saved")
        close(sid, fail=True)
        assert len(sessions()) == 1 and len(live()) == 1
        (home / "saved").rename(meta)
        (home / "offline").touch()
        close(sid, fail=True)
        (home / "offline").unlink()
        assert close(sid)["closed"] and not live() and not sessions()
        assert not close(sid)["closed"]
        (home / "drop").touch()
        connect(fail=True)
        (home / "drop").unlink()
        pending, = sessions()
        assert pending["opening"] and live() == [pending["tmux_name"]]
        close(pending["sid"])
        call("session", "gc", "--older-than=-1h", fail=True)
        sid = connect("--ttl", "1s")["sid"]
        job = call("session", "exec-async", "-s", sid, "--", "sleep 60")
        time.sleep(2)
        assert not call("session", "gc", "--execute")["deleted"]
        assert len(live()) == 1
        cancel = ("session", "job-cancel", "-s", sid, "--job-id", job["job_id"])
        (home / "refuse").touch()
        call(*cancel, fail=True)
        (home / "refuse").unlink()
        assert call(*cancel)["status"] == "cancelled"
        close(sid)
        sid = connect("--ttl", "1s")["sid"]
        time.sleep(2)
        gc = call("session", "gc", "--execute")
        assert gc["deleted"] == [sid], gc
        assert not live() and not sessions()
        sid = connect()["sid"]
        assert call("session", "discover", "-s", sid)["sessions"][0]["registered"]
        call("session", "exec", "-s", sid, "--", "echo hello; echo diagnostic >&2")
        call("session", "export", "-s", sid, "--fetch")
        close(sid)
        archive = call("session", "export", "-s", sid)["archive"]
        with tarfile.open(archive) as tar:
            assert b"echo hello" in tar.extractfile("transcript.log").read()
            assert b"diagnostic" in tar.extractfile("outputs/seq-1-stderr-offset-0-limit-1000.json").read()
        for flags in [[], ["--force-pty"]]:
            sid = connect(*flags)["sid"]

            def run(command, *options, **kwargs):
                return call("session", "exec", "-s", sid, *options, "--", command, **kwargs)

            def read(seq):
                return call("session", "read", "--batch", "-s", sid, "--seq", str(seq))["content"].strip()

            assert run("export DEMO=ok")["rc"] == 0
            assert read(run('echo "$DEMO"')["seq"]) == "ok"
            assert "BatchMode=yes" in (home / "args").read_text().splitlines()[-1]
            assert run("false", "--after", "true")["rc"] == 1
            assert run("touch should-not-exist", "--before", "false")["rc"] == 1
            assert run("exit 7; touch should-not-exist")["rc"] == 7
            assert not (home / "should-not-exist").exists()
            pending = run("sleep 3; echo late; false", "-t", "1", fail=True)
            assert pending["error"] == "timeout" and pending["sid"] == sid
            time.sleep(3)
            page = call("session", "read", "-s", sid, "--seq", str(pending["seq"]))
            assert page["content"].strip() == "late" and page["rc"] == 1, page
            close(sid)
        sid = connect()["sid"]
        for seq in range(1, 101):
            result = call("session", "exec", "-s", sid, "-t", "15", "--", "true")
            assert result["seq"] == seq and result["rc"] == 0
        assert len(live()) == 1
        close(sid)
        targets = [call("session", "open", "-H", f"demo{i}.invalid")["sid"] for i in range(5)]
        assert len(live()) == 5
        for sid in targets:
            assert close(sid)["closed"]
        hosts = [f"demo{i}.invalid" for i in range(55)]
        flags = [flag for host in hosts for flag in ("-H", host)]
        fleet = call("fleet", "exec", *flags, "--", "yes sample | head -n 5000; echo last")
        assert [r["host"] for r in fleet["results"]] == hosts and not fleet["failed"]
        for result in fleet["results"]:
            assert result["truncated"] and result["stdout"].endswith("last\n")
            assert len(result["stdout"]) <= 8192
        assert call("audit", "--savings", "--host", "demo.invalid")["reads"] >= 4
        assert not live() and not sessions()
    finally:
        subprocess.run(["tmux", "kill-server"], env=env, capture_output=True)
