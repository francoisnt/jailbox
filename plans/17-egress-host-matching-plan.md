# 17. Make the network allowlist exact and visible

## Intent

Start after plan 16 and complete this plan before v0.6.0. A developer should be able to tell exactly which hosts a filtered sandbox can reach.

### Required outcomes

1. An `EGRESS_ALLOW` entry such as `github.com` allows only that hostname. `*.github.com` allows that hostname and all its subdomains. [R1](#r1-exact-names)
2. Users can see the full list in force, including the hosts jailbox adds for the selected editor.
3. Plain HTTP requests through the proxy reach an allowed host only on port 80. If tinyproxy cannot enforce this, the security guide states the limit. [R2](#r2-http-port)
4. The proxy listens only on its internal network address.
5. The security guide explains that filtering checks the hostname in the proxy request. It does not inspect encrypted traffic or control what an allowed service does.

### Constraints

Keep the internal network without a direct route, HTTPS tunnels limited to port 443, end-to-end encryption, the read-only container and no added capabilities. Keep delivering the proxy settings to every SSH session and checking them before reuse. Editors must still install their servers in filtered sandboxes.

### Acceptance

Runtime tests cover denied direct connections, unlisted hosts, subdomains with and without `*.`, HTTPS ports, and plain HTTP allowed on port 80 and denied on another port. If the port limit cannot be enforced, they cover the documented behavior instead. Editor tests pass with filtering for both editors. Release notes explain that existing entries stop covering subdomains and show how to restore them.

## Implementation detail

The filter rendered in core's `resources` package currently writes one expression for the host and one for its subdomains. The editor hosts include `githubusercontent.com`, which works only through subdomains, so update those entries in the same change.

The network check in `.agents/skills/assess/SKILL.md` serves plain HTTP on port 8111. If the port limit is enforced, update it in the same change to expect success on port 80 and refusal on 8111.

### Design rationale

#### R1. Exact names

Allowing a shared domain such as `github.com` can admit more hosts than the developer meant to trust. Exact names make the list say what it does. The `*.` form is widely recognized. Elsewhere it often excludes the bare hostname, so the settings reference must state that it is included here. The cost is a breaking change for settings that rely on subdomains. Making it in v0.6.0 keeps it with the other changes users must act on.

#### R2. HTTP port

Port 80 is the standard port for plain HTTP, as 443 is for the HTTPS tunnels already allowed. The cost is that a project using plain HTTP on another port cannot reach it with filtering on.
