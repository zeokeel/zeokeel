// 命令步骤的业务标题（第 21.3.4.3 节，ADR-368，修 U3）：模型没给 description 时，从 bash 命令里提取主程序做概括，
// 例如 `cd "$WORK" && cat > a.py <<'EOF' … EOF\npython3 a.py` → "运行 Python 脚本 a.py"。只产出 i18n 键（assistantProcess.cmd.*）。

export interface CommandSummary {
  key: string
  params?: Record<string, string>
}

/** 去掉 heredoc 正文（<<EOF … EOF），保留起始行。 */
function stripHeredocs(cmd: string): string {
  const lines = cmd.replace(/\r\n/g, '\n').split('\n')
  const out: string[] = []
  let end: string | undefined
  for (const line of lines) {
    if (end !== undefined) {
      if (line.trim() === end) end = undefined
      continue
    }
    out.push(line)
    const m = /<<-?\s*(['"]?)([A-Za-z_][\w]*)\1/.exec(line)
    if (m) end = m[2]
  }
  return out.join('\n')
}

/** 粗略分词：按空白切分，尊重单 / 双引号。 */
function tokenize(s: string): string[] {
  const out: string[] = []
  const re = /"((?:[^"\\]|\\.)*)"|'([^']*)'|(\S+)/g
  for (let m = re.exec(s); m; m = re.exec(s)) out.push(m[1] ?? m[2] ?? m[3] ?? '')
  return out
}

const base = (p: string) => p.replace(/^.*\//, '')
const isFile = (t: string | undefined) => !!t && !t.startsWith('-') && /\.[A-Za-z0-9]{1,6}$/.test(t)
const firstFile = (args: string[]) => args.find((a) => isFile(a) && !a.includes('$'))

const PREFIXES = new Set(['sudo', 'time', 'env', 'nohup', 'exec', 'command', 'timeout', 'nice', 'xargs'])
const IGNORE = new Set(['cd', 'export', 'set', 'source', '.', 'true', ':', 'pushd', 'popd', 'unset', 'trap', 'sleep'])

interface Candidate extends CommandSummary {
  rank: number
}

/** 一条简单命令的概括与优先级（越大越能代表这条命令在做什么）。 */
function classify(tokens: string[], redirect: string | undefined): Candidate | undefined {
  let i = 0
  // 跳过环境变量赋值与 sudo / time 等前缀（timeout 的秒数一并跳过）
  for (; i < tokens.length; i++) {
    const t = tokens[i] as string
    if (/^[A-Za-z_]\w*=/.test(t)) continue
    if (PREFIXES.has(t)) {
      if (t === 'timeout' && /^\d/.test(tokens[i + 1] ?? '')) i++
      continue
    }
    break
  }
  const prog0 = tokens[i]
  if (!prog0) return undefined
  const prog = base(prog0)
  const args = tokens.slice(i + 1)
  const name = (n: string | undefined) => (n ? { params: { name: base(n) } } : {})
  if (IGNORE.has(prog)) return undefined
  if (/^python(\d(\.\d+)?)?$/.test(prog)) {
    if (args[0] === '-m' && args[1] === 'pip') return { key: 'pipInstall', rank: 8 }
    if (args.includes('-c') || args[0] === '-' || args.length === 0) return { key: 'pythonCode', rank: 9 }
    const script = args.find((a) => !a.startsWith('-'))
    return script && isFile(script)
      ? { key: 'pythonScript', ...name(script), rank: 10 }
      : { key: 'pythonCode', rank: 9 }
  }
  if (prog === 'node' || prog === 'deno' || prog === 'bun') {
    if (args.includes('-e') || args.length === 0) return { key: 'nodeCode', rank: 9 }
    const script = args.find((a) => !a.startsWith('-'))
    return { key: 'nodeScript', ...name(script), rank: 10 }
  }
  if ((prog === 'bash' || prog === 'sh' || prog === 'zsh') && isFile(args[0])) {
    return { key: 'shellScript', ...name(args[0]), rank: 10 }
  }
  if (/\.(sh|py|js)$/.test(prog) && prog0.includes('/')) return { key: 'shellScript', ...name(prog), rank: 10 }
  if (prog === 'pip' || prog === 'pip3' || prog === 'uv' || prog === 'conda') return { key: 'pipInstall', rank: 8 }
  if (prog === 'npm' || prog === 'pnpm' || prog === 'yarn' || prog === 'npx') return { key: 'npmInstall', rank: 8 }
  if (prog === 'apt' || prog === 'apt-get' || prog === 'apk' || prog === 'yum' || prog === 'dnf')
    return { key: 'aptInstall', rank: 8 }
  if (prog === 'curl' || prog === 'wget' || prog === 'http' || prog === 'ping') return { key: 'network', rank: 7 }
  if (prog === 'pandoc' || prog === 'soffice' || prog === 'libreoffice' || prog === 'convert' || prog === 'ffmpeg')
    return { key: 'convert', rank: 7 }
  if (prog === 'zip' || prog === 'unzip' || prog === 'tar' || prog === 'gzip' || prog === 'gunzip' || prog === '7z')
    return { key: 'archive', rank: 7 }
  if (prog === 'git') return { key: 'git', rank: 7 }
  if (prog === 'sqlite3' || prog === 'psql' || prog === 'mysql' || prog === 'duckdb')
    return { key: 'database', rank: 7 }
  if (['free', 'nproc', 'df', 'du', 'uname', 'top', 'ps', 'uptime', 'lscpu', 'whoami', 'id'].includes(prog))
    return { key: 'system', rank: 4 }
  if ((prog === 'cat' || prog === 'echo' || prog === 'printf' || prog === 'tee') && redirect)
    return { key: 'writeFile', ...name(redirect), rank: 6 }
  if (prog === 'tee' && firstFile(args)) return { key: 'writeFile', ...name(firstFile(args)), rank: 6 }
  if (['cat', 'head', 'tail', 'less', 'more', 'nl', 'file', 'stat'].includes(prog))
    return firstFile(args) ? { key: 'readFile', ...name(firstFile(args)), rank: 3 } : { key: 'readFileAny', rank: 2 }
  if (['ls', 'find', 'tree', 'fd'].includes(prog)) return { key: 'listFiles', rank: 3 }
  if (['grep', 'rg', 'egrep', 'ag'].includes(prog)) return { key: 'searchText', rank: 3 }
  if (prog === 'wc' || prog === 'sort' || prog === 'uniq') return { key: 'count', rank: 3 }
  if (prog === 'cp' || prog === 'mv' || prog === 'mkdir' || prog === 'ln' || prog === 'touch')
    return { key: 'copyMove', rank: 2 }
  if (prog === 'rm' || prog === 'rmdir') return { key: 'remove', rank: 5 }
  if (prog === 'echo' || prog === 'printf') return undefined
  return { key: 'program', params: { name: prog }, rank: 5 }
}

/**
 * bash 命令的业务概括：按 && / || / ; / | / 换行切成简单命令，挑最能代表意图的一条（解释器 > 安装 > 网络 / 转换 > 写文件 > 查看）。
 * 只有 cd、export 之类时返回 undefined（界面退回 "运行命令"）。
 */
export function commandSummary(cmd: string | undefined): CommandSummary | undefined {
  if (!cmd?.trim()) return undefined
  const body = stripHeredocs(cmd)
  let best: Candidate | undefined
  for (const part of body.split(/&&|\|\||;|\||\n/)) {
    const seg = part.trim()
    if (!seg) continue
    // 输出重定向：`> file` / `>> file`（2> 不算）；heredoc 标记去掉
    const redirect = /(?:^|[^0-9&])>>?\s*(['"]?)([^\s'"]+)\1/.exec(seg)?.[2]
    const clean = seg
      .replace(/<<-?\s*(['"]?)[A-Za-z_]\w*\1/g, ' ')
      .replace(/\d?>>?\s*\S+/g, ' ')
      .replace(/<\s*\S+/g, ' ')
    const c = classify(tokenize(clean), redirect && !redirect.startsWith('/dev/') ? redirect : undefined)
    if (c && (!best || c.rank > best.rank)) best = c
  }
  if (!best) return undefined
  return { key: `assistantProcess.cmd.${best.key}`, ...(best.params ? { params: best.params } : {}) }
}
