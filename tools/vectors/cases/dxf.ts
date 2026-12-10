// DXF readers of M:roads/dxf-import.ts: parseDxf and guessSignType (road sign import), parseDxfDesign (pit design
// overlay; parseDxfDesignCount only counts the result of the vertex limit cases, whose text is built from a spec).
// The old file imports server-only, the app's tr() and AppError, which cannot load outside Next; its text is read
// from <ref> with git show, those three imports are replaced by stubs, and the rest runs unchanged over the real
// npm package dxf-parser 1.1.2 (resolved from the old repo's apps/web). A failure is recorded as { error: { status,
// code } } (the message is translated text, not the reader's business).
// "test" cases copy dxf-import.test.ts (mini.dxf and the sample file); "gen" cases cover what a real CAD export holds:
// every known entity, unknown entities, other sections, line endings, text distances, MTEXT codes, and broken files.
import { execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';
import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Parsed = { candidates: unknown[]; skipped: number };
type Design = { lines: unknown[]; points: unknown[] };
type Mod = {
  parseDxf: (t: string) => Parsed;
  guessSignType: (b: string) => string | null;
  parseDxfDesign: (t: string) => Design;
};

const SRC = 'apps/web/src/server/modules/roads/dxf-import.ts';

async function load(): Promise<Mod> {
  const old = process.env.OLD_REPO as string;
  const ref = process.env.OLD_REF ?? 'dev';
  let src = execFileSync('git', ['-C', old, 'show', `${ref}:${SRC}`], { encoding: 'utf8' });
  const parser = createRequire(join(old, 'apps/web/package.json')).resolve('dxf-parser');
  const swaps: [string, string][] = [
    ["import 'server-only'", ''],
    ["import { tr } from '@/lib/i18n'", 'const tr = (s: string) => s'],
    [
      "import { AppError } from '../../http'",
      'class AppError extends Error { constructor(readonly status: number, readonly code: string, message: string) { super(message) } }',
    ],
    ["import DxfParser from 'dxf-parser'", `import DxfParser from '${pathToFileURL(parser).href}'`],
    ["export { limitFromText } from '@fms/domain'", ''],
    ["/** Dipakai juga di pratinjau klien (pemetaan blok diubah tanpa request baru). */", ''],
  ];
  for (const [from, to] of swaps) {
    if (!src.includes(from)) throw new Error(`dxf-import.ts changed: ${from} is gone`);
    src = src.replace(from, to);
  }
  const dir = mkdtempSync(join(tmpdir(), 'dxf-vectors-'));
  const file = join(dir, 'dxf-import.mts');
  writeFileSync(file, src);
  return (await import(pathToFileURL(file).href)) as Mod;
}

// DXF building blocks: a group is "code\nvalue\n".
const g = (code: number, value: string | number): string => `${code}\n${value}\n`;
const section = (name: string, body: string): string => `${g(0, 'SECTION')}${g(2, name)}${body}${g(0, 'ENDSEC')}`;
const entities = (body: string): string => section('ENTITIES', body);
const file = (...parts: string[]): string => `${parts.join('')}${g(0, 'EOF')}`;
const xyz = (code: number, x: number | string, y: number | string, z: number | string = 0): string =>
  g(code, x) + g(code + 10, y) + g(code + 20, z);
const insert = (name: string, x: number | string, y: number | string): string =>
  g(0, 'INSERT') + g(8, 'RAMBU') + g(2, name) + xyz(10, x, y);
const point = (x: number | string, y: number | string): string => g(0, 'POINT') + g(8, 'STA') + xyz(10, x, y);
const text = (x: number | string, y: number | string, t: string): string =>
  g(0, 'TEXT') + g(8, 'T') + xyz(10, x, y) + g(40, 2.5) + g(1, t);
const mtext = (x: number | string, y: number | string, t: string): string =>
  g(0, 'MTEXT') + g(8, 'T') + xyz(10, x, y) + g(40, 2.5) + g(1, t);
const line = (): string => g(0, 'LINE') + g(8, 'JALAN') + xyz(10, 0, 0) + xyz(11, 5, 5);
const circle = (): string => g(0, 'CIRCLE') + g(8, 'C') + xyz(10, 1, 1) + g(40, 3);
const lwpoly = (): string =>
  g(0, 'LWPOLYLINE') + g(8, 'JALAN') + g(90, 2) + g(70, 0) + g(10, 0) + g(20, 0) + g(10, 5) + g(20, 5);
const polyline = (): string =>
  g(0, 'POLYLINE') + g(8, 'P') + g(66, 1) + xyz(10, 0, 0) + g(70, 0) +
  g(0, 'VERTEX') + g(8, 'P') + xyz(10, 0, 0) + g(0, 'VERTEX') + g(8, 'P') + xyz(10, 4, 4) + g(0, 'SEQEND') + g(8, 'P');

export async function build(ctx: Ctx): Promise<void> {
  const mod = await load();
  const old = process.env.OLD_REPO as string;
  const ref = process.env.OLD_REF ?? 'dev';
  const show = (p: string): string => execFileSync('git', ['-C', old, 'show', `${ref}:${p}`], { encoding: 'utf8' });

  const parse = (label: string, t: string) =>
    ctx.case('parseDxf', `parseDxf ${label}`, { text: t }, () => {
      try {
        return mod.parseDxf(t);
      } catch (e) {
        const err = e as { status?: number; code?: string };
        if (typeof err.status === 'number') return { error: { status: err.status, code: err.code } };
        throw e;
      }
    });

  // dxf-import.test.ts
  const mini = show('apps/web/src/server/modules/roads/__fixtures__/mini.dxf');
  const sample = show('data/site/sample-import.dxf');
  parse('test mini.dxf', mini);
  parse('test sample-import.dxf', sample);
  parse('test not a dxf', 'ini bukan file dxf\nsama sekali');
  parse('test only a LINE', '0\nSECTION\n2\nENTITIES\n0\nLINE\n8\n0\n10\n1\n20\n1\n11\n2\n21\n2\n0\nENDSEC\n0\nEOF\n');

  // every known entity is skipped, unknown ones are not even counted
  const known = [line(), circle(), lwpoly(), polyline()];
  parse('gen known entities skipped', file(entities(point(1, 1) + known.join(''))));
  const unknown =
    g(0, 'HATCH') + g(8, 'H') + g(2, 'SOLID') + g(0, 'LEADER') + g(8, 'L') + g(0, 'ATTRIB') + g(8, 'A') + g(1, 'x') +
    g(0, 'VIEWPORT') + g(8, 'V');
  parse('gen unknown entities not counted', file(entities(insert('A', 1, 1) + unknown + line())));
  parse(
    'gen all handled names',
    file(
      entities(
        point(0, 0) +
          ['3DFACE', 'ARC', 'ATTDEF', 'CIRCLE', 'DIMENSION', 'ELLIPSE', 'LINE', 'SOLID', 'SPLINE']
            .map((n) => g(0, n) + g(8, 'X') + xyz(10, 1, 1))
            .join('') +
          lwpoly() +
          polyline(),
      ),
    ),
  );
  // a skipped entity that dxf-parser cannot read makes the whole file DXF_INVALID
  parse('gen lwpolyline without a vertex count', file(entities(point(0, 0) + g(0, 'LWPOLYLINE') + g(8, 'X') + xyz(10, 1, 1))));
  parse('gen lwpolyline with zero vertices', file(entities(point(0, 0) + g(0, 'LWPOLYLINE') + g(90, 0) + g(10, 1) + g(20, 1))));
  parse('gen lwpolyline count after the vertex', file(entities(point(0, 0) + g(0, 'LWPOLYLINE') + g(10, 1) + g(20, 1) + g(90, 1))));
  parse('gen lwpolyline without vertices', file(entities(point(0, 0) + g(0, 'LWPOLYLINE') + g(90, 0) + g(70, 1))));
  parse('gen line with a broken start point', file(entities(point(0, 0) + g(0, 'LINE') + g(10, 1) + g(40, 2))));
  parse('gen circle with a broken center', file(entities(point(0, 0) + g(0, 'CIRCLE') + g(10, 1) + g(30, 2))));
  parse('gen spline with fit and control points', file(entities(point(0, 0) + g(0, 'SPLINE') + g(70, 8) + xyz(10, 1, 1) + xyz(10, 2, 2) + xyz(11, 3, 3) + xyz(12, 4, 4))));
  parse('gen dimension points', file(entities(point(0, 0) + g(0, 'DIMENSION') + xyz(10, 1, 1) + xyz(11, 2, 2) + xyz(13, 3, 3) + xyz(14, 4, 4) + xyz(16, 5, 5))));
  parse('gen point 2d after a solid', file(entities(g(0, 'SOLID') + xyz(10, 0, 0) + xyz(11, 1, 0) + xyz(12, 0, 1) + xyz(13, 1, 1) + point(5, 5))));

  // labels: nearest within 10 m, exactly 10 m away (6-8-10 triangle), just past it, ties, empty text
  parse('gen text exactly 10 m away', file(entities(insert('RAMBU_BATAS', 100, 100) + text(106, 108, '30'))));
  parse('gen text just past 10 m', file(entities(insert('RAMBU_BATAS', 100, 100) + text(106, 108.0001, '30'))));
  parse(
    'gen nearest of two texts',
    file(entities(text(103, 100, 'jauh') + insert('A', 100, 100) + text(101, 100, 'dekat') + text(100, 99, 'sama dekat'))),
  );
  parse('gen text tie first wins', file(entities(insert('A', 0, 0) + text(3, 0, 'satu') + text(0, 3, 'dua'))));
  parse('gen empty text is the nearest', file(entities(insert('A', 0, 0) + text(1, 0, '') + text(5, 0, 'jauh'))));
  parse('gen text without a text group', file(entities(insert('A', 0, 0) + g(0, 'TEXT') + g(8, 'T') + xyz(10, 1, 1))));
  parse('gen text only blanks after the format codes', file(entities(insert('A', 0, 0) + mtext(1, 0, '{\\fArial;}\\P'))));
  parse('gen one text for two candidates', file(entities(insert('A', 0, 0) + point(8, 0) + text(4, 0, 'tengah'))));
  parse('gen text before and after', file(entities(text(1, 1, 'awal') + insert('A', 0, 0) + point(2, 2) + text(2, 3, 'akhir'))));

  // MTEXT format codes
  const codes = [
    '{\\fArial;Awas\\Plongsor}',
    'a\\~b',
    '\\H2.5;besar\\C1;merah',
    '{\\fArial|b1|i0;Tebal}{\\Cx;}',
    '\\\\P tetap',
    '  banyak   spasi \\P\\P  ',
    'x y　z',
    '\\pxqc;rata',
    'tanpa kode',
    '{}{{}}',
    '\\L\\l garis',
    '\\Fsimplex;huruf',
    '{\\fArial;a;b}',
  ];
  for (const [i, t] of codes.entries()) parse(`gen mtext code ${i}`, file(entities(point(0, 0) + mtext(1, 0, t))));
  // MTEXT in two parts: group 3 chunks then 1
  parse(
    'gen mtext chunks',
    file(entities(point(0, 0) + g(0, 'MTEXT') + xyz(10, 1, 0) + g(3, 'bagian satu ') + g(3, 'dua ') + g(1, 'tiga'))),
  );
  parse('gen text group 1 twice', file(entities(point(0, 0) + g(0, 'TEXT') + xyz(10, 1, 0) + g(1, 'a') + g(1, 'b'))));

  // candidates without a position and the "at" rules
  parse('gen insert without position', file(entities(point(0, 0) + g(0, 'INSERT') + g(8, 'R') + g(2, 'TANPA_POSISI'))));
  parse('gen insert without a name', file(entities(g(0, 'INSERT') + g(8, 'R') + xyz(10, 5, 5))));
  parse('gen insert with an empty name', file(entities(g(0, 'INSERT') + g(8, 'R') + g(2, '') + xyz(10, 5, 5))));
  parse('gen insert 2d point', file(entities(g(0, 'INSERT') + g(2, 'DUA_D') + g(10, 1) + g(20, 2))));
  parse(
    'gen insert extrusion and scale',
    file(entities(g(0, 'INSERT') + g(2, 'SKALA') + g(41, 2) + g(42, 2) + xyz(10, 7, 8) + g(50, 90) + xyz(210, 0, 0, 1))),
  );
  parse('gen point 2d', file(entities(g(0, 'POINT') + g(10, 3) + g(20, 4))));
  parse('gen point with thickness', file(entities(g(0, 'POINT') + g(39, 1) + xyz(10, 3, 4))));
  parse('gen entity subclass markers and handles', file(entities(g(0, 'POINT') + g(5, 'ABC') + g(100, 'AcDbEntity') + g(8, '0') + g(100, 'AcDbPoint') + xyz(10, 9, 9) + g(330, '1F'))));
  parse('gen embedded object group 101', file(entities(g(0, 'POINT') + g(101, 'Embedded Object') + g(1, 'x') + g(2, 'y') + g(0, 'POINT') + xyz(10, 1, 2))));

  // numbers the way parseFloat reads them
  parse(
    'gen number formats',
    file(entities(point(' 1.5e2 ', '+7') + point('.5', '5.') + point('1e3', '0x10') + point('12abc', '-0'))),
  );
  parse('gen number is not a number', file(entities(point('abc', 'xyz') + insert('N', '', ''))));
  parse('gen infinity', file(entities(point('Infinity', '-Infinity') + point('1e999', '-1e999'))));
  parse('gen huge and tiny', file(entities(point(123456789012345680000, 1e-7) + point(0.1, 0.2))));

  // counts: 500 is fine, 501 is too many, 500 candidates plus other entities, none after the first 500 skipped
  const many = (n: number): string => Array.from({ length: n }, (_, i) => insert(`B${i % 7}`, i, i * 2)).join('');
  parse('gen 500 candidates', file(entities(many(500))));
  parse('gen 501 candidates', file(entities(many(501))));
  parse('gen 500 inserts and 1 point', file(entities(many(500) + point(1, 1))));
  parse('gen 250 inserts 251 points', file(entities(many(250) + Array.from({ length: 251 }, (_, i) => point(i, i)).join(''))));

  // line endings, spaces and the end of the file
  const small = file(entities(insert('RAMBU_STOP', 10, 20) + point(30, 40)));
  parse('gen CRLF', small.replaceAll('\n', '\r\n'));
  parse('gen CR only', small.replaceAll('\n', '\r'));
  parse('gen mixed line endings', small.replace('\n', '\r\n').replace('\n', '\r'));
  parse('gen no final newline', small.replace(/\n$/, ''));
  parse('gen trailing blank lines', `${small}\n\n\n`);
  parse('gen padded values', small.replaceAll('\n', '  \n  '));
  parse('gen leading blank line shifts pairs', `\n${small}`);
  parse('gen no EOF group', `${entities(insert('A', 1, 2))}`);
  parse('gen EOF before ENDSEC', `${g(0, 'SECTION')}${g(2, 'ENTITIES')}${insert('A', 1, 2)}${g(0, 'EOF')}`);
  parse('gen odd number of lines', `${small}0\n`);
  parse('gen text after EOF', `${small}${g(0, 'POINT')}${xyz(10, 1, 1)}`);
  parse('gen empty file', '');
  parse('gen only EOF', '0\nEOF\n');
  parse('gen only EOF no newline', '0\nEOF');
  parse('gen single newline', '\n');
  parse('gen just an empty section', file(entities('')));
  parse('gen section name is not code 2', `${g(0, 'SECTION')}${g(3, 'ENTITIES')}${g(0, 'ENDSEC')}${g(0, 'EOF')}`);
  parse('gen section without a name', `${g(0, 'SECTION')}${g(0, 'ENDSEC')}${g(0, 'EOF')}`);
  parse('gen no ENTITIES section', file(section('HEADER', g(9, '$ACADVER') + g(1, 'AC1027'))));
  parse('gen ENTITIES twice, the last wins', file(entities(insert('A', 1, 1)), entities(point(2, 2))));
  parse('gen ENTITIES twice, the last is empty', file(entities(insert('A', 1, 1)), entities('')));
  parse('gen group code is not a number', file(entities(g(0, 'POINT') + 'abc\nzzz\n' + xyz(10, 1, 1))));
  parse('gen group code with spaces', file(entities(g(0, 'POINT') + ' 10 \n5\n 20 \n6\n')));
  parse('gen group code with decimals', file(entities(g(0, 'POINT') + '10.7\n5\n20.2\n6\n')));
  parse('gen invalid boolean group', file(entities(g(0, 'POINT') + g(290, 5) + xyz(10, 1, 1))));
  parse('gen valid boolean group', file(entities(g(0, 'POINT') + g(290, 1) + xyz(10, 1, 1))));
  parse('gen Y group missing', file(entities(g(0, 'POINT') + g(10, 5) + g(40, 1))));
  parse('gen Y group missing at the end', `${g(0, 'SECTION')}${g(2, 'ENTITIES')}${g(0, 'POINT')}${g(10, 5)}`);
  parse('gen Z group right before EOF', `${g(0, 'SECTION')}${g(2, 'ENTITIES')}${g(0, 'POINT')}${g(10, 1)}${g(20, 2)}${g(0, 'EOF')}`);

  // other sections and layout
  const header = section('HEADER', g(9, '$ACADVER') + g(1, 'AC1027') + g(9, '$INSBASE') + xyz(10, 0, 0) + g(9, '$INSUNITS') + g(70, 6));
  const tables = section(
    'TABLES',
    g(0, 'TABLE') + g(2, 'LAYER') + g(70, 1) + g(0, 'LAYER') + g(2, 'RAMBU') + g(70, 0) + g(62, 7) + g(0, 'ENDTAB') +
      g(0, 'TABLE') + g(2, 'LTYPE') + g(70, 1) + g(0, 'LTYPE') + g(2, 'CONTINUOUS') + g(73, 0) + g(0, 'ENDTAB'),
  );
  const blocks = section(
    'BLOCKS',
    g(0, 'BLOCK') + g(2, 'RAMBU_X') + g(8, '0') + xyz(10, 0, 0) + insert('DALAM_BLOK', 1, 1) + point(2, 2) + g(0, 'ENDBLK') + g(8, '0'),
  );
  const classes = section('CLASSES', g(0, 'CLASS') + g(1, 'ACDBDICTIONARYWDFLT') + g(90, 0));
  const objects = section('OBJECTS', g(0, 'DICTIONARY') + g(5, 'C'));
  const body = entities(insert('RAMBU_STOP', 5, 5) + point(6, 6));
  parse('gen header tables blocks entities', file(header, tables, blocks, body));
  parse('gen blocks only candidates in blocks', file(header, blocks, entities(line())));
  parse('gen classes and objects around entities', file(header, classes, tables, blocks, body, objects));
  parse('gen entities before header', file(body, header));
  parse('gen unknown section name', file(section('THUMBNAILIMAGE', g(90, 1)), body));
  parse('gen comment lines 999', g(999, 'awal') + file(g(999, 'komentar dari CAD'), header, body));
  parse('gen BLOCKS ends at EOF', file(header, g(0, 'SECTION') + g(2, 'BLOCKS') + g(0, 'BLOCK') + g(2, 'X')));
  parse('gen TABLES ends at EOF', `${body}${g(0, 'SECTION')}${g(2, 'TABLES')}${g(0, 'EOF')}`);
  parse('gen HEADER ends at EOF', `${body}${g(0, 'SECTION')}${g(2, 'HEADER')}${g(0, 'EOF')}`);

  // the "looks like a DXF" check reads only the first 200 UTF-16 units
  const filler = 'x'.repeat(205);
  parse('gen no 0 line in the first 200 chars', `1\n${filler}\n${file(body)}`);
  parse('gen 0 line just inside 200 chars', `1\n${'x'.repeat(190)}\n${file(body)}`);
  parse('gen 0 line starts at char 199', `1\n${'x'.repeat(196)}\n0\n${file(body.slice(2))}`);
  parse('gen first line is 999', `999\n${filler}\n${file(body)}`);
  parse('gen first line is 0 with spaces', '  0  \nSECTION\n2\nENTITIES\n0\nPOINT\n10\n1\n20\n2\n0\nENDSEC\n0\nEOF\n');
  parse('gen astral chars before the cut', `1\n${'\u{1F600}'.repeat(100)}\n${file(body)}`);
  parse('gen BOM first', `﻿${small}`);

  // text and block names with non ASCII
  parse('gen unicode block and text', file(entities(insert('RAMBU_ÜBER', 1, 1) + text(2, 1, 'Awas — longsor \u{1F6A7}'))));
  parse('gen name with spaces and lower case', file(entities(insert(' rambu batas ', 1, 1))));

  // parseDxfDesign (pit design overlay): dxf-design.test.ts, then generated shapes
  const design = (label: string, t: string) =>
    ctx.case('parseDxfDesign', `parseDxfDesign ${label}`, { text: t }, () => {
      try {
        return mod.parseDxfDesign(t);
      } catch (e) {
        const err = e as { status?: number; code?: string };
        if (typeof err.status === 'number') return { error: { status: err.status, code: err.code } };
        throw e;
      }
    });
  design('test design-sample.dxf', show('e2e/fixtures/maps/design-sample.dxf'));
  design(
    'test polyline z differs',
    [
      '0\nSECTION\n2\nENTITIES',
      '0\nPOLYLINE\n8\nA\n66\n1\n70\n8',
      '0\nVERTEX\n8\nA\n10\n1\n20\n1\n30\n5',
      '0\nVERTEX\n8\nA\n10\n2\n20\n2\n30\n6',
      '0\nSEQEND\n8\nA',
      '0\nENDSEC\n0\nEOF',
    ].join('\n'),
  );
  design('test only text', '0\nSECTION\n2\nENTITIES\n0\nTEXT\n8\n0\n10\n1\n20\n1\n40\n2\n1\nhalo\n0\nENDSEC\n0\nEOF\n');
  design('test not a dxf', 'ini bukan file dxf\nsama sekali');
  const vtx = (x: number | string, y: number | string, z?: number | string, layer = 'P'): string =>
    g(0, 'VERTEX') + g(8, layer) + g(10, x) + g(20, y) + (z === undefined ? '' : g(30, z));
  const poly = (flags: number | string | null, vs: string, layer: string | null = 'P'): string =>
    g(0, 'POLYLINE') + (layer === null ? '' : g(8, layer)) + g(66, 1) + xyz(10, 0, 0) +
    (flags === null ? '' : g(70, flags)) + vs + g(0, 'SEQEND') + g(8, 'P');
  design('gen polyline closed same z', file(entities(poly(1, vtx(1, 1, 5) + vtx(2, 2, 5) + vtx(3, 1, 5)))));
  design('gen polyline 3d flag not closed', file(entities(poly(8, vtx(1, 1, 5) + vtx(2, 2, 5)))));
  design('gen polyline flag 9', file(entities(poly(9, vtx(1, 1, 0) + vtx(2, 2, 0)))));
  design('gen polyline flag text', file(entities(poly('abc', vtx(1, 1) + vtx(2, 2)))));
  design('gen polyline flag odd huge', file(entities(poly('4294967297', vtx(1, 1) + vtx(2, 2)))));
  design('gen polyline flag minus one', file(entities(poly(-1, vtx(1, 1) + vtx(2, 2)))));
  design('gen polyline no flag', file(entities(poly(null, vtx(1, 1) + vtx(2, 2)))));
  design('gen polyline no z', file(entities(poly(0, vtx(1, 1) + vtx(2, 2)))));
  design('gen polyline one z missing', file(entities(poly(0, vtx(1, 1, 4) + vtx(2, 2)))));
  design('gen polyline first z missing', file(entities(poly(0, vtx(1, 1) + vtx(2, 2, 4)))));
  design('gen polyline z text', file(entities(poly(0, vtx(1, 1, 'abc') + vtx(2, 2, 'abc')))));
  design('gen polyline z zero', file(entities(poly(0, vtx(1, 1, 0) + vtx(2, 2, '-0')))));
  design('gen polyline vertex without y', file(entities(poly(0, g(0, 'VERTEX') + g(10, 5) + vtx(1, 1, 3) + vtx(2, 2, 3)))));
  design('gen polyline one valid vertex', file(entities(point(0, 0) + poly(0, vtx(1, 1) + vtx('x', 2)))));
  design('gen polyline no vertices', file(entities(point(0, 0) + poly(0, ''))));
  design('gen polyline no layer', file(entities(poly(0, vtx(1, 1) + vtx(2, 2), null))));
  design('gen polyline empty layer', file(entities(poly(0, vtx(1, 1) + vtx(2, 2), ''))));
  design('gen polyline layer on vertices only', file(entities(poly(0, vtx(1, 1, 1, 'V') + vtx(2, 2, 1, 'V'), null))));
  design('gen polyline vertex widths and bulge', file(entities(poly(0, vtx(1, 1, 2) + g(40, 1) + g(41, 1) + g(42, 0.5) + g(70, 32) + vtx(2, 2, 2)))));
  design('gen polyline embedded object in vertex', file(entities(poly(0, vtx(1, 1) + g(101, 'Embedded Object') + g(10, 99) + vtx(2, 2)))));
  design('gen polyline ends at EOF', `${g(0, 'SECTION')}${g(2, 'ENTITIES')}${g(0, 'POLYLINE')}${g(70, 0)}${vtx(1, 1)}${vtx(2, 2)}${g(0, 'EOF')}`);
  design('gen polyline extrusion', file(entities(g(0, 'POLYLINE') + g(70, 1) + xyz(210, 0, 0, 1) + vtx(1, 1) + vtx(2, 2) + g(0, 'SEQEND'))));
  design('gen polyline broken extrusion', file(entities(g(0, 'POLYLINE') + g(210, 0) + g(70, 1) + vtx(1, 1) + vtx(2, 2) + g(0, 'SEQEND'))));
  design('gen stray vertex and seqend', file(entities(vtx(1, 1) + g(0, 'SEQEND') + point(3, 3))));
  const lw = (head: string, verts: string, tail = ''): string => g(0, 'LWPOLYLINE') + g(8, 'L') + head + verts + tail;
  const v2 = (x: number | string, y: number | string): string => g(10, x) + g(20, y);
  design('gen lwpolyline elevation closed', file(entities(lw(g(90, 3) + g(70, 1) + g(38, 270), v2(1, 1) + v2(2, 2) + v2(3, 1)))));
  design('gen lwpolyline no elevation', file(entities(lw(g(90, 2), v2(1, 1) + v2(2, 2)))));
  design('gen lwpolyline elevation text', file(entities(lw(g(90, 2) + g(38, 'abc'), v2(1, 1) + v2(2, 2)))));
  design('gen lwpolyline flag 128', file(entities(lw(g(90, 2) + g(70, 128), v2(1, 1) + v2(2, 2)))));
  design('gen lwpolyline flag 129', file(entities(lw(g(90, 2) + g(70, 129), v2(1, 1) + v2(2, 2)))));
  design('gen lwpolyline count above vertices', file(entities(lw(g(90, 5), v2(1, 1) + v2(2, 2) + v2(3, 3)))));
  design('gen lwpolyline count below vertices', file(entities(lw(g(90, 2), v2(1, 1) + v2(2, 2) + v2(3, 3)))));
  design('gen lwpolyline count below vertices by 2', file(entities(lw(g(90, 2), v2(1, 1) + v2(2, 2) + v2(3, 3) + v2(4, 4) + v2(5, 5)))));
  design('gen lwpolyline widths', file(entities(lw(g(90, 2) + g(43, 0.5), v2(1, 1) + g(40, 1) + g(41, 2) + g(42, 0.3) + v2(2, 2)))));
  design('gen lwpolyline vertex z', file(entities(lw(g(90, 2), v2(1, 1) + g(30, 9) + v2(2, 2) + g(30, 9)))));
  design('gen lwpolyline extrusion after', file(entities(lw(g(90, 2), v2(1, 1) + v2(2, 2), g(210, 0) + g(220, 0) + g(230, 1)))));
  design('gen lwpolyline layer after', file(entities(g(0, 'LWPOLYLINE') + g(90, 2) + v2(1, 1) + v2(2, 2) + g(8, 'LATE'))));
  design('gen lwpolyline no count', file(entities(lw('', v2(1, 1) + v2(2, 2)))));
  design('gen lwpolyline zero count', file(entities(lw(g(90, 0), v2(1, 1) + v2(2, 2)))));
  design('gen lwpolyline one vertex', file(entities(point(0, 0) + lw(g(90, 1), v2(1, 1)))));
  design('gen lwpolyline vertex without y', file(entities(lw(g(90, 3), g(10, 7) + v2(1, 1) + v2(2, 2)))));
  design('gen lwpolyline y before x', file(entities(lw(g(90, 2), g(20, 7) + v2(1, 1) + v2(2, 2)))));
  const ln = (body: string): string => g(0, 'LINE') + g(8, 'A') + body;
  design('gen line 3d', file(entities(ln(xyz(10, 1, 1, 5) + xyz(11, 2, 2, 5)))));
  design('gen line 2d', file(entities(ln(v2(1, 1) + g(11, 2) + g(21, 2)))));
  design('gen line end before start', file(entities(ln(xyz(11, 2, 2) + xyz(10, 1, 1)))));
  design('gen line two ends', file(entities(ln(xyz(10, 1, 1) + xyz(11, 2, 2) + xyz(11, 3, 3)))));
  design('gen line two starts', file(entities(ln(xyz(10, 1, 1) + xyz(10, 0, 0) + xyz(11, 2, 2)))));
  design('gen line start only', file(entities(point(0, 0) + ln(xyz(10, 1, 1)))));
  design('gen line broken point', file(entities(point(0, 0) + ln(g(10, 1) + g(40, 2)))));
  design('gen line extrusion and subclass', file(entities(ln(g(100, 'AcDbLine') + xyz(10, 1, 1) + xyz(11, 2, 2) + xyz(210, 0, 0, 1)))));
  design('gen line coordinate text', file(entities(point(0, 0) + ln(xyz(10, 'a', 1) + xyz(11, 2, 2)))));
  design('gen point 3d', file(entities(g(0, 'POINT') + g(8, 'S') + xyz(10, 1, 2, 3.5))));
  design('gen point 2d', file(entities(g(0, 'POINT') + v2(1, 2))));
  design('gen point z text', file(entities(g(0, 'POINT') + xyz(10, 1, 2, 'abc'))));
  design('gen point x text only', file(entities(g(0, 'POINT') + xyz(10, 'abc', 2))));
  design('gen point infinity', file(entities(g(0, 'POINT') + xyz(10, 'Infinity', 2) + point(1, 1))));
  design('gen point z infinity', file(entities(g(0, 'POINT') + xyz(10, 1, 2, '-Infinity'))));
  design('gen point thickness extrusion', file(entities(g(0, 'POINT') + g(39, 2) + xyz(10, 1, 2, 3) + xyz(210, 0, 0, 1))));
  design('gen point without position', file(entities(g(0, 'POINT') + g(8, 'S') + point(1, 1))));
  design('gen point embedded object', file(entities(g(0, 'POINT') + g(101, 'Embedded Object') + g(10, 5) + point(1, 2))));
  design('gen other entities ignored', file(entities(insert('A', 1, 1) + text(1, 1, 'x') + circle() + point(5, 5) + g(0, 'HATCH') + g(8, 'H'))));
  design('gen broken circle', file(entities(point(0, 0) + g(0, 'CIRCLE') + g(10, 1) + g(30, 2))));
  design('gen only inserts', file(entities(insert('A', 1, 1))));
  design('gen sections around', file(section('HEADER', g(9, '$ACADVER') + g(1, 'AC1027')), entities(point(1, 1)), section('OBJECTS', g(0, 'DICTIONARY'))));
  design('gen ENTITIES twice', file(entities(point(1, 1)), entities(ln(xyz(10, 1, 1) + xyz(11, 2, 2)))));
  design('gen CRLF', file(entities(poly(1, vtx(1, 1, 2) + vtx(2, 2, 2)) + point(3, 3))).replaceAll('\n', '\r\n'));
  design('gen BOM first', `﻿${file(entities(point(1, 1)))}`);
  design('gen empty file', '');
  design('gen no ENTITIES', file(section('HEADER', g(9, '$ACADVER') + g(1, 'AC1027'))));
  design('gen numbers', file(entities(point(' 1.5e2 ', '+7') + point('.5', '5.') + point(123456789012345680000, 1e-7) + point('12abc', '-0'))));
  design('gen mixed order', file(entities(point(9, 9) + ln(xyz(10, 1, 1) + xyz(11, 2, 2)) + lw(g(90, 2) + g(38, 1), v2(1, 1) + v2(2, 2)) + poly(1, vtx(1, 1, 3) + vtx(2, 2, 3)))));

  // vertex limit: the text is built from a spec (the files are megabytes); the result is only counted
  const pts = (n: number, from = 0): string =>
    Array.from({ length: n }, (_, i) => `0\nPOINT\n10\n${from + i}\n20\n0\n`).join('');
  const lwN = (n: number): string => `0\nLWPOLYLINE\n90\n${n}\n${Array.from({ length: n }, (_, i) => `10\n${i}\n20\n1\n`).join('')}`;
  const nan = (n: number): string => Array.from({ length: n }, () => '0\nPOINT\n10\nx\n20\n0\n').join('');
  const builders: Record<string, (n: number) => string> = {
    points: (n) => pts(n),
    lwpolyline: (n) => lwN(n),
    'points-and-nan': (n) => pts(n) + nan(5),
    'closed-lw-and-points': (n) => `0\nLWPOLYLINE\n90\n3\n70\n1\n10\n0\n20\n0\n10\n1\n20\n0\n10\n1\n20\n1\n${pts(n)}`,
  };
  const count = (kind: string, n: number) =>
    ctx.case('parseDxfDesignCount', `parseDxfDesignCount ${kind} ${n}`, { kind, n }, () => {
      const t = `0\nSECTION\n2\nENTITIES\n${builders[kind]?.(n)}0\nENDSEC\n0\nEOF\n`;
      try {
        const r = mod.parseDxfDesign(t);
        return { lines: r.lines.length, points: r.points.length };
      } catch (e) {
        return { error: { code: (e as { code?: string }).code } };
      }
    });
  count('points', 100_000);
  count('points', 100_001);
  count('lwpolyline', 100_000);
  count('lwpolyline', 100_001);
  count('points-and-nan', 100_000);
  count('closed-lw-and-points', 99_997);
  count('closed-lw-and-points', 99_998);

  // guessSignType over block names
  for (const b of [
    'RAMBU_BATAS_KECEPATAN', 'rambu_tikungan', 'RAMBU_STOP', 'RAMBU_DILARANG_MENYALIP', 'LOGO_PT', 'SPEED', 'speed limit',
    'STOP_BATAS', 'KECEPATAN_STOP', 'TANJAKAN', 'uphill', 'TURUNAN', 'downhill', 'CURVE', 'TIKUNGAN_TAJAM', 'SIMPANG_4',
    'intersection', 'DEBU', 'dust', 'AREA_ALAT', 'equipment', 'SALIP', 'overtaking', 'NYALIP', '', ' ', 'XYZ', 'batas',
    'Stop', 'sTOP', 'TANJAK_TURUN', 'TIKUNG_SIMPANG', 'DEBU_ALAT', 'ALAT_BERAT', 'BATASAN', 'RAMBU 30',
  ])
    ctx.case('guessSignType', `guessSignType ${JSON.stringify(b)}`, { block: b }, () => mod.guessSignType(b));
}
