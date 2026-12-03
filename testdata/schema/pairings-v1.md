# Pairings contract v1 (iter-20261130-pairing-replace)

A computer can hold several pairings of one phone (an old plaintext one beside a new private one) and sends
every event to each. Nothing in a pairing said which phone it belongs to. The App now sends a **phone tag**,
and the Hook lists its pairings so the user can retire the old ones. Nothing is retired automatically
(F1b's dead 401 pairings are unchanged). Schema: `pairings-v1.schema.json`; fixtures: `testdata/pairings/`
(outputs are what this Hook prints; `go test -run TestPairingsContractFixtures -update-pairings`).

## Phone tag

`phone` = first 32 lowercase hex of `HMAC-SHA256(phone secret, server host key fingerprint)` (the App's).
Stored in the credential file, never printed, never traced. Malformed → `invalid_phone` (400), nothing changed.

| input | rule |
|---|---|
| `pair` with `code` (fresh pair) | stores `phone` |
| `pair` without `code` (in-place update) | stores `phone` only when the pairing has none; `updated` lists `"phone"` when it did; answer has `thisPhone` (stored tag == input). A different tag is **never stored and is not an error**: `thisPhone: false`, the rest of the update still applies |
| `pairing-status` | same rule as the update (the next reach); answers `phoneTagged` (always present on a Hook that knows tags; `false` when not paired) and, when the input had `phone` and the pairing is tagged, `thisPhone` |

In-place updates keep the credential file's mtime: it is the pairing's creation time.

## `pairings` JSON forms

| command | stdout |
|---|---|
| `shinphony-hook pairings --stdin` with `{"phone"?, "retireProfiles"?: [profile…]}` (the App's form) | `{"pairings":[pairing…],"retired":[profile…]}` |
| `shinphony-hook pairings --json [--phone <tag>]` | `{"pairings":[pairing…]}` |
| `shinphony-hook pairings --retire-profile <profile>` | `{"retired":"<profile>"}` |
| any failure | `{"error": code}` and a nonzero exit; nothing moved. `unknown_profile` (any listed profile is not an active pairing: none is retired), `invalid_input`, `service_outdated` (the running service predates the route: restart it; the command never retires beside a service that may be sending) |

`pairing` = `{profile, lane, private, created, last, thisPhone}`: `created` the credential's mtime (RFC 3339 UTC),
`last` `{code, at}` of the relay's last answer for it (`accepted`, `http_401`, …) or `null`, `thisPhone` `true`/`false`
for a tagged pairing when the caller gave `phone`, else `"unknown"`. Every active pairing is listed, the caller's own
included (the App finds it by profile). Never a token, hostId, host hash or tag.

A retire moves the credential to `<creds>/retired/` (as F1b), drops the pairing's pending events, sets its
`pairing_health` last code to `pairing_retired`, and traces `deliver.pairing_retired` with `data.by: "user"`
(trace-v1.md). When the service runs, the forms go through it (POST /v1/pairings, under the delivery lock, so
nothing is sent to a pairing after its retire answers; the service's trace records it); otherwise (no service answers) the command does it itself. A Hook older than this contract exits nonzero on these flags (the App: no sheet).
The text `pairings` list and `pairings --retire <hostId>` are unchanged.
