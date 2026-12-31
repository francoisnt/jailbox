# 19. Replace tinyproxy with nginx if it passes

**Status: waiting until a stable nginx release includes the tunnel module, which is so far only in the 1.31 mainline series. The maintainer must also review this plan. Do not implement it before this line is removed.**

## Intent

Start after v0.6.0 is published and the status above is cleared. Plan 18 does not wait for this plan. Replace tinyproxy with the official nginx image, and give users proxy updates without a jailbox release. If nginx does not meet the conditions below, keep tinyproxy. Both results complete this plan. [R1](#r1-why-try-it-and-when)

### Required outcomes

1. **nginx enforces the same allowlist.** `EGRESS_ALLOW` keeps its syntax. The documented port limit of `*.` entries is gone, and its declaration is removed from the tests. An explicit `http://host:80/` works. Numeric addresses and names over 253 characters are still refused.
2. **Traffic is never decrypted,** and HTTP on port 80 and tunnels on port 443 remain the only ways out.
3. **The container stays as restricted as today:** read-only root, an unprivileged user, no added capabilities, the memory, CPU, process and connection limits from plan 17.1.2.6, and a listener only on the internal address. A quiet tunnel stays open for at least 10 minutes, as today.
4. **Users get proxy updates without a jailbox release.** The image follows a version series, and jailbox asks for a newer image whenever it creates a sandbox. If the registry cannot be reached, it uses the local copy and says so. Running and resumed sandboxes keep their image. [R2](#r2-updates)
5. **A bad update fails closed.** nginx refusing its configuration stops launch. Before a sandbox is usable, launch confirms that a host outside the list is refused, as today. If either fails, the error names the nginx version and says a recent proxy update may be the cause.
6. **A daily check tests the newest nginx image with the newest release,** using that release's own filtering tests from plan 17.1.2.4. A failure is reported like a failing editor check. [R3](#r3-daily-check)
7. **Everyday use is tested before the proxy changes.** A large download, a tunnel that stays idle for longer than a minute and Git over HTTPS pass with tinyproxy first, then with the proxy that is kept. The idle test runs beside other work instead of adding its full wait.

### When to stop

Keep tinyproxy if, after two rounds of fixes, any of these is true:

- a forbidden server is reached;
- an editor or a common tool that works today stops working;
- the container needs more privileges;
- the DNS server cannot be determined reliably under Podman;
- a gate still fails because of nginx.

A failure of the update mechanism or the daily check alone is not a reason to reject nginx, but this plan waits until it is fixed or the maintainer decides otherwise, for example to ship one exact nginx version without automatic updates.

If nginx is rejected, restore tinyproxy with its declared limit and keep every test that still applies. Outcomes 4 to 6 then apply to tinyproxy: creating a sandbox refreshes both the base image and the installed tinyproxy package, or uses the local copy and says so, and the daily check tests a freshly built image. Record the reason in the backlog together with building tinyproxy without transparent mode as the fallback.

### Acceptance

**With either proxy,** all six gates pass, including the limit and overload tests from plan 17.1.2.6, with its limits measured again for nginx. Tests cover a newer image, an unreachable registry with and without a local copy, and an image that rejects the configuration. The guides and release notes describe the updates and the daily check. The report names the exact image version and digest tested.

**With nginx,** the tests from plan 17.1.2.4 pass with no declared limit. No reference to tinyproxy remains in the product, guides or tooling, except in release notes. `docs/security.md`, `docs/development.md`, `docs/automation.md`, `ARCHITECTURE.md`, `AGENTS.md` and the release notes describe the new proxy.

**With tinyproxy,** the tests from plan 17.1.2.4 pass with its declared limit, no nginx code or configuration remains, and a test shows that a newer tinyproxy package is installed even when the base image has not changed.

### Non-goals

Do not add settings, refuse private addresses, check server names inside encrypted connections, or add API key handling.

## Implementation detail

- Get nginx through the gates with one exact image first. Add the updates after that, so that a failure points to one of them.
- The module was added in 1.31.0, so the first stable series with it should be 1.32. Confirm that the official image, for example `docker.io/library/nginx:1.32-alpine-slim`, includes it on amd64 and arm64. Declare the series in `versions.env` through the update tooling.
- `ProxyImage` in core's `resources/images.go` builds without asking for a newer base, so a local copy is used indefinitely. Podman's `--pull=newer` hides registry errors when a local copy exists, so it cannot give the required message. Pull as a separate step whose failure jailbox can see, then build from the local copy. Check on the minimum Podman version, including how long an offline launch waits.
- nginx needs an explicit DNS server. The container program that the image already includes can read the container's own settings at startup. Cover more than one server and IPv6 addresses.
- nginx closes a quiet tunnel after 60 seconds by default (`tunnel_read_timeout`). Tinyproxy's `Timeout` is 600.
- nginx used about 9.5 MB when idle in the investigation.
- One generated host map replaces the filter and the `Upstream` list. Ports are fixed in the targets. Never build a destination from unchecked request text.
- The investigation's test setup and configuration are in `testlog/investigate-egress-proxy/claude/` in the maintainer's sandbox, if still present.
- List every changed workflow, installer or build input at handoff.

### Design rationale

#### R1. Why try it, and when

The [proxy comparison](research/egress-proxy.md) advised against switching because nginx needed another package source and had not run in real containers. The official image removes the first concern, and CI can settle the second. The maintainer chose to try it with clear stopping conditions, but only once the tunnel feature is in a stable release, because it is new and still changing in the mainline series. The cost is that tinyproxy's documented port limit of `*.` entries stays until then, and so does its lack of automatic updates.

#### R2. Updates

nginx often releases security fixes, and a fixed version would make users wait for jailbox. The maintainer chose to follow new versions. The cost is that users can receive an nginx version before the daily check has tested it, and that two sandboxes created on different days can differ. Following one series limits what an update can change. Following every mainline version was rejected because a new series can change behavior.

#### R3. Daily check

The current daily check covers only editors. Users now receive nginx updates directly, so testing must follow the same updates.
