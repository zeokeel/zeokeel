import { readFileSync } from 'node:fs'
const names = new Set(Intl.supportedValuesOf('timeZone'))
for (const line of readFileSync(process.argv[2], 'utf8').split('\n')) {
  const f = line.split(' ')
  if (f[0] === 'Z') names.add(f[1])
  if (f[0] === 'L') { names.add(f[1]); names.add(f[2]) }
}
const IANA = /^[A-Za-z][A-Za-z0-9_+.-]*(?:\/[A-Za-z0-9_+.-]+)+$/
const rows = []
for (const name of [...names].sort()) {
  if (name !== 'UTC' && !IANA.test(name)) continue
  let canonical
  try { canonical = new Intl.DateTimeFormat('en-US', { timeZone: name }).resolvedOptions().timeZone } catch { continue }
  rows.push(`\t${JSON.stringify(name.toLowerCase())}: ${JSON.stringify(canonical)},`)
}
console.log(`// Code generated from Node ${process.version} (ICU ${process.versions.icu}, tz ${process.versions.tz}); DO NOT EDIT.
//
// icuTimeZones maps every lower-cased UTC or Area/Location zone name that ICU
// accepts to the name Intl.DateTimeFormat#resolvedOptions().timeZone answers
// for it (V8 folds Etc/UTC and Etc/GMT aliases to "UTC"). Candidate names are
// Intl.supportedValuesOf("timeZone") plus every Zone and Link in tzdata.zi.
// Regenerate: node icu_time_zones_gen.mjs /usr/share/zoneinfo/tzdata.zi > icu_time_zones.go
// (see PARITY.md).

package time

var icuTimeZones = map[string]string{
${rows.join('\n')}
}`)
