#!/usr/bin/python3
"""Forced SSH command. A key is mapped to exactly one node; no command string is evaluated."""

import os
import select
import socket
import sys


def run(node):
    if node not in ("mac", "windows", "linux") or os.environ.get(
        "SSH_ORIGINAL_COMMAND"
    ):
        raise SystemExit(2)
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as peer:
        peer.settimeout(10)
        peer.connect("/run/superagent/hub.sock")
        peer.sendall((node + "\n").encode("ascii"))
        while True:
            ready, _, _ = select.select([0, peer], [], [], 70)
            if not ready:
                return
            if 0 in ready:
                data = os.read(0, 65536)
                if not data:
                    return
                peer.sendall(data)
            if peer in ready:
                data = peer.recv(65536)
                if not data:
                    return
                sys.stdout.buffer.write(data)
                sys.stdout.buffer.flush()


if __name__ == "__main__":
    try:
        run(sys.argv[1])
    except (ConnectionError, OSError, TimeoutError):
        sys.exit(1)
