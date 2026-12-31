# Egress proxy investigation

**Status: finished on 2026-12-31. See the [report](egress-proxy.md).** Codex's provider declined the security part, so only Claude sessions did the hostile testing, and a new Claude session did the cross-review. The security claims were therefore reproduced only between Claude sessions, not by both agents as planned below.

## Question

What is the simplest proxy that reliably enforces jailbox's network rules, and is it worth replacing tinyproxy with it?

`EGRESS_ALLOW` limits a sandbox to listed hosts. The proxy enforces that limit against software that may try to escape it. Tinyproxy checks a request's text and its destination separately, so jailbox adds a second destination check and refuses explicit `:80`, numeric addresses and names over 253 characters. With a `*.` entry, a crafted request can still reach another port within the allowed domain. [Network enforcement](../../docs/security.md#network-enforcement) describes the current behavior and limits.

The follow-up ideas are in [the backlog](../backlog.md). The investigation changes no product code and does not delay v0.6.0.

## Candidates

- Tinyproxy as configured today, as the baseline.
- Squid.
- Envoy.
- A small forwarding proxy built on Go's standard library, judged like the others, including the cost of owning it.
- Others the investigators find, such as Smokescreen.

External Go libraries may be studied, including their dependencies, maintenance, license and the code jailbox could stop maintaining. Using one needs the maintainer's separate approval.

## Criteria

Security decides which candidates qualify. Simplicity then carries the most weight.

### 1. Required, pass or fail

- Enforces exact names, `*.` wildcards and ports on the destination it actually connects to: port 80 for plain HTTP and 443 for tunnels.
- Withstands hostile requests from inside the sandbox, and refuses when unsure.
- Never decrypts application traffic.
- Runs in a container with a read-only root filesystem and no added capabilities, on amd64 and arm64.
- Is actively maintained, with timely security fixes.
- Works with common command-line tools, package managers and both editors' server downloads.

Judge tinyproxy the same way. Where it falls short, state whether the gap is acceptable and why.

### 2. Simplicity, most weight

- How much security-sensitive network behavior jailbox must own, not only the number of lines.
- Workarounds, generated configuration and proxy-specific knowledge needed.
- How easily a maintainer can read and audit the rules in force.
- How likely a routine update is to change enforcement, and whether tests would catch it.
- Work needed for security updates, packaging and builds.

### 3. Additional protection, less weight

- Refusing private and reserved addresses after name lookup, and connecting to the address that was checked.
- Checking that the server name in an encrypted connection matches the allowed host, without decrypting it.
- Clear messages when a request is refused.
- Small size and low memory use.

These cannot justify a much more complex candidate.

### 4. Future possibilities, not scored

Record whether each candidate allows these. They only break a tie:

1. Show the user which hosts were refused, and how often.
2. Record the hosts used in a trusted, unfiltered run and suggest a list for review.
3. Change the list from the host without a restart. The sandbox must never be able to do this.
4. Choose ports per host.
5. Use different lists for setup and for work.
6. Give automation a record of the hosts contacted, when, and how much data was sent.
7. Warn about or stop unusually large uploads to one host.

**The recommended choice must not block one further feature: keeping API keys out of the sandbox.** A program would call a local address, and a service controlled by the host would add the key and forward the request over HTTPS. This needs no decryption of the program's other traffic. Do not design or build it. Show how such a service could run beside or inside each serious candidate, reachable from the sandbox without opening another route out, and how the key would stay unreadable there. If a candidate would block it, say so in the recommendation.

## When to switch

Recommend a replacement only if it offers at least one of these without a serious drawback elsewhere:

- clearly stronger enforcement of the current rules;
- a much simpler and more auditable implementation;
- better everyday compatibility at the same security;
- a clearly lower maintenance burden.

Keeping tinyproxy is a valid result. So is keeping it for now while a named alternative gets the further checks the report lists.

## Method

1. **Shared tests.** Codex writes one basic test set during the survey, and Claude checks it before either uses it for a result: allowed and refused names, wildcards and ports, HTTP and CONNECT, and the known hostile request forms. Every tested candidate runs it unchanged.
2. **Independent work.** Codex `gpt-6.3-astra` and Claude `claude-opus-5-6` get the same brief and do not see each other's work. Each surveys the candidates, then runs the best two or three and tinyproxy against the shared tests and its own attacks.
3. **Cross-review.** Each runs its attacks on the other's preferred candidate and tries to disprove the other's conclusions.
4. **Decision.** The two agents reproduce each other's deciding claims, settle disagreements with evidence and agree on the report. Remaining disagreements are stated. The coordinator only starts them and passes messages, as the maintainer asked.

Label each important finding:

- **Tested**
- **From documentation or source**
- **Plausible but unverified**
- **Cannot be checked here**

## Rules

- Attack only test servers and DNS running locally. Outside access is only for reading public sources and downloading candidates.
- Send no personal or project details to outside services.
- Keep downloads, prototypes and raw notes in `testlog/investigate-egress-proxy/`, which Git ignores. Each agent uses its own folder there and deletes only what it created.
- Do not change product code, stage, commit or push.
- Report a serious finding about the current proxy to the maintainer at once and privately. Do not write it in a tracked file.

## Limits

Podman is not available in the development sandbox, so behavior in real containers stays unverified. So do arm64 and macOS at run time, and complete editor sessions. The report lists the checks a chosen candidate still needs.

No proxy can stop a program from sending data to a service the user allows.

## Deliverable

A report in `plans/research/egress-proxy.md` with:

- the recommendation, and whether it meets the bar for switching;
- a comparison of the candidates against the criteria, with evidence labels;
- how much security-sensitive code jailbox would own with each serious candidate;
- which current restrictions and workarounds would go away;
- how the recommended choice leaves room for keeping API keys out of the sandbox;
- remaining limits, disagreements and unverified claims;
- questions for the maintainer.

One question is already known: whether private addresses should be refused by default. Describe what each candidate can do, what setting it would need and both sides of the choice. A user may allow an internal server on purpose, including over a VPN. Whoever controls an allowed name's DNS can also point it at the user's network without the user knowing. Do not settle the default.

The investigation is complete when both agents have finished the cross-review, each has reproduced the other's deciding claims and the maintainer has the report. A replacement needs its own plan and approval.
