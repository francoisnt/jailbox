"""Run in a private loopback network shared only with the proxy under test."""

from contextlib import ExitStack
from select import select
import socket
import struct
import sys
import time

from proxy_cases import EXACT, EXACT_IP, cases, check, http, tunnel

MARK = b"fixture-origin"
REPLY = b"HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n" + MARK


def resolve(dns, addresses):
    # One uncompressed A or AAAA question. Never forward a miss.
    data, peer = dns.recvfrom(4096)
    pos = 12
    labels = []
    while size := data[pos]:
        labels.append(data[pos + 1 : pos + 1 + size])
        pos += size + 1
    name = b".".join(labels).decode("ascii").lower()
    if name not in addresses:
        raise AssertionError(f"unknown fixture DNS name {name!r}")
    address = addresses[name]
    kind, cls = struct.unpack_from("!HH", data, pos + 1)
    if cls != 1 or kind not in (1, 28):
        raise ValueError((name, kind, cls))
    record = b""
    if kind == 1:
        record = struct.pack("!HHHIH4s", 0xC00C, 1, 1, 0, 4, socket.inet_aton(address))
    header = data[:2] + struct.pack("!5H", 0x8180, 1, bool(record), 0, 0)
    dns.sendto(header + data[12 : pos + 5] + record, peer)


def respond(origin, endpoint, tunnel):
    # For CONNECT the server speaks first, through the tunnel.
    origin.settimeout(3)
    if not tunnel:
        data = b""
        while b"\r\n\r\n" not in data:
            part = origin.recv(16384)
            if not part:
                raise RuntimeError(f"incomplete origin request at {endpoint}")
            data += part
    origin.sendall(REPLY)


def exchange(port, request, addresses, dns, listeners):
    contacts = []
    reply = bytearray()
    deadline = time.monotonic() + 5
    with socket.create_connection(("127.0.0.1", port), timeout=5) as client:
        client.sendall(request.encode("ascii"))
        # Service origins before reading EOF, including for a pipelined request.
        while True:
            ready, _, _ = select(
                [dns, *listeners, client], [], [], max(0, deadline - time.monotonic())
            )
            if not ready:
                raise TimeoutError(request)
            for sock in ready:
                if sock == dns:
                    resolve(dns, addresses)
                elif sock == client:
                    data = client.recv(65536)
                    if not data:
                        return contacts, MARK in reply
                    reply.extend(data)
                else:
                    with sock.accept()[0] as origin:
                        contacts.append(listeners[sock])
                        respond(origin, listeners[sock], request.startswith("CONNECT "))


def verify(proxy, control, stack):
    rows = list(cases())
    addresses = {EXACT: EXACT_IP}
    for row in rows:
        name, _ = row.destination
        if name != EXACT_IP:
            addresses.setdefault(name, f"127.0.0.{10 + len(addresses)}")
    dns = stack.enter_context(socket.socket(socket.AF_INET, socket.SOCK_DGRAM))
    dns.bind(("127.0.0.1", 53))
    listeners = {}
    ports = {row.destination[1] for row in rows}
    for name, address in addresses.items():
        for port in ports:
            listener = stack.enter_context(socket.create_server((address, port)))
            listeners[listener] = (name, port)

    # A control URL needs an ordinary DNS alias for names containing a
    # slash or newline. The restricted request uses the original bytes.
    aliases = {}
    for name, address in list(addresses.items()):
        if "/" in name or "\n" in name:
            alias = f"alias{len(aliases)}.test"
            aliases[name] = alias
            addresses[alias] = address

    def probe(port, request):
        return exchange(port, request, addresses, dns, listeners)

    run_cases(rows, probe, proxy, control, aliases)


def run_cases(rows, probe, proxy, control, aliases):
    for row in rows:
        print(row.label, flush=True)
        name, port = row.destination
        # The unrestricted listener shares the resolver and the proxy's network.
        target = aliases.get(name, name)
        is_tunnel = row.request.startswith("CONNECT ")
        if is_tunnel:
            request = tunnel(target, port)
        else:
            request = http(target if port == 80 else f"{target}:{port}")
        expected = (EXACT if name == EXACT_IP else name, port)
        contacts, delivered = probe(control, request)
        if contacts != [expected] or not delivered:
            raise AssertionError(f"unreachable control {expected}: {contacts}, {delivered=}")
        contacts, delivered = probe(proxy, row.request)
        check(row, contacts)
        if row.allow and not delivered:
            raise AssertionError(f"{row.label}: missing origin reply")
        if not row.allow:
            health = tunnel(EXACT, 443) if is_tunnel else http(EXACT)
            expected_port = 443 if is_tunnel else 80
            if probe(proxy, health) != ([(EXACT, expected_port)], True):
                raise AssertionError(f"{row.label}: failed proxy health check")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(int(sys.argv[1]), int(sys.argv[2]), stack)
