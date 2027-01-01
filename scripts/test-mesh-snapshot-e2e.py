#!/usr/bin/env python3
"""Exercise real isolated CodeBay daemons, never the installed daemon or user data."""
import argparse
import concurrent.futures
import json
import os
from pathlib import Path
import secrets
import socket
import sqlite3
import subprocess
import tempfile
import time
import urllib.request


def address():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return f"127.0.0.1:{s.getsockname()[1]}"


def wait_for(label, fn, timeout=45):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        try:
            if fn():
                return
        except (OSError, subprocess.SubprocessError, RuntimeError) as exc:
            last = exc
        time.sleep(0.25)
    raise AssertionError(f"{label}: timed out ({last})")


def exercise(args, relay_only):
    with tempfile.TemporaryDirectory(prefix="cbmesh-", dir="/tmp") as d:
        root = Path(d)
        procs = {}
        relay = None
        mode = "relay" if relay_only else "direct"
        addrs = [address() for _ in range(3)]
        subprocess.run([args.mesh, "init", *addrs], cwd=d, check=True)
        relay_addr = address()
        relay_key = secrets.token_hex(24)

        def env(i):
            home = str(root / str(i))
            return dict(os.environ, HOME=home, CODEBAY_DATA_DIR=home,
                        XDG_RUNTIME_DIR=home + "/run", XDG_DATA_HOME=home,
                        XDG_CACHE_HOME=home + "/cache")

        def rpc(i, method, **params):
            p = subprocess.run([args.daemon, "rpc", method, json.dumps(params)],
                               env=env(i), capture_output=True, text=True, timeout=12)
            try:
                answer = json.loads(p.stdout)
            except ValueError:
                raise RuntimeError(f"{method} on node {i}: {p.stderr[-300:]}")
            if p.returncode or "error" in answer:
                raise RuntimeError(f"{method} on node {i}: {answer.get('error', p.returncode)}")
            return answer["result"]

        def prepare(i):
            home = Path(env(i)["HOME"])
            home.mkdir()
            cfg = json.loads((root / "mesh-config" / f"node-{i}.json").read_text())
            if relay_only:
                cfg["Managed"] = True
                cfg["MeshRelayURL"] = "http://" + relay_addr
                cfg["MeshRelayKey"] = relay_key
                for peer in cfg["Peers"].values():
                    peer["Address" if "Address" in peer else "address"] = ""
                (home / "phone-pairing-relay.json").write_text(json.dumps({
                    "url": "http://" + relay_addr, "key": relay_key, "id": f"fixture-{i}"
                }))
                (home / "phone-pairing-relay.json").chmod(0o600)
            if i == 3:
                cfg["BoundedJoin"] = True
            (home / "mesh.json").write_text(json.dumps(cfg))
            (home / "mesh.json").chmod(0o600)

        def start(i):
            home = Path(env(i)["HOME"])
            with (home / "log").open("ab") as out:
                p = subprocess.Popen([args.daemon, "--daemon"], env=env(i),
                                     stdout=out, stderr=out)
            procs[i] = p
            wait_for(f"node {i} ready", lambda: p.poll() is None and
                     rpc(i, "channels.list") is not None)

        def stop(i):
            p = procs.pop(i)
            p.terminate()
            try:
                p.wait(timeout=15)
            except subprocess.TimeoutExpired:
                p.kill()
                p.wait()

        def channel(i, label):
            ch = rpc(i, "channels.create", name=label, project_key=f"test/{label}")
            msg = rpc(i, "channels.send", channel_id=ch["id"], text=f"e2e-{label}")
            assert msg["id"] % 256 == i, (i, msg["id"])
            return ch, msg

        def has(i, msg, label):
            return f"e2e-{label}" in json.dumps(
                rpc(i, "channels.messages.list", topic_id=msg["topic_id"]))

        def start_relay():
            with (root / "relay.log").open("ab") as out:
                p = subprocess.Popen([args.relay, "relay", "-listen", relay_addr],
                                     env=dict(os.environ, CODEBAY_RELAY_KEY=relay_key),
                                     stdout=out, stderr=out)
            def healthy():
                with urllib.request.urlopen("http://" + relay_addr + "/healthz", timeout=2) as r:
                    return r.status == 200
            wait_for("relay health", healthy)
            return p

        try:
            if relay_only:
                relay = start_relay()
            for i in (1, 2, 3):
                prepare(i)
            # Existing full-log workspace: old record already belongs to the
            # established journal, not a legacy seed filtered at activation.
            founder = Path(env(1)["HOME"])
            start(1)
            legacy = rpc(1, "channels.create", name="existing-full", project_key="test/legacy")
            older = rpc(1, "channels.send", channel_id=legacy["id"], text="e2e-older-legacy")
            recent = rpc(1, "channels.send", channel_id=legacy["id"], text="e2e-recent-legacy")
            stop(1)
            with sqlite3.connect(founder / "channels.sqlite") as db:
                db.execute("UPDATE channel_messages SET created_at=? WHERE id=?", (int(time.time() * 1000) - 30 * 86400000, older["id"]))
            start(1)
            start(2)
            wait_for("B imported existing full old history", lambda: has(2, older, "older-legacy"))
            wait_for("B imported recent history", lambda: has(2, recent, "recent-legacy"))
            first, m1 = channel(1, "founder")
            wait_for("B replicated A", lambda: has(2, m1, "founder"))
            wait_for("B confirmed founder full state", lambda: rpc(2,"mesh.topology").get("copies",0)>=2)
            stop(1)
            start(3)
            wait_for("C receives A-origin history from B without A", lambda: has(3, m1, "founder"))
            with sqlite3.connect(Path(env(3)["HOME"]) / "channels.sqlite") as db:
                assert db.execute("SELECT cutoff FROM mesh_snapshot_state").fetchone(), "C did not bootstrap snapshot from B"
                assert db.execute("SELECT count(*) FROM mesh_log WHERE omitted=1").fetchone()[0]>0, "no receipt persisted"
            assert has(3, recent, "recent-legacy") and not has(3, older, "older-legacy")
            assert has(2, older, "older-legacy"), "full B lost history"
            # C can relay new data and a later explicit reference hydrates the
            # exact old body through B while the original A remains offline.
            rpc(2, "channels.thread.open", channel_id=legacy["id"], message_id=older["id"])
            wait_for("C hydrates old referenced message through B", lambda: has(3, older, "older-legacy"))
            try:
                rpc(3, "channels.send", channel_id=first["id"], text="wrong-owner")
            except RuntimeError as exc:
                assert "another mesh node" in str(exc), exc
            else:
                raise AssertionError("replica accepted execution-owner write")
            if relay_only:
                relay.terminate()
                relay.wait(timeout=10)
                relay = None
            with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
                b = pool.submit(channel, 2, "server-b")
                c = pool.submit(channel, 3, "server-c")
                _, m2 = b.result()
                _, m3 = c.result()
            if relay_only:
                for node, msg, label in ((2, m3, "server-c"), (3, m2, "server-b")):
                    try:
                        present = has(node, msg, label)
                    except RuntimeError:
                        present = False
                    assert not present, "unexpected replication through stopped relay"
                relay = start_relay()
            wait_for("B sees C", lambda: has(2, m3, "server-c"))
            wait_for("C sees B", lambda: has(3, m2, "server-b"))
            stop(2)
            assert has(3, m1, "founder") and has(3, m2, "server-b")
            start(1)
            wait_for("founder catches up from C", lambda: has(1, m2, "server-b") and has(1, m3, "server-c"))
            start(2)
            stop(3)
            start(3)
            for i in (1, 2, 3):
                for msg, label in ((m1, "founder"), (m2, "server-b"), (m3, "server-c")):
                    wait_for(f"node {i} convergence after restart {label}", lambda: has(i, msg, label))
                    payload = json.dumps(rpc(i, "channels.messages.list", topic_id=msg["topic_id"]))
                    assert payload.count(f"e2e-{label}") == 1, (i, label)
                    assert "wrong-owner" not in payload
            failure = ", relay outage and recovery" if relay_only else ""
            print(f"PASS {mode}: 3 real daemons, bounded existing-workspace snapshot via B, old dependency hydration, founder offline, multi-origin writes, forwarding, owner guard, restart, dedup{failure}", flush=True)
        except BaseException:
            for i in (1, 2, 3):
                log = root / str(i) / "log"
                if log.exists():
                    print(f"node {i} log tail: {log.read_text(errors='replace')[-1500:]}", flush=True)
            raise
        finally:
            for i in list(procs):
                stop(i)
            if relay is not None:
                relay.terminate()
                relay.wait(timeout=10)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--daemon", required=True, type=lambda v: str(Path(v).resolve()))
    parser.add_argument("--mesh", required=True, type=lambda v: str(Path(v).resolve()))
    parser.add_argument("--relay", type=lambda v: str(Path(v).resolve()))
    parser.add_argument("--repeat", type=int, default=1)
    args = parser.parse_args()
    for _ in range(args.repeat):
        exercise(args, False)
        if args.relay:
            exercise(args, True)
