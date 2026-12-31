# Egress proxy: which proxy should jailbox use?

A report for the maintainer and later readers. Written by two AI investigators (Codex and Claude) plus a third reviewer (the "challenger"). Only Claude sessions ran the hostile network tests; Codex's provider declined that part, so Codex judged simplicity and everyday use. The challenger is a Claude session and did hostile testing too.

Labels on each finding: **[Tested]**, **[From source]** (code or documentation), **[Plausible]** (likely but not checked), **[Unchecked]** (could not be checked here, for example without real containers).

Tested on 2026-12-31 on Linux amd64, without containers: tinyproxy 1.11.3 and Squid 7.8 from Alpine 3.25, nginx 1.31.11 from nginx.org, and a prototype built with Go 1.27.4. The test programs and raw results are not published.

**Later note:** the official nginx container image includes the tunnel module, so nginx would not need the extra package source counted against it below. The maintainer chose to try it in plan 19, once a stable nginx release includes the module.

## The question

When `EGRESS_ALLOW` is set, the sandbox has no direct route out. A small proxy beside it is the only way out, and it must let traffic reach only the listed hosts. Today that proxy is **tinyproxy**. This investigation asked whether a different proxy would enforce the list more reliably or be simpler to maintain, and whether a switch is worth making now.

See [network enforcement](../../docs/security.md#network-enforcement) for how the current proxy works and the limit it documents.

## Recommendation

**Do not switch proxies now.** Keep tinyproxy. All three investigators reached this position. The reasons:

- No candidate enforces the current rules **more** strictly than tinyproxy once tinyproxy's one known limit (below) is addressed, and none is clearly simpler to own.
- The alternatives each bring their own cost: a hand-written proxy means jailbox owns security-sensitive forwarding code; nginx means a new, fast-moving package source and a new module; Squid is large and easy to misconfigure.

One small, separate improvement is worth making whatever else is decided: a higher client limit (see "Decisions for the maintainer").

## Candidates compared

Security decided which candidates qualified; among those, simplicity carried the most weight. The serious candidates were tinyproxy (today's choice), nginx with its CONNECT-tunnel module, Squid, and a purpose-built Go proxy. Envoy, Smokescreen and several others were dropped early.

| Criterion | tinyproxy | nginx | Squid | Go proxy |
|---|---|---|---|---|
| Enforces names, wildcards and the right ports | Yes, within one documented limit **[Tested]** | Yes **[Tested]** | Yes **[Tested]** | Yes **[Tested]** |
| Kept hostile requests away from forbidden hosts | Yes **[Tested]** | Yes **[Tested]** | Yes **[Tested]** | Yes **[Tested]** |
| Never decrypts traffic | Yes **[From source]** | Yes **[Tested]** | Yes, but the optional name check needs one extra rule to avoid decrypting refused connections **[Tested]** | Yes **[Tested]** |
| Runs unprivileged, no added capabilities | Yes **[Tested]**; real container **[Unchecked]** | Yes | Yes | Yes |
| amd64 and arm64 | Packaged **[From source]** | Packaged **[From source]** | Packaged **[From source]** | Builds for both **[Tested]**; arm64 not run |
| Actively maintained, timely fixes | Mixed (see below) **[From source]** | Yes **[From source]** | Yes **[From source]** | Go itself yes; the proxy code would be jailbox's |
| Works with common tools and editor downloads | Yes **[Tested]** | Yes **[Tested]** | Yes **[Tested]** | Yes **[Tested]** |

Everyday use (curl, wget, Python, git, npm, pip, Go modules, cargo, apk, apt, and both editors' server downloads) worked through every candidate, including large and concurrent downloads **[Tested]**.

### Memory and size

Resident memory, idle, measured in the lab **[Tested]**. Added size is the extra in the proxy image.

| | Added size | Idle memory |
|---|---|---|
| tinyproxy | ~0.1 MB | ~2.3 MB |
| nginx | ~3.7 MB | ~9.5 MB |
| Squid | ~16 MB | ~21 MB |
| Go proxy | ~6.5 MB (less if folded into the existing container program) | ~7 MB |

None of this is large enough to decide the question.

## Tinyproxy's known limit

With a wildcard entry such as `*.example.com`, a crafted request can reach another **port** inside that same allowed domain. This is already described in [network enforcement](../../docs/security.md#network-enforcement); it does not let traffic reach any other domain **[Tested]**. Exact-name entries do not have this limit **[Tested]**.

The investigation found a clean way to remove this limit without changing proxies: tinyproxy has it only because it also accepts requests meant for a "transparent" proxy, which jailbox never uses. Tinyproxy can be built with that mode turned off (a compile-time option). Built that way, the crafted requests reached nothing, and the configuration becomes simpler as a bonus **[Tested]**. See "Decisions for the maintainer".

## Maintenance notes

- **Tinyproxy [From source].** The latest release is 1.11.3 (March 2026). Several later fixes exist only in the project's source, not in any release, so the Alpine package does not include them. None of those issues was found to matter for how jailbox uses the proxy **[Tested]**: each sandbox has its own proxy, the client rule is a fixed subnet, and no crafted request reached a forbidden host. Debian's newer packages carry the fixes; Alpine's do not.
- **nginx [From source].** Very actively maintained, with frequent releases. The CONNECT-tunnel module is new and still changing, and Alpine's current nginx does not include it, so jailbox would track nginx's own fast-moving package. Most of its recent security fixes are in features this setup would not use.
- **Squid [From source].** Actively maintained. Large, with many settings that affect safety, so it is the easiest to get subtly wrong.
- **Go proxy.** Go itself has frequent, prompt security releases. The proxy code would be jailbox's own to maintain and test.

## If jailbox ever did build its own or switch

- **A Go proxy** gives the cleanest rules and can also refuse private addresses and check the server name in an encrypted connection without decrypting it. The cost is real: jailbox would own HTTP and tunnel-forwarding code. The prototype written for this study had real defects — for example a tunnel whose far end stops responding could tie up a connection slot indefinitely, because it set no idle timeout **[Tested]**. A production version needs careful code and a large test suite.
- **nginx** needs only a short configuration, but cannot refuse private addresses on its own, and jailbox would have to supply it the DNS server address.
- **Squid** can do the most out of the box, but its safety depends on getting several settings right; with the server-name check on, it must be told to reset refused connections rather than answer them itself **[Tested]**.

## Keeping API keys out of the sandbox

A separate goal, not built here: a small service, controlled by the host, that holds an API key and adds it to requests the sandbox sends to one fixed service, so a program in the sandbox can use the key but not read it.

Every serious candidate leaves room for this **[Tested, feasibility only]**. The safe shape is the same for all: run it as a **separate** process or container on the internal network, listed so the sandbox reaches it directly rather than through the egress proxy. It opens no new way out, because it only ever talks to its one fixed destination. The key stays in that separate service, which the sandbox cannot enter, and the egress proxy never sees it. A short trial with a second nginx instance worked, and the key never reached the client. The choice of egress proxy does not block this.

## Private addresses

Open question left for the maintainer: should the proxy refuse to connect to private or internal addresses by default, even for an allowed name? A user might point an allowed name at an internal server on purpose (for example over a VPN), but whoever controls an allowed name's DNS could also point it at the user's network. Each candidate differs: the Go proxy and Squid can refuse these addresses; nginx and tinyproxy cannot on their own. This report does not settle the default.

## Decisions for the maintainer

1. **Raise tinyproxy's client limit** from 20. At 20, the 21st connection waits, which slows busy use (many open tunnels); at 100 it kept pace with the others and still used only ~3 MB **[Tested]**.
2. **Decide whether the wildcard-port limit must be closed.** If yes, the simplest route is to build tinyproxy with transparent mode off, which removes the limit and simplifies the configuration, at the cost of compiling tinyproxy during the image build instead of installing the package. The simpler configuration is safe only with that build. If no, keep the current behaviour, which is already documented.
3. **Decide the private-address default** (above). If private addresses must be refused, that favours the Go proxy or Squid, since tinyproxy and nginx cannot do it alone.

## Agreements and disagreements

- All three investigators agree: **do not switch now**, and raise the client limit.
- Codex ranks the options for simplicity as tinyproxy, then nginx, then Go.
- On the wildcard-port limit, there is a mild disagreement about the best fix if the maintainer wants it closed: rebuilding tinyproxy with transparent mode off (favoured by the challenger, and reproduced independently) versus switching to nginx. Both were shown to close it **[Tested]**.
- A Claude session wrote the Go prototype, so its own ranking of that prototype should be read with that in mind; the challenger attacked it hardest and found the defects noted above.

## What was not checked

Real Podman containers, the network and DNS setup inside them, SELinux, arm64 at run time, macOS, and full editor sessions **[Unchecked]**. The rebuilt tinyproxy was compiled and run here, but not through Alpine's own package build on both architectures. The Go prototype has had no independent code review beyond this study.
