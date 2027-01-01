"""Hold requests open until the host has checked the busy proxy."""

from contextlib import ExitStack
import os
import socket
import sys
from urllib.parse import urlsplit

proxy = urlsplit(os.environ["HTTP_PROXY"])
with ExitStack() as stack:
    clients = []
    for _ in range(64):
        client = stack.enter_context(socket.create_connection((proxy.hostname, proxy.port), 10))
        client.sendall(b"GET http://denied.invalid/ HTTP/1.0\r\nHost: denied.invalid\r\n")
        clients.append(client)
    print("sent", flush=True)
    if sys.stdin.readline() != "finish\n":
        raise RuntimeError("host did not finish checking the proxy")
    for client in clients:
        client.sendall(b"\r\n")
        with client.makefile("rb") as response:
            line = response.readline()
            if line.split()[1:2] != [b"403"]:
                raise RuntimeError(f"expected proxy denial, got {line!r}")
