// The lab's relay: the real Relay (server/relay.mjs, in memory)
// behind the real HTTP layer and queue scheduler, on 127.0.0.1 only, with a
// fake APNs. The real apnsDelivery builds every request (alert, Live Activity
// update, push-to-start); the fake `send` stores it instead of calling Apple
// and streams it to stdout for the lab's phone sink. Never any network.
//
// stdout, one JSON object per line:
//   {"ready": {"port"}}
//   {"reply": id, ...}                        answer to a stdin command
//   {"events": {at, host, body, status, answer, shown}}  every POST /v1/events the Hook
//       made, and the event the Live Activity shows after it
//   {"apns": {seq, at, kind, host, eventId, headers, body}}  every request the fake APNs got
// stdin, one JSON command per line, each with an "id":
//   {"id", "setup": {"hosts": [{"name", "active"}], "follow": name|null}}
//       one phone (device token) with these pairings; answers {"tokens": {name: hostToken}}
//   {"id", "faults": {"eventsDelayMs", "events5xx", "apnsDelayMs", "apnsFail"}}
//       the lessons dimensions: a slow relay, 5xx answers (count), a slow
//       or failing APNs (count)
//   {"id", "state": true}  the Live Activity rows and queued events
import { createInterface } from 'node:readline';
import { Relay, httpServer, queueScheduler } from '../server/relay.mjs';
import { apnsDelivery } from '../server/relay-core.mjs';

const out = value => process.stdout.write(JSON.stringify(value) + '\n');
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
let faults = { eventsDelayMs: 0, events5xx: 0, apnsDelayMs: 0, apnsFail: 0 };
let seq = 0;

const send = async request => {
  if (faults.apnsDelayMs) await sleep(faults.apnsDelayMs);
  const path = request.headers[':path'];
  const topic = request.headers['apns-topic'];
  let body;
  try { body = JSON.parse(request.body); } catch { body = request.body; }
  const kind = topic.endsWith('.liveactivity') ? (body?.aps?.event === 'start' ? 'start' : 'live') : 'alert';
  const failing = faults.apnsFail > 0;
  if (failing) faults.apnsFail--;
  out({ apns: { seq: seq++, at: Date.now(), kind, token: path.split('/').pop(), headers: request.headers, body,
    eventId: body?.shinphony?.eventId ?? body?.aps?.['content-state']?.eventId ?? null, failed: failing } });
  return failing ? { status: 503, reason: 'ServiceUnavailable', retryable: true } : { status: 200, accepted: true };
};

const relay = new Relay({ path: ':memory:', environment: 'sandbox',
  deliver: apnsDelivery({ keyId: 'LAB0000000', teamId: 'LAB0000000' }, send, Date.now, async () => 'lab-provider-token') });
const scheduler = queueScheduler(relay);
const inner = httpServer(relay, scheduler.wake);
const handler = inner.listeners('request')[0];
inner.removeAllListeners('request');

// The lab's own layer in front of the real one: faults, and a copy of every
// event the Hook sent (the body as the relay got it, and the answer).
inner.on('request', async (req, res) => {
  if (req.url !== '/v1/events' || req.method !== 'POST') return handler(req, res);
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  const raw = Buffer.concat(chunks);
  if (faults.eventsDelayMs) await sleep(faults.eventsDelayMs);
  const auth = req.headers.authorization?.slice(7);
  const host = Object.entries(tokens).find(([, token]) => token === auth)?.[0] ?? null;
  let body;
  try { body = JSON.parse(raw.toString('utf8')); } catch { body = null; }
  if (faults.events5xx > 0) {
    faults.events5xx--;
    out({ events: { at: Date.now(), host, body, status: 503, answer: { error: 'unavailable' } } });
    res.writeHead(503, { 'Content-Type': 'application/json', Connection: 'close' });
    res.end('{"error":"unavailable"}');
    return;
  }
  // Replay the body into the real handler and capture its answer.
  const { Readable } = await import('node:stream');
  const fake = Object.assign(Readable.from([raw]), { method: req.method, url: req.url, headers: req.headers });
  const writeHead = res.writeHead.bind(res), end = res.end.bind(res);
  let status = 0;
  res.writeHead = (code, headers) => { status = code; return writeHead(code, headers); };
  res.end = data => {
    let answer;
    try { answer = JSON.parse(String(data)); } catch { answer = null; }
    // What the followed Live Activity shows once the relay took this event.
    const shown = relay.get('SELECT latest_event_id FROM live_activities')?.latest_event_id ?? null;
    out({ events: { at: Date.now(), host, body, status, answer, shown } });
    return end(data);
  };
  return handler(fake, res);
});

let tokens = {};
let owner;
function setup({ hosts = [{ name: 'lab-host', active: true }], follow = null } = {}) {
  owner = relay.handle('POST', '/v1/register', null, { invite: relay.invite().invite, deviceToken: 'a'.repeat(64) }).ownerToken;
  tokens = {};
  for (const { name } of hosts) {
    const { pairingCode } = relay.handle('POST', '/v1/pair', owner, { hostId: name });
    tokens[name] = relay.handle('POST', '/v1/pair/exchange', null, { pairingCode }).hostToken;
  }
  if (follow) {
    const ticket = relay.handle('POST', '/v1/live-activity', owner, { hostId: follow, activityId: 'lab-activity' }).registrationToken;
    relay.handle('PUT', '/v1/live-activity/token', ticket, { activityId: 'lab-activity', pushToken: 'b'.repeat(64) });
  }
  for (const { name, active } of hosts) {
    if (active === false) relay.handle('POST', '/v1/hosts/revoke', owner, { hostId: name });
  }
  return { tokens };
}

inner.listen(0, '127.0.0.1', () => out({ ready: { port: inner.address().port } }));
for await (const line of createInterface({ input: process.stdin })) {
  if (!line.trim()) continue;
  let command;
  try { command = JSON.parse(line); } catch { continue; }
  try {
    if (command.setup) out({ reply: command.id, ...setup(command.setup) });
    else if (command.faults) { faults = { ...faults, ...command.faults }; out({ reply: command.id, faults }); }
    else if (command.state) {
      out({ reply: command.id, liveActivities: relay.db.prepare('SELECT host, activity_id, latest_event_id FROM live_activities').all(),
        queued: relay.get("SELECT count(*) n FROM events WHERE state='queued'").n });
    } else out({ reply: command.id, error: 'unknown_command' });
  } catch (error) {
    out({ reply: command.id, error: String(error.code ?? error.message) });
  }
}
scheduler.stop();
inner.close();
relay.close();
