// Only --update contacts upstream. Fetch objects without checking out or running upstream code.
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { lstatSync, mkdtempSync, readFileSync, readlinkSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

process.chdir(fileURLToPath(new URL('..', import.meta.url)))
const lock = '.github/emela-skills.lock.json'
const sources = {
  'emela-spec': 'emela-lang/emela',
  'emela-implement': 'emela-lang/emela',
  'emela-proposal': 'emela-lang/spec',
}
const path = name => `.agents/skills/${name}/SKILL.md`
const hash = data => createHash('sha256').update(data).digest('hex')
const git = (...args) => execFileSync('git', args, { maxBuffer: 256 * 1024 })

function validate(name, data) {
  const [header, body] = new TextDecoder('utf-8', { fatal: true }).decode(data).split('\n---\n')
  if (!header.startsWith(`---\nname: ${name}\n`) || !header.includes('\ndescription: ') || !body?.trim() || data.includes(0)) {
    throw Error(`${path(name)}: unexpected skill header or binary file. Check the upstream format.`)
  }
}

function check() {
  if (!lstatSync(lock).isFile()) throw Error(`${lock}: expected a regular file`)
  const pins = JSON.parse(readFileSync(lock, 'utf8'))
  for (const [name, repo] of Object.entries(sources)) {
    const file = path(name)
    for (const dir of ['.agents', '.agents/skills', `.agents/skills/${name}`]) {
      if (!lstatSync(dir).isDirectory()) throw Error(`${dir}: expected a directory, not a link`)
    }
    if (!lstatSync(file).isFile() || readlinkSync(`.claude/skills/${name}`) !== `../../.agents/skills/${name}`) {
      throw Error(`${file}: restore the regular file and its Claude skill link`)
    }
    const data = readFileSync(file)
    validate(name, data)
    const pin = pins[name]
    if (pin?.repo !== repo || !/^[0-9a-f]{40}$/.test(pin.commit) || pin.sha256 !== hash(data)) {
      throw Error(`${file}: differs from ${lock}. Restore the mirror before updating.`)
    }
  }
  return pins
}

function update(pins, tmp) {
  const changes = new Map()
  for (const repo of new Set(Object.values(sources))) {
    const dir = join(tmp, repo)
    git('init', '-q', '--bare', dir)
    const upstream = (...args) => git('-C', dir, ...args)
    upstream('fetch', '-q', '--no-tags', '--depth=1', `https://github.com/${repo}.git`, 'refs/heads/main')
    const commit = upstream('rev-parse', 'FETCH_HEAD').toString().trim()
    for (const [name, source] of Object.entries(sources)) {
      if (source !== repo) continue
      const file = path(name)
      const tree = upstream('ls-tree', '-r', commit, '--', `.agents/skills/${name}`).toString()
      const entry = /^100644 blob ([0-9a-f]{40})\t([^\n]+)\n$/.exec(tree)
      if (entry?.[2] !== file) {
        throw Error(`${repo}/${name}: expected only a regular SKILL.md. Review the upstream layout.`)
      }
      const data = upstream('cat-file', 'blob', entry[1])
      validate(name, data)
      const sha256 = hash(data)
      if (pins[name].sha256 === sha256) continue // Ignore unrelated upstream commits.
      pins[name] = { repo, commit, sha256 }
      changes.set(file, data)
    }
  }
  // Validate both repositories before replacing any local instructions.
  if (!changes.size) return console.log('Emela skills are current.')
  for (const [file, data] of changes) {
    writeFileSync(file, data)
    console.log(`Updated ${file}`)
  }
  writeFileSync(lock, JSON.stringify(pins, null, 2) + '\n')
  check()
}

if (process.argv.length !== 3 || !['--check', '--update'].includes(process.argv[2])) {
  throw Error('Usage: node scripts/emela-skills.mjs --check | --update')
}
const pins = check()
if (process.argv[2] === '--update') {
  const tmp = mkdtempSync(join(tmpdir(), 'mamela-skills-'))
  try {
    update(pins, tmp)
  } finally {
    rmSync(tmp, { recursive: true, force: true })
  }
}
