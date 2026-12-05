// Minimal vitest-compatible runner used by the Go tests to execute DSH's
// object-API specs (translated copies in this directory) against the
// embedded lib/bridge.js. Only the matchers those specs use are provided.
import { isDeepStrictEqual, inspect } from 'node:util'

const tests = []
const prefix = []

export function describe(name, body) {
  prefix.push(name)
  try { body() } finally { prefix.pop() }
}

function format(name, row) {
  let i = 0
  const values = Array.isArray(row) ? row : [row]
  return name.replace(/%[sjdio]/g, () => {
    const value = values[i++]
    return typeof value === 'string' ? value : JSON.stringify(value)
  })
}

export function it(name, fn) { tests.push({ name: [...prefix, name].join(' > '), fn }) }
it.each = table => (name, fn) => {
  for (const row of table) {
    const args = Array.isArray(row) ? row : [row]
    it(format(name, row), () => fn(...args))
  }
}
export const test = it

const ASYMMETRIC = Symbol('asymmetric')

function matches(actual, expected) {
  if (expected && expected[ASYMMETRIC]) return expected.test(actual)
  if (expected === actual) return true
  if (Array.isArray(expected)) {
    return Array.isArray(actual) && actual.length === expected.length && expected.every((e, i) => matches(actual[i], e))
  }
  if (expected && typeof expected === 'object' && actual && typeof actual === 'object') {
    if (expected instanceof Error || actual instanceof Error) return isDeepStrictEqual(actual, expected)
    const keys = Object.keys(expected).filter(k => expected[k] !== undefined)
    const actualKeys = Object.keys(actual).filter(k => actual[k] !== undefined)
    if (keys.length !== actualKeys.length) return false
    return keys.every(k => Object.hasOwn(actual, k) && matches(actual[k], expected[k]))
  }
  return Object.is(actual, expected)
}

function subset(actual, expected) {
  if (expected && expected[ASYMMETRIC]) return expected.test(actual)
  if (Array.isArray(expected)) {
    return Array.isArray(actual) && actual.length === expected.length && expected.every((e, i) => subset(actual[i], e))
  }
  if (expected && typeof expected === 'object') {
    return actual !== null && typeof actual === 'object'
      && Object.keys(expected).every(k => subset(actual[k], expected[k]))
  }
  return Object.is(actual, expected)
}

function fail(message) { throw new Error(message) }
const show = value => inspect(value, { depth: 8 })

function throwMatches(error, expected) {
  if (expected === undefined) return true
  const message = error instanceof Error ? error.message : String(error)
  if (typeof expected === 'string') return message.includes(expected)
  if (expected instanceof RegExp) return expected.test(message)
  if (typeof expected === 'function') return error instanceof expected
  if (expected instanceof Error) return message === expected.message
  if (expected && typeof expected === 'object') return subset(error, expected)
  return false
}

function matchers(actual, negate) {
  const check = (pass, message) => { if (pass === negate) fail((negate ? 'not: ' : '') + message) }
  const calls = () => {
    if (!actual || !actual.mock) fail('expected a mock function')
    return actual.mock.calls
  }
  return {
    toBe: expected => check(Object.is(actual, expected), `expected ${show(actual)} to be ${show(expected)}`),
    toEqual: expected => check(matches(actual, expected), `expected ${show(actual)} to equal ${show(expected)}`),
    toStrictEqual: expected => check(isDeepStrictEqual(actual, expected), `expected ${show(actual)} to strictly equal ${show(expected)}`),
    toMatchObject: expected => check(subset(actual, expected), `expected ${show(actual)} to match ${show(expected)}`),
    toHaveLength: length => check(actual?.length === length, `expected length ${length}, got ${actual?.length}`),
    toHaveProperty: (key, ...value) => {
      const has = actual !== null && actual !== undefined && key in Object(actual)
      check(has && (value.length === 0 || matches(actual[key], value[0])), `expected property ${key} on ${show(actual)}`)
    },
    toBeUndefined: () => check(actual === undefined, `expected ${show(actual)} to be undefined`),
    toBeDefined: () => check(actual !== undefined, 'expected a defined value'),
    toBeInstanceOf: type => check(actual instanceof type, `expected instance of ${type.name}`),
    toContain: item => check(actual.includes(item), `expected ${show(actual)} to contain ${show(item)}`),
    toThrow: expected => {
      let thrown = false, error
      try { actual() } catch (e) { thrown = true; error = e }
      check(thrown && throwMatches(error, expected), `expected throw matching ${show(expected)}, got ${show(error)}`)
    },
    toHaveBeenCalled: () => check(calls().length > 0, 'expected a call'),
    toHaveBeenCalledOnce: () => check(calls().length === 1, `expected one call, got ${calls().length}`),
    toHaveBeenCalledTimes: n => check(calls().length === n, `expected ${n} calls, got ${calls().length}: ${show(calls())}`),
    toHaveBeenCalledWith: (...args) => check(calls().some(call => matches(call, args)), `expected call ${show(args)} in ${show(calls())}`),
    toHaveBeenLastCalledWith: (...args) => check(calls().length > 0 && matches(calls().at(-1), args),
      `expected last call ${show(args)}, got ${show(calls().at(-1))}`),
    toHaveBeenCalledExactlyOnceWith: (...args) => check(calls().length === 1 && matches(calls()[0], args),
      `expected exactly one call ${show(args)}, got ${show(calls())}`),
  }
}

export function expect(actual) {
  const positive = matchers(actual, false)
  positive.not = matchers(actual, true)
  const settled = async (wantReject) => {
    let value, rejected = false
    try { value = await actual } catch (error) { value = error; rejected = true }
    if (rejected !== wantReject) fail(wantReject ? `expected rejection, resolved ${show(value)}` : `expected resolution, rejected ${show(value)}`)
    return value
  }
  const asyncMatchers = (wantReject) => new Proxy({}, {
    get: (_, name) => {
      if (name === 'not') {
        return new Proxy({}, { get: (_, inner) => async (...args) => {
          const value = await settled(wantReject)
          return matchers(wantReject && inner === 'toThrow' ? () => { throw value } : value, true)[inner](...args)
        } })
      }
      return async (...args) => {
        const value = await settled(wantReject)
        if (wantReject && name === 'toThrow') return matchers(() => { throw value }, false).toThrow(...args)
        return matchers(value, false)[name](...args)
      }
    },
  })
  positive.resolves = asyncMatchers(false)
  positive.rejects = asyncMatchers(true)
  return positive
}
expect.objectContaining = expected => ({ [ASYMMETRIC]: true, test: actual => subset(actual, expected) })
expect.any = type => ({ [ASYMMETRIC]: true, test: actual => actual !== null && actual !== undefined && (Object(actual) instanceof type || actual.constructor === type) })

const typeProxy = new Proxy(function () {}, { get: () => typeProxy, apply: () => typeProxy })
export const expectTypeOf = () => typeProxy

function mockFunction(implementation) {
  const once = []
  let impl = implementation
  const fn = function (...args) {
    fn.mock.calls.push(args)
    const next = once.length ? once.shift() : impl
    return next ? next.apply(this, args) : undefined
  }
  fn.mock = { calls: [] }
  fn.mockResolvedValueOnce = value => { once.push(async () => value); return fn }
  fn.mockRejectedValueOnce = value => { once.push(async () => { throw value }); return fn }
  fn.mockReturnValueOnce = value => { once.push(() => value); return fn }
  fn.mockImplementation = next => { impl = next; return fn }
  fn.mockImplementationOnce = next => { once.push(next); return fn }
  fn.getMockImplementation = () => impl
  fn.mockClear = () => { fn.mock.calls = []; return fn }
  return fn
}
export const vi = { fn: mockFunction }

/** Brands are compile-time only. */
export const brandString = value => value

/** Native failure shape used by the specs' fixture dispatchers. */
export class NativeError extends Error {
  constructor(code, message, options) {
    super(`${code}: ${message}`, options)
    this.name = 'NativeError'
    this.code = code
  }
}

/** Run the collected tests; prints one line per result and exits nonzero on failure. */
export async function run() {
  let failed = 0
  for (const { name, fn } of tests) {
    try {
      await fn()
      console.log(`ok ${name}`)
    } catch (error) {
      failed++
      console.log(`FAIL ${name}\n  ${String(error?.stack ?? error).split('\n').slice(0, 4).join('\n  ')}`)
    }
  }
  console.log(`${tests.length - failed}/${tests.length} passed`)
  process.exitCode = failed ? 1 : 0
}
