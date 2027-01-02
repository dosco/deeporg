import { cloud, glassRenderer } from './map-glass.js';
import { createCells, drift, spring } from './map-cells.js';
import { home, moveCamera } from './map-camera.js';
import { connections, drawPaths, placePin } from './map-paths.js';

// Integrate the smoothstep speed over this frame, including any time at
// full speed. A slow frame or reversing a partial pause preserves the phase.
export function advanceClock(clock, dt, playing) {
  const duration = .4;
  const before = clock.ramp;
  const after = Math.max(0,Math.min(1,before + (playing ? dt : -dt)/duration));
  const integral = x => x*x*x*(1-.5*x);
  clock.time += duration*Math.abs(integral(after)-integral(before));
  if (playing) clock.time += Math.max(0,dt-duration*(1-before));
  clock.ramp = after;
}

function path(points) {
  const result = new Path2D();
  result.moveTo(...points[0]);
  for (const point of points.slice(1)) result.lineTo(...point);
  result.closePath();
  return result;
}

// Bend both sides of each shared edge with the same disc projection.
const sides = 240;
const circle = Array.from({length:sides}, (_, i) => {
  const theta = i*2*Math.PI/sides;
  return [Math.cos(theta), Math.sin(theta)];
});

function project([x,y]) {
  const r = Math.min(1, Math.hypot(x,y));
  const theta = Math.atan2(y,x) + .035*Math.sin(y*3);
  const angle = (sides + theta*sides/(Math.PI*2)) % sides;
  return { x:r*Math.cos(theta), y:r*Math.sin(theta), r, angle };
}

// Find the largest centered text rectangle inside every half-plane of
// the resting cell. Use its resting size so motion never toggles labels.
function labelSize(cell, rx, ry, columns, lines) {
  const [cx,cy] = cell.center;
  let fit = Infinity, a = cell.polygon.at(-1);
  for (const b of cell.polygon) {
    const dx = b[0]-a[0], dy = b[1]-a[1];
    const space = Math.abs(dx*(cy-a[1])-dy*(cx-a[0]));
    const unit = Math.abs(dy)*columns*.29/rx + Math.abs(dx)*(.59*lines+.38)/ry;
    if (unit) fit = Math.min(fit, space/unit);
    a = b;
  }
  return fit;
}

const landmarks = {
  chat:'Chat', bots:'Bots', docs:'Docs', plans:'Plans', access:'Access',
  sources:'Sources', engine:'GraphQL', rl:'RL', automation:'Automation',
};

export function createScene(container, tick) {
  const canvas = container.querySelector('canvas');
  const ctx = canvas.getContext('2d');
  if (!ctx) return null;
  let glass;
  const radii = new Float32Array(sides+1);
  let w, h, dpr, rx, ry, regions, cells, active, hovered, visible, frame, last;
  const clock = { time:0, ramp:0 };
  let playing = false;
  let primary, detail, transition;
  let tour, tourView, litAt = 0;
  const pins = new Map();
  let camera = home;
  let zoom = 1, ox, oy;
  let labelZoom;

  function layout(items, system, journey) {
    w = container.clientWidth;
    h = container.clientHeight;
    if (!w || !h) return;
    dpr = Math.min(devicePixelRatio, 2);
    canvas.width = Math.round(w*dpr);
    canvas.height = Math.round(h*dpr);
    ctx.setTransform(canvas.width/w, 0, 0, canvas.height/h, 0, 0);
    ctx.lineJoin = 'round';

    detail = !!system;
    tour = journey;
    pins.clear();
    const aspect = tour ? Math.min(1.32, w*.433/(h*.418)) : !detail && w <= 512 ? .815 : 1.32;
    primary = detail ? undefined : items.find(item => item.id === 'plans');
    rx = Math.min(w*.433, h*.418*aspect);
    ry = rx/aspect;
    // Keep the whole journey legible in the shorter mobile map without
    // changing the visitor's own zoom or pan.
    if (tour?.id === 'rl') {
      tourView = {x:.46, y:.45, zoom:w <= 512 ? 3.1 : 2.55};
    } else if (tour?.id === 'permissions') {
      tourView = {x:.56, y:-.24, zoom:w <= 512 ? 2.45 : 2.6};
    } else {
      tourView = {x:0, y:0, zoom:Math.max(1, Math.min(1.55, 208/rx))};
    }
    container.toggleAttribute('data-closeup', !!tour && tourView.zoom > 1);
    cells = createCells(detail);
    regions = items.map((item,i) => {
      const cell = cells[i], {button} = item;
      const name = item.title || item.name;
      const short = !detail && landmarks[item.id];
      const words = name.split(/\s+/);
      const longest = Math.max(...words.map(word => word.length));
      const size = labelSize(cell,rx,ry,longest,words.length);
      const single = labelSize(cell,rx,ry,name.length,1);
      const brief = short ? labelSize(cell,rx,ry,short.length,1) : 0;
      button.toggleAttribute('data-primary', item === primary);
      button.toggleAttribute('data-large', detail || !!short);
      const waypoint = !!tour?.steps.some(step => step.id === item.id);
      button.toggleAttribute('data-waypoint', waypoint);
      pins.set(item.id,{});
      return {item, cell, short, name, longest, single, size, brief, waypoint};
    });
    labelZoom = undefined;
    draw();
    schedule();
  }

  function labels() {
    if (labelZoom === zoom) return;
    labelZoom = zoom;
    for (const {item,cell,short,name,longest,single,size,brief,waypoint} of regions) {
      const button = item.button;
      const compact = short && (size*zoom < 11 || (tour && w < 360 && item.id === 'bots'));
      const max = detail ? 22 : compact ? 13 : short ? 18 : 14;
      const text = compact ? short : name;
      const tooSmall = short ? compact && brief*zoom < 10 : zoom < 1.16 || size*zoom < 12;
      let marker = !detail && !waypoint && (tooSmall || (!!tour && w <= 512));
      const line = compact ? brief : single;
      const wrap = !compact && line*zoom < max && line < size*.87;
      const fit = (wrap ? size : line)*zoom;
      const font = Math.max(10.5, Math.min(max, fit*(short || detail ? .9 : .82)));
      const width = (wrap ? longest : text.length)*.6 + .25;
      // A close-up can leave a fragment of a neighboring name in the
      // fade. Use its number there, based on its resting position.
      if (tour && zoom > 1 && !waypoint && !marker) {
        const center = project(cell.center);
        const x = ox + rx*zoom*center.x, y = oy + ry*zoom*center.y;
        marker = Math.min(x,w-x) < width*font/2 + 24 || Math.min(y,h-y) < font + 24;
      }
      const title = button.querySelector('b');
      const display = marker ? name : text;
      if (title.textContent !== display) title.textContent = display;
      button.toggleAttribute('data-marker',marker);
      button.style.fontSize = marker ? '' : font.toFixed(1)+'px';
      button.style.maxWidth = marker ? '' : width+'em';
      const pin = pins.get(item.id);
      pin.offset = marker ? 12 : font*(wrap ? 1.2 : .6) + 10;
      pin.halfWidth = marker ? 6 : width*font/2;
    }
  }

  function onSurface({x,y,r,angle}) {
    const i = Math.floor(angle);
    const radius = radii[i] + (radii[i+1]-radii[i])*(angle-i);
    const scale = zoom*(1 + r*r*(radius-1));
    return [ox + rx*x*scale, oy + ry*y*scale];
  }

  // Sample each edge directly into the hit path. Shared bisectors get
  // the same sample count and projection even when traversed in reverse.
  function cellPath(polygon) {
    const area = new Path2D();
    for (let i = 0; i < polygon.length; i++) {
      const [x,y] = polygon[i], [u,v] = polygon[(i+1)%polygon.length];
      const steps = Math.max(1,Math.ceil(Math.hypot(u-x,v-y)*36));
      for (let n = 0; n < steps; n++) {
        const p = project([x+(u-x)*n/steps, y+(v-y)*n/steps]);
        area.lineTo(...onSurface(p));
      }
    }
    area.closePath();
    return area;
  }

  function drawCells() {
    drift(cells,clock.time,rx*zoom,ry*zoom);
    const dots = new Path2D();
    const dot = detail || zoom >= 1.5 ? 2 : 1.45;
    // Each shared seam gets one pass from each neighboring cell.
    ctx.strokeStyle = detail || zoom > 1.3 ? '#b6d7ef58' : '#b6d7ef42';
    ctx.lineWidth = 1;
    for (const region of regions) {
      const { cell, item } = region;
      const { polygon } = cell;
      region.area = cellPath(polygon);
      if (!detail && (tour ? region.waypoint : hovered?.parts?.some(part => part.id === item.id))) {
        ctx.fillStyle = tour ? '#5fcac11c' : '#52cfc825';
        ctx.fill(region.area);
      }
      ctx.stroke(region.area);

      // At a junction, only the lowest-numbered of the three owners adds
      // the dot. Perimeter edges have negative IDs and get no dots.
      for (let i = 0; i < polygon.length; i++) {
        if (polygon[i][2] <= cell.id || polygon[(i+1)%polygon.length][2] <= cell.id) continue;
        const [x,y] = onSurface(project(polygon[i]));
        dots.moveTo(x+dot,y);
        dots.arc(x,y,dot,0,2*Math.PI);
      }

      const [x,y] = onSurface(project([
        cell.center[0] + .28*(cell.x-cell.anchorPos[0]),
        cell.center[1] + .28*(cell.y-cell.anchorPos[1]),
      ]));
      item.button.style.left = x+'px';
      item.button.style.top = y+'px';
      placePin(pins.get(item.id), x, y, item.id, tour?.id);
    }
    ctx.fillStyle = '#c5e4fed6';
    ctx.fill(dots);
  }

  function draw() {
    if (!regions || !visible || !w || !h) return;
    const view = detail ? home : tour ? tourView : camera;
    zoom = view.zoom;
    ox = w/2 - view.x*rx*zoom;
    oy = h*.485 - view.y*ry*zoom;
    labels();
    const shape = cloud(clock.time);
    const surface = path(circle.map(([x,y],i) => {
      const radius = radii[i] = shape.radius(x,y);
      return [ox+rx*x*radius*zoom, oy+ry*y*radius*zoom];
    }));
    radii[sides] = radii[0];
    ctx.clearRect(0,0,w,h);
    ctx.save();
    ctx.clip(surface);
    // Defer the WebGL context and light texture until the map is in view.
    glass ??= glassRenderer();
    glass(ctx, shape.field, ox, oy, rx*zoom, ry*zoom, dpr/zoom);
    drawCells();
    if (!detail && (tour || hovered?.parts)) {
      const elapsed = clock.time-litAt;
      if (!tour && playing) ctx.globalAlpha = Math.min(1,elapsed/.25);
      drawPaths(ctx, pins, connections(hovered,tour), elapsed, tour?.id);
    }
    ctx.restore();
    ctx.strokeStyle = '#b5d3f065';
    ctx.lineWidth = 1;
    ctx.stroke(surface);
    const focus = regions.find(({item}) => item === (active || (zoom === 1 && primary)));
    if (focus) {
      ctx.save();
      if (tour && playing) {
        const t = Math.min(1, (clock.time-litAt)/.55);
        ctx.globalAlpha = .4 + .6*t*t*(3-2*t);
      }
      ctx.fillStyle = active ? '#3297cc40' : '#308ac528';
      ctx.shadowColor = '#3ebaff80';
      ctx.shadowBlur = 14*dpr;
      ctx.fill(focus.area);
      ctx.strokeStyle = active ? '#a7e8ff' : '#8ddcffbf';
      ctx.lineWidth = active ? 1.5 : 1.1;
      ctx.stroke(focus.area);
      ctx.restore();
    }
  }

  function advance(now) {
    const dt = Math.max(0,now-last)/1000;
    last = now;
    // Tour playback shares visibility and frame timing with the map, but
    // visitors can advance the story with the glass completely still.
    if (tour?.running) tick(dt);
    if (!playing && !clock.ramp) return;
    advanceClock(clock,dt,playing);
    for (const {cell,item} of regions) {
      spring(cell, playing && hovered === item ? 1 : 0,dt);
      if (!clock.ramp) cell.hover = cell.velocity = 0;
    }
  }

  function animate(now) {
    frame = undefined;
    const panning = !!transition;
    if (transition) {
      const {from,to,start} = transition;
      const t = Math.min(1,Math.max(0,(now-start)/275));
      const lerp = key => to[key] + (from[key]-to[key])*(1-t)**3;
      camera = {zoom:lerp('zoom'), x:lerp('x'), y:lerp('y')};
      if (t === 1) transition = undefined;
    }
    if (panning || now-last >= 1000/30-1) {
      const redraw = panning || playing || clock.ramp;
      advance(now);
      if (redraw) draw();
    }
    schedule();
  }

  function schedule() {
    if (!visible || document.hidden || !regions || (!playing && !clock.ramp && !transition && !tour?.running)) {
      cancelAnimationFrame(frame);
      frame = last = undefined;
    } else if (frame === undefined) {
      last ??= performance.now();
      frame = requestAnimationFrame(animate);
    }
  }

  function play(enabled, immediate = false) {
    if (last !== undefined) advance(performance.now());
    playing = enabled;
    if (immediate || !visible || document.hidden) {
      clock.ramp = enabled ? 1 : 0;
      if (!enabled && cells) {
        for (const cell of cells) cell.hover = cell.velocity = 0;
        draw();
      }
    }
    schedule();
  }

  new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting;
    if (visible) draw();
    schedule();
  }).observe(container);
  document.addEventListener('visibilitychange', schedule);

  function highlight(item, expand = false) {
    hovered = expand ? item : undefined;
    if (!regions) return;
    if (active === item) {
      // The first and last RL steps both visit Practice worlds.
      if (tour) draw();
      return;
    }
    litAt = clock.time;
    active?.button.removeAttribute('data-active');
    active = item;
    active?.button.setAttribute('data-active','');
    draw();
  }

  function at(event) {
    if (!regions) return;
    const rect = canvas.getBoundingClientRect();
    const x = (event.clientX-rect.left)*canvas.width/rect.width;
    const y = (event.clientY-rect.top)*canvas.height/rect.height;
    return regions.find(({area}) => area && ctx.isPointInPath(area,x,y))?.item;
  }

  function point({clientX, clientY}) {
    const rect = canvas.getBoundingClientRect();
    return {x:(clientX-rect.left-w/2)/rx, y:(clientY-rect.top-h*.485)/ry};
  }

  function move(view, smooth) {
    if (smooth && playing && visible && !document.hidden) {
      transition = {from:camera, to:view, start:performance.now()};
      schedule();
    } else {
      transition = undefined;
      camera = view;
      draw();
    }
  }

  function centered(item, level) {
    const region = regions.find(region => region.item === item);
    const position = project(region.cell.center);
    // The outer sites follow the moving rim. Use their actual location
    // when zooming to a system by name.
    const [u,v] = onSurface(position);
    const x = visible ? (u-ox)/(rx*zoom) : position.x;
    const y = visible ? (v-oy)/(ry*zoom) : position.y;
    return moveCamera({x,y,zoom:level},level);
  }

  return { layout, highlight, at, play, schedule, point, move, centered, camera:() => transition?.to || camera };
}
