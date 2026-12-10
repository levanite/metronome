# Ideas Log

Running list of ideas discussed for the Homelab Automation Platform.

Status tags: **Proposed** · **Accepted** · **Rejected** · **Deferred**.
Nothing here is a locked decision until it says Accepted.

---

## Automatic server discovery (mobile)

**Status:** Proposed — added 2026-12-09

**Motivation:** When a user opens the mobile app for the first time (or while logged
out), make it easy to find the homelab server on the local network instead of
typing a URL. Reduces onboarding friction and matches how people expect a
"connect to my device" flow to feel.

**Desired behavior:**
- The mobile app detects available homelab servers on the LAN.
- If the user is not already logged in, it offers to connect / prefill the server.
- If already logged in, discovery is silent / used only for reconnect.

**How it could work:**
- Backend advertises a DNS-SD/mDNS service on the LAN (e.g. `_homelab._tcp`),
  publishing a TXT record with: instance name, stable server ID, version, and
  TLS certificate fingerprint.
- Logged-out app browses mDNS, lists discovered servers, and offers to connect.
- Connecting still requires authentication — discovery only *proposes* a target;
  it never auto-trusts.

**Caveats / risks:**
- mDNS across platforms in React Native needs native modules
  (iOS `NWBrowser`/Bonjour, Android `NsdManager`) — not pure JS.
- Multicast is often blocked across VLANs / subnets — must fall back to
  manual URL entry or QR-code pairing.
- mDNS can be spoofed. Treat discovery as a *hint only*; verify the advertised
  TLS fingerprint / pairing code before trusting the server.
- iOS requires a Local Network permission prompt — needs to be explained in-app.
- Requires the backend to have a stable identity concept (server ID + cert
  fingerprint) and a sane default-TLS story (self-signed + pinning / TOFU).

**Open questions:**
- QR-code pairing as a first-class fallback (backend shows QR: URL + fingerprint)?
- How long to cache discovered servers, and how to handle multiple homelabs?
- Do we ever want discovery across subnets (e.g. DNS-SD unicast / a registry)?
  Deferred — keep LAN-only and privacy-preserving for now.

---

## Two distributions: `minimal` vs `full`

**Status:** Proposed — needs refinement (see discussion notes; risk is packaging
skew, not the basic idea)

**Intent:** Ship a small, dependency-light build for people who only want the
native modules, and a heavier build that includes the Ansible toolchain for the
full catalog.

**Rough shape:**
- `minimal` — pure-Go static binary/container; no Python, no Ansible. Covers
  native modules only (monitoring probes, WireGuard via `wg`, WoL, Docker API,
  notifications, secrets, RBAC).
- `full` — container that adds `python3` + `ansible-core` + collections, plus
  `sops`, `wg`, and other tooling for the Ansible-backed catalog modules.

**Key constraint:** build both from **one** Dockerfile (multi-stage / build
targets) and decide module availability by **runtime capability detection**
(does `ansible-playbook` exist? `sops`? `wg`?), exposed via a capabilities API —
not by forking code or maintaining two hand-written Dockerfiles.

**Open questions:**
- What problem is `minimal` solving — image size, attack surface, or "no Python
  on the host for the bare binary"? (The answer changes the design.)
- How do we keep docs / support surface from silently diverging between the two?

---

## Security monitoring (posture checks + guided remediation)

**Status:** Proposed — added 2026-12-09

**Motivation:** The platform already holds the SSH access and the desired-state
engine. That makes it well placed to *surface* insecure host configuration and
offer a one-click fix — turning "monitoring" into "harden", not just "alert".

**First example — SSH password auth:**
- Inspect each linked host's effective SSH config (sshd_config + include /
drop-in dirs; prefer `sshd -T` when available, else parse the files).
- If `PasswordAuthentication yes` is in effect, raise a **finding**: password
  login is enabled, which is brute-forceable.
- Offer a guided remediation: ensure an SSH key is registered (and verify it
  actually works first), then set `PasswordAuthentication no` and reload sshd.
- The remediation must warn loudly: *"Make sure this key works from another
  session before continuing, or you will lock yourself out."*
- Require an explicit confirm (this is a destructive-ish remote change) and,
  where possible, verify key login before applying the change.

**Findings vs. acknowledgements (important distinction):**
- A finding has a state: `open`, `acknowledged`, `resolved`.
- "Dismiss" = **acknowledge**, not delete. It stops counting as an active issue
  in the UI, but it is still recorded (with who/when) and remains visible in the
  security log. This lets users intentionally accept a risk without the tool
  nagging forever, while keeping an audit trail.
- "Fix it" (the guided remediation) resolves the finding.

**Design notes:**
- This is a module (`security` or `ssh-posture`) — capability-gated like the
  rest; it needs `ssh` at minimum and `sshd -T` when present.
- OS-agnostic parsing is the hard part: `/etc/ssh/sshd_config`, `Include`
  directives, `/etc/ssh/sshd_config.d/*`, and distro differences. `sshd -T`
  (effective config) is the reliable path when available.
- Never auto-apply on a schedule. Auto-apply only if the user opts in *and* key
  login has been proven; default is propose + confirm.
- Findings should feed the existing alerting/notification module.

**Future checks (same framework):**
- Root login over SSH (`PermitRootLogin yes`)
- Firewall disabled / no default-deny
- Fail2ban absent with exposed SSH
- World-readable private keys or `authorized_keys` issues
- Expired/self-signed certs, passwordless sudo, outdated SSH protocol options

**Open questions:**
- Ack scope: per-host, per-check, or per-(host, check) pair? (Likely the pair.)
- Should acknowledgements expire (re-surface after N days) or last forever until
  explicitly revoked?
- How do we safely reload sshd without dropping the current session?
