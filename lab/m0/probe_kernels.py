"""Opt-in smoke probes for installed CLIs using isolated macOS homes and a local streaming fixture.

No real API credentials, commercial endpoints or project workspaces are used.
This tests process/transport contracts, not actual reasoning or production isolation.
"""

import argparse
import json
import os
import queue
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
from contextlib import contextmanager
from pathlib import Path

from probe_server import HOLD, MARK, LocalModel


class Failure(RuntimeError):
    pass


def require(ok, name):
    if not ok:
        raise Failure(name)


def environment(home, server):
    env = {
        "HOME": str(home),
        "USERPROFILE": str(home),
        "TMPDIR": str(home),
        "PATH": os.environ["PATH"],
        "LANG": "en_US.UTF-8",
        "XDG_CONFIG_HOME": str(home / "config"),
        "XDG_DATA_HOME": str(home / "data"),
        "XDG_CACHE_HOME": str(home / "cache"),
        "CODEX_HOME": str(home / "codex"),
        "CLAUDE_CONFIG_DIR": str(home / "claude"),
        "PI_CODING_AGENT_DIR": str(home / "pi"),
        "DSH_HOME": str(home / "dsh"),
        "NO_PROXY": "127.0.0.1,localhost",
        "DISABLE_TELEMETRY": "1",
        "PI_SKIP_VERSION_CHECK": "1",
        "DSH_PERMISSION_MODE": "read-only",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "1",
        "DEEPSEEK_API_KEY": "local-fixture",
        "DEEPSEEK_BASE_URL": server.url,
        "ANTHROPIC_BASE_URL": server.url,
        "ANTHROPIC_API_KEY": "local-fixture",
        "M0_TEST_KEY": "local-fixture",
    }
    for name in ("codex", "claude", "pi", "dsh", "work"):
        (home / name).mkdir()
    (home / "codex/config.toml").write_text(
        f'''model_provider = "lab"
model = "m0-local"
approval_policy = "on-request"
sandbox_mode = "read-only"
[model_providers.lab]
name = "M0"
base_url = "{server.url}/v1"
wire_api = "responses"
env_key = "M0_TEST_KEY"
''',
        encoding="utf-8",
    )
    (home / "pi/models.json").write_text(
        json.dumps(
            {
                "providers": {
                    "lab": {
                        "baseUrl": server.url + "/v1",
                        "api": "openai-completions",
                        "apiKey": "local-fixture",
                        "models": [
                            {
                                "id": "m0-local",
                                "name": "M0",
                                "contextWindow": 64000,
                                "maxTokens": 1024,
                            }
                        ],
                    }
                }
            }
        )
    )
    return env


def guard(home, server):
    if sys.platform != "darwin" or not Path("/usr/bin/sandbox-exec").is_file():
        raise Failure("no_supported_offline_guard")
    # The OS, not just proxy environment variables, restricts outbound connections.
    profile = f"""(version 1)
(allow default)
(deny network*)
(allow network-outbound (remote tcp "localhost:{server.server_port}"))
(deny file-write*)
(allow file-write* (subpath {json.dumps(str(home))}) (literal "/dev/null"))
(deny file-read* (subpath {json.dumps(str(Path.home() / ".ssh"))})
                 (subpath {json.dumps(str(Path.home() / ".superagent"))})
                 (subpath {json.dumps(str(Path.home() / ".claude"))})
                 (subpath {json.dumps(str(Path.home() / ".codex"))})
                 (subpath {json.dumps(str(Path.home() / "Library" / "Keychains"))}))
"""
    return ["/usr/bin/sandbox-exec", "-p", profile]


class Stream:
    def __init__(self, proc, server):
        self.p = proc
        self.server = server
        self.q = queue.Queue()
        self.seen = []
        self.paused = False
        self.reader = threading.Thread(target=self.read, daemon=True)
        self.reader.start()

    def read(self):
        for line in self.p.stdout:
            try:
                item = json.loads(line)
            except ValueError:
                continue
            if isinstance(item, dict):
                self.q.put(item)
        self.q.put(None)

    def send(self, obj):
        self.p.stdin.write(json.dumps(obj) + "\n")
        self.p.stdin.flush()

    def rpc(self, op, params, number=None):
        body = dict(jsonrpc="2.0", method=op, params=params)
        if number is not None:
            body["id"] = number
        self.send(body)

    def wait(self, predicate, label, timeout=15):
        stop = time.monotonic() + timeout
        while time.monotonic() < stop:
            try:
                obj = self.q.get(timeout=max(0.01, stop - time.monotonic()))
            except queue.Empty:
                break
            if obj is None:
                raise Failure("exit_before_" + label)
            self.seen.append(obj)
            if obj.get("method") and "id" in obj:
                # Decline any unexpected server request including a permission request.
                self.send(
                    dict(
                        jsonrpc="2.0",
                        id=obj["id"],
                        error={"code": -32601, "message": "disabled in fixture"},
                    )
                )
            if predicate(obj):
                return obj
        raise Failure("timeout_" + label)

    def result(self, number):
        obj = self.wait(
            lambda e: e.get("id") == number and "method" not in e, "reply_" + str(number)
        )
        require("result" in obj, "rpc_error_" + str(number))
        return obj["result"]

    def pending(self):
        require(self.server.pending.wait(12), "no_second_inference")
        # Only suspend our own isolated process group. This is not a protocol
        # checkpoint and says nothing about pausing a remote model provider.
        os.killpg(self.p.pid, signal.SIGSTOP)
        try:
            until = time.monotonic() + 2
            while time.monotonic() < until:
                pid, status = os.waitpid(self.p.pid, os.WUNTRACED | os.WNOHANG)
                if pid and os.WIFSTOPPED(status):
                    self.paused = True
                    return
                time.sleep(0.01)
            raise Failure("not_stopped")
        finally:
            os.killpg(self.p.pid, signal.SIGCONT)


@contextmanager
def launch(cmd, home, server):
    env = environment(home, server)
    prefix = guard(home, server)
    with (home / "stderr").open("w+", encoding="utf-8") as logs:
        p = subprocess.Popen(
            prefix + cmd,
            cwd=home / "work",
            env=env,
            start_new_session=True,
            stdout=subprocess.PIPE,
            stdin=subprocess.PIPE,
            stderr=logs,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
        stream = Stream(p, server)
        try:
            yield stream
        finally:
            if server.pending.is_set():
                server.disconnected.wait(2)
            server.release.set()
            try:
                p.stdin.close()
            except BrokenPipeError:
                pass
            try:
                p.wait(timeout=2)
            except subprocess.TimeoutExpired:
                os.killpg(p.pid, signal.SIGTERM)
                try:
                    p.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    os.killpg(p.pid, signal.SIGKILL)
                    p.wait(timeout=3)
            stream.reader.join(2)
            p.stdout.close()


def codex(cli, home, server, info):
    with launch([cli, "app-server", "--stdio"], home, server) as s:
        s.rpc("initialize", dict(clientInfo=dict(name="m0_probe", version="1.0.0")), 1)
        s.result(1)
        s.rpc("initialized", {})
        info["handshake"] = True
        s.rpc(
            "thread/start",
            dict(
                cwd=str(home / "work"),
                model="m0-local",
                modelProvider="lab",
                approvalPolicy="on-request",
                sandbox="read-only",
                ephemeral=True,
            ),
            2,
        )
        thread = s.result(2)
        tid = thread["thread"]["id"]
        info["restriction"] = thread.get("sandbox", {}).get("type", "unverified")

        def begin(text, n):
            s.rpc("turn/start", dict(threadId=tid, input=[dict(type="text", text=text)]), n)
            return s.result(n)["turn"]["id"]

        t = begin("Synthetic result, no tools", 3)

        def terminal(t):
            event = s.wait(
                lambda x: x.get("method") == "turn/completed" and x["params"]["turn"]["id"] == t,
                "turn_end",
            )
            return event["params"]["turn"]["status"]

        require(terminal(t) == "completed", "bad_terminal")
        require(any(MARK in str(e.get("params", "")) for e in s.seen), "no_output")
        info["output"] = True
        t = begin(HOLD, 4)
        s.pending()
        s.rpc("turn/interrupt", dict(threadId=tid, turnId=t), 5)
        require(terminal(t) == "interrupted", "no_interrupt")
        info["os_pause"] = s.paused
        info["cancel"] = True


def pi(cli, home, server, info):
    args = [
        cli,
        "--mode",
        "rpc",
        "--no-session",
        "--no-tools",
        "--no-extensions",
        "--no-skills",
        "--no-mcp",
        "--no-context-files",
        "--no-prompt-templates",
        "--provider",
        "lab",
        "--model",
        "m0-local",
    ]
    with launch(args, home, server) as s:
        s.send(dict(type="get_state", id="initial"))
        require(s.wait(lambda x: x.get("id") == "initial", "initial").get("success"), "pi_state")
        info["handshake"] = True
        s.send(dict(type="prompt", message="Synthetic result, no tools", id="first"))
        s.wait(lambda x: x.get("type") == "agent_settled", "settled")
        require(any(MARK in str(e) for e in s.seen), "no_output")
        info["output"] = True
        s.send(dict(type="prompt", message=HOLD, id="second"))
        s.pending()
        s.send(dict(type="clear_queue", id="clear"))
        s.send(dict(type="abort", id="abort"))
        settled = s.wait(lambda x: x.get("type") == "agent_settled", "abort_settled")
        require(settled.get("aborted") is True, "no_abort")
        s.send(dict(type="get_state", id="state"))
        state = s.wait(lambda x: x.get("id") == "state", "abort_state")
        require(state.get("success") and state["data"]["isStreaming"] is False, "still_streaming")
        info["os_pause"] = s.paused
        info["cancel"] = True


def dsh(cli, home, server, info):
    tools = "bash pwsh fs fs-search jobs goal workflow skill todo web agent-team subagent subagent-fork subagent-control".split()
    patch = home / "no-tools.yml"
    patch.write_text("".join(f"- id: tool-{tool}\n  disabled: true\n" for tool in tools))
    with launch([cli, "--profile", "acp", "--patch", str(patch)], home, server) as s:
        s.rpc(
            "initialize",
            dict(
                protocolVersion=1,
                clientCapabilities={"terminal": False, "fs": {}},
                clientInfo=dict(name="m0-probe", version="1.0"),
            ),
            1,
        )
        require(s.result(1)["protocolVersion"] == 1, "unexpected_version")
        info["handshake"] = True
        s.rpc("session/new", dict(cwd=str(home / "work"), mcpServers=[]), 2)
        sid = s.result(2)["sessionId"]

        def begin(text, n):
            s.rpc("session/prompt", dict(sessionId=sid, prompt=[dict(type="text", text=text)]), n)

        begin("Synthetic result, no tools", 3)
        require(s.result(3).get("stopReason") == "end_turn", "not_complete")
        require(any(MARK in str(e) for e in s.seen), "no_output")
        info["output"] = True
        begin(HOLD, 4)
        s.pending()
        s.rpc("session/cancel", dict(sessionId=sid))
        require(s.result(4).get("stopReason") == "cancelled", "not_cancelled")
        info["os_pause"] = s.paused
        info["cancel"] = True
        s.rpc("session/close", dict(sessionId=sid), 5)
        s.result(5)
        info["closed"] = True


def claude(cli, home, server, info):
    args = [
        cli,
        "--bare",
        "-p",
        "--verbose",
        "--model",
        "claude-sonnet-4-6",
        "--tools",
        "",
        "--no-session-persistence",
        "--permission-mode",
        "dontAsk",
        "--strict-mcp-config",
        "--input-format",
        "stream-json",
        "--output-format",
        "stream-json",
    ]
    with launch(args, home, server) as s:

        def control(subtype, number):
            s.send(dict(type="control_request", request_id=number, request=dict(subtype=subtype)))

        control("initialize", "start")

        def success(event):
            return (
                event.get("type") == "control_response"
                and event["response"]["subtype"] == "success"
            )

        s.wait(success, "initialization")
        info["handshake"] = True

        def begin(text):
            s.send(
                dict(
                    type="user", message={"role": "user", "content": text}, parent_tool_use_id=None
                )
            )

        begin("Synthetic result, no tools")
        result = s.wait(lambda x: x.get("type") == "result", "result")
        require(not result.get("is_error") and MARK in result.get("result", ""), "bad_result")
        info["output"] = True
        begin(HOLD)
        s.pending()
        control("interrupt", "cancel")
        s.wait(lambda x: success(x) and x["response"]["request_id"] == "cancel", "cancel_ack")
        info["os_pause"] = s.paused
        info["cancel"] = True


PROGRAMS = {"codex": codex, "claude": claude, "pi": pi, "dsh": dsh}


def probe(name):
    info = dict(name=name, handshake=False, output=False, cancel=False, restriction="unverified")
    cli = shutil.which(name)
    if not cli:
        return dict(info, error="not_installed")
    with tempfile.TemporaryDirectory(prefix="m0-probe-") as folder, LocalModel() as server:
        home = Path(folder).resolve()
        try:
            data = subprocess.run(
                guard(home, server) + [cli, "--version"],
                capture_output=True,
                text=True,
                cwd=home,
                env=dict(
                    PATH=os.environ["PATH"],
                    HOME=str(home),
                    TMPDIR=str(home),
                    LANG="en_US.UTF-8",
                    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC="1",
                ),
                timeout=10,
                check=True,
            )
            info["version"] = data.stdout.strip().splitlines()[0][:90]
            PROGRAMS[name](cli, home, server, info)
            require(any(not a["held"] for a in server.calls), "no_local_inference")
        except Failure as err:
            info["error"] = str(err)
        except (
            OSError,
            subprocess.SubprocessError,
            IndexError,
            KeyError,
            TypeError,
            ValueError,
        ) as err:
            info["error"] = type(err).__name__
        info["local_requests"] = len(server.calls)
        info["cancel_disconnected"] = server.disconnected.is_set()
        if server.calls:
            info["tool_count"] = max(len(r["tools"]) for r in server.calls)
            if not info["tool_count"]:
                info["restriction"] = "no_tools_advertised"
            info["protocol"] = server.calls[0]["protocol"]
            if info["restriction"] not in ("readOnly", "no_tools_advertised"):
                info.setdefault("error", "tool_policy_changed")
        if not info["cancel_disconnected"]:
            info.setdefault("error", "interrupt_not_confirmed")
    return info


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("names", nargs="*", default=list(PROGRAMS))
    names = parser.parse_args().names
    reports = [probe(x) for x in names if x in PROGRAMS]
    print(json.dumps(reports, indent=2))
    sys.exit(int(len(reports) != len(names) or any("error" in r for r in reports)))
