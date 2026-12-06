// Prints the old English dictionary as JSON: EN, EN_DATA and EN_PATTERNS of A:lib/i18n/en.ts, plus the P2H item
// labels that a pattern function reads. Run through tools/i18n/sync.sh, which extracts <ref> of the old repo into a
// scratch dir (argv[2]) first, so the text is always <ref>'s and never the old working tree's.
//
// Shape (internal/i18n/data.go reads it):
//   { "en": {...}, "data": {...},
//     "patterns": [[source, flags, replacement | null, function source (only when the replacement is a function)], ...],
//     "p2hLabels": [...] }
// A pattern whose replacement is a function has no JSON form: replacement is null and Go has its own function
// for it (patternFuncs in data.go, proven by the vectors of tools/vectors/cases/i18n-data.ts). The function source
// is only there so that `sync.sh --check` notices when the old function changes.
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const src = process.argv[2];
if (!src) throw new Error('need the extract dir; run tools/i18n/sync.sh');

type Pattern = [RegExp, string | ((...m: string[]) => string)];
type P2h = { P2H_SECTIONS: { items: { label: string }[] }[] };

async function main(): Promise<void> {
  const en = (await import(pathToFileURL(join(src as string, 'apps/web/src/lib/i18n/en.ts')).href)) as {
    EN: Record<string, string>;
    EN_DATA: Record<string, string>;
    EN_PATTERNS: Pattern[];
  };
  const p2h = (await import(pathToFileURL(join(src as string, 'apps/web/src/lib/p2h.ts')).href)) as P2h;

  const patterns = en.EN_PATTERNS.map(([re, to]) => {
    if (!(re instanceof RegExp)) throw new Error('EN_PATTERNS entry without a RegExp');
    return typeof to === 'string' ? [re.source, re.flags, to] : [re.source, re.flags, null, to.toString()];
  });

  const out = {
    en: en.EN,
    data: en.EN_DATA,
    patterns,
    p2hLabels: p2h.P2H_SECTIONS.flatMap((s) => s.items.map((i) => i.label)),
  };
  process.stdout.write(`${JSON.stringify(out, null, 2)}\n`);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
