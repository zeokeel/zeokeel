#!/usr/bin/env node
/**
 * Golden for `parseEnv`: Node's own `util.parseEnv` output for a fixed corpus.
 * The Go port (`packages/boot/app-boot/env.go` `ParseEnv`) must reproduce it
 * byte for byte, so the `.env` dialect stays the one DSH reads.
 *
 *   node tools/dshgolden/parse-env.mjs > packages/boot/app-boot/testdata/parse-env.json
 */
import { parseEnv } from 'node:util'

const corpus = [
  'A=1\nB=two words\n',
  '# comment\nA=1 \n  B = 2\n',
  'C="quoted value"\nD=\'sq val\'\n',
  'E=a#b\nF=a #b\n',
  'G=\nH="a\\nb"\nI=\'a\\nb\'\n',
  'export J=5\n',
  'K:colon\n',
  'L=x\nL=y\n',
  'M=true\nN=null\nO=1.5\n',
  'P="a b"#c\n',
  'Q=a\n\n\nR=b\n',
  'S="multi\nline"\n',
  'T = spaced value \n',
  'U=  "dq"  \n',
  'V=a\\tb\n',
  'W="a\\"b"\n',
  'X=`bt`\n',
  'Y=a b # c\n',
  'Z=1_000\n',
  'EMPTY=\n=noname\n',
  'A1="x y"\nB1=\'it\'\'s\'\n',
  'A.B-c_d=1\n',
  'A=a=b\n',
  'A=a\r\nB=b\r\n',
  "A='multi\nline'\n",
  'A="a b" trailing\n',
  '  # indented comment\nA=1\n',
  '\ufeffA=1\n',
  'A="${B}"\n',
  'A=$B\n',
  'export   C = 3\n',
  "A='x' # c\n",
  'A=""\n',
  "A=''\n",
  'A=   \n',
  'A=1 #\n',
  'A=1#\n',
  'A=#\n',
  'A="a#b"\n',
  'A="un\nclosed\n',
  'A=va\\lue\n',
  'A="a\\\\b"\n',
  'export=A=1\n',
  'X=\'it\'s here\'\n',
  'A=`a b`\n',
  'A=1\nA=2\nB=3\n',
  'noequals\nA=1\n',
  'A="\\\\n"\n',
]
const cases = corpus.map(content => ({ content, parsed: parseEnv(content) }))
process.stdout.write(`${JSON.stringify({ node: process.version, cases }, null, 2)}\n`)
