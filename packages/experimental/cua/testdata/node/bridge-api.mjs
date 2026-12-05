// Loads the materialized embedded bridge named by CUA_BRIDGE_URL.
const { connectCua } = await import(process.env.CUA_BRIDGE_URL)
export { connectCua }
/** DSH `createCuaApi(dispatch)`: the bridge's object API over one dispatcher. */
export const createCuaApi = dispatch => connectCua(() => dispatch)
