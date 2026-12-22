# #186: bounded manual delivery probe (offline review only)

This is the separate #186 work branch; it is not a new polling job, a VPN
recovery rule, a DNS switch or an installed release. Do not send Internet
traffic on the strength of the supplied device observation alone.

## Evidence from Keenetic Viva

On the target, the installed BusyBox ip applet successfully read a local
route with IPv4 from and oif selectors. The returned route was local
127.0.0.1 from 127.0.0.1 dev lo. That confirms the applet syntax on the
target, but no external route, usable source address on the tunnel,
transport binding, availability or per-client native admission. No packet
was needed for that lookup. A client-scoped rule/ownership gate is separate.

## Local diagnostic contract

- Only an explicit manual invocation with tunnel name and a separately
  trusted single IPv4 address can attempt transfer. No DNS bootstrap: curl
  carries the fixed TLS name and the exact trusted address via --resolve.
  Missing/ambiguous peer, source, device, link or route is a refusal.
- The unchanged immutable HTTPS asset is fetched once, with normal public
  TLS trust and hostname verification, a mandatory device bind, no proxy,
  redirect or retry, and fixed byte and time limits. Successful result
  requires HTTP 200, exact size and SHA-256, unchanged interface identity,
  matching actual local and remote addresses and repeated exact FIB lookup.
  TLS, truncation, changed route and changed content are distinct outcomes.
- The latest result is only in RAM. No customer DNS/route configuration,
  package feed, panel selector, automatic health or active writer changes.
  The short health check remains a separate signal.

The BPF/firmware forwarding path and user-client traffic are not inferred
from this router-origin diagnostic. Any live HTTPS trial still needs a
separately accepted controlled peer/path and a safe time. Native routing and
normal fix.40 release gates are unchanged.
