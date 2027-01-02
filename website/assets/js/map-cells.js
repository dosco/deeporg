// Keep the published system numbers. Coordinates are in the unit disc,
// so related systems stay together at every zoom level and screen size.
const sites = {
  chat: [-.288,-.292,.023], bots: [.016,-.412,.025], docs: [-.431,.027,.022],
  plans: [-.009,-.03,.031], access: [.425,-.006,.020], setup: [-.305,-.846],
  engine: [.012,.388,.022], learning: [.573,.344], sources: [-.298,.318,.019],
  automation: [.303,-.294,.019],

  lead: [.014,-.671], worker: [.205,.862], author: [-.564,-.332],
  rl: [.306,.298,.026], policy: [.68,-.061], designer: [.34,-.566],
  worlds: [.351,.58], training: [.662,.607], skills: [-.022,-.888], memory: [-.324,-.573],

  tasks: [.58,-.336], inbox: [.749,-.48], watches: [.259,-.845],
  metrics: [-.888,-.073], workflows: [.561,-.709], context: [-.622,-.679],
  knowledge: [-.774,-.386], reviews: [.889,-.226], reports: [-.683,.003],
  artifacts: [-.85,.226],

  catalog: [-.005,.668], connectors: [-.568,.363], goals: [-.727,.505],
  federation: [-.34,.57], live: [-.052,.894], changes: [-.30,.845], security: [.884,.087],
  clients: [.456,.806], cache: [-.536,.713], deployment: [.822,.37],
};
export const systemIDs = Object.keys(sites);
const detail = [[-.5,-.5,.075], [.5,-.5,0], [-.5,.5,0], [.5,.5,.075]];

// Clip to the disc before applying the glass distortion. Negative edge IDs
// mark the outer membrane, the other IDs identify neighboring systems.
const outline = Array.from({length:120}, (_,i) => {
  const a = i*Math.PI/60;
  return [Math.cos(a), Math.sin(a), -1];
});

function territory(site) {
  let polygon = outline;
  let radius = 2;
  for (const other of site.others) {
    const dx = other.x-site.x, dy = other.y-site.y;
    // A bisector beyond the surviving polygon cannot trim it. Most of
    // the 39 other sites drop out after the first few cuts.
    const distance2 = dx*dx + dy*dy;
    if (distance2 + site.weight-other.weight > 2*radius*Math.sqrt(distance2)) continue;
    // Squared distance minus weight gives the power diagram. Increasing
    // a site's weight moves each shared bisector towards its neighbor.
    const limit = ((site.x+other.x)*dx + (site.y+other.y)*dy + site.weight-other.weight)/2;
    const clipped = [];
    let a = polygon.at(-1), da = a[0]*dx + a[1]*dy - limit;
    for (const b of polygon) {
      const db = b[0]*dx + b[1]*dy - limit;
      if ((da < 0) !== (db < 0)) {
        const t = da/(da-db);
        clipped.push([a[0]+(b[0]-a[0])*t, a[1]+(b[1]-a[1])*t, da < 0 ? b[2] : other.id]);
      }
      if (db < 0) clipped.push(b);
      a = b;
      da = db;
    }
    if (clipped.length !== polygon.length || clipped[0] !== polygon[0]) {
      radius = 0;
      for (const b of clipped) radius = Math.max(radius, (b[0]-site.x)**2 + (b[1]-site.y)**2);
      radius = Math.sqrt(radius);
    }
    polygon = clipped;
  }
  return polygon;
}

function neighbors(polygon) {
  // JS bitwise masks truncate at 32 bits. Store each neighbor once in
  // the exact integer range instead, with bit zero for the perimeter.
  let bits = 0;
  for (const [, , id] of polygon) if (id >= 0) bits += 2 ** (id + 1);
  return bits + Number(polygon.some(point => point[2] < 0));
}

export function createCells(system = false) {
  const anchors = system ? detail : Object.values(sites);
  const cells = anchors.map(([x,y,weight = 0],id) => ({
    id, anchorPos:[x,y], x, y, weight, baseWeight:weight,
    maxDrift:system ? .035 : .032,
    phase: .53*x + .38*y, hover:0, velocity:0,
  }));
  for (const cell of cells) {
    const distance = other => (other.x-cell.x)**2 + (other.y-cell.y)**2;
    // Clip nearby bisectors first so the remaining cuts are inexpensive.
    cell.others = cells.filter(other => other !== cell).sort((a,b) => distance(a)-distance(b));
    const polygon = territory(cell);
    cell.polygon = polygon;
    cell.neighbors = neighbors(polygon);
    // A weight change dw moves a shared edge by dw/(2 * site distance).
    // Sum the swept strips to estimate the weight for ~6% area growth.
    let twiceArea = 0, rate = 0, cx = 0, cy = 0;
    let a = polygon.at(-1);
    for (const b of polygon) {
      const cross = a[0]*b[1] - b[0]*a[1];
      twiceArea += cross;
      cx += (a[0]+b[0])*cross;
      cy += (a[1]+b[1])*cross;
      const other = cells[b[2]];
      if (other) {
        const distance = Math.hypot(cell.x-other.x,cell.y-other.y);
        rate += Math.hypot(b[0]-a[0], b[1]-a[1])/distance;
      }
      a = b;
    }
    cell.boost = .057*twiceArea/rate;
    cell.center = [cx/(3*twiceArea),cy/(3*twiceArea)];
  }
  return cells;
}

// Exact critically damped spring step, independent of the display refresh rate.
export function spring(cell, target, dt) {
  const offset = cell.hover-target;
  const slope = cell.velocity + 13*offset;
  const decay = Math.exp(-13*dt);
  cell.hover = target + (offset + slope*dt)*decay;
  cell.velocity = (cell.velocity - 13*slope*dt)*decay;
}

export function drift(cells, time, rx, ry) {
  // Nearby sites share some motion, but each follows a different slow
  // Lissajous curve. Cap the excursion in pixels and in map coordinates.
  const { maxDrift } = cells[0];
  const dx = .76 * Math.min(maxDrift,16/rx);
  const dy = .64 * Math.min(maxDrift,16/ry);
  for (const cell of cells) {
    cell.dx = dx*Math.sin(time*.235 + cell.phase);
    cell.dy = dy*Math.sin(time*.19 - cell.phase*1.17);
  }
  // Keep the original neighbors even during a hover handoff. If a proposed
  // frame would flip an edge, reduce the displacement for the whole mesh.
  for (const scale of [1,.5,.25,.125,.0625,0]) {
    for (const cell of cells) {
      cell.x = cell.anchorPos[0]+scale*cell.dx;
      cell.y = cell.anchorPos[1]+scale*cell.dy;
      cell.weight = cell.baseWeight + scale*cell.boost*cell.hover;
    }
    for (const cell of cells) cell.polygon = territory(cell);
    if (!scale || cells.every(cell => neighbors(cell.polygon) === cell.neighbors)) return scale;
  }
}
