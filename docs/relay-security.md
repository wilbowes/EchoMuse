# Relay: threat model and protocol

The relay joins an Echo away from home to its own controller. Both dial out
to it. This page is the contract; the code and its tests cite rule numbers.

**The relay is untrusted.** Everything below has to hold with the relay run by
an attacker.

## What each party can do

| Party | Can | Cannot |
|---|---|---|
| Relay operator, or whoever breaks in | See IP addresses, times and data volumes; drop or delay connections | Read or change audio, commands, config or tokens; impersonate either end |
| Anyone on the internet | Open a socket and be refused | Learn whether a home exists; reach a controller |
| A removed Echo | Nothing: its live streams close and new ones are refused | |
| A stolen, still enrolled Echo | What that Echo could do at home, until it is removed | Act as another Echo |

## Two layers

- **Inner:** the existing device link. TLS to the controller, checked against
  the CA the Echo pinned at pairing, then its token. The relay carries this as
  opaque bytes. All confidentiality and integrity comes from here.
- **Outer:** a WebSocket to the relay, authenticated with Ed25519 keys. It
  decides only who may ask for a connection.

## Rules

1. **No CA, no relay.** An Echo without a usable pinned CA never dials it.
   There is no plain mode and no pairing over it.
2. **A relayed connection always needs a matching token.** The leniency for a
   token not yet confirmed (`em_linkauth.decide` rule 2) is for the LAN only.
3. **Relayed connections reach their own listener**, never the LAN one, so
   their origin is known by where they arrive and not by an address. They
   reach the three device planes and nothing else.
4. **Each side makes its own key; private keys never travel.** The Echo's
   public key reaches the controller over its authenticated link.
5. **Every connection signs a fresh 32-byte challenge** together with its role,
   the relay's host name and what it asks for, so a signature cannot be reused
   for another connection, role or relay.
6. **An Echo reaches only a home that lists its key.** The list comes from the
   controller and is held in memory. On a removal the controller first drops
   every connection of that Echo itself, then tells the relay: a relay that
   wants to can stall being told.
7. **When a controller's connection goes, its streams close.** The relay could
   not hear of a removal otherwise.
8. **The relay connects to nothing.** It only joins two connections it accepted,
   and the controller follows no redirect from it.
9. **Refusals look the same** whatever the cause.
10. **Everything is bounded** before authentication (sockets, time, size,
    request bodies, rate per address, sockets per IPv6 /48) and after it
    (streams, bytes, pings). The controller bounds the relay too: 64 KB from a
    connection not yet proved, a limit on streams, and on what may queue at
    either end of one that is not being read, from the dial to the close. An
    Echo reads at most 64 KB before the relay has connected it.
11. **Logs carry counts only**: no address, key or home id.
12. **A relay belongs to one owner.** It will not start without an access code,
    and has no open mode. The project runs none: whoever runs the controller
    runs its relay.
13. **Only an Echo that listens privately may connect.** One set to stream to
    the controller is refused at the switch and again at the gate, so a remote
    room is never sent across the internet continuously.
14. **The switch needs the Echo at home**, on its TLS link. It gets its relay
    settings, and its key is accepted, nowhere else.

## Protocol, version 1

WebSocket, each frame at most 65,536 bytes. Base64 is standard, padded.
`home id` is the lower-case hex SHA-256 of the home's 32-byte public key.

The relay speaks first: `{"v":1,"nonce":"<32 bytes>"}`. The client answers
within 10 s: `{"v":1,"key":"<public key>","sig":"<signature>", ...}`. The
signature covers these lines joined by `\n`:

    echomuse-relay/1
    <role>            home | accept | echo
    <relay host>      as dialled, lower case, with no port
    <subject>         home: empty; accept: stream id; echo: home id
    <nonce>           base64, as received

| Path | Extra fields | Then |
|---|---|---|
| `/v1/home` | `code`: base64 HMAC-SHA256 of the signed text, keyed by the code | Relay sends `{"type":"ready","version":"<its build>"}`. Controller sends `{"type":"allow","echoes":["<key>"]}` on every change; relay sends `{"type":"open","id":"<stream id>","echo":"<key>"}` |
| `/v1/accept` | `id`, also sent as the header `X-Relay-Stream` | `{"type":"ready"}`, then binary frames |
| `/v1/echo` | `home` | `{"type":"ready"}`, then binary frames |

The header lets a home's answer past the per-address limits, once for each
stream the relay is waiting on. Without it a stranger behind the same public
address (carrier-grade NAT) could keep an Echo out. An older relay ignores it.

## Known limits

- Behind a proxy the per-address limits trust one header. The proxy must
  overwrite what a client sends in it; check that on a real deployment.
- A relay can always refuse service. Nothing here prevents that.
- A hotel network working with whoever runs the relay can make an Echo think
  it is home. It still reaches only its own controller, which still knows the
  connection came through the relay, so the gain is an extra reconnect.
