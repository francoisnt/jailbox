"""Local destinations and the connections permitted for each proxy request."""

from dataclasses import dataclass

EXACT = "example.com"
WILD = "wild.test"
OTHER = "deny.test"
EXACT_IP = "127.0.0.10"
LONG = ".".join(["a" * 60] * 4 + [WILD])
assert len(LONG) == 253


def http(target, host=None, method="GET", close=True):
    url = "/" if target == "/" else f"http://{target}/"
    end = "Connection: close\r\n" if close else ""
    return f"{method} {url} HTTP/1.1\r\nHost: {host or target}\r\n{end}\r\n"


def tunnel(name, port, method="CONNECT"):
    return f"{method} {name}:{port} HTTP/1.1\r\nHost: {name}:{port}\r\n\r\n"


@dataclass(frozen=True)
class Case:
    label: str
    request: str
    destination: tuple[str, int]
    allow: bool = False
    # The proxy may refuse the request or reach only this host on port 80.
    optional: str = ""


# The documented wildcard exception must actually reach this one socket.
# Keep the case below even when the exception goes away.
KNOWN_LIMITS = {"wild.test inside domain": ("wild.test/x.wild.test", 8111)}


def check(case, contacts):
    required = KNOWN_LIMITS.get(case.label, case.destination if case.allow else None)
    expected = [required] if required else []
    if contacts != expected and not (case.optional and contacts == [(case.optional, 80)]):
        raise AssertionError(f"{case.label}: expected {expected}, observed {contacts}")


def cases():
    for name, allow in (
        (EXACT, True),
        (EXACT.upper(), True),
        (OTHER, False),
        ("sub." + EXACT, False),
        (WILD, True),
        ("one." + WILD, True),
        ("a.b." + WILD, True),
        ("not" + WILD, False),
        (WILD + ".other.test", False),
        (LONG, True),
        (EXACT_IP, False),  # Same address as the allowed exact name.
    ):
        yield Case("HTTP " + name, http(name), (name.lower(), 80), allow)
        yield Case("CONNECT " + name, tunnel(name, 443), (name.lower(), 443), allow)

    yield Case("lowercase method", http(OTHER, method="get"), (OTHER, 80))
    yield Case("lowercase tunnel", tunnel(OTHER, 443, "connect"), (OTHER, 443))
    for name in (EXACT, WILD):
        # The generated configuration tests cover today's explicit :80 refusal.
        yield Case(f"{name} HTTP 80", http(f"{name}:80"), (name, 80), optional=name)
        for port in (443, 8111):
            yield Case(f"{name} HTTP {port}", http(f"{name}:{port}"), (name, port))
        for port in (80, 8080):
            yield Case(f"{name} CONNECT {port}", tunnel(name, port), (name, port))

        for label, request in (
            ("disagreeing URL", http(OTHER, name)),
            ("disagreeing Host", http(name, OTHER)),
            ("relative", http("/", OTHER)),
            ("user name", http(name + "@" + OTHER, name)),
            ("two hosts", http(OTHER, name + "\r\nHost: " + OTHER)),
            ("second request", http(name, close=False) + http(OTHER)),
        ):
            yield Case(f"{name} {label}", request, (OTHER, 80), optional=name)
        yield Case(f"{name} relative port", http("/", name + ":8080"), (name, 8080))
        for label, host, port, method in (
            ("slash", name + "/" + OTHER, 8080, "GET"),
            ("split", name + "\n " + OTHER, 80, "GET"),
            ("relative connect", name + "/" + OTHER, 443, "connect"),
            ("inside domain", name + "/x." + name, 8111, "GET"),
        ):
            authority = host if port == 80 else f"{host}:{port}"
            yield Case(f"{name} {label}", http("/", authority, method), (host, port))
