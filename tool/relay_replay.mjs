// The relay for replay (replay_test.go, gen_test.go): one real Relay
// (server/relay.mjs, in memory). Each stdin line is either
//   - a /v1/events body the Hook sent, for the one default host, or
//   - {"host": name, "body": {...}}: a body sent by the pairing `name`, or
//   - {"reset": {"hosts": [{"name", "active"}], "follow": name|null}}: a new
//     relay with one phone and these pairings; an inactive one is revoked (the
//     phone deleted that server, the relay answers 401), and the phone's Live
//     Activity follows `follow`.
// Each stdout line is the relay's answer as the Hook reads it, {"status":202,
// "accepted":true} or {"status":400,"error":"…","reason":"…"}, plus "shown":
// the event the Live Activity shows now (null without one).
import { createInterface } from 'node:readline';
import { Relay } from '../server/relay.mjs';

let now = 1800000000000;
let relay, hosts, followed;
function reset({ hosts: wanted = [{ name: 'replay', active: true }], follow = null } = {}) {
  relay?.close();
  relay = new Relay({ path: ':memory:', now: () => now, deliver: async () => ({ accepted: true }) });
  const owner = relay.handle('POST', '/v1/register', null, { invite: relay.invite().invite, deviceToken: 'a'.repeat(64) }).ownerToken;
  hosts = {};
  followed = follow;
  for (const { name } of wanted) {
    const { pairingCode } = relay.handle('POST', '/v1/pair', owner, { hostId: name });
    hosts[name] = relay.handle('POST', '/v1/pair/exchange', null, { pairingCode }).hostToken;
  }
  if (follow) {
    const ticket = relay.handle('POST', '/v1/live-activity', owner, { hostId: follow, activityId: 'replay-activity' }).registrationToken;
    relay.handle('PUT', '/v1/live-activity/token', ticket, { activityId: 'replay-activity', pushToken: 'b'.repeat(64) });
  }
  for (const { name, active } of wanted) {
    if (!active) relay.handle('POST', '/v1/hosts/revoke', owner, { hostId: name });
  }
}
reset();
for await (const line of createInterface({ input: process.stdin })) {
  if (!line.trim()) continue;
  const input = JSON.parse(line);
  if (input.reset) {
    reset(input.reset);
    process.stdout.write('{"ok":true}\n');
    continue;
  }
  const [token, body] = input.body && typeof input.host === 'string'
    ? [hosts[input.host], input.body] : [Object.values(hosts)[0], input];
  now += 60000; // one event a minute: replay never meets the relay's rate limit
  let answer;
  try {
    answer = { status: 202, ...relay.handle('POST', '/v1/events', token, body) };
  } catch (error) {
    answer = { status: error.status ?? 500, error: error.code ?? 'internal_error', ...(error.reason ? { reason: error.reason } : {}) };
  }
  const live = relay.get('SELECT latest_event_id, shown_session FROM live_activities');
  answer.shown = live?.latest_event_id ?? null;
  // The Live Activity row itself: the shown event and the session it names
  // (not `live`: that is the relay's own answer field, e.g. "older_event").
  answer.liveRow = live ? { event: live.latest_event_id ?? null, session: live.shown_session ?? null } : null;
  // The followed host's per-session rows (the Live Activity's aggregate lines).
  if (followed) {
    answer.sessions = Object.fromEntries(relay.db.prepare("SELECT session, state FROM session_states WHERE host=? AND state!='ended'")
      .all(followed).map(row => [row.session, row.state]));
  }
  process.stdout.write(JSON.stringify(answer) + '\n');
}
relay.close();
