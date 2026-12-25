# Explicit new service: scoped exclusive native transaction

The existing Panel command `service on ID OpkgTunN` (new service, explicitly
chosen VWARD VPN tunnel; not Automatic) now dispatches to the native core
under the same route admission lock. It does not fall back to the old
shell "members first, route later" path if the core, tunnel, catalog, or
native configuration evidence is unavailable. Existing ordinary Auto
operations remain unchanged. The new path never writes DNS servers, profiles,
existing lists, the RU WAN group, or the tunnel itself.

For a new selection, a reserved service-specific name must be independently
observed unused, including dangling references; no preexisting group is
adopted. The functional catalog and saved local intent are checked again
throughout. Explicit VPN policy is used, including eligible Russian
dependencies where unambiguous. Shared/foreign scope, exclusions, DNS overlap,
unknown syntax or a conflicting RU group hold the transaction; no existing
route is retargeted to override another list.

Three durable phases, each with a fresh native A/B/A running+flash+running
baseline, exact positive command ACK, whole unrelated-config CAS, and actual
independent saved readback before the next phase:

1. Create a private **empty** FQDN group carrying the operation marker.
2. Install exactly `dns-proxy route object-group GROUP OpkgTunN auto reject`.
   Confirm this option set and the only reference in the independently saved
   empty group before any domain can be added.
3. Include the exact validated scope, independently save and reread it, then
   publish the claim and selected service row atomically under the same lock.

The syntax is the documented global Default-policy option combination in
KeeneticOS 5.1/5.2. The native firmware version and local tunnel Up/Running
state must remain stable. This proves configuration only, not client TCP
delivery, effective routing for IPv4/IPv6, or physical failover. If the
firmware does not expose a complete empty group, does not support the option
set, or cannot provide the independent saved frame, no members are added.

After interruption, retry the same explicit service+tunnel action. An
acknowledged phase that is independently saved byte-exact may advance without
replaying the native command. Wrong/missing ACK, unsaved/mixed frame, changed
owner/catalog/intent or foreign mutation remains HOLD; no automatic deletion,
compensation, or broad save of an ambiguous foreign change. The pending
core journal blocks other stock console/core/update writes. Local publication
is recoverable after final independent saved membership; an unknown native
outcome requires explicit recovery with the evidence retained. Existing
exclusive bootstrap selections are not silently downgraded by the older
retarget path: changing VPN holds; the owner can explicitly turn the service
off and then on with a different supported tunnel.

Explicit OFF for a saved bootstrap marker is a separate native transaction
with exact current claim and the original saved creation journal. It removes
only the exact existing exclusive route, independently saves/readbacks, then
deletes the now-unreferenced exact group and independently saves/readbacks
again. No fallback route, name-server row or DNS profile is inserted. Only
after confirmed absence does the service row and owned claim disappear.
Uncertain results remain pending, no blind undo or replacement by plain auto;
repeat the same explicit OFF to complete an acknowledged independently saved
phase, including interruption during local publication. An unknown ACK,
foreign dependency or changed image stays HOLD.

The fixture backend exercises real phase commands and disjoint running/flash
images, including failed/missing/wrong ACK, wrong options, external edits,
loss of save reply for every phase, explicit RU, and competing scopes.
The stock shell dispatch fixture verifies lock ownership, no legacy fallback
and exact pending retry. No router was contacted. This does not claim
physical support for initial empty-group routing on every hardware model.
