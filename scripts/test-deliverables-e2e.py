#!/usr/bin/env python3
"""Exercise result collection through real daemon + deterministic ACP + MCP.

All accounts, repositories, databases, keys and nodes are temporary fixtures.
No real model provider is called and no installed daemon is modified.
"""
import argparse
import base64
import hashlib
import io
import json
import os
import re
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
import zipfile


def reply(i, result=None, error=None):
    print(json.dumps(dict(jsonrpc="2.0", id=i, **({"error": error} if error else {"result": result or {}}))), flush=True)


def fixture():
    cwd = Path.cwd()
    servers = []
    turns = 0
    for line in sys.stdin:
        p = json.loads(line)
        method, args, ident = p.get("method"), p.get("params") or {}, p.get("id")
        if method == "initialize":
            reply(ident, {"protocolVersion": 1, "agentCapabilities": {"loadSession": True}})
        elif method in ("session/new", "session/load", "session/resume"):
            cwd = Path(args["cwd"])
            servers = args.get("mcpServers", [])
            reply(ident, {"sessionId": "fixture-session"})
        elif method == "session/prompt":
            # A real new-topic ACP task exercises the public MCP tool, rather
            # than fetching an artifact through a privileged test database.
            prompt=json.dumps(args)
            reuse=re.search(r"E2E_REUSE_KNOWLEDGE\s+([A-Za-z0-9:_-]+)",prompt)
            reject=re.search(r"E2E_REJECT_CROSS_GROUP\s+([A-Za-z0-9:_-]+)",prompt)
            if reuse or reject:
                srv=next(x for x in servers if x.get("name")=="codebay-channel")
                init={"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}
                def mcp(name, arguments):
                    call={"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":name,"arguments":arguments}}
                    proc=subprocess.run([srv["command"],*srv.get("args",[])],input=json.dumps(init)+"\n"+json.dumps(call)+"\n",text=True,capture_output=True,timeout=15,cwd=cwd)
                    result=next((json.loads(line) for line in proc.stdout.splitlines() if line.startswith("{") and json.loads(line).get("id")==2),None)
                    if not result:raise RuntimeError(f"MCP {name} no result: {proc.stderr[-400:]}")
                    return result
                kid=(reuse or reject).group(1)
                destination="reused.zip" if reuse else "denied.zip"
                downloaded_path=cwd/"codebay-inbox"/destination
                if reuse:
                    result=mcp("channel_search",{"scope":"channel","text":"Sprint Demo"})
                    assert not result.get("error") and not result["result"].get("isError"),result
                    decoded=json.loads(next(x["text"] for x in result["result"]["content"] if x.get("type")=="text"))
                    selected=next(x for x in decoded["items"] if x.get("knowledge_id")==kid and x.get("artifact"))
                    assert selected["artifact"]["digest"]
                downloaded=mcp("artifact_read",{"action":"download","knowledge_id":kid,"path":destination})
                failed=bool(downloaded.get("error") or downloaded.get("result",{}).get("isError"))
                if reuse:
                    assert not failed and downloaded_path.is_file(),downloaded
                    assert hashlib.sha256(downloaded_path.read_bytes()).hexdigest()==selected["artifact"]["digest"]
                    with zipfile.ZipFile(downloaded_path) as z:
                        assert any(x.endswith("style.css") for x in z.namelist()) and any(x.endswith("app.js") for x in z.namelist()),z.namelist()
                    answer="Cross-topic knowledge reused exact HTML bundle."
                else:
                    assert failed and not downloaded_path.exists(),downloaded
                    answer="Cross-group knowledge access rejected."
                print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":answer}}}}),flush=True)
                reply(ident,{"stopReason":"end_turn"});continue
            turns += 1
            (cwd / "README.md").write_text(f"before\nactual edit {turns}\n")
            (cwd / "obsolete.txt").unlink(missing_ok=True)
            demo = cwd / "demo"
            demo.mkdir(exist_ok=True)
            (demo / "index.html").write_text(f"<!doctype html><link rel='stylesheet' href='style.css'><h1>Demo {turns}</h1><script src='app.js'></script>")
            (demo / "style.css").write_text("h1 { color: green; }")
            (demo / "app.js").write_text("document.querySelector('h1').dataset.ready='yes';")
            (cwd / ".env").write_text("E2E_SENSITIVE_SHOULD_NOT_SYNC=fixture-only\n")
            # Publish the actual multi-file Demo through the same MCP tool agents use.
            for server in servers:
                if server.get("name") != "codebay-channel":
                    continue
                mode = os.environ.get("CODEBAY_DELIVERABLE_E2E_BASELINE")
                call = {"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"artifact_publish","arguments":{"path":"demo/index.html" if mode else "demo","kind":"file" if mode else "html_bundle","name":"Sprint Demo","text":"Real fixture preview"}}}
                init = {"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}
                proc = subprocess.run([server["command"], *server.get("args", [])], input=json.dumps(init)+"\n"+json.dumps(call)+"\n", text=True, capture_output=True, timeout=15, cwd=cwd)
                results = [json.loads(s) for s in proc.stdout.splitlines() if s.startswith("{")]
                found = [s for s in results if s.get("id") == 2]
                if not found or found[0].get("result",{}).get("isError") or found[0].get("error"):
                    raise RuntimeError(f"MCP fixture publication failed: {found or proc.stderr[-400:]}")
                if os.environ.get("CODEBAY_KNOWLEDGE_E2E") == "1":
                    large=cwd/"large-knowledge.bin"
                    large.write_bytes(b"KNOWLEDGE_SOURCE_ONLY_MARKER"*131072)
                    large_call={"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"artifact_publish","arguments":{"path":"large-knowledge.bin","kind":"file","name":"Large fixture bundle","text":"Large reusable source-only fixture"}}}
                    proc=subprocess.run([server["command"],*server.get("args",[])],input=json.dumps(init)+"\n"+json.dumps(large_call)+"\n",text=True,capture_output=True,timeout=15,cwd=cwd)
                    result=next((json.loads(x) for x in proc.stdout.splitlines() if x.startswith("{") and json.loads(x).get("id")==4),None)
                    if not result or result.get("error") or result.get("result",{}).get("isError"):
                        raise RuntimeError(f"MCP large source-only publication failed: {result or proc.stderr[-400:]}")
                # Exercise the genuine deferred collaboration path (not another
                # user message). Only the first member issues this assignment.
                dispatched=cwd.parent/"handoff-sent"
                if cwd.name=="fixture-work" and "E2E_DEFERRED_HANDOFF" in json.dumps(args) and not dispatched.exists():
                    dispatch={"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"member_dispatch","arguments":{"target":"reviewer","mode":"assign","text":"Complete the next step of this fixture request","immediate":False}}}
                    p=subprocess.run([server["command"],*server.get("args",[])],input=json.dumps(init)+"\n"+json.dumps(dispatch)+"\n",text=True,capture_output=True,timeout=15,cwd=cwd)
                    result=next((json.loads(x) for x in p.stdout.splitlines() if x.startswith("{") and json.loads(x).get("id")==3),None)
                    if not result or result.get("error") or result.get("result",{}).get("isError"):
                        raise RuntimeError(f"MCP fixture dispatch failed: {result or p.stderr[-400:]}")
                    dispatched.touch()
                break
            else:
                raise RuntimeError("MCP server not attached")
            print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"fixture-session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Implemented the fixture demo; actual workspace files modified."}}}}), flush=True)
            reply(ident, {"stopReason":"end_turn"})
        elif ident is not None:
            reply(ident)


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return f"127.0.0.1:{s.getsockname()[1]}"


def wait(label, fn, timeout=50):
    deadline = time.monotonic()+timeout
    last = None
    while time.monotonic() < deadline:
        try:
            value = fn()
            if value:
                return value
        except (RuntimeError, OSError, subprocess.SubprocessError) as e:
            last=e
        time.sleep(.25)
    raise AssertionError(f"{label}: timeout ({last})")


def run(args, relay_only=False):
    with tempfile.TemporaryDirectory(prefix="cbdeliverables-", dir="/tmp") as tmp:
        home = Path(tmp)
        work = home / "fixture-work"
        work.mkdir()
        (work / "README.md").write_text("before\n")
        (work / "obsolete.txt").write_text("remove me\n")
        if args.git:
            subprocess.run(["git", "init", "-q", str(work)], check=True)
            subprocess.run(["git", "-C", str(work), "add", "README.md", "obsolete.txt"], check=True)
            subprocess.run(["git", "-C", str(work), "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "baseline"], check=True)
        bin_dir = home / "bin"
        bin_dir.mkdir()
        launcher = bin_dir / "npx"
        launcher.write_text(f'#!/bin/sh\nexec "{sys.executable}" "{Path(__file__).resolve()}" --agent-fixture\n')
        launcher.chmod(0o700)
        nodes = {}
        # Legacy-upgrade intentionally uses the real archived old binary and
        # its own disposable DB, never the user's installed app or data.
        legacy_mode = bool(args.baseline or args.upgrade_from)
        standalone = legacy_mode
        daemon_binary = args.upgrade_from or args.daemon
        relay = None
        relay_addr = port()
        relay_key = secrets.token_hex(24)
        mesh_addrs = [port() for _ in range(3)]
        if not standalone:
            subprocess.run([args.mesh, "init", *mesh_addrs], cwd=tmp, check=True)

        def env(i):
            root = str(home / str(i))
            return dict(os.environ, HOME=root, CODEBAY_DATA_DIR=root, XDG_RUNTIME_DIR=root+"/run", XDG_DATA_HOME=root, XDG_CACHE_HOME=root+"/cache", CODEBAY_DELIVERABLE_E2E_BASELINE="1" if legacy_mode else "", CODEBAY_KNOWLEDGE_E2E="1" if args.knowledge else "", PATH=str(bin_dir)+os.pathsep+os.environ.get("PATH", "/usr/bin:/bin"))

        def rpc(i, method, **params):
            p = subprocess.run([daemon_binary, "rpc", method, json.dumps(params)], env=env(i), capture_output=True, text=True, timeout=20)
            try:
                result=json.loads(p.stdout)
            except ValueError:
                raise RuntimeError(f"{method}: {p.stderr[-500:]}")
            if p.returncode or "error" in result:
                raise RuntimeError(f"{method}: {result.get('error',p.returncode)}")
            return result["result"]

        def prepare(i):
            root = Path(env(i)["HOME"])
            root.mkdir()
            if not standalone:
                cfg=json.loads((home/"mesh-config"/f"node-{i}.json").read_text())
                if relay_only:
                    cfg.update(Managed=True,MeshRelayURL="http://"+relay_addr,MeshRelayKey=relay_key)
                    for peer in cfg["Peers"].values():
                        peer["Address" if "Address" in peer else "address"]=""
                    relay_config=root/"phone-pairing-relay.json"
                    relay_config.write_text(json.dumps({"url":"http://"+relay_addr,"key":relay_key,"id":f"fixture-{i}"}))
                    relay_config.chmod(0o600)
                (root/"mesh.json").write_text(json.dumps(cfg)); (root/"mesh.json").chmod(0o600)

        def start(i):
            with (Path(env(i)["HOME"])/"log").open("ab") as logfile:
                nodes[i]=subprocess.Popen([daemon_binary,"--daemon"],env=env(i),stdout=logfile,stderr=logfile)
            wait(f"node {i} start",lambda: nodes[i].poll() is None and rpc(i,"channels.list") is not None)

        def stop(i):
            p=nodes.pop(i); p.terminate()
            try:p.wait(timeout=15)
            except subprocess.TimeoutExpired:p.kill();p.wait()

        def start_relay():
            with (home/"relay.log").open("ab") as out:
                p=subprocess.Popen([args.relay,"relay","-listen",relay_addr],env=dict(os.environ,CODEBAY_RELAY_KEY=relay_key),stdout=out,stderr=out)
            def ready():
                with urllib.request.urlopen("http://"+relay_addr+"/healthz",timeout=2) as r:return r.status==200
            wait("relay health",ready)
            return p

        try:
            if relay_only:relay=start_relay()
            for i in ((1,) if standalone else (1,2,3)):prepare(i)
            start(1)
            if not standalone:start(2)
            group=rpc(1,"channels.create",name="成果验收",project_key="fixture",isolation_mode="shared")
            gid=group["id"]
            member=rpc(1,"channels.member.add",channel_id=gid,handle="fixture",display_name="Fixture Developer",agent_kind="codex",work_dir=str(work),enabled=True,auto_approve=True)
            sent=rpc(1,"channels.send",channel_id=gid,text="@fixture create actual demo",members=[member["id"]])
            tid=sent["topic_id"]
            def complete():
                return "Implemented the fixture demo" in json.dumps(rpc(1,"channels.messages.list",topic_id=tid))
            wait("real ACP turn ended",complete)
            assert (work/"demo/index.html").exists() and not (work/"obsolete.txt").exists()
            if legacy_mode:
                wait("published file",lambda: rpc(1,"channels.workspace.artifacts",topic_id=tid))
                if args.baseline:
                    print("PASS baseline actual ACP turn + MCP artifact",flush=True);return
                def field(row,key,default=None):
                    return next((v for k,v in row.items() if k.replace("_","").lower()==key.replace("_","").lower()),default)
                def old_reply(message_id):
                    return next((x for x in rpc(1,"channels.messages.list",topic_id=tid) if x.get("trigger_id")==message_id and x.get("sender_type")=="member" and x.get("status")=="done" and "Implemented the fixture demo" in x.get("text","")),None)
                reply1=wait("first old actual reply",lambda:old_reply(sent["id"]))
                long_request="@fixture second independent request " + "detailed requirements; "*180
                second=rpc(1,"channels.send",channel_id=gid,topic_id=tid,text=long_request,members=[member["id"]])
                reply2=wait("second old actual reply",lambda:old_reply(second["id"]))
                files=rpc(1,"channels.workspace.artifacts",topic_id=tid)
                old_file=next(x for x in files if field(x,"name")=="Sprint Demo")
                manual=home/"manual.txt";manual.write_text("manual published independently")
                rpc(1,"channels.workspace.publishFile",group_id=gid,topic_id=tid,name="manual.txt",path=str(manual))
                stop(1);daemon_binary=args.daemon;legacy_mode=False;start(1)
                def legacy_stages():
                    rows=rpc(1,"channels.deliverables.list",channel_id=gid,topic_id=tid)["items"]
                    return rows if len([x for x in rows if x.get("kind")=="stage"])>=2 else None
                rows=wait("legacy upgrade reconstructs tasks",legacy_stages)
                groups={x["request_message_id"]:x for x in rows if x.get("kind")=="stage"}
                assert set(groups)=={sent["id"],second["id"]},groups
                assert any(x.get("kind")=="artifact" and any(a.get("name")=="manual.txt" for a in x.get("artifacts",[])) for x in rows),rows
                for request,original_reply in ((sent,reply1),(second,reply2)):
                    card=groups[request["id"]]
                    assert card.get("audit_count")==0 and card.get("reply_count",0)>=1 and card.get("coverage")=="historical_reply_only",card
                    assert card.get("task_status") in ("completed","answered"),card
                    exact=rpc(1,"channels.deliverables.list",channel_id=gid,topic_id=tid,message_id=request["id"])["items"]
                    assert len(exact)==1 and exact[0]["id"]==card["id"],exact
                    children=rpc(1,"channels.deliverables.list",channel_id=gid,topic_id=tid,stage_id=card["stage_id"])["items"]
                    assert any(x["kind"]=="reply" and x["message_id"]==original_reply["id"] for x in children),children
                    assert any(x["kind"]=="artifact" for x in children),children
                    assert all(not x.get("changes") for x in children),"pretended to audit legacy code"
                    assert len(card.get("request_title",""))<=181 and 0<len(card.get("request_excerpt",""))<=1024 and not card.get("request_text"),card
                    if request["id"]==second["id"]:
                        assert len(card["request_excerpt"])<len(long_request) and long_request.startswith(card["request_excerpt"]),card
                        full=exact[0].get("request_text","")
                        assert 0<len(full.encode())<=4096 and long_request.startswith(full),exact[0]
                        assert exact[0].get("request_text_truncated")== (full!=long_request),exact[0]
                def old_knowledge():
                    out=rpc(1,"channels.knowledge.list",channel_id=gid,active_only=True)
                    out=out.get("items",[]) if isinstance(out,dict) else (out or [])
                    roots={x.get("source_msg_id") for x in out if x.get("automatic") and not x.get("artifact")}
                    return out if {sent["id"],second["id"]} <= roots else None
                historical=wait("bounded historical group snapshot from reliable legacy artifacts",old_knowledge)
                assert not any(x.get("automatic") and "manual.txt" in x.get("title","") for x in historical),historical
                assert any(x.get("artifact") and x["artifact"]["digest"]==field(old_file,"digest") for x in historical),historical
                chunk=rpc(1,"channels.deliverables.artifactBlob",channel_id=gid,topic_id=tid,id=field(old_file,"id"),version=field(old_file,"version"),hash=field(old_file,"digest"),offset=0,limit=131072)
                assert chunk["done"] and hashlib.sha256(base64.b64decode(chunk["data"])).hexdigest()==field(old_file,"digest")
                new=rpc(1,"channels.send",channel_id=gid,topic_id=tid,text="@fixture new audited request",members=[member["id"]])
                def new_stage():
                    x=next((v for v in rpc(1,"channels.deliverables.list",channel_id=gid,topic_id=tid)["items"] if v.get("request_message_id")==new["id"] and v["kind"]=="stage"),None)
                    return x if x and x.get("status")=="done" and x.get("audit_count",0)>=1 else None
                wait("new request on upgraded daemon captured real evidence",new_stage)
                print("PASS legacy upgrade actual old ACP two tasks + old files, bounded long request, exact task/stage routing, manual file independent, historical reusable knowledge, no invented Diff, new actual audit",flush=True);return
            def items(i):return rpc(i,"channels.deliverables.list",channel_id=gid,topic_id=tid,view="turns")["items"]
            def stages(i):return rpc(i,"channels.deliverables.list",channel_id=gid,topic_id=tid)["items"]
            def stage(i, request_id):return next((x for x in stages(i) if x["kind"]=="stage" and x.get("request_message_id")==request_id),None)
            def turn(i):return next((x for x in items(i) if x["kind"]=="turn" and x.get("changes")),None)
            result=wait("first immutable audit result",lambda:turn(1))
            first_id=result["id"]
            def first_turn(i):return next((x for x in items(i) if x["id"]==first_id),None)
            first_stage=wait("first request groups into a stage",lambda:stage(1,sent["id"]))
            assert first_id in first_stage["result_ids"], first_stage
            if args.knowledge:
                def knowledge_rows(i):
                    out=rpc(i,"channels.knowledge.list",channel_id=gid,active_only=True)
                    return out.get("items",[]) if isinstance(out,dict) else (out or [])
                def candidate(i):
                    return next((x for x in knowledge_rows(i) if x.get("artifact") and "Sprint Demo" in json.dumps(x)),None)
                reusable=wait("group auto-knowledge of completed published demo",lambda:candidate(1))
                kid=reusable.get("id",reusable.get("knowledge_id"))
                assert kid and reusable.get("automatic"),reusable
                def snapshot_row(i):
                    return next((x for x in knowledge_rows(i) if x.get("automatic") and not x.get("artifact") and x.get("source_msg_id")==sent["id"]),None)
                snapshot=wait("meaningful completed stage has reusable snapshot",lambda:snapshot_row(1))
                assert len(snapshot.get("content","").encode())<=8192 and "README.md" in snapshot.get("content",""),snapshot
                wait("auto group knowledge metadata on replica",lambda:candidate(2))
                def large_knowledge(i):
                    return next((x for x in knowledge_rows(i) if x.get("artifact") and "Large fixture bundle" in json.dumps(x)),None)
                local_large=wait("source-only knowledge recorded",lambda:large_knowledge(1))
                peer_large=wait("source-only knowledge metadata replicated",lambda:large_knowledge(2))
                la=local_large["artifact"];pa=peer_large["artifact"]
                assert la["source_only"] and la["local_available"] and pa["source_only"] and not pa["local_available"] and pa["size"]>2*1024*1024,peer_large
                local_chunk=rpc(1,"channels.deliverables.artifactBlob",channel_id=gid,topic_id=la.get("topic_id",tid),id=la["id"],version=la["version"],hash=la["digest"],offset=0,limit=4096)
                assert base64.b64decode(local_chunk["data"]).startswith(b"KNOWLEDGE_SOURCE_ONLY_MARKER")
                try:
                    rpc(2,"channels.deliverables.artifactBlob",channel_id=gid,topic_id=pa.get("topic_id",tid),id=pa["id"],version=pa["version"],hash=pa["digest"],offset=0,limit=4096)
                    raise AssertionError("knowledge inadvertently replicated large body")
                except RuntimeError:
                    pass
                # New independent topic with the same member consumes the old
                # topic's exact artifact by knowledge_id through actual MCP.
                next_topic=rpc(1,"channels.topic.create",channel_id=gid,title="Reuse design from history")
                reuse_tid=next_topic["id"]
                rpc(1,"channels.send",channel_id=gid,topic_id=reuse_tid,text=f"@fixture E2E_REUSE_KNOWLEDGE {kid}",members=[member["id"]])
                wait("actual new topic consumes reusable bundle",lambda:"Cross-topic knowledge reused exact HTML bundle." in json.dumps(rpc(1,"channels.messages.list",topic_id=reuse_tid)))
                assert (work/"codebay-inbox"/"reused.zip").exists()
                # A different group's Agent gets the same knowledge ID but
                # must not be allowed to read it (no arbitrary cross-topic ID).
                other=rpc(1,"channels.create",name="Other fixture group",project_key="other",isolation_mode="shared")
                other_dir=home/"other-work";other_dir.mkdir()
                om=rpc(1,"channels.member.add",channel_id=other["id"],handle="fixture",display_name="Other member",agent_kind="codex",work_dir=str(other_dir),enabled=True,auto_approve=True)
                omessage=rpc(1,"channels.send",channel_id=other["id"],text=f"@fixture E2E_REJECT_CROSS_GROUP {kid}",members=[om["id"]])
                wait("actual other group denied",lambda:"Cross-group knowledge access rejected." in json.dumps(rpc(1,"channels.messages.list",topic_id=omessage["topic_id"])))
                assert not (other_dir/"codebay-inbox"/"denied.zip").exists()
                stop(1);start(3)
                third=wait("auto group knowledge forwarded without founder",lambda:candidate(3))
                assert third.get("id",third.get("knowledge_id"))==kid and third["artifact"]["digest"]==reusable["artifact"]["digest"]
                ref=third["artifact"]
                chunk=rpc(3,"channels.deliverables.artifactBlob",channel_id=gid,topic_id=ref.get("topic_id",tid),id=ref["id"],version=ref["version"],hash=ref["digest"],offset=0,limit=131072)
                assert chunk["done"] and hashlib.sha256(base64.b64decode(chunk["data"])).hexdigest()==ref["digest"]
                third_large=wait("third node only receives large knowledge reference",lambda:large_knowledge(3))
                assert third_large["artifact"]["source_only"] and not third_large["artifact"]["local_available"] and third_large["artifact"]["digest"]==la["digest"]
                print(f"PASS {'relay' if relay_only else 'direct'}: automatic group knowledge, actual cross-topic MCP download, cross-group denial, replicated metadata/small files with founder offline, large source-only knowledge",flush=True);return
            changes={c["path"]:c for c in result["changes"]}
            assert {"README.md","obsolete.txt","demo/index.html","demo/style.css","demo/app.js"} <= set(changes), changes.keys()
            assert ".env" not in changes, "sensitive file appeared in auto audit"
            def body(i,r,hash_):
                offset=0; data=bytearray()
                while True:
                    page=rpc(i,"channels.deliverables.blob",channel_id=gid,topic_id=tid,deliverable_id=r["id"],hash=hash_,offset=offset,limit=8192)
                    data.extend(base64.b64decode(page["data"]));offset=page.get("next_offset",len(data))
                    if page["done"]:break
                assert hashlib.sha256(data).hexdigest()==hash_
                return bytes(data)
            before=changes["README.md"]["before_blob"]
            after=changes["README.md"]["after_blob"]
            assert body(1,result,before)==b"before\n"
            assert b"actual edit" in body(1,result,after)
            # Large outcomes remain source-only. Metadata can replicate, not bytes.
            large = home / "large-result.bin"
            big_bytes = b"E2E_LARGE_SOURCE_ONLY_MARKER" * 131072
            large.write_bytes(big_bytes)
            assert len(big_bytes)>2*1024*1024
            rpc(1,"channels.workspace.publishFile",group_id=gid,topic_id=tid,name="large-result.bin",path=str(large))
            def field(row,key,default=None):
                return next((v for k,v in row.items() if k.replace("_","").lower()==key.replace("_","").lower()),default)
            def large_artifact(i):
                return next((x for x in rpc(i,"channels.workspace.artifacts",topic_id=tid) if field(x,"name")=="large-result.bin"),None)
            original_large=wait("source-only artifact recorded",lambda:large_artifact(1))
            assert field(original_large,"source_only") is True, original_large
            def read_artifact(i,row):
                data=bytearray();offset=0
                while True:
                    chunk=rpc(i,"channels.deliverables.artifactBlob",channel_id=gid,topic_id=tid,id=field(row,"id"),version=field(row,"version"),hash=field(row,"digest"),offset=offset,limit=131072)
                    data.extend(base64.b64decode(chunk["data"]));offset=chunk["next_offset"]
                    if chunk["done"]:break
                assert hashlib.sha256(data).hexdigest()==field(row,"digest")
                return bytes(data)
            assert hashlib.sha256(read_artifact(1,original_large)).digest()==hashlib.sha256(big_bytes).digest()
            remote_large=wait("large artifact metadata on B",lambda:large_artifact(2))
            assert field(remote_large,"source_only") is True and field(remote_large,"source_node")==1
            try:
                data=read_artifact(2,remote_large)
                assert not data,"large body replicated unexpectedly"
            except RuntimeError:
                pass
            phase=rpc(1,"channels.deliverables.milestone",channel_id=gid,topic_id=tid,title="Phase 1",summary="Actual demo and audit",result_ids=[result["id"]])
            assert phase["id"]
            wait("replica sees result and milestone",lambda: turn(2) and any(x["id"]==phase["id"] for x in items(2)))
            wait("replica immutable blob",lambda:body(2,first_turn(2),after)==body(1,result,after))
            # A second request addresses two independently running real ACP members.
            # Their output is grouped by request ID, not chronological proximity.
            work2=home/"fixture-work2";work2.mkdir()
            (work2/"README.md").write_text("second member baseline\n")
            (work2/"obsolete.txt").write_text("remove me\n")
            if args.git:
                subprocess.run(["git","init","-q",str(work2)],check=True)
                subprocess.run(["git","-C",str(work2),"add","README.md","obsolete.txt"],check=True)
                subprocess.run(["git","-C",str(work2),"-c","user.name=Fixture","-c","user.email=fixture@example.invalid","commit","-qm","baseline"],check=True)
            member2=rpc(1,"channels.member.add",channel_id=gid,handle="reviewer",display_name="Fixture Reviewer",agent_kind="codex",work_dir=str(work2),enabled=True,auto_approve=True)
            sent2=rpc(1,"channels.send",channel_id=gid,topic_id=tid,text="@fixture @reviewer create actual demo together",members=[member["id"],member2["id"]])
            def settled(i):
                x=stage(i,sent2["id"])
                return x if x and x.get("turn_count")==2 and x.get("status")=="done" else None
            second_stage=wait("two agents complete one request stage",lambda:settled(1))
            assert first_stage["id"]!=second_stage["id"] and first_id not in second_stage["result_ids"]
            stage_key=second_stage.get("stage_id",second_stage["id"])
            detail=rpc(1,"channels.deliverables.list",channel_id=gid,topic_id=tid,stage_id=stage_key)["items"]
            assert {x["member_id"] for x in detail if x["kind"]=="turn"}=={member["id"],member2["id"]},detail
            wait("replica sees second stage",lambda:settled(2))
            sent3=rpc(1,"channels.send",channel_id=gid,topic_id=tid,text="@fixture E2E_DEFERRED_HANDOFF",members=[member["id"]])
            def handed_off(i):
                x=stage(i,sent3["id"])
                return x if x and x.get("turn_count")==2 and x.get("status")=="done" else None
            handoff_stage=wait("actual Agent MCP deferred handoff is one stage",lambda:handed_off(1))
            assert (home/"handoff-sent").exists() and handoff_stage["id"] not in (first_stage["id"],second_stage["id"])
            handoff_detail=rpc(1,"channels.deliverables.list",channel_id=gid,topic_id=tid,stage_id=handoff_stage["stage_id"])["items"]
            assert {x["member_id"] for x in handoff_detail if x["kind"]=="turn"}=={member["id"],member2["id"]},handoff_detail
            wait("replica sees collaboration stage",lambda:handed_off(2))
            stop(1)
            start(3)
            replica=wait("new node reads result from server B without founder",lambda:first_turn(3))
            assert body(3,replica,before)==b"before\n"
            assert b"actual edit" in body(3,replica,after)
            assert any(x["id"]==phase["id"] for x in items(3))
            third_stage=wait("third node reconstructs request stage without source",lambda:settled(3))
            assert third_stage["id"]==second_stage["id"]
            assert wait("third node sees handoff stage",lambda:handed_off(3))["id"]==handoff_stage["id"]
            third_large=wait("large metadata forwarded without source",lambda:large_artifact(3))
            assert field(third_large,"source_only") is True
            try:
                assert not read_artifact(3,third_large), "third node unexpectedly holds large artifact body"
            except RuntimeError:
                pass
            # Real message file links also resolve captured versions from B/C.
            preview=rpc(3,"channels.file.preview",channel_id=gid,topic_id=tid,message_id=replica["message_id"],path="README.md")
            assert preview.get("source")=="deliverable" and "actual edit" in preview.get("text", "")
            files=rpc(3,"channels.workspace.artifacts",topic_id=tid)
            bundle=next(x for x in files if field(x,"kind")=="html_bundle")
            z=rpc(3,"channels.workspace.readArtifact",topic_id=tid,id=field(bundle,"id"),version=field(bundle,"version"))
            with zipfile.ZipFile(io.BytesIO(base64.b64decode(z["data"]))) as f:
                assert any(name.endswith("index.html") for name in f.namelist()) and any(name.endswith("style.css") for name in f.namelist())
                assert not any(name.endswith(".env") for name in f.namelist())
            print(f"PASS {'relay' if relay_only else 'direct'} {'Git' if args.git else 'non-Git'}: real ACP, request stages with multiple agents and MCP handoff, MCP multi-file HTML, before/after blobs, milestone, offline founder, third-node forwarding, exact file-link preview, source-only large metadata, sensitive-file exclusion",flush=True)
        except BaseException:
            for i in (1,2,3):
                p=home/str(i)/"log"
                if p.exists():print(f"node {i} log tail:\n{p.read_text(errors='replace')[-3000:]}",flush=True)
            raise
        finally:
            for i in list(nodes):stop(i)
            if relay is not None:relay.terminate();relay.wait(timeout=10)


if __name__ == "__main__":
    if "--agent-fixture" in sys.argv:
        fixture();sys.exit()
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--daemon",required=True,type=lambda s:str(Path(s).resolve()))
    p.add_argument("--mesh",type=lambda s:str(Path(s).resolve()))
    p.add_argument("--relay",type=lambda s:str(Path(s).resolve()))
    p.add_argument("--baseline",action="store_true")
    p.add_argument("--upgrade-from",type=lambda s:str(Path(s).resolve()),help="Run old standalone binary then upgrade the same fixture DB")
    p.add_argument("--git",action="store_true")
    p.add_argument("--knowledge",action="store_true",help="exercise automatic group knowledge and cross-topic reuse")
    a=p.parse_args()
    run(a)
    if a.relay and not a.baseline and not a.upgrade_from:run(a,True)
