// Writes testdata/vectors/<module>.json from tools/vectors/cases/<module>.ts.
// Run through tools/vectors/run.sh, which checks the old repo and Node version first.
import { execFileSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const oldRepo = process.env.OLD_REPO;
const ref = process.env.OLD_REF ?? 'dev';
const moduleName = process.argv[2];
if (!oldRepo || !moduleName) {
  throw new Error('need OLD_REPO and a module name; run tools/vectors/run.sh');
}

type Case = { fn: string; name: string; in: unknown; out: unknown };

// encode turns values JSON cannot carry into the strings and arrays testvec expects.
function encode(v: unknown): unknown {
  if (typeof v === 'number') {
    if (Number.isNaN(v)) return 'NaN';
    if (v === Infinity) return 'Infinity';
    if (v === -Infinity) return '-Infinity';
    if (Object.is(v, -0)) return '-0';
    return v;
  }
  if (v instanceof Date) return v.toISOString();
  if (v instanceof Map) return [...v].map(([k, x]) => [encode(k), encode(x)]);
  if (v instanceof Set) return [...v].map(encode);
  if (Array.isArray(v)) return v.map(encode);
  if (v !== null && typeof v === 'object') {
    return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, encode(x)]));
  }
  return v;
}

function git(...args: string[]): string {
  return execFileSync('git', ['-C', oldRepo as string, ...args], { encoding: 'utf8' });
}

// mulberry32: small seeded PRNG so generated inputs are the same on every run.
function rng(seed: number): () => number {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

const cases: Case[] = [];
const names = new Set<string>();
const fixtures: Record<string, unknown> = {};

export type Ctx = typeof ctx;

const ctx = {
  domain: (file: string): Promise<Record<string, unknown>> =>
    import(pathToFileURL(join(oldRepo, 'packages/domain/src', file)).href),
  siteFile: (name: string): unknown => JSON.parse(git('show', `${ref}:data/site/${name}`)),
  rng,
  fixture(name: string, value: unknown): void {
    if (name in fixtures) throw new Error(`duplicate fixture ${name}`);
    fixtures[name] = encode(value);
  },
  case(fn: string, name: string, input: unknown, thunk: () => unknown): void {
    if (names.has(name)) throw new Error(`duplicate case name ${name}`);
    names.add(name);
    const encodedIn = encode(input); // before the call, so a function that mutates its input cannot change it
    let result: unknown;
    try {
      result = thunk();
    } catch (e) {
      // A missing file is a broken exporter setup, never domain behaviour: stop instead of recording it.
      if ((e as { code?: unknown } | null)?.code === 'ENOENT') throw e;
      cases.push({ fn, name, in: encodedIn, out: { throws: e instanceof Error ? e.message : String(e) } });
      return;
    }
    if (result === undefined) throw new Error(`case ${name}: ${fn} returned undefined, which JSON cannot carry`);
    cases.push({ fn, name, in: encodedIn, out: encode(result) });
  },
};

async function main(): Promise<void> {
  const mod = (await import(`./cases/${moduleName}.ts`)) as { build: (c: Ctx) => unknown };
  await mod.build(ctx);

  const sha = git('rev-parse', ref).trim();
  const file = {
    meta: {
      source: `perspective-fms ${ref}@${sha}`,
      node: process.version,
      icu: process.versions.icu,
    },
    fixtures,
    cases,
  };
  // run.sh starts us from the fms-be root.
  const dir = join(process.cwd(), 'testdata/vectors');
  mkdirSync(dir, { recursive: true });
  const outPath = join(dir, `${moduleName}.json`);
  writeFileSync(outPath, `${JSON.stringify(file, null, 2)}\n`);
  console.log(`wrote ${outPath}: ${cases.length} cases`);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
