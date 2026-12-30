// translateData of A:lib/i18n/index.ts over EN_DATA and EN_PATTERNS of A:lib/i18n/en.ts.
// "test ..." cases copy i18n.test.ts; "data ..." cases are every EN_DATA key; "pattern N ..." cases are 3 texts per
// EN_PATTERNS entry (checked to match entry N, so a new old pattern without samples stops the export);
// "gen ..." cases add edges (P2H labels, unknown text, nothing that a pattern may swallow).
// apps/web/src/lib is loaded from the old working tree (run.sh guards it and sets the app's tsconfig).
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Mod = Record<string, unknown>;

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  const i18n = await imp('apps/web/src/lib/i18n/index.ts');
  const dict = (await imp('apps/web/src/lib/i18n/en.ts')) as {
    EN: Record<string, string>;
    EN_DATA: Record<string, string>;
    EN_PATTERNS: [RegExp, unknown][];
  };
  const p2h = (await imp('apps/web/src/lib/p2h.ts')) as { P2H_SECTIONS: { items: { label: string }[] }[] };
  const fit = (await imp('apps/web/src/lib/fit-check.ts')) as { FIT_QUESTIONS: { risk: string }[] };
  const translateData = i18n.translateData as (s: string) => string;
  const add = (name: string, text: string): void =>
    ctx.case('translateData', `translateData: ${name}`, { text }, () => translateData(text));

  // every EN_DATA key
  for (const key of Object.keys(dict.EN_DATA)) add(`data ${key}`, key);

  // 3 texts per pattern, in EN_PATTERNS order
  const risks = fit.FIT_QUESTIONS.map((q) => q.risk);
  const samples: string[][] = [
    ['DT-103 idle lebih dari 10 menit', 'Dump truck 7 idle lebih dari 5 menit', 'HD 785 idle lebih dari 120 menit'],
    ['Sensor BBM DT-103 janggal', 'Sensor BBM unit 7 janggal', 'Sensor BBM EX-01 janggal'],
    ['Fatigue operator OPR-1001', 'Fatigue operator Budi', 'Fatigue operator X'],
    ['DT-103 keluar Pit Utara masih bermuatan', 'DT-1 keluar area buang masih bermuatan', 'LV-02 keluar Stockpile A masih bermuatan'],
    [
      `DT-103: operator belum fit (${risks[0]})`,
      `DT-103: operator belum fit (${risks.join(', ')})`,
      'DT-104: operator belum fit (alasan bebas, ' + (risks[1] ?? '') + ')',
    ],
    ['HM akhir DT-103 belum diisi', 'HM akhir unit 7 belum diisi', 'HM akhir LV-02 belum diisi'],
    ['Overspeed DT-103: 52 km/jam di batas 40', 'Overspeed EX-01: 8 km/jam di batas 5', 'Overspeed DT 1: 61 km/jam di batas 30'],
    [
      'Tingkat ringan, 5 detik di atas batas.',
      'Tingkat sedang, 12 detik di atas batas.',
      'Tingkat berat, 90 detik di atas batas.',
    ],
    ['Selisih BBM DT-106: 18,8%', 'Selisih BBM DT-106: -3%', 'Selisih BBM EX-01: 1.234,5%'],
    [
      'Isi ulang 200 L, terbakar menurut flow meter 180 L sejak isi sebelumnya.',
      'Isi ulang 0 L, terbakar menurut flow meter 0 L sejak isi sebelumnya.',
      'Isi ulang 1500 L, terbakar menurut flow meter 90 L sejak isi sebelumnya.',
    ],
    ['Sinyal DT-302 hilang', 'Sinyal unit 7 hilang', 'Sinyal EX-01 hilang'],
    [
      'Tidak ada data lebih dari 30 detik. Data di perangkat dikirim otomatis saat sinyal kembali.',
      'Tidak ada data lebih dari 120 detik. ',
      'Tidak ada data lebih dari 60 detik. apa saja',
    ],
    [
      'Pindahkan DT-103 dari EX-01 ke EX-02. Antri EX-01 4,5 jadi 2,1 mnt/rit, produksi naik ~120,5 BCM/jam.',
      'Pindahkan DT 3 dari F1 ke F2. Antri F1 10 jadi 8 mnt/rit, produksi naik ~1.234,5 ton/jam.',
      'Pindahkan LV-02 dari A ke B. Antri A 0,5 jadi 0,4 mnt/rit, produksi naik ~3 BCM/jam.',
    ],
    ['Saran dispatch: DT-103 ke EX-02', 'Saran dispatch: tiga unit ke fleet baru', 'Saran dispatch: DT 1 ke Pit Utara'],
    [
      'Status unit diubah control room menjadi Standby, Hujan. Catatan: tunggu info',
      'Status unit diubah control room menjadi Operasi.',
      'Status unit diubah control room menjadi Delay, alasan bebas. Catatan: baris 1\nbaris 2.',
    ],
    [
      'Control room memilih Budi Santoso untuk unit ini. Masuk dengan PIN lalu isi P2H.',
      'Control room memilih X untuk unit ini. Masuk dengan PIN lalu isi P2H.',
      'Control room memilih A. B. untuk unit ini. Masuk dengan PIN lalu isi P2H.',
    ],
    ['DT-103 bergerak saat Standby', 'EX-01 bergerak saat Standby', 'LV-02 bergerak saat Standby'],
    ['DT-103 masuk Pit Utara', 'EX-01 masuk area buang barat', 'LV-02 masuk Workshop'],
    [
      'DT-103 laporan breakdown telat: Mesin',
      'DT-103 laporan breakdown telat: Ban pecah / bocor',
      'EX-01 laporan breakdown telat: bebas',
    ],
    [
      'Ditekan operator 10:32 saat tablet putus. Status unit tidak diubah, cek unit lewat radio.',
      'Ditekan operator 10:32 saat tablet putus. Status unit tidak diubah, cek unit lewat radio. Catatan: asap',
      'Ditekan operator 5 Des 23:59 saat tablet putus. Status unit tidak diubah, cek unit lewat radio. Catatan: a\nb',
    ],
    ['DT-103 breakdown: Mesin', 'DT-103 breakdown: Ban pecah / bocor', 'DT-103 breakdown: kerusakan yang tidak ada di kamus'],
    ['Ditugaskan ke LV-02 Mekanik', 'Ditugaskan ke LV-02 Mekanik: cek hidrolik', 'Ditugaskan ke Budi: Mekanik bantu'],
    ['Mekanik Budi ditugaskan', 'Mekanik LV-02 ditugaskan', 'Mekanik A B ditugaskan'],
    ['Mekanik diganti dari Budi ke Andi', 'Mekanik diganti dari LV-02 ke LV-03', 'Mekanik diganti dari A ke B C'],
    [
      'Peledakan jam 13.30. Kosongkan Pit Utara radius 500 m.',
      'Peledakan jam 9:05. Kosongkan Pit Utara radius 500 m.',
      'Peledakan jam 14.00. Kosongkan Pit Utara radius 500 m.',
    ],
    [
      'P2H tidak lolos (1 poin): Tidak ada kebocoran angin saat mesin hidup (rusak)',
      'P2H tidak lolos (2 poin): Drain compressor tank (tangki udara) (macet); Fungsi AC (tidak dingin)',
      'P2H tidak lolos (1 poin): Poin baru tanpa terjemahan (rusak)',
    ],
    ['HR-01 KM 5,0 (dekat J2)', 'HR-01 KM 12,5', 'HR-02 KM 1.234,5 (dekat Pit Utara)'],
    ['1,2 km dari Pit Utara', 'HR-01 KM 5,0, 300 m dari Disposal Barat', '45 m dari Workshop'],
  ];
  if (samples.length !== dict.EN_PATTERNS.length) {
    throw new Error(`${dict.EN_PATTERNS.length} EN_PATTERNS entries but samples for ${samples.length}: add samples`);
  }
  samples.forEach((texts, n) => {
    const re = (dict.EN_PATTERNS[n] as [RegExp, unknown])[0];
    if (texts.length !== 3) throw new Error(`pattern ${n}: need 3 samples`);
    texts.forEach((text, k) => {
      if (!re.test(text)) throw new Error(`pattern ${n} ${re}: sample ${JSON.stringify(text)} does not match`);
      add(`pattern ${n} #${k} ${text}`, text);
    });
  });

  // i18n.test.ts
  add('test overspeed', 'Overspeed DT-103: 52 km/jam di batas 40');
  add('test lokasi', 'HR-01 KM 5,0 (dekat J2)');
  add('test jarak', '1,2 km dari Pit Utara');
  add('test selisih bbm', 'Selisih BBM DT-106: 18,8%');
  add('test kategori', 'Ban pecah / bocor');
  add('test nama tempat tetap', 'Pit Utara');
  add('test p2h satu poin', 'P2H tidak lolos (1 poin): Tidak ada kebocoran angin saat mesin hidup (rusak)');
  add(
    'test p2h dua poin',
    'P2H tidak lolos (2 poin): Drain compressor tank (tangki udara) (macet); Fungsi AC (tidak dingin)',
  );
  add('test teks bebas', 'tolong cek ban');
  add('test sinyal hilang', 'Sinyal DT-302 hilang');

  // every P2H label alone, and a note with a part that is no label
  for (const s of p2h.P2H_SECTIONS) {
    for (const i of s.items) add(`gen p2h ${i.label}`, `P2H tidak lolos (1 poin): ${i.label} (rusak)`);
  }
  const labels = p2h.P2H_SECTIONS.flatMap((s) => s.items.map((i) => i.label));
  add('gen p2h campur label dan ketikan', `P2H tidak lolos (3 poin): ${labels[0]} (a); ketikan operator; ${labels[1]} (b)`);
  add('gen p2h label tanpa kurung', `P2H tidak lolos (1 poin): ${labels[0]}`);

  // function patterns with EN lookups
  add('gen belum fit alasan kamus dan bebas', `DT-1: operator belum fit (${risks[0]}, bebas, ${risks[2] ?? ''})`);
  add('gen breakdown di kamus data', 'DT-1 breakdown: Hidrolik');

  // text no pattern or key matches stays as written
  add('gen kosong', '');
  add('gen spasi', ' ');
  add('gen id unit', 'DT-103');
  add('gen mirip pola tanpa jangkar', 'Catatan: Sinyal DT-302 hilang kemarin');
  add('gen huruf besar kecil', 'sinyal DT-302 hilang');
  add('gen baris baru', 'Sinyal DT-302\nhilang');
  add('gen angka koma', 'Selisih BBM DT-106: 1.234,5%');
  add('gen satuan tidak dikenal', '12 mm dari Pit');
}
