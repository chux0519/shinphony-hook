// Request body caps, shared by the Node relay (relay.mjs) and the Cloudflare
// Worker entry (worker/src/index.mjs): one table, so a lane's limits cannot
// drift between the two runtimes.
export const bodyLimit = path => path === '/v1/register' || path === '/v1/device' ? 32768
  // A sealed inventory blob is at most 24 KB; this leaves room for the wrapper.
  : path === '/v1/events' ? 4096
  : path === '/v1/inventory' ? 32768 : 2048;