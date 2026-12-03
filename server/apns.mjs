// APNs over node:http2 (Node server). Payloads/tokens: apns-core.mjs.
import { connect } from 'node:http2';
export { providerToken, notificationRequest } from './apns-core.mjs';

export function sendNotification(request, { connectFn = connect, timeoutMs = 10000 } = {}) {
  // Request must come from notificationRequest; prevent accidental token exfiltration.
  if (!['https://api.sandbox.push.apple.com', 'https://api.push.apple.com'].includes(request.origin)) {
    throw new Error('Non-APNs destination refused');
  }
  return new Promise((resolve, reject) => {
    let client, stream, timer, settled = false;
    const finish = (error, result) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      stream?.close();
      client?.destroy();
      if (error) reject(error); else resolve(result);
    };
    timer = setTimeout(() => finish(new Error('APNs request timed out; delivery unknown')), timeoutMs);
    try {
      client = connectFn(request.origin);
      client.on('error', () => finish(new Error('APNs transport failed; delivery unknown')));
      client.on('close', () => finish(new Error('APNs connection closed; delivery unknown')));
      stream = client.request(request.headers);
      let status, response = '';
      stream.setEncoding('utf8');
      stream.on('response', headers => { status = headers[':status']; });
      stream.on('data', chunk => {
        response += chunk;
        if (response.length > 4096) finish(new Error('APNs response too large'));
      });
      stream.on('error', () => finish(new Error('APNs stream failed; delivery unknown')));
      stream.on('end', () => {
        let reason;
        try { reason = JSON.parse(response).reason; } catch { /* empty success body */ }
        resolveResult();
        function resolveResult() {
          if (!Number.isInteger(status)) return finish(new Error('Missing APNs response status'));
          finish(null, {
            accepted: status === 200, status,
            reason: typeof reason === 'string' && /^[A-Za-z]{1,80}$/.test(reason) ? reason : undefined,
            invalidateDevice: status === 410,
            retryable: status === 429 || status >= 500,
          });
        }
      });
      stream.on('close', () => finish(new Error('APNs stream closed; delivery unknown')));
      stream.end(request.body);
    } catch {
      finish(new Error('APNs transport setup failed'));
    }
  });
}
