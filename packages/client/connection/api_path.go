// Port of DSH packages/client/connection/src/api-path.ts.
//
// The /api URL prefix — single source for both halves of the web transport.
// The node half registers this prefix on the web server.

package connection

// APIPath is the route prefix owning every api request (`/api` and
// `/api/<anything>`).
const APIPath = "/api"
