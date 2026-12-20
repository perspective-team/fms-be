// graph.ts (RoadGraph, routeManeuvers) and road-edit.ts.
// Old test files: graph.test.ts, road-edit.test.ts ("test" cases); everything else is generated
// ("gen" cases) over two real road networks: data/site (fixtures edges/nodes) and the WBN nickel
// profile (fixtures wbnEdges/wbnNodes, read from <ref> with git show).
// Simulator-only code (route, edgeAt, nextCorner, cornerKmh, lane offset, along.ts) is not ported.
import { execFileSync } from 'node:child_process';
import type { Ctx } from '../export.ts';

type XY = { x: number; y: number };
type LonLat = [number, number];
type Ref = { edge: string; dir: 'forward' | 'reverse' };
type EdgeIn = Record<string, unknown> & { id: string; from_node: string; to_node: string; coordinates: LonLat[] };
type NodeIn = { id: string; kind: string; name: string; coordinates: LonLat };
type Feature = { properties: Record<string, unknown>; geometry: { coordinates: unknown } };
type Route = { id: string; from_node: string; to_node: string; edges: Ref[] };
// Graph input of every case: an optional real network, one edge patched in place, edges dropped,
// then extra edges and nodes appended (Go rebuilds it the same way).
type Spec = {
  base?: 'site' | 'wbn';
  patch?: { id: string; active?: boolean; two_way?: boolean };
  // splitGraph of road-edit.test.ts: this edge is cut at half its length into <id> (start, to N-001)
  // and E-001 (end); both go to the end of the edge list and N-001 to the end of the nodes.
  split?: string;
  drop?: string[];
  edges?: EdgeIn[];
  nodes?: NodeIn[];
};

const EDGE_KEYS = [
  'id',
  'road',
  'road_name',
  'from_node',
  'to_node',
  'kind',
  'length_m',
  'speed_limit_kmh',
  'grade_pct',
  'two_way',
  'active',
];

// Like graph.test.ts (properties spread + coordinates), keeping only EdgeInput keys: the other
// GeoJSON properties (width_m, elev) are never read by the graph.
function edgesOf(fc: { features: Feature[] }): EdgeIn[] {
  return fc.features.map((f) => {
    const e: Record<string, unknown> = {};
    for (const k of EDGE_KEYS) if (k in f.properties) e[k] = f.properties[k];
    e.coordinates = f.geometry.coordinates;
    return e as EdgeIn;
  });
}

function nodesOf(fc: { features: Feature[] }): NodeIn[] {
  return fc.features.map((f) => ({
    id: f.properties.id as string,
    kind: f.properties.kind as string,
    name: f.properties.name as string,
    coordinates: f.geometry.coordinates as LonLat,
  }));
}

function profileFile(name: string): unknown {
  const repo = process.env.OLD_REPO as string;
  const ref = process.env.OLD_REF ?? 'dev';
  return JSON.parse(
    execFileSync('git', ['-C', repo, 'show', `${ref}:data/profiles/wbn/site/${name}`], {
      encoding: 'utf8',
      maxBuffer: 64 << 20,
    }),
  );
}

// shortestEdges output, one string per route to keep the file small: "E10:reverse E05:reverse"
const refsStr = (refs: Ref[] | null) => (refs === null ? null : refs.map((r) => `${r.edge}:${r.dir}`).join(' '));

export async function build(ctx: Ctx): Promise<void>  {
  const geo = await ctx.domain('geo.ts');
  const graph = await ctx.domain('graph.ts');
  const edit = await ctx.domain('road-edit.ts');
  // biome-ignore lint: dynamic module shapes
  const G = geo as any;
  // biome-ignore lint: dynamic module shapes
  const R = graph as any;
  // biome-ignore lint: dynamic module shapes
  const E = edit as any;

  const proj = new G.LocalProjection(G.SITE_ORIGIN);
  const ll = (x: number, y: number) => proj.toLonLat(x, y) as LonLat;

  const nets = {
    site: {
      edges: edgesOf(ctx.siteFile('road-network.geojson') as { features: Feature[] }),
      nodes: nodesOf(ctx.siteFile('road-nodes.geojson') as { features: Feature[] }),
      routes: (ctx.siteFile('routes.json') as { routes: Route[] }).routes,
    },
    wbn: {
      edges: edgesOf(profileFile('road-network.geojson') as { features: Feature[] }),
      nodes: nodesOf(profileFile('road-nodes.geojson') as { features: Feature[] }),
      routes: (profileFile('routes.json') as { routes: Route[] }).routes,
    },
  };
  ctx.fixture('edges', nets.site.edges);
  ctx.fixture('nodes', nets.site.nodes);
  ctx.fixture('wbnEdges', nets.wbn.edges);
  ctx.fixture('wbnNodes', nets.wbn.nodes);

  const cache = new Map<string, unknown>();
  // biome-ignore lint: dynamic module shapes
  const mk = (spec: Spec): any => {
    const key = JSON.stringify(spec);
    if (!cache.has(key)) {
      let es: EdgeIn[] = spec.base ? nets[spec.base].edges : [];
      const p = spec.patch;
      if (p) {
        const { id: _id, ...fields } = p;
        es = es.map((e) => (e.id === p.id ? { ...e, ...fields } : e));
      }
      let ns = [...(spec.base ? nets[spec.base].nodes : [])];
      if (spec.split) {
        const e = es.find((x) => x.id === spec.split) as EdgeIn;
        const len = new R.RoadGraph([e], []).edges.get(e.id).lengthM;
        const [a, b] = E.splitLineAt(e.coordinates, len / 2);
        es = [
          ...es.filter((x) => x.id !== e.id),
          { ...e, to_node: 'N-001', coordinates: a },
          { ...e, id: 'E-001', from_node: 'N-001', coordinates: b },
        ];
        ns = [...ns, { id: 'N-001', kind: 'junction', name: 'Simpang', coordinates: a[a.length - 1] }];
      }
      if (spec.drop) es = es.filter((e) => !spec.drop?.includes(e.id));
      es = [...es, ...(spec.edges ?? [])];
      ns = [...ns, ...(spec.nodes ?? [])];
      cache.set(key, new R.RoadGraph(es, ns));
    }
    return cache.get(key);
  };
  const site: Spec = { base: 'site' };
  const g = mk(site);

  // biome-ignore lint: dynamic module shapes
  const pathOut = (p: any, withCum = false) => {
    if (p === null) return null;
    // run-length segs: one entry per edge instead of one per polyline segment
    const segs: Record<string, unknown>[] = [];
    for (const s of p.segs) {
      const last = segs[segs.length - 1];
      if (last && last.edgeId === s.edgeId && last.gradePct === s.gradePct) last.n = (last.n as number) + 1;
      else segs.push({ ...s, n: 1 });
    }
    return {
      id: p.id,
      lengthM: p.lengthM,
      // full cum only where asked (file size); always its length and last value through lengthM
      cum: withCum ? p.cum : null,
      nPts: p.pts.length,
      first: p.pts[0] ?? null,
      last: p.pts[p.pts.length - 1] ?? null,
      segs,
      fromNode: p.fromNode,
      toNode: p.toNode,
      edges: p.edges,
    };
  };

  // case names are unique per file, so they carry the fn
  const cs = (fn: string, name: string, input: unknown, thunk: () => unknown) =>
    ctx.case(fn, `${fn} ${name}`, input, thunk);
  const shortest = (name: string, spec: Spec, from: string, to: string) =>
    cs('shortestEdges', name, { graph: spec, from, tos: [to] }, () => {
      const r = mk(spec).shortestEdges(from, to);
      return [refsStr(r)];
    });
  const buildPath = (name: string, spec: Spec, id: string, refs: Ref[], from: string, to: string, withCum = false) =>
    cs('buildPath', name, { graph: spec, id, refs, fromNode: from, toNode: to }, () =>
      pathOut(mk(spec).buildPath(id, refs, from, to), withCum),
    );
  const routeVia = (name: string, spec: Spec, stops: string[]) =>
    cs('routeVia', name, { graph: spec, stops }, () => pathOut(mk(spec).routeVia(stops)));
  const nodeSeq = (name: string, spec: Spec, refs: Ref[], from: string) =>
    cs('nodeSequence', name, { graph: spec, refs, from }, () => mk(spec).nodeSequence(refs, from));
  const maneuvers = (name: string, spec: Spec, refs: Ref[], from: string) =>
    cs('routeManeuvers', name, { graph: spec, refs, fromNode: from }, () =>
      R.routeManeuvers(mk(spec), refs, from),
    );
  const nearest = (name: string, spec: Spec, p: XY) =>
    cs('nearestNode', name, { graph: spec, p }, () => mk(spec).nearestNode(p));
  const snap = (name: string, spec: Spec, lonlat: LonLat, maxM: number) =>
    cs('snapEndpoint', name, { graph: spec, lonlat, maxM }, () => E.snapEndpoint(mk(spec), lonlat, maxM));
  // `edge`: the coordinates are those of that edge in fixture `edges` (file size)
  const split = (name: string, coords: LonLat[], atM: number, edge?: string) =>
    cs('splitLineAt', name, edge ? { edge, atM } : { coords, atM }, () => {
      // vertices copied from coords are checked against the input in Go; only the cut points are listed
      const [a, b] = E.splitLineAt(coords, atM) as [LonLat[], LonLat[]];
      return { aLen: a.length, bLen: b.length, aLast: a[a.length - 1], bFirst: b[0], bLast: b[b.length - 1] };
    });
  const splitRefs = (name: string, refs: Ref[], oldId: string, newId: string) =>
    cs('splitEdgeRefs', name, { refs, oldId, newId }, () => E.splitEdgeRefs(refs, oldId, newId));
  const repair = (name: string, spec: Spec, refs: Ref[], from: string, to: string) =>
    cs('repairEdgeRefs', name, { graph: spec, refs, fromNode: from, toNode: to }, () =>
      E.repairEdgeRefs(mk(spec), refs, from, to),
    );
  const cutOff = (name: string, spec: Spec, edgeId: string, patch: object, nodeIds: string[]) =>
    cs('cutOffBy', name, { graph: spec, edgeId, patch, nodeIds }, () =>
      E.cutOffBy(mk(spec), edgeId, patch, nodeIds),
    );

  const f = (edge: string): Ref => ({ edge, dir: 'forward' });
  const r = (edge: string): Ref => ({ edge, dir: 'reverse' });
  const nodeLL = (id: string) => nets.site.nodes.find((n) => n.id === id)?.coordinates as LonLat;
  const siteEdge = (id: string) => nets.site.edges.find((e) => e.id === id) as EdgeIn;

  // ---------- graph.test.ts
  for (const rt of nets.site.routes)
    buildPath(`test ${rt.id}`, site, rt.id, rt.edges, rt.from_node, rt.to_node, true);
  for (const rt of nets.site.routes) shortest(`test route ${rt.id}`, site, rt.from_node, rt.to_node);
  shortest('test direct ROM WS', site, 'ROM', 'WS');
  routeVia('test via ROM J2 WS', site, ['ROM', 'J2', 'WS']);
  nodeSeq('test via nodeSequence', site, g.routeVia(['ROM', 'J2', 'WS']).edges, 'ROM');
  const e18Off: Spec = { base: 'site', patch: { id: 'E18', active: false } };
  shortest('test E18 inactive J1 WS', e18Off, 'J1', 'WS');
  buildPath('test E18 inactive still builds', e18Off, 'x', [f('E18')], 'J1', 'WS');
  routeVia('test via one stop', site, ['ROM']);
  routeVia('test via unknown node', site, ['ROM', 'TIDAK_ADA']);

  // routeManeuvers synthetic graphs
  const nodeT = (id: string, x: number, y: number): NodeIn => ({ id, kind: 'junction', name: id, coordinates: ll(x, y) });
  type P = [string, number, number];
  const edgeT = (id: string, road: string, a: P, b: P, active = true): EdgeIn => ({
    id,
    road,
    road_name: road,
    from_node: a[0],
    to_node: b[0],
    kind: 'haul',
    length_m: Math.hypot(b[1] - a[1], b[2] - a[2]),
    speed_limit_kmh: 30,
    grade_pct: 0,
    active,
    coordinates: [ll(a[1], a[2]), ll(b[1], b[2])],
  });
  const A: P = ['A', 0, 0];
  const J: P = ['J', 0, 200];
  const B: P = ['B', 0, 400];
  const L: P = ['L', -200, 200];
  const Rr: P = ['R', 200, 200];
  const S: P = ['S', 0, 190];
  const FL: P = ['FL', -100, 373];
  const FR: P = ['FR', 100, 373];
  const nodesT = [A, J, B, L, Rr, S].map(([id, x, y]) => nodeT(id, x, y));
  const nodesY = [...nodesT, nodeT('FL', -100, 373), nodeT('FR', 100, 373)];
  const plus = (active = true): Spec => ({
    edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JB', 'HR-01', J, B), edgeT('JL', 'HR-02', J, L, active), edgeT('JR', 'HR-03', J, Rr, active)],
    nodes: nodesT,
  });
  maneuvers('test left', plus(), [f('AJ'), f('JL')], 'A');
  maneuvers('test right', plus(), [f('AJ'), f('JR')], 'A');
  maneuvers('test straight same road', plus(), [f('AJ'), f('JB')], 'A');
  maneuvers(
    'test straight other road',
    { edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JB', 'HR-09', J, B), edgeT('JL', 'HR-02', J, L)], nodes: nodesT },
    [f('AJ'), f('JB')],
    'A',
  );
  const y2: Spec = { edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JB', 'HR-01', J, B), edgeT('JFL', 'HR-02', J, FL)], nodes: nodesY };
  maneuvers('test fork y2 left', y2, [f('AJ'), f('JFL')], 'A');
  maneuvers('test fork y2 right', y2, [f('AJ'), f('JB')], 'A');
  const y3: Spec = {
    edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JB', 'HR-01', J, B), edgeT('JFL', 'HR-02', J, FL), edgeT('JFR', 'HR-03', J, FR)],
    nodes: nodesY,
  };
  maneuvers('test fork y3 middle', y3, [f('AJ'), f('JB')], 'A');
  maneuvers('test fork y3 right', y3, [f('AJ'), f('JFR')], 'A');
  maneuvers('test degree 2 inactive', plus(false), [f('AJ'), f('JB')], 'A');
  maneuvers('test bend', { edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JL', 'HR-01', J, L)], nodes: nodesT }, [f('AJ'), f('JL')], 'A');
  maneuvers(
    'test junction near start',
    { edges: [edgeT('SJ', 'HR-01', S, J), edgeT('JB', 'HR-01', J, B), edgeT('JL', 'HR-02', J, L), edgeT('JR', 'HR-03', J, Rr)], nodes: nodesT },
    [f('SJ'), f('JL')],
    'S',
  );
  maneuvers('test unknown edge', plus(), [f('AJ'), f('XX')], 'A');
  maneuvers('test empty', plus(), [], 'A');
  // extra branches: reverse refs, u-turn on another edge, one-way exit not a fork option
  maneuvers('gen reverse left', plus(), [r('JB'), f('JL')], 'B');
  maneuvers(
    'gen uturn',
    { edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JA2', 'HR-05', J, ['A2', 2, 0]), edgeT('JL', 'HR-02', J, L)], nodes: [...nodesT, nodeT('A2', 2, 0)] },
    [f('AJ'), f('JA2')],
    'A',
  );
  maneuvers(
    'gen one-way exit ignored',
    {
      edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JB', 'HR-01', J, B), { ...edgeT('FLJ', 'HR-02', FL, J), two_way: false }, edgeT('JR', 'HR-03', J, Rr)],
      nodes: nodesY,
    },
    [f('AJ'), f('JB')],
    'A',
  );
  maneuvers('gen single edge', plus(), [f('AJ')], 'A');

  // ---------- road-edit.test.ts
  snap('test node wins', site, nodeLL('J3'), 25);
  const midOf = (id: string, sideM: number): LonLat => {
    const e = g.edges.get(id);
    let acc = 0;
    for (let i = 1; i < e.pts.length; i++) {
      const a = e.pts[i - 1];
      const b = e.pts[i];
      const l = G.dist(a, b);
      if (acc + l >= e.lengthM / 2) {
        const t = (e.lengthM / 2 - acc) / l;
        const nx = -(b.y - a.y) / l;
        const ny = (b.x - a.x) / l;
        return proj.toLonLat(a.x + (b.x - a.x) * t + nx * sideM, a.y + (b.y - a.y) * t + ny * sideM);
      }
      acc += l;
    }
    throw new Error('no mid');
  };
  snap('test E05 side 10', site, midOf('E05', 10), 25);
  snap('test E05 side 200 free', site, midOf('E05', 200), 25);
  snap('test E05 inactive', { base: 'site', patch: { id: 'E05', active: false } }, midOf('E05', 10), 25);
  const line: LonLat[] = [
    [116.85, -0.62],
    [116.851, -0.62],
    [116.851, -0.621],
  ];
  const lenOf = (c: LonLat[]) => {
    let m = 0;
    for (let i = 1; i < c.length; i++) m += G.dist(proj.toXY(...(c[i - 1] as LonLat)), proj.toXY(...(c[i] as LonLat)));
    return m;
  };
  split('test half line', line, lenOf(line) / 2);
  // warpLineEnd (road-edit.test.ts): a straight 200 m line east, a point every 20 m
  const warp = (name: string, coords: LonLat[], to: LonLat, end: string, falloff?: number) =>
    cs('warpLineEnd', name, { coords, to, end, falloff: falloff ?? null }, () =>
      E.warpLineEnd(coords, to, end, proj, falloff),
    );
  const east: LonLat[] = Array.from({ length: 11 }, (_, i) => ll(i * 20, 0));
  warp('test start 30 north', east, ll(0, 30), 'start');
  warp('test end', east, ll(200, -20), 'end');
  warp('test both', east, ll(10, 10), 'both');
  warp('gen start node warp', east, ll(-15, 25), 'start', E.NODE_WARP_M);
  warp('gen end node warp', east, ll(205, 12), 'end', E.NODE_WARP_M);
  warp('gen far shift whole line', east, ll(0, 400), 'start');
  warp('gen no shift', east, ll(0, 0), 'end');
  warp('gen empty', [], ll(0, 0), 'start');
  warp('gen one point', [ll(5, 5)], ll(9, 9), 'start');
  warp('gen E05 start', siteEdge('E05').coordinates, ll(10, 10), 'start', E.NODE_WARP_M);
  warp('gen E05 end', siteEdge('E05').coordinates, ll(10, 10), 'end', E.NODE_WARP_M);
  splitRefs('test forward', [f('E04'), f('E05'), f('E06')], 'E05', 'E-001');
  splitRefs('test reverse', [r('E05')], 'E05', 'E-001');

  const gsSpec: Spec = { base: 'site', split: 'E05' };
  repair('test split forward', gsSpec, [f('E04'), f('E05'), f('E06')], 'J2', 'PU_WEST');
  repair('test split reverse', gsSpec, [r('E06'), r('E05'), r('E04')], 'PU_WEST', 'J2');
  repair('test unsplit unchanged', site, [f('E04'), f('E05'), f('E06')], 'J2', 'PU_WEST');

  const siteIds = nets.site.nodes.map((n) => n.id);
  cutOff('test E21 inactive', site, 'E21', { active: false }, siteIds);
  cutOff('test E21 one way', site, 'E21', { two_way: false }, siteIds);
  const loop: Spec = {
    base: 'site',
    edges: [{ ...siteEdge('E21'), id: 'E-001', from_node: 'WS', to_node: 'FS', coordinates: [nodeLL('WS'), nodeLL('FS')] }],
  };
  cutOff('test loop E21 inactive', loop, 'E21', { active: false }, siteIds);

  // ---------- generated
  const tie = (spec: Spec, label: string, ids: string[]) => {
    for (const from of [...ids, 'NOPE'])
      cs('shortestEdges', `gen ${label} from ${from}`, { graph: spec, from, tos: [...ids, 'NOPE'] }, () => {
        const gr = mk(spec);
        return [...ids, 'NOPE'].map((to) => refsStr(gr.shortestEdges(from, to)));
      });
  };
  // every ordered pair of both real networks (Review Focus: equal-cost ties)
  tie(site, 'site', siteIds);
  tie({ base: 'wbn' }, 'wbn', nets.wbn.nodes.map((n) => n.id));

  // 3 x 3 grid of equal edges: many equal-cost routes, first-inserted node must win
  const grid: Spec = { edges: [], nodes: [] };
  for (let y = 0; y < 3; y++)
    for (let x = 0; x < 3; x++) grid.nodes?.push(nodeT(`G${x}${y}`, x * 100, y * 100));
  const gp = (x: number, y: number): P => [`G${x}${y}`, x * 100, y * 100];
  for (let y = 0; y < 3; y++)
    for (let x = 0; x < 3; x++) {
      if (x < 2) grid.edges?.push({ ...edgeT(`H${x}${y}`, 'HR-01', gp(x, y), gp(x + 1, y)), length_m: 100 });
      if (y < 2) grid.edges?.push({ ...edgeT(`V${x}${y}`, 'HR-02', gp(x, y), gp(x, y + 1)), length_m: 100 });
    }
  tie(grid, 'grid', grid.nodes?.map((n) => n.id) ?? []);
  // same grid with edges inserted in reverse order and one one-way edge
  const gridRev: Spec = {
    edges: [...(grid.edges ?? [])].reverse().map((e) => (e.id === 'H11' ? { ...e, two_way: false } : e)),
    nodes: [...(grid.nodes ?? [])].reverse(),
  };
  tie(gridRev, 'grid reversed', grid.nodes?.map((n) => n.id) ?? []);
  // repeated ids: the later edge/node replaces the value but keeps the first position; both edges stay linked
  const dup: Spec = {
    edges: [edgeT('AJ', 'HR-01', A, J), edgeT('JB', 'HR-01', J, B), edgeT('AJ', 'HR-07', A, L), edgeT('JL', 'HR-02', J, L), edgeT('JR', 'HR-03', J, Rr)],
    nodes: [...nodesT, nodeT('J', 0, 210)],
  };
  tie(dup, 'dup ids', ['A', 'J', 'B', 'L', 'R', 'S']);
  maneuvers('gen dup ids', dup, [f('AJ'), f('JL')], 'A');
  buildPath('gen dup ids', dup, 'd', [f('AJ'), f('JB')], 'A', 'B');
  nearest('gen dup ids', dup, { x: 0, y: 205 });
  // speed limit under 5 counts as 5; a slow short road against a fast long one
  const speed: Spec = {
    edges: [
      { ...edgeT('AB1', 'HR-01', A, B), speed_limit_kmh: 1 },
      { ...edgeT('AL', 'HR-02', A, L), speed_limit_kmh: 80 },
      { ...edgeT('LB', 'HR-02', L, B), speed_limit_kmh: 80 },
    ],
    nodes: nodesT,
  };
  tie(speed, 'speed floor', ['A', 'B', 'L']);
  // bit-exact ties need identical geometry (the cost uses the geometric length, not length_m):
  // B and C sit on the same point, so A>B and A>C cost the same, and so do B>D and C>D.
  // C enters the open set before B (adjacency order), the node list has B first.
  const pA = ll(0, 0);
  const pP = ll(100, 0);
  const pQ = ll(200, 0);
  const at = (id: string, p: LonLat): NodeIn => ({ id, kind: 'junction', name: id, coordinates: p });
  const lineE = (id: string, from: string, to: string, coords: LonLat[]): EdgeIn => ({
    ...edgeT(id, 'HR-01', A, B),
    from_node: from,
    to_node: to,
    coordinates: coords,
  });
  const exact: Spec = {
    edges: [
      lineE('AC', 'A', 'C', [pA, pP]),
      lineE('AB', 'A', 'B', [pA, pP]),
      lineE('BD', 'B', 'D', [pP, pQ]),
      lineE('CD', 'C', 'D', [pP, pQ]),
      lineE('DE1', 'D', 'E', [pQ, pA]),
      lineE('DE2', 'D', 'E', [pQ, pA]),
      lineE('BF', 'B', 'F', [pP, pA]),
      lineE('CF', 'C', 'F', [pP, pA]),
    ],
    nodes: [at('A', pA), at('B', pP), at('C', pP), at('D', pQ), at('E', pA), at('F', pA)],
  };
  tie(exact, 'exact ties', ['A', 'B', 'C', 'D', 'E', 'F']);
  // a node already open that gets cheaper keeps its place (JS Set.add): X is opened first via a
  // detour, then improved through the zero-length S>M to tie with Z; X must still be expanded first.
  const pD = ll(50, 80);
  const pT = ll(200, 0);
  const readd: Spec = {
    edges: [
      lineE('SX', 'S', 'X', [pA, pD, pP]),
      lineE('SZ', 'S', 'Z', [pA, pP]),
      lineE('SM', 'S', 'M', [pA, pA]),
      lineE('MX', 'M', 'X', [pA, pP]),
      lineE('XT', 'X', 'T', [pP, pT]),
      lineE('ZT', 'Z', 'T', [pP, pT]),
    ],
    nodes: [at('S', pA), at('M', pA), at('X', pP), at('Z', pP), at('T', pT)],
  };
  tie(readd, 're-add keeps place', ['S', 'M', 'X', 'Z', 'T']);
  // forks with two exits at exactly the same turn: stable sort keeps input order, so the first
  // of the leftmost and the last of the rightmost win
  const yDup: Spec = {
    edges: [
      edgeT('AJ', 'HR-01', A, J),
      edgeT('JB', 'HR-01', J, B),
      edgeT('JFL', 'HR-02', J, FL),
      edgeT('JFL2', 'HR-04', J, FL),
      edgeT('JB2', 'HR-05', J, B),
    ],
    nodes: nodesY,
  };
  for (const out of ['JB', 'JFL', 'JFL2', 'JB2']) maneuvers(`gen fork equal turns ${out}`, yDup, [f('AJ'), f(out)], 'A');

  for (const [base, net] of Object.entries(nets) as ['site' | 'wbn', (typeof nets)['site']][]) {
    const spec: Spec = { base };
    for (const rt of net.routes) {
      // site paths are already "test" cases with full cum
      if (base === 'wbn') buildPath(`gen ${base} ${rt.id}`, spec, rt.id, rt.edges, rt.from_node, rt.to_node);
      maneuvers(`gen ${base} ${rt.id}`, spec, rt.edges, rt.from_node);
      nodeSeq(`gen ${base} ${rt.id}`, spec, rt.edges, rt.from_node);
      if (rt.edges.length === 0) continue;
      const mid = (rt.edges[Math.floor(rt.edges.length / 2)] as Ref).edge;
      repair(`gen ${base} ${rt.id} split ${mid}`, { base, split: mid }, rt.edges, rt.from_node, rt.to_node);
      splitRefs(`gen ${base} ${rt.id} ${mid}`, rt.edges, mid, 'E-001');
      const gap = rt.edges.filter((_, i) => i !== Math.floor(rt.edges.length / 2));
      repair(`gen ${base} ${rt.id} gap`, spec, gap, rt.from_node, rt.to_node);
    }
  }
  buildPath('gen unknown edge throws', site, 'x', [f('E01'), f('NOPE')], 'ROM', 'J1');
  buildPath('gen empty refs at node', site, 'x', [], 'ROM', 'ROM');
  buildPath('gen empty refs unknown node', site, 'x', [], 'NOPE', 'NOPE');
  nodeSeq('gen unknown edges skipped', site, [f('NOPE'), f('E01'), r('E01')], 'ROM');
  repair('gen unknown edge', site, [f('NOPE')], 'ROM', 'J1');
  repair('gen to unknown', site, [f('E01')], 'ROM', 'NOPE');
  repair('gen empty same node', site, [], 'ROM', 'ROM');
  repair('gen bridge blocked', { base: 'site', patch: { id: 'E21', active: false } }, [f('E01')], 'FS', 'J1');
  splitRefs('gen no match', [f('E01')], 'E05', 'E-001');

  const r21 = ctx.rng(21);
  for (const [base, ids] of [
    ['site', siteIds],
    ['wbn', nets.wbn.nodes.map((n) => n.id)],
  ] as ['site' | 'wbn', string[]][]) {
    for (let i = 0; i < 30; i++) {
      const n = 2 + Math.floor(r21() * 4);
      const stops = Array.from({ length: n }, () => ids[Math.floor(r21() * ids.length)] as string);
      if (i === 7) stops[1] = 'NOPE';
      if (i === 11) stops[0] = '';
      routeVia(`gen ${base} via ${i}`, { base }, stops);
    }
  }
  routeVia('gen via empty', site, []);

  // nearest node and snapping: near nodes, near edges, anywhere on site
  const r22 = ctx.rng(22);
  const siteNodePts = nets.site.nodes.map((n) => proj.toXY(n.coordinates[0], n.coordinates[1]) as XY);
  const xs = siteNodePts.map((p) => p.x);
  const ys = siteNodePts.map((p) => p.y);
  const [minX, maxX, minY, maxY] = [Math.min(...xs) - 200, Math.max(...xs) + 200, Math.min(...ys) - 200, Math.max(...ys) + 200];
  for (let i = 0; i < 300; i++) {
    let p: XY;
    const ang = r22() * 2 * Math.PI;
    const off = r22() * 40;
    if (i % 3 === 0) {
      const c = siteNodePts[Math.floor(r22() * siteNodePts.length)] as XY;
      p = { x: c.x + Math.cos(ang) * off, y: c.y + Math.sin(ang) * off };
    } else if (i % 3 === 1) {
      const e = [...g.edges.values()][Math.floor(r22() * g.edges.size)];
      const c = e.pts[Math.floor(r22() * e.pts.length)] as XY;
      p = { x: c.x + Math.cos(ang) * off, y: c.y + Math.sin(ang) * off };
    } else p = { x: minX + r22() * (maxX - minX), y: minY + r22() * (maxY - minY) };
    nearest(`gen ${i}`, site, p);
    snap(`gen ${i}`, site, proj.toLonLat(p.x, p.y), 25);
  }
  for (const maxM of [0, 5, 100]) snap(`gen E05 side 10 max ${maxM}`, site, midOf('E05', 10), maxM);
  nearest('gen empty graph', {}, { x: 0, y: 0 });
  snap('gen empty graph', {}, [116.85, -0.62], 25);
  snap('gen exact node', site, nodeLL('ROM'), 0);

  for (const e of nets.site.edges) {
    const len = g.edges.get(e.id).lengthM;
    for (const [label, atM] of [
      ['0', 0],
      ['1', 1],
      ['half', len / 2],
      ['len', len],
      ['len+5', len + 5],
      ['-3', -3],
    ] as [string, number][])
      split(`gen ${e.id} at ${label}`, e.coordinates, atM, e.id);
  }
  split('gen empty', [], 5);
  split('gen one point', [[116.85, -0.62]], 0);
  split('gen repeated point', [[116.85, -0.62], [116.85, -0.62], [116.851, -0.62]], 0);
  split('gen repeated point mid', [[116.85, -0.62], [116.85, -0.62], [116.851, -0.62]], 50);

  for (const [base, net] of Object.entries(nets) as ['site' | 'wbn', (typeof nets)['site']][]) {
    const ids = net.nodes.map((n) => n.id);
    for (const e of net.edges) {
      cutOff(`gen ${base} ${e.id} inactive`, { base }, e.id, { active: false }, ids);
      cutOff(`gen ${base} ${e.id} one way`, { base }, e.id, { two_way: false }, ids);
    }
  }
  cutOff('gen hub first id', site, 'E21', { active: false }, ['WS', 'FS', 'J1']);
  cutOff('gen hub first id cut', site, 'E21', { active: false }, ['FS', 'WS', 'J1']);
  cutOff('gen empty ids', site, 'E21', { active: false }, []);
  cutOff('gen unknown ids', site, 'E21', { active: false }, ['NOPE', 'FS', 'ROM']);
  cutOff('gen unknown edge', site, 'NOPE', { active: false }, siteIds);
  cutOff('gen reactivate', { base: 'site', patch: { id: 'E21', active: false } }, 'E21', { active: true }, siteIds);
}
