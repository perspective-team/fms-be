// geo.ts, geofence-index.ts, pit.ts (turf booleanPointInPolygon) and road-signs.ts.
// Old test files: geofence-index.test.ts, pit.test.ts, road-signs.test.ts ("test" cases);
// everything else is generated ("gen" cases), including the real site geofences from data/site.
import type { Ctx } from '../export.ts';

type XY = { x: number; y: number };
type LonLat = [number, number];
type Geom = { type: 'Polygon'; coordinates: LonLat[][] } | { type: 'MultiPolygon'; coordinates: LonLat[][][] };
type Input = {
  id: string;
  name: string;
  type: string;
  speedLimitKmh: number | null;
  materialCode: string | null;
  loaderUnitId: string | null;
  nodeId: string | null;
  isActive: boolean;
  parentId?: string | null;
  props?: Record<string, unknown>;
  geometry: Geom;
};
type Feature = { properties: Record<string, unknown>; geometry: Geom };

const SITE_KEYS = ['id', 'name', 'type', 'speed_limit_kmh', 'material', 'loader_unit_id', 'node', 'active'];

// Seed (packages/db/src/seed/master.ts) + loadGeofences (ST_Multi, ORDER BY id) + worker toGeofenceInputs.
// Destination boxes come from SQL (fms_destination_box) and are not part of the file, so they are left out.
function siteInputs(features: Feature[]): Input[] {
  const rows = features.map((f): Input => {
    const p = f.properties;
    return {
      id: p.id as string,
      name: p.name as string,
      type: p.type as string,
      speedLimitKmh: (p.speed_limit_kmh as number) ?? null,
      materialCode: (p.material as string) ?? null,
      loaderUnitId: (p.loader_unit_id as string) ?? null,
      nodeId: (p.node as string) ?? null,
      isActive: (p.active as boolean) ?? true,
      parentId: null,
      props: Object.fromEntries(Object.entries(p).filter(([k]) => !SITE_KEYS.includes(k))),
      geometry:
        f.geometry.type === 'Polygon'
          ? { type: 'MultiPolygon', coordinates: [f.geometry.coordinates] }
          : f.geometry,
    };
  });
  // ids are ASCII, so code-unit order equals the C-collation ORDER BY id.
  return rows.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
}

function polysOf(g: Geom): LonLat[][][] {
  return g.type === 'Polygon' ? [g.coordinates] : g.coordinates;
}

export async function build(ctx: Ctx): Promise<void> {
  const geo = await ctx.domain('geo.ts');
  const gfi = await ctx.domain('geofence-index.ts');
  const pit = await ctx.domain('pit.ts');
  const signs = await ctx.domain('road-signs.ts');

  // biome-ignore lint: dynamic module shapes
  const G = geo as any;
  // biome-ignore lint: dynamic module shapes
  const I = gfi as any;
  // biome-ignore lint: dynamic module shapes
  const P = pit as any;
  // biome-ignore lint: dynamic module shapes
  const S = signs as any;

  const siteOrigin: LonLat = [...G.SITE_ORIGIN] as LonLat;
  const siteProj = new G.LocalProjection(siteOrigin);

  // ---------- projection
  const r14 = ctx.rng(14);
  const projOrigins: LonLat[] = [siteOrigin, [117, -0.6], [0, 0], [-70.5, 45.25]];
  for (let i = 0; i < 50; i++) {
    const origin = projOrigins[i % projOrigins.length] as LonLat;
    const proj = new G.LocalProjection(origin);
    const lon = origin[0] + (r14() * 2 - 1) * 0.05;
    const lat = origin[1] + (r14() * 2 - 1) * 0.05;
    ctx.case('toXY', `gen toXY #${i}`, { origin, lon, lat }, () => proj.toXY(lon, lat));
    const x = (r14() * 2 - 1) * 4000;
    const y = (r14() * 2 - 1) * 4000;
    ctx.case('toLonLat', `gen toLonLat #${i}`, { origin, x, y }, () => proj.toLonLat(x, y));
  }
  ctx.case('toXY', 'gen toXY origin itself', { origin: siteOrigin, lon: siteOrigin[0], lat: siteOrigin[1] }, () =>
    siteProj.toXY(siteOrigin[0], siteOrigin[1]),
  );

  // ---------- plane helpers
  const r13 = ctx.rng(13);
  const pt = (): XY => ({ x: (r13() * 2 - 1) * 3000, y: (r13() * 2 - 1) * 3000 });
  const star: XY[] = [];
  for (let k = 0; k < 10; k++) {
    const rad = k % 2 === 0 ? 1000 : 400;
    const a = (k / 10) * 2 * Math.PI;
    star.push({ x: rad * Math.cos(a), y: rad * Math.sin(a) });
  }
  const sq: XY[] = [
    { x: 0, y: 0 },
    { x: 100, y: 0 },
    { x: 100, y: 100 },
    { x: 0, y: 100 },
    { x: 0, y: 0 },
  ];
  for (let i = 0; i < 300; i++) {
    const a = pt();
    const b = pt();
    const p = pt();
    ctx.case('dist', `gen dist #${i}`, { a, b }, () => G.dist(a, b));
    ctx.case('headingDeg', `gen headingDeg #${i}`, { a, b }, () => G.headingDeg(a, b));
    ctx.case('distToSegment', `gen distToSegment #${i}`, { p, a, b }, () => G.distToSegment(p, a, b));
    ctx.case('pointInRing', `gen pointInRing star #${i}`, { p, ring: star }, () => G.pointInRing(p, star));
    const pts = [a, b, p, pt()].slice(0, 1 + (i % 4));
    ctx.case('bboxOf', `gen bboxOf #${i}`, { points: pts }, () => G.bboxOf(pts));
    const box = G.bboxOf([a, b]);
    const pad = [0, 5, 250][i % 3];
    ctx.case('inBBox', `gen inBBox #${i}`, { p, b: box, pad }, () => G.inBBox(p, box, pad));
  }
  const o = { x: 0, y: 0 };
  ctx.case('headingDeg', 'gen headingDeg same point', { a: o, b: o }, () => G.headingDeg(o, o));
  for (const [n, b] of [
    ['north', { x: 0, y: 5 }],
    ['east', { x: 5, y: 0 }],
    ['south', { x: 0, y: -5 }],
    ['west', { x: -5, y: 0 }],
    ['nw', { x: -5, y: 5 }],
  ] as [string, XY][]) {
    ctx.case('headingDeg', `gen headingDeg ${n}`, { a: o, b }, () => G.headingDeg(o, b));
  }
  ctx.case('distToSegment', 'gen distToSegment zero length', { p: { x: 3, y: 4 }, a: o, b: o }, () =>
    G.distToSegment({ x: 3, y: 4 }, o, o),
  );
  ctx.case('distToSegment', 'gen distToSegment before a', { p: { x: -3, y: 4 }, a: o, b: { x: 10, y: 0 } }, () =>
    G.distToSegment({ x: -3, y: 4 }, o, { x: 10, y: 0 }),
  );
  ctx.case('distToSegment', 'gen distToSegment past b', { p: { x: 13, y: 4 }, a: o, b: { x: 10, y: 0 } }, () =>
    G.distToSegment({ x: 13, y: 4 }, o, { x: 10, y: 0 }),
  );
  ctx.case('bboxOf', 'gen bboxOf empty', { points: [] }, () => G.bboxOf([]));
  ctx.case('pointInRing', 'gen pointInRing empty ring', { p: o, ring: [] }, () => G.pointInRing(o, []));
  // Ray casting on the square's own boundary: half-open rule decides edges and vertices.
  const sqPts: [string, XY][] = [
    ['inside', { x: 50, y: 50 }],
    ['outside', { x: 150, y: 50 }],
    ['left edge', { x: 0, y: 50 }],
    ['right edge', { x: 100, y: 50 }],
    ['bottom edge', { x: 50, y: 0 }],
    ['top edge', { x: 50, y: 100 }],
    ['vertex 0 0', { x: 0, y: 0 }],
    ['vertex 100 0', { x: 100, y: 0 }],
    ['vertex 100 100', { x: 100, y: 100 }],
    ['vertex 0 100', { x: 0, y: 100 }],
    ['just inside right', { x: 100 - 1e-9, y: 50 }],
    ['just outside right', { x: 100 + 1e-9, y: 50 }],
    ['just inside top', { x: 50, y: 100 - 1e-9 }],
    ['just outside top', { x: 50, y: 100 + 1e-9 }],
  ];
  for (const [n, p] of sqPts) {
    ctx.case('pointInRing', `gen pointInRing square ${n}`, { p, ring: sq }, () => G.pointInRing(p, sq));
  }
  ctx.case('inBBox', 'gen inBBox on edge', { p: { x: 100, y: 0 }, b: G.bboxOf(sq), pad: 0 }, () =>
    G.inBBox({ x: 100, y: 0 }, G.bboxOf(sq), 0),
  );

  // ---------- booleanPointInPolygon (turf 7.4, ignoreBoundary false), via pitAt with one pit
  const bpip = (p: LonLat, g: Geom): boolean => P.pitAt(p[0], p[1], [{ name: 'in', geometry: g }]) === 'in';

  const outer: LonLat[] = [
    [0, 0],
    [10, 0],
    [10, 10],
    [0, 10],
    [0, 0],
  ];
  const hole: LonLat[] = [
    [3, 3],
    [7, 3],
    [7, 7],
    [3, 7],
    [3, 3],
  ];
  const holeCw: LonLat[] = [...hole].reverse();
  const tri: LonLat[] = [
    [0.1, 0.2],
    [0.3, 0.7],
    [-0.4, 0.9],
    [0.1, 0.2],
  ];
  const dup: LonLat[] = [
    [0, 0],
    [0, 0],
    [4, 0],
    [4, 0],
    [4, 4],
    [0, 4],
    [0, 0],
  ];
  const synth: [string, Geom][] = [
    ['square', { type: 'Polygon', coordinates: [outer] }],
    ['square cw', { type: 'Polygon', coordinates: [[...outer].reverse()] }],
    ['holed', { type: 'Polygon', coordinates: [outer, hole] }],
    ['holed cw hole', { type: 'Polygon', coordinates: [outer, holeCw] }],
    ['triangle', { type: 'Polygon', coordinates: [tri] }],
    ['dup vertices', { type: 'Polygon', coordinates: [dup] }],
    [
      'multi',
      {
        type: 'MultiPolygon',
        coordinates: [
          [outer, hole],
          [
            [
              [20, 0],
              [25, 0],
              [25, 5],
              [20, 5],
              [20, 0],
            ],
          ],
          [
            [
              [4, 4],
              [6, 4],
              [6, 6],
              [4, 6],
              [4, 4],
            ],
          ],
        ],
      },
    ],
  ];
  const e = 1e-9;
  const synthPts: [string, LonLat][] = [
    ['inside', [1, 1]],
    ['outside', [-1, 5]],
    ['in hole', [5, 5]],
    ['in hole off center', [3.5, 6.5]],
    ['bottom edge', [5, 0]],
    ['top edge', [5, 10]],
    ['left edge', [0, 5]],
    ['right edge', [10, 5]],
    ['vertex', [10, 10]],
    ['vertex origin', [0, 0]],
    ['horizontal extension', [11, 0]],
    ['horizontal extension left', [-1, 0]],
    ['ray through vertex', [-1, 10]],
    ['ray through hole vertex', [1, 3]],
    ['hole edge', [5, 3]],
    ['hole edge vertical', [7, 5]],
    ['hole vertex', [7, 7]],
    ['just inside bottom', [5, e]],
    ['just outside bottom', [5, -e]],
    ['just inside right', [10 - e, 5]],
    ['just outside right', [10 + e, 5]],
    ['just in hole', [5, 3 + e]],
    ['just out of hole', [5, 3 - e]],
    ['second part', [22, 2]],
    ['second part edge', [25, 2.5]],
    ['island in hole', [5, 5.5]],
    ['island edge', [6, 5]],
    ['dup edge', [2, 0]],
    ['dup vertex', [4, 0]],
    ['dup inside', [2, 2]],
  ];
  // Points along the triangle's slanted edges: floats rarely sit exactly on them, the exact orient2d decides.
  for (let k = 0; k <= 8; k++) {
    const t = k / 8;
    for (let s = 0; s < 3; s++) {
      const a = tri[s] as LonLat;
      const b = tri[s + 1] as LonLat;
      synthPts.push([`tri edge ${s} t${k}`, [a[0] + t * (b[0] - a[0]), a[1] + t * (b[1] - a[1])]]);
      synthPts.push([`tri edge ${s} t${k} mid`, [(a[0] * (8 - k) + b[0] * k) / 8, (a[1] * (8 - k) + b[1] * k) / 8]]);
    }
  }
  for (const [gn, g] of synth) {
    for (const [pn, p] of synthPts) {
      ctx.case('booleanPointInPolygon', `gen bpip ${gn} ${pn}`, { pt: p, geometry: g }, () => bpip(p, g));
    }
  }

  // Real site geofences: vertices, edge midpoints, centroid, 30 rng(11) points in the bbox,
  // and points 1e-9 deg either side of edge midpoints (all edges of small rings; rings over 100 vertices
// get every 5th edge, and the 1e-9 points on every 25th).
  const features = (ctx.siteFile('geofences.geojson') as { features: Feature[] }).features;
  const site = siteInputs(features);
  ctx.fixture('siteGeofences', site);
  const r11 = ctx.rng(11);
  for (const g of site) {
    const geom = g.geometry;
    const all = polysOf(geom).flat(2);
    const minX = Math.min(...all.map((c) => c[0]));
    const maxX = Math.max(...all.map((c) => c[0]));
    const minY = Math.min(...all.map((c) => c[1]));
    const maxY = Math.max(...all.map((c) => c[1]));
    const add = (n: string, p: LonLat) =>
      ctx.case('booleanPointInPolygon', `gen bpip ${g.id} ${n}`, { pt: p, id: g.id }, () => bpip(p, geom));
    polysOf(geom).forEach((rings, pi) =>
      rings.forEach((ring, ri) => {
        const big = ring.length > 100;
        for (let v = 0; v < ring.length - 1; v++) {
          if (big && v % 5 !== 0) continue; // keeps the vector file small; small rings get every edge
          const a = ring[v] as LonLat;
          const b = ring[v + 1] as LonLat;
          const tag = `p${pi} r${ri} e${v}`;
          add(`${tag} vertex`, a);
          const mid: LonLat = [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2];
          add(`${tag} mid`, mid);
          if (!big || v % 25 === 0) {
            add(`${tag} mid lat+`, [mid[0], mid[1] + 1e-9]);
            add(`${tag} mid lat-`, [mid[0], mid[1] - 1e-9]);
            add(`${tag} mid lon+`, [mid[0] + 1e-9, mid[1]]);
            add(`${tag} mid lon-`, [mid[0] - 1e-9, mid[1]]);
          }
        }
      }),
    );
    const outerRing = polysOf(geom)[0]?.[0] ?? [];
    const n = outerRing.length - 1;
    const cx = outerRing.slice(0, n).reduce((s, c) => s + c[0], 0) / n;
    const cy = outerRing.slice(0, n).reduce((s, c) => s + c[1], 0) / n;
    add('centroid', [cx, cy]);
    for (let i = 0; i < 30; i++) {
      add(`rng11 #${i}`, [minX + r11() * (maxX - minX), minY + r11() * (maxY - minY)]);
    }
  }

  // ---------- pitAt (pit.test.ts + generated)
  const square = (x: number, y: number): Geom => ({
    type: 'Polygon',
    coordinates: [
      [
        [x, y],
        [x + 1, y],
        [x + 1, y + 1],
        [x, y + 1],
        [x, y],
      ],
    ],
  });
  const pits = [
    { name: 'Pit Utara', geometry: square(0, 0) },
    { name: 'Pit Selatan', geometry: square(5, 5) },
  ];
  const pitCalls: [string, number, number][] = [
    ['test nama pit yang memuat titik #1', 0.5, 0.5],
    ['test nama pit yang memuat titik #2', 5.2, 5.9],
    ['test di luar pit: null', 3, 3],
  ];
  for (const [n, lon, lat] of pitCalls) ctx.case('pitAt', n, { lon, lat, pits }, () => P.pitAt(lon, lat, pits));
  const overlap = [
    { name: 'Pit A', geometry: square(0, 0) },
    { name: 'Pit B', geometry: square(0.5, 0.5) },
    { name: 'Pit C', geometry: synth[6]?.[1] as Geom },
  ];
  const pitGen: [string, number, number][] = [
    ['overlap first wins', 0.75, 0.75],
    ['second only', 1.25, 1.25],
    ['shared edge', 1, 1],
    ['multipolygon', 22, 2],
    ['multipolygon hole', 5, 3.5],
    ['none', -5, -5],
  ];
  for (const [n, lon, lat] of pitGen) {
    ctx.case('pitAt', `gen pitAt ${n}`, { lon, lat, pits: overlap }, () => P.pitAt(lon, lat, overlap));
  }
  ctx.case('pitAt', 'gen pitAt no pits', { lon: 0, lat: 0, pits: [] }, () => P.pitAt(0, 0, []));

  // ---------- GeofenceIndex (geofence-index.test.ts + generated)
  const tproj = new G.LocalProjection([117, -0.6]);
  const tOrigin: LonLat = [117, -0.6];
  const sqGf = (id: string, type: string, x0: number, y0: number, x1: number, y1: number, extra = {}): Input => {
    const ring = [
      [x0, y0],
      [x1, y0],
      [x1, y1],
      [x0, y1],
      [x0, y0],
    ].map(([x, y]) => tproj.toLonLat(x ?? 0, y ?? 0));
    return {
      id,
      name: id,
      type,
      speedLimitKmh: null,
      materialCode: null,
      loaderUnitId: null,
      nodeId: null,
      isActive: true,
      geometry: { type: 'Polygon', coordinates: [ring] },
      ...extra,
    };
  };
  const W = sqGf('GF-LZ-01', 'loading', 0, 0, 100, 100);
  const D = sqGf('GF-DS-LZ-01', 'destination', 0, -30, 100, 0, { parentId: 'GF-LZ-01' });
  const hit = (gs: { id: string; parentId?: string | null }[]) => gs.map((g) => ({ id: g.id, parentId: g.parentId ?? null }));
  const idOr = (g: { id: string } | undefined) => g?.id ?? null;

  const destCase = (name: string, inputs: Input[], parentId: string) =>
    ctx.case('destinationOf', name, { origin: tOrigin, inputs, parentId }, () =>
      idOr(new I.GeofenceIndex(tproj, inputs).destinationOf(parentId)),
    );
  destCase('test destinationOf: D aktif dengan parent aktif', [W, D], 'GF-LZ-01');
  destCase('test D nonaktif = undefined', [W, { ...D, isActive: false }], 'GF-LZ-01');
  destCase('test parent nonaktif = undefined', [{ ...W, isActive: false }, D], 'GF-LZ-01');
  const D2 = sqGf('GF-DS-LZ-01-B', 'destination', 0, -60, 100, -30, { parentId: 'GF-LZ-01' });
  destCase('gen destinationOf last one wins', [W, D, D2], 'GF-LZ-01');
  destCase('gen destinationOf parent missing', [D], 'GF-LZ-01');
  destCase('gen destinationOf null parentId', [W, { ...D, parentId: null }], 'GF-LZ-01');
  destCase('gen destinationOf non destination type', [W, { ...D, type: 'loading' }], 'GF-LZ-01');
  destCase('gen destinationOf unknown parent', [W, D], 'GF-LZ-99');

  const containCase = (name: string, inputs: Input[], p: XY) =>
    ctx.case('containing', name, { origin: tOrigin, inputs, p }, () => {
      const idx = new I.GeofenceIndex(tproj, inputs);
      const zones = idx.containing(p);
      return { hits: hit(zones), limit: idx.zoneLimit(zones) };
    });
  containCase('test containing titik di D mengembalikan D dengan parentId', [W, D], { x: 50, y: -15 });

  const holed: Input = {
    ...sqGf('GF-SZ-H', 'speed_zone', 0, 0, 1, 1, { speedLimitKmh: 30 }),
    geometry: {
      type: 'MultiPolygon',
      coordinates: [
        [
          [
            [0, 0],
            [100, 0],
            [100, 100],
            [0, 100],
            [0, 0],
          ].map(([x, y]) => tproj.toLonLat(x ?? 0, y ?? 0)),
          [
            [30, 30],
            [70, 30],
            [70, 70],
            [30, 70],
            [30, 30],
          ].map(([x, y]) => tproj.toLonLat(x ?? 0, y ?? 0)),
        ],
        [
          [
            [40, 40],
            [60, 40],
            [60, 60],
            [40, 60],
            [40, 40],
          ].map(([x, y]) => tproj.toLonLat(x ?? 0, y ?? 0)),
        ],
      ],
    },
  };
  const many: Input[] = [
    holed,
    sqGf('GF-LZ-A', 'loading', 0, 0, 50, 50, { speedLimitKmh: 20 }),
    sqGf('GF-FC-A', 'facility', 10, 10, 40, 40, { speedLimitKmh: 20 }),
    sqGf('GF-RZ-A', 'restricted', 0, 0, 100, 100, { speedLimitKmh: 5 }),
    sqGf('GF-CP-A', 'checkpoint', 0, 0, 100, 100, { speedLimitKmh: 1 }),
    sqGf('GF-DZ-A', 'dumping', 0, 0, 100, 100),
    sqGf('GF-SZ-OFF', 'speed_zone', 0, 0, 100, 100, { speedLimitKmh: 2, isActive: false }),
  ];
  const manyPts: [string, XY][] = [
    ['in all', { x: 20, y: 20 }],
    ['in hole', { x: 35, y: 35 }],
    ['in island', { x: 50, y: 50 }],
    ['ring only', { x: 80, y: 80 }],
    ['outside', { x: 150, y: 50 }],
    ['bbox pad edge', { x: 100, y: 100 }],
    ['left edge', { x: 0, y: 20 }],
    ['bottom edge', { x: 20, y: 0 }],
  ];
  for (const [n, p] of manyPts) containCase(`gen containing ${n}`, many, p);

  const getCase = (name: string, inputs: Input[], id: string) =>
    ctx.case('get', name, { origin: tOrigin, inputs, id }, () => {
      const g = new I.GeofenceIndex(tproj, inputs).get(id);
      return g ? { id: g.id, name: g.name } : null;
    });
  getCase('gen get found', [W, D], 'GF-DS-LZ-01');
  getCase('gen get missing', [W, D], 'nope');
  getCase('gen get first of duplicates', [W, { ...W, name: 'second' }], 'GF-LZ-01');

  // load: projected rings and bbox (all() keeps input order, geometry dropped).
  const loadCase = (name: string, origin: LonLat, inputs: Input[] | string, list: Input[]) =>
    ctx.case(
      'load',
      name,
      typeof inputs === 'string' ? { origin, fixture: inputs } : { origin, inputs },
      () =>
        new I.GeofenceIndex(new G.LocalProjection(origin), list)
          .all()
          .map((g: { id: string; polys: XY[][][]; bbox: unknown }) => ({ id: g.id, polys: g.polys, bbox: g.bbox })),
    );
  loadCase('gen load synthetic', tOrigin, [W, D, ...many], [W, D, ...many]);
  loadCase('gen load site', siteOrigin, 'siteGeofences', site);
  ctx.case('load', 'gen load empty', { origin: tOrigin, inputs: [] }, () => new I.GeofenceIndex(tproj, []).all());

  // containing + zoneLimit on the real site, as the worker calls them.
  const siteIdx = new I.GeofenceIndex(siteProj, site);
  const siteCase = (name: string, p: XY) =>
    ctx.case('containing', name, { origin: siteOrigin, fixture: 'siteGeofences', p }, () => {
      const zones = siteIdx.containing(p);
      return { hits: hit(zones), limit: siteIdx.zoneLimit(zones) };
    });
  const r12 = ctx.rng(12);
  for (let i = 0; i < 400; i++) {
    const g = site[i % site.length] as Input;
    const all = polysOf(g.geometry).flat(2);
    const minX = Math.min(...all.map((c) => c[0]));
    const maxX = Math.max(...all.map((c) => c[0]));
    const minY = Math.min(...all.map((c) => c[1]));
    const maxY = Math.max(...all.map((c) => c[1]));
    const padX = (maxX - minX) * 0.2;
    const padY = (maxY - minY) * 0.2;
    const lon = minX - padX + r12() * (maxX - minX + 2 * padX);
    const lat = minY - padY + r12() * (maxY - minY + 2 * padY);
    siteCase(`gen containing site rng12 #${i}`, siteProj.toXY(lon, lat));
  }
  // Projected vertices and edge midpoints (ray-casting boundary rule on real rings).
  for (const g of site) {
    polysOf(g.geometry).forEach((rings, pi) =>
      rings.forEach((ring, ri) => {
        const big = ring.length > 100;
        for (let v = 0; v < ring.length - 1; v++) {
          if (big && v % 10 !== 0) continue;
          const a = ring[v] as LonLat;
          const b = ring[v + 1] as LonLat;
          siteCase(`gen containing ${g.id} p${pi} r${ri} e${v} vertex`, siteProj.toXY(a[0], a[1]));
          const pa = siteProj.toXY(a[0], a[1]);
          const pb = siteProj.toXY(b[0], b[1]);
          siteCase(`gen containing ${g.id} p${pi} r${ri} e${v} mid`, { x: (pa.x + pb.x) / 2, y: (pa.y + pb.y) / 2 });
        }
      }),
    );
  }

  // zoneLimit on hand-built zone lists (type filter, null limit, strictly lower wins).
  const z = (id: string, type: string, speedLimitKmh: number | null) => ({ id, type, speedLimitKmh });
  const zoneLists: [string, ReturnType<typeof z>[]][] = [
    ['empty', []],
    ['only non limit types', [z('a', 'restricted', 5), z('b', 'checkpoint', 3), z('c', 'destination', 1)]],
    ['null limit skipped', [z('a', 'speed_zone', null), z('b', 'loading', 25)]],
    ['lowest wins', [z('a', 'speed_zone', 30), z('b', 'dumping', 15), z('c', 'facility', 20)]],
    ['tie keeps first', [z('a', 'speed_zone', 15), z('b', 'loading', 15)]],
    ['zero limit', [z('a', 'speed_zone', 10), z('b', 'facility', 0)]],
  ];
  for (const [n, zones] of zoneLists) {
    ctx.case('zoneLimit', `gen zoneLimit ${n}`, { zones }, () => new I.GeofenceIndex(tproj, []).zoneLimit(zones));
  }

  // ---------- road signs (road-signs.test.ts + generated)
  const sg = (id: string, offsetM: number, direction: string, kmh: number, segmentId = 'E05') => ({
    id,
    segmentId,
    offsetM,
    direction,
    kmh,
  });
  const allSigns = [sg('A', 100, 'forward', 20), sg('B', 300, 'forward', 40), sg('C', 200, 'reverse', 15), sg('D', 50, 'both', 25)];
  const sl = (name: string, list: unknown[], segmentId: string, offsetM: number, dir: string) =>
    ctx.case('signLimit', name, { signs: list, segmentId, offsetM, dir }, () => S.signLimit(list, segmentId, offsetM, dir));
  sl('test arah maju 99', allSigns, 'E05', 99, 'forward');
  sl('test arah maju 150', allSigns, 'E05', 150, 'forward');
  sl('test arah maju 350', allSigns, 'E05', 350, 'forward');
  sl('test arah maju 40', allSigns, 'E05', 40, 'forward');
  sl('test arah balik 250', allSigns, 'E05', 250, 'reverse');
  sl('test arah balik 180', allSigns, 'E05', 180, 'reverse');
  sl('test arah balik 10', allSigns, 'E05', 10, 'reverse');
  sl('test rambu searah tidak berlaku untuk arah balik', [sg('A', 100, 'forward', 20)], 'E05', 150, 'reverse');
  sl('test ruas lain tidak kena', allSigns, 'E06', 150, 'forward');
  sl('gen signLimit forward exactly on sign', allSigns, 'E05', 100, 'forward');
  sl('gen signLimit reverse exactly on sign', allSigns, 'E05', 200, 'reverse');
  const ties = [sg('T1', 100, 'forward', 20), sg('T2', 100, 'both', 30)];
  sl('gen signLimit forward tie keeps first', ties, 'E05', 120, 'forward');
  sl('gen signLimit reverse tie keeps first', ties.map((x) => ({ ...x, direction: 'both' })), 'E05', 80, 'reverse');
  sl('gen signLimit empty', [], 'E05', 80, 'forward');

  const grouped = [...allSigns, { ...sg('X', 1, 'both', 30), segmentId: 'E01' }, sg('Y', 5, 'forward', 10, 'E01')];
  ctx.case('signsBySegment', 'test signsBySegment mengelompokkan per ruas', { signs: grouped }, () =>
    S.signsBySegment(grouped),
  );
  ctx.case('signsBySegment', 'gen signsBySegment empty', { signs: [] }, () => S.signsBySegment([]));

  const texts: (string | null)[] = [null, '', '40', 'km 3 batas 40', '007', '4', '81', '99999999999999999999', '5', '80', 'batas 25 km', 'no digits'];
  for (const text of texts) {
    ctx.case('limitFromText', `gen limitFromText ${JSON.stringify(text)}`, { text }, () => S.limitFromText(text));
  }

  // ---------- site map (site-map.ts): the two helpers the api uses (upload part 1 check, MBTiles row)
  // biome-ignore lint: dynamic module shapes
  const M = (await ctx.domain('site-map.ts')) as any;
  const heads: [string, number[]][] = [
    ['pdf', [0x25, 0x50, 0x44, 0x46, 0x2d, 0x31, 0x2e, 0x37]],
    ['pdf exact 5 bytes', [0x25, 0x50, 0x44, 0x46, 0x2d]],
    ['pdf short', [0x25, 0x50, 0x44, 0x46]],
    ['pdf no dash', [0x25, 0x50, 0x44, 0x46, 0x20, 0x31, 0x2e, 0x37]],
    ['tiff II classic', [0x49, 0x49, 0x2a, 0x00, 8, 0, 0, 0]],
    ['tiff II big', [0x49, 0x49, 0x2b, 0x00, 8, 0, 0, 0]],
    ['tiff MM classic', [0x4d, 0x4d, 0x00, 0x2a, 0, 0, 0, 8]],
    ['tiff MM big', [0x4d, 0x4d, 0x00, 0x2b, 0, 0, 0, 8]],
    ['tiff mixed order', [0x49, 0x4d, 0x2a, 0x00, 8, 0, 0, 0]],
    ['zip', [0x50, 0x4b, 0x03, 0x04, 0x14, 0, 0, 0]],
    ['png', [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]],
    ['empty', []],
    ['zeros', [0, 0, 0, 0, 0, 0, 0, 0]],
  ];
  for (const [n, head] of heads) {
    ctx.case('sniffMapFile', `gen sniffMapFile ${n}`, { head }, () => M.sniffMapFile(new Uint8Array(head)));
  }
  for (const z of [0, 1, 2, 14, 18, 20]) {
    for (const y of new Set([0, 1, 2 ** z - 1, Math.floor(2 ** z / 3)])) {
      ctx.case('tmsRow', `gen tmsRow z${z} y${y}`, { z, y }, () => M.tmsRow(z, y));
    }
  }
  ctx.case('tmsRow', 'test tiles.test.ts z2 y0', { z: 2, y: 0 }, () => M.tmsRow(2, 0));
}
