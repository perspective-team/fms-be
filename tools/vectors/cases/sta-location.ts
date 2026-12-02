// sta.ts (chainRoad, staPoints, chainOffsetAt), location.ts (createLocator) and the turf 7.4 functions
// they call (distance, length, nearestPointOnLine). "test" cases repeat sta.test.ts and
// location.test.ts; "gen" cases are generated from the site files and small synthetic sites.
// Also formatSta edges (NaN, Infinity, huge) for the format.Sta fix.
import { createRequire } from 'node:module';
import { join } from 'node:path';
import type { Ctx } from '../export.ts';

type LonLat = [number, number];
type F = { type?: string; properties: Record<string, unknown>; geometry: { type: string; coordinates: unknown } };
type StaSeg = { id: string; road: string; from_node: string; to_node: string; coordinates: LonLat[]; active?: boolean };

// Go-side shapes (camelCase, no geojson wrapper).
const staOut = (s: StaSeg) => ({
  id: s.id,
  road: s.road,
  fromNode: s.from_node,
  toNode: s.to_node,
  coordinates: s.coordinates,
  active: s.active ?? null,
});
const segOut = (f: F) => {
  const p = f.properties;
  return {
    id: p.id,
    road: p.road,
    roadName: p.road_name ?? '',
    fromNode: p.from_node,
    toNode: p.to_node,
    kind: p.kind ?? '',
    lengthM: p.length_m ?? 0,
    speedLimitKmh: p.speed_limit_kmh ?? 0,
    widthM: p.width_m ?? null,
    coordinates: f.geometry.coordinates,
  };
};
const nodeOut = (f: F) => ({
  id: f.properties.id,
  kind: f.properties.kind ?? '',
  name: f.properties.name,
  coordinates: f.geometry.coordinates,
});
const gfOut = (f: F) => ({
  id: f.properties.id,
  type: f.properties.type,
  name: f.properties.name,
  speedLimitKmh: f.properties.speed_limit_kmh ?? null,
  active: f.properties.active ?? null,
  geometry: f.geometry,
});
type Site = { segments: F[]; nodes: F[]; geofences: F[] };
const siteOut = (s: Site) => ({
  segments: s.segments.map(segOut),
  nodes: s.nodes.map(nodeOut),
  geofences: s.geofences.map(gfOut),
});

const toSta = (f: F): StaSeg => ({
  id: f.properties.id as string,
  road: f.properties.road as string,
  from_node: f.properties.from_node as string,
  to_node: f.properties.to_node as string,
  coordinates: f.geometry.coordinates as LonLat[],
});

const line = (coords: LonLat[]): F => ({ type: 'Feature', properties: {}, geometry: { type: 'LineString', coordinates: coords } });
const pt = (c: LonLat): F => ({ type: 'Feature', properties: {}, geometry: { type: 'Point', coordinates: c } });
const seg = (id: string, road: string, from: string, to: string, coords: LonLat[], width?: number): F => ({
  type: 'Feature',
  properties: { id, road, road_name: `Jalan ${road}`, from_node: from, to_node: to, kind: 'haul', length_m: 1, speed_limit_kmh: 30, ...(width === undefined ? {} : { width_m: width }) },
  geometry: { type: 'LineString', coordinates: coords },
});
const node = (id: string, name: string, c: LonLat): F => ({
  type: 'Feature',
  properties: { id, kind: 'junction', name },
  geometry: { type: 'Point', coordinates: c },
});
const box = (id: string, type: string, name: string, c: LonLat, r: number, active?: boolean): F => ({
  type: 'Feature',
  properties: { id, type, name, ...(active === undefined ? {} : { active }) },
  geometry: {
    type: 'Polygon',
    coordinates: [
      [
        [c[0] - r, c[1] - r],
        [c[0] + r, c[1] - r],
        [c[0] + r, c[1] + r],
        [c[0] - r, c[1] + r],
        [c[0] - r, c[1] - r],
      ],
    ],
  },
});

export async function build(ctx: Ctx): Promise<void> {
  // biome-ignore lint: dynamic module shapes
  const fmt = (await ctx.domain('format.ts')) as any;
  fmt.setLocaleResolver(() => 'id'); // the worker, the only caller of the port, always ran in id
  // biome-ignore lint: dynamic module shapes
  const S = (await ctx.domain('sta.ts')) as any;
  // biome-ignore lint: dynamic module shapes
  const L = (await ctx.domain('location.ts')) as any;
  // Same @turf/turf 7.4.0 that location.ts imports.
  const req = createRequire(join(process.env.OLD_REPO as string, 'packages/domain/package.json'));
  // biome-ignore lint: dynamic module shapes
  const turf = req('@turf/turf') as any;

  const roads = (ctx.siteFile('road-network.geojson') as { features: F[] }).features;
  const nodes = (ctx.siteFile('road-nodes.geojson') as { features: F[] }).features;
  const gfs = (ctx.siteFile('geofences.geojson') as { features: F[] }).features;
  const markers = (ctx.siteFile('km-markers.geojson') as { features: F[] }).features;

  // ---------- formatSta edges (format.Sta fix)
  for (const m of [Number.NaN, Infinity, -Infinity, 0, -0, -3, 0.5, 1249.5, 2 ** 53 + 2, 9.3e18, 1e20, 9.999999999999999e20, 1e21, 1.2345678901234567e24, 1.5e21, 1e24, 1.7976931348623157e308]) {
    ctx.case('formatSta', `gen formatSta ${Object.is(m, -0) ? '-0' : String(m)}`, { m }, () => fmt.formatSta(m));
  }

  // ---------- sta sets
  const all = roads.map(toSta);
  const hr01 = all.filter((s) => s.road === 'HR-01');
  const byId = (id: string) => hr01.find((s) => s.id === id) as StaSeg;
  const e03 = byId('E03');
  const flipped: StaSeg = { ...e03, from_node: e03.to_node, to_node: e03.from_node, coordinates: [...e03.coordinates].reverse() };
  const shuffled = [byId('E06'), byId('E02'), flipped, byId('E07'), byId('E01'), byId('E05'), byId('E04')];
  const e05 = byId('E05');
  const mid = Math.floor(e05.coordinates.length / 2);
  const splitA: StaSeg = { ...e05, to_node: 'N-001', coordinates: e05.coordinates.slice(0, mid + 1) };
  const splitB: StaSeg = { ...e05, id: 'E-001', from_node: 'N-001', coordinates: e05.coordinates.slice(mid) };
  const split = [...hr01.filter((s) => s.id !== 'E05'), splitA, splitB];
  const e03Off = hr01.map((s) => (s.id === 'E03' ? { ...s, active: false } : s));
  const o: LonLat = [116.85, -0.62];
  const d = (dx: number, dy: number): LonLat => [o[0] + dx * 0.001, o[1] + dy * 0.001];
  // Branch, gap, cycle, self loop, inactive first, one-point and empty geometry, ids out of order.
  const synthetic: StaSeg[] = [
    { id: 'S2', road: 'R1', from_node: 'b', to_node: 'c', coordinates: [d(1, 0), d(2, 0.5), d(3, 0)] },
    { id: 'S1', road: 'R1', from_node: 'a', to_node: 'b', coordinates: [d(0, 0), d(1, 0)], active: false },
    { id: 'S3', road: 'R1', from_node: 'b', to_node: 'd', coordinates: [d(1, 0), d(1, -2)] },
    { id: 'S4', road: 'R1', from_node: 'x', to_node: 'y', coordinates: [d(5, 5), d(5.2, 5.4)] },
    { id: 'T1', road: 'R2', from_node: 'p', to_node: 'q', coordinates: [d(0, 3), d(-1, 3.2)] },
    { id: 'T2', road: 'R2', from_node: 'q', to_node: 'p', coordinates: [d(-1, 3.2), d(0, 3)] },
    { id: 'T3', road: 'R2', from_node: 'q', to_node: 'q', coordinates: [d(-1, 3.2), d(-1.5, 3.5), d(-1, 3.2)] },
    { id: 'U1', road: 'R3', from_node: 'm', to_node: 'n', coordinates: [d(2, 2)] },
    { id: 'U2', road: 'R3', from_node: 'n', to_node: 'k', coordinates: [] },
    { id: 'V1', road: 'R4', from_node: 'v', to_node: 'w', coordinates: [] },
    { id: 'W1', road: 'R5', from_node: 'g', to_node: 'h', coordinates: [d(3, 3), d(3, 3), d(3.05, 3)] },
    { id: 'W2', road: 'R5', from_node: 'h', to_node: 'i', coordinates: [d(3.05, 3), d(3.05, 3.1)], active: true },
  ];
  const staSets: Record<string, StaSeg[]> = { all, hr01, shuffled, split, e03Off, synthetic };
  for (const [name, set] of Object.entries(staSets)) ctx.fixture(`sta:${name}`, set.map(staOut));

  // test cases (sta.test.ts)
  ctx.case('chainRoad', 'test chainRoad hr01', { set: 'hr01' }, () => S.chainRoad(hr01));
  ctx.case('chainRoad', 'test chainRoad shuffled with flipped E03', { set: 'shuffled' }, () => S.chainRoad(shuffled));
  ctx.case('staPoints', 'test staPoints hr01', { set: 'hr01', step: 50 }, () => S.staPoints(hr01));
  ctx.case('staPoints', 'test staPoints split E05', { set: 'split', step: 50 }, () => S.staPoints(split));
  ctx.case('staPoints', 'test staPoints E03 inactive', { set: 'e03Off', step: 50 }, () => S.staPoints(e03Off));
  ctx.case('chainOffsetAt', 'test chainOffsetAt E02 100', { set: 'hr01', segmentId: 'E02', offsetM: 100 }, () =>
    S.chainOffsetAt(hr01, 'E02', 100),
  );
  ctx.case('chainOffsetAt', 'test chainOffsetAt missing', { set: 'hr01', segmentId: 'TIDAK_ADA', offsetM: 10 }, () =>
    S.chainOffsetAt(hr01, 'TIDAK_ADA', 10),
  );
  // generated
  for (const name of ['all', 'split', 'e03Off', 'synthetic']) {
    const set = staSets[name] as StaSeg[];
    ctx.case('chainRoad', `gen chainRoad ${name}`, { set: name }, () => S.chainRoad(set));
    ctx.case('staPoints', `gen staPoints ${name}`, { set: name, step: 50 }, () => S.staPoints(set));
  }
  for (const step of [30, 100, 0, Number.NaN, Infinity]) {
    ctx.case('staPoints', `gen staPoints hr01 step ${step}`, { set: 'hr01', step }, () => S.staPoints(hr01, step));
  }
  ctx.case('staPoints', 'gen staPoints synthetic step 7', { set: 'synthetic', step: 7 }, () => S.staPoints(synthetic, 7));
  for (const name of ['all', 'synthetic', 'shuffled']) {
    const set = staSets[name] as StaSeg[];
    for (const s of set) {
      const len = S.chainRoad([s])[0]?.items[0]?.lengthM ?? 0;
      for (const [k, offsetM] of [0, 10.5, len / 2].entries()) {
        ctx.case('chainOffsetAt', `gen chainOffsetAt ${name} ${s.id} #${k}`,{ set: name, segmentId: s.id, offsetM }, () =>
          S.chainOffsetAt(set, s.id, offsetM),
        );
      }
    }
  }

  // ---------- locator sites
  const site: Site = { segments: roads, nodes, geofences: gfs };
  const e05f = roads.find((s) => s.properties.id === 'E05') as F;
  const c = e05f.geometry.coordinates as LonLat[];
  const m2 = Math.floor(c.length / 2);
  const a: F = { ...e05f, properties: { ...e05f.properties, to_node: 'N-001' }, geometry: { ...e05f.geometry, coordinates: c.slice(0, m2 + 1) } };
  const b: F = { ...e05f, properties: { ...e05f.properties, id: 'E-001', from_node: 'N-001' }, geometry: { ...e05f.geometry, coordinates: c.slice(m2) } };
  const siteSplit: Site = { ...site, segments: [...roads.filter((s) => s !== e05f), a, b] };
  // mini: HR-01 in two pieces (one with no width), a side road with one missing end node, a road whose
  // nodes are all missing, an inactive loading area, an active facility, a speed zone (not a named type).
  const mini: Site = {
    segments: [
      seg('M2', 'HR-01', 'n1', 'n2', [d(1, 0), d(2, 0.3), d(3, 0)], 30),
      seg('M1', 'HR-01', 'n0', 'n1', [d(0, 0), d(1, 0)]),
      seg('M3', 'HR-09', 'n1', 'nZ', [d(1, 0), d(1, -3)], 10),
      seg('M4', 'HR-10', 'q1', 'q2', [d(-2, 2), d(-2, 4)], 40),
    ],
    nodes: [node('n0', 'Ujung Barat', d(0, 0)), node('n1', 'Simpang Mini', d(1, 0)), node('n2', 'Ujung Timur', d(3, 0)), node('n1', 'Simpang Dobel', d(1, 0.01))],
    geofences: [
      box('G-OFF', 'loading', 'Area Mati', d(2, 0.3), 0.0003, false),
      box('G-SZ', 'speed_zone', 'Zona Lambat', d(0.5, 0), 0.0003),
      box('G-FAC', 'facility', 'Bengkel Mini', d(3, 0), 0.0002, true),
    ],
  };
  const miniNoNodes: Site = { ...mini, nodes: [] };
  const sites: Record<string, Site> = { site, siteSplit, mini, miniNoNodes };
  const locs: Record<string, ReturnType<typeof L.createLocator>> = {};
  for (const [name, s] of Object.entries(sites)) {
    ctx.fixture(`site:${name}`, siteOut(s));
    locs[name] = L.createLocator(s);
  }

  // createLocator errors and lengths
  const noMain: Site = { ...mini, segments: mini.segments.filter((s) => s.properties.road !== 'HR-01') };
  const shortMain: Site = { ...mini, segments: [seg('Z1', 'HR-01', 'z0', 'z1', [d(0, 0)])] };
  const emptyFirst: Site = { ...mini, segments: [seg('Z1', 'HR-01', 'z0', 'z1', []), seg('Z2', 'HR-01', 'z1', 'z2', [d(0, 0), d(1, 0)])] };
  for (const [name, s] of Object.entries({ noMain, shortMain, emptyFirst })) {
    ctx.case('newLocator', `gen newLocator ${name}`, { site: siteOut(s) }, () => L.createLocator(s).mainRoadLengthM);
  }
  for (const name of Object.keys(sites)) {
    ctx.case('newLocator', `gen newLocator fixture ${name}`, { fixture: name }, () => locs[name].mainRoadLengthM);
  }

  const describe = (name: string, caseName: string, lon: number, lat: number) =>
    ctx.case('describe', caseName, { fixture: name, lon, lat }, () => locs[name].describe(lon, lat));
  const pointAtKm = (name: string, caseName: string, km: number) =>
    ctx.case('pointAtKm', caseName, { fixture: name, km }, () => locs[name].pointAtKm(km));
  const nearestSegment = (name: string, caseName: string, lon: number, lat: number) =>
    ctx.case('nearestSegment', caseName, { fixture: name, lon, lat }, () => {
      const r = locs[name].nearestSegment(lon, lat);
      return { id: r.segment.properties.id, distanceM: r.distanceM };
    });

  // test cases (location.test.ts)
  for (const m of markers) {
    const [lon, lat] = m.geometry.coordinates as LonLat;
    describe('site', `test describe km marker ${m.properties.road} ${m.properties.km}`, lon, lat);
  }
  const p5 = locs.site.pointAtKm(5) as LonLat;
  pointAtKm('site', 'test pointAtKm 5', 5);
  describe('site', 'test describe KM 5', p5[0], p5[1]);
  const lp02 = nodes.find((n) => n.properties.id === 'LP02')?.geometry.coordinates as LonLat;
  describe('site', 'test describe LP02 loading area', lp02[0], lp02[1]);
  const e08 = roads.find((s) => s.properties.id === 'E08')?.geometry.coordinates as LonLat[];
  const e08mid = e08[Math.floor(e08.length / 2)] as LonLat;
  describe('site', 'test describe E08 middle', e08mid[0], e08mid[1]);
  describe('site', 'test describe far from road', 116.8205, -0.6395);
  pointAtKm('siteSplit', 'test pointAtKm split 3', 3);
  pointAtKm('site', 'test pointAtKm 3', 3);

  // generated: site
  const r31 = ctx.rng(31);
  for (let i = 0; i < 400; i++) {
    const lon = 116.82 + r31() * (116.877496 - 116.82);
    const lat = -0.64 + r31() * (-0.597268 + 0.64);
    describe('site', `gen describe site rng #${i}`, lon, lat);
    if (i % 4 === 0) nearestSegment('site', `gen nearestSegment site rng #${i}`, lon, lat);
  }
  for (const n of nodes) {
    const [lon, lat] = n.geometry.coordinates as LonLat;
    describe('site', `gen describe node ${n.properties.id}`, lon, lat);
    describe('siteSplit', `gen describe split node ${n.properties.id}`, lon, lat);
  }
  for (const g of gfs) {
    const ring = (g.geometry.type === 'Polygon' ? (g.geometry.coordinates as LonLat[][])[0] : (g.geometry.coordinates as LonLat[][][])[0]?.[0]) as LonLat[];
    const vs = ring.slice(0, -1);
    const lon = vs.reduce((s, v) => s + v[0], 0) / vs.length;
    const lat = vs.reduce((s, v) => s + v[1], 0) / vs.length;
    describe('site', `gen describe centroid ${g.properties.id}`, lon, lat);
  }
  // turf point() throws on NaN (the Go port returns the unknown-location label instead); Infinity passes.
  describe('site', 'gen describe NaN', Number.NaN, -0.62);
  describe('site', 'gen describe Infinity', Infinity, -0.62);
  describe('mini', 'gen describe mini -Infinity lat', 116.85, -Infinity);
  const mainLen = locs.site.mainRoadLengthM / 1000;
  const kms = [-1, Number.NaN];
  for (let k = 0; k <= mainLen; k += 0.25) kms.push(k);
  kms.push(mainLen, mainLen + 1);
  for (const km of kms) pointAtKm('site', `gen pointAtKm site ${km}`, km);
  for (const km of [-1, 0, 0.1, 0.25, 1, 2.5, 100]) pointAtKm('siteSplit', `gen pointAtKm split ${km}`, km);

  // generated: mini sites (every describe branch)
  const r32 = ctx.rng(32);
  const miniPts: [string, LonLat][] = [
    ['inactive loading area on HR-01', d(2, 0.3)],
    ['speed zone on HR-01', d(0.5, 0)],
    ['facility', d(3, 0)],
    ['HR-01 near n0', d(0.1, 0.0001)],
    ['HR-01 far from nodes', d(2, 0.2)],
    ['side road at n1', d(1, -0.3)],
    ['side road far', d(1, -2.5)],
    ['side road end without node', d(1, -3)],
    ['road without nodes', d(-2, 3)],
    ['off road near node', d(0, 1)],
    ['off road far', d(-6, -6)],
    ['beyond HR-01 start', d(-0.2, 0)],
    ['beyond HR-01 end', d(3.2, 0)],
    ['vertex n1', d(1, 0)],
  ];
  for (let i = 0; i < 40; i++) miniPts.push([`rng #${i}`, d(r32() * 8 - 3, r32() * 8 - 4)]);
  for (const name of ['mini', 'miniNoNodes']) {
    for (const [label, p] of miniPts) describe(name, `gen describe ${name} ${label}`, p[0], p[1]);
    for (const [label, p] of miniPts.slice(0, 14)) nearestSegment(name, `gen nearestSegment ${name} ${label}`, p[0], p[1]);
  }
  for (const km of [-1, 0, 0.05, 0.1, 0.2, 0.3, 0.33, 1]) pointAtKm('mini', `gen pointAtKm mini ${km}`, km);

  // ---------- turf direct
  const r33 = ctx.rng(33);
  const sitePt = (): LonLat => [116.82 + r33() * 0.06, -0.64 + r33() * 0.045];
  const units = ['meters', 'kilometers'] as const;
  const dist = (name: string, a: LonLat, b2: LonLat, u: string) =>
    ctx.case('turfDistance', name, { a, b: b2, units: u }, () => turf.distance(pt(a), pt(b2), { units: u }));
  for (let i = 0; i < 100; i++) dist(`gen turfDistance site #${i}`, sitePt(), sitePt(), units[i % 2] as string);
  dist('gen turfDistance same point', [116.85, -0.62], [116.85, -0.62], 'meters');
  dist('gen turfDistance wrap 370', [370, 10], [10, 10.5], 'meters');
  dist('gen turfDistance negative wrap', [-370, -10], [-10, -10.5], 'kilometers');
  dist('gen turfDistance antipodal', [0, 0], [180, 0], 'kilometers');
  dist('gen turfDistance poles', [0, 90], [0, -90], 'meters');
  dist('gen turfDistance far', [116.85, -0.62], [-70.5, 45.25], 'kilometers');

  const len = (name: string, coords: LonLat[], u: string) =>
    ctx.case('turfLength', name, { line: coords, units: u }, () => turf.length(line(coords), { units: u }));
  for (let i = 0; i < 20; i++) {
    const n = 2 + (i % 6);
    len(`gen turfLength site #${i}`, Array.from({ length: n }, sitePt), units[i % 2] as string);
  }
  len('gen turfLength one point', [[116.85, -0.62]], 'meters');
  len('gen turfLength empty', [], 'meters');
  len('gen turfLength duplicate vertex', [[116.85, -0.62], [116.85, -0.62], [116.86, -0.62]], 'kilometers');
  for (const s of hr01) len(`gen turfLength ${s.id}`, s.coordinates, 'meters');

  const npol = (name: string, coords: LonLat[], p: LonLat, u: string) =>
    ctx.case('nearestPointOnLine', name, { line: coords, p, units: u }, () => {
      const r = turf.nearestPointOnLine(line(coords), pt(p), { units: u });
      return { pt: r.geometry.coordinates, location: r.properties.location, dist: r.properties.dist };
    });
  for (let i = 0; i < 100; i++) {
    const n = 2 + (i % 5);
    npol(`gen nearestPointOnLine site #${i}`, Array.from({ length: n }, sitePt), sitePt(), units[i % 2] as string);
  }
  const e01 = byId('E01').coordinates;
  npol('gen nearestPointOnLine on first vertex', e01, e01[0] as LonLat, 'meters');
  npol('gen nearestPointOnLine on middle vertex', e01, e01[50] as LonLat, 'meters');
  npol('gen nearestPointOnLine on last vertex', e01, e01[e01.length - 1] as LonLat, 'kilometers');
  for (let i = 0; i < 20; i++) npol(`gen nearestPointOnLine near E01 #${i}`, e01, e01[(i * 5) % e01.length] as LonLat, 'meters');
  const r34 = ctx.rng(34);
  for (let i = 0; i < 20; i++) {
    const v = e01[(i * 5) % e01.length] as LonLat;
    npol(`gen nearestPointOnLine off E01 #${i}`, e01, [v[0] + (r34() - 0.5) * 0.002, v[1] + (r34() - 0.5) * 0.002], 'meters');
  }
  npol('gen nearestPointOnLine degenerate segment', [[116.85, -0.62], [116.85, -0.62]], [116.851, -0.62], 'meters');
  npol('gen nearestPointOnLine antipodal segment', [[0, 0], [180, 0]], [10, 10], 'kilometers');
  npol('gen nearestPointOnLine pole of segment', [[0, 0], [10, 0]], [0, 90], 'kilometers');
  npol('gen nearestPointOnLine before start', [[0, 0], [10, 0]], [-5, 1], 'kilometers');
  npol('gen nearestPointOnLine past end', [[0, 0], [10, 0]], [15, -1], 'kilometers');
  npol('gen nearestPointOnLine one point', [[0, 0]], [1, 1], 'meters');
  npol('gen nearestPointOnLine wrap lon', [[350, 0], [370, 0]], [0, 1], 'kilometers');
}
