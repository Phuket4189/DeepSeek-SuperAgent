"""A loopback-only fake model. It records tool names and protocol families, never message bodies."""

import json
import select
import socket
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

MARK = "m0-local-verified"
HOLD = "m0-hold-for-interrupt"


def messages(model):
    start = dict(
        id="msg_fixture",
        type="message",
        role="assistant",
        content=[],
        model=model,
        stop_reason=None,
        stop_sequence=None,
        usage=dict(input_tokens=9, output_tokens=0),
    )
    yield "message_start", dict(message=start)
    yield "content_block_start", dict(index=0, content_block=dict(type="text", text=""))
    yield "content_block_delta", dict(index=0, delta=dict(type="text_delta", text=MARK))
    yield "content_block_stop", dict(index=0)
    yield (
        "message_delta",
        dict(delta=dict(stop_reason="end_turn", stop_sequence=None), usage=dict(output_tokens=4)),
    )
    yield "message_stop", {}


def responses(model):
    response = dict(
        id="resp_fixture",
        object="response",
        created_at=1700000000,
        status="in_progress",
        model=model,
        output=[],
    )
    item = dict(
        id="msg_fixture", type="message", status="in_progress", role="assistant", content=[]
    )
    part = dict(type="output_text", text="", annotations=[])
    yield "response.created", dict(response=response)
    yield "response.output_item.added", dict(output_index=0, item=item)
    yield (
        "response.content_part.added",
        dict(output_index=0, item_id=item["id"], content_index=0, part=part),
    )
    yield (
        "response.output_text.delta",
        dict(output_index=0, item_id=item["id"], content_index=0, delta=MARK),
    )
    yield (
        "response.output_text.done",
        dict(output_index=0, item_id=item["id"], content_index=0, text=MARK),
    )
    item = dict(item, status="completed", content=[dict(part, text=MARK)])
    yield "response.output_item.done", dict(output_index=0, item=item)
    yield (
        "response.completed",
        dict(
            response=dict(
                response,
                output=[item],
                status="completed",
                usage=dict(input_tokens=9, output_tokens=4, total_tokens=13),
            )
        ),
    )


def completions(model):
    for i, delta in enumerate([dict(role="assistant", content=MARK), {}]):
        yield (
            "",
            dict(
                id="chatcmpl_fixture",
                object="chat.completion.chunk",
                created=1700000000,
                model=model,
                choices=[dict(index=0, delta=delta, finish_reason="stop" if i else None)],
            ),
        )


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def payload(self, obj, status=200):
        data = json.dumps(obj).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if urlsplit(self.path).path.endswith("/models"):
            self.payload(
                dict(
                    object="list",
                    data=[
                        dict(
                            id=m,
                            object="model",
                            type="model",
                            display_name=m,
                            created_at="2026-01-01T00:00:00Z",
                        )
                        for m in (
                            "deepseek-v4-flash",
                            "deepseek-flash",
                            "m0-local",
                            "claude-sonnet-4-6",
                        )
                    ],
                    has_more=False,
                )
            )
        else:
            self.payload({}, 404)

    def do_POST(self):
        try:
            size = int(self.headers.get("Content-Length", 0))
            if not 0 < size <= 2**21:
                self.payload({}, 413)
                return
            data = self.rfile.read(size)
            obj = json.loads(data)
            path = urlsplit(self.path).path
            kind = next(
                (
                    fmt
                    for fmt in ("messages", "responses", "chat/completions")
                    if path.endswith("/" + fmt)
                ),
                None,
            )
            if not kind:
                self.payload({}, 404)
                return
            holding = HOLD.encode() in data
            self.server.calls.append(
                dict(
                    protocol=kind,
                    held=holding,
                    tools=[t.get("name", t.get("type", "?")) for t in obj.get("tools", []) or []],
                )
            )
            if holding:
                self.server.pending.set()
                stop = time.monotonic() + 25
                while not self.server.release.wait(0.02) and time.monotonic() < stop:
                    if select.select([self.connection], [], [], 0)[0]:
                        try:
                            if self.connection.recv(1, socket.MSG_PEEK):
                                continue
                        except ConnectionError:
                            pass
                        self.server.disconnected.set()
                        return
                self.payload({}, 503)
                return
            model = obj.get("model", "m0-local")
            stream = {
                "messages": messages,
                "responses": responses,
                "chat/completions": completions,
            }[kind]
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            for idx, (name, fields) in enumerate(stream(model)):
                if name:
                    self.wfile.write(f"event: {name}\n".encode())
                    fields["type"] = name
                    if kind == "responses":
                        fields["sequence_number"] = idx
                self.wfile.write(b"data: " + json.dumps(fields).encode() + b"\n\n")
            if kind == "chat/completions":
                self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
        except (ConnectionError, TimeoutError, ValueError):
            # Disconnection is the expected outcome of the interrupt test.
            return


class LocalModel(ThreadingHTTPServer):
    def __init__(self):
        super().__init__(("127.0.0.1", 0), Handler)
        self.calls = []
        self.pending = threading.Event()
        self.disconnected = threading.Event()
        self.release = threading.Event()
        self.url = f"http://127.0.0.1:{self.server_port}"
        self.thread = threading.Thread(
            target=self.serve_forever, kwargs=dict(poll_interval=0.05), daemon=True
        )

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *_):
        self.release.set()
        self.shutdown()
        self.server_close()
        self.thread.join(timeout=2)
