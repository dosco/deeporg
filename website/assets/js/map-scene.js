import { cloud, glassRenderer } from './map-glass.js';
import { createCells, drift, spring } from './map-cells.js';
import { frameTarget, home, interpolateCamera, moveCamera, visibleMap } from './map-camera.js';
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
  const plane = container.querySelector('.map-plane');
  const canvas = container.querySelector('canvas');
  const ctx = canvas.getContext('2d');
  if (!ctx) return null;
  let glass;
  const radii = new Float32Array(sides+1);
  let w, h, dpr, rx, ry, regions, active, hovered, visible, frame, last;
  const clock = { time:0, ramp:0 };
  let playing = false;
  const cells = createCells();
  let primary, transition, blur = 0;
  let tour, litAt = 0;
  const pins = new Map();
  let camera = home;
  let zoom = 1, ox, oy;
  let labelView, space;

  function layout(items, journey, card, smooth) {
    w = container.clientWidth;
    h = container.clientHeight;
    if (!w || !h) return;
    dpr = Math.min(devicePixelRatio, 2);
    // Assigning even the same canvas dimensions clears its backing store.
    if (canvas.width !== Math.round(w*dpr)) canvas.width = Math.round(w*dpr);
    if (canvas.height !== Math.round(h*dpr)) canvas.height = Math.round(h*dpr);
    ctx.setTransform(canvas.width/w, 0, 0, canvas.height/h, 0, 0);
    ctx.lineJoin = 'round';

    tour = journey;
    primary = items.find(item => item.id === 'plans');
    const rect = container.getBoundingClientRect();
    space = visibleMap(rect, card);
    const aspect = w <= 512 ? .815 : 1.32;
    rx = Math.min(w*.433, h*.418*aspect);
    ry = rx/aspect;
    container.toggleAttribute('data-closeup', !!card);
    regions = items.map((item,i) => {
      const cell = cells[i], {button} = item;
      const name = item.title || item.name;
      const short = landmarks[item.id];
      const words = name.split(/\s+/);
      const longest = Math.max(...words.map(word => word.length));
      const size = labelSize(cell,rx,ry,longest,words.length);
      const single = labelSize(cell,rx,ry,name.length,1);
      const brief = short ? labelSize(cell,rx,ry,short.length,1) : 0;
      button.toggleAttribute('data-primary', item === primary);
      button.toggleAttribute('data-large', !!short);
      const waypoint = !!tour?.steps.some(step => step.id === item.id);
      button.toggleAttribute('data-waypoint', waypoint);
      if (!pins.has(item.id)) pins.set(item.id,{});
      return {item, cell, short, name, longest, single, size, brief, waypoint};
    });
    if (!smooth) labelView = undefined;
    if (tour) {
      // Fit the route into the space beside the card without changing
      // projection when a visitor opens a waypoint or resumes the tour.
      const fit = Math.min(space.width*.433/rx, space.height*.418/ry);
      const narrow = space.width <= 512;
      const view = tour.id === 'rl' ? {x:.46, y:.45, zoom:narrow ? 3.1 : 2.55}
        : tour.id === 'permissions' ? {x:.56, y:-.24, zoom:narrow ? 2.45 : 2.6}
        : {x:0, y:0, zoom:Math.max(1, Math.min(1.55, 208/(rx*fit)))};
      move(frameTarget(view, view.zoom*fit, rx, ry, rect, space), smooth);
    } else if (!smooth) draw();
    schedule();
  }

  // Swap numbers and names just once at peak blur. The label positions
  // still follow the live cells every frame, including during a reversal.
  function labels() {
    if (transition && transition.progress < .5 && labelView) return;
    const view = transition?.to || camera;
    if (labelView === view) return;
    labelView = view;
    const zoom = view.zoom;
    for (const {item,cell,short,name,longest,single,size,brief,waypoint} of regions) {
      const button = item.button;
      const compact = short && (size*zoom < 11 || (tour && w < 360 && item.id === 'bots'));
      const max = compact ? 13 : short ? 18 : 14;
      const text = compact ? short : name;
      const tooSmall = short ? compact && brief*zoom < 10 : zoom < 1.16 || size*zoom < 12;
      let marker = !waypoint && (tooSmall || (!!tour && w <= 512));
      const line = compact ? brief : single;
      const wrap = !compact && line*zoom < max && line < size*.87;
      const fit = (wrap ? size : line)*zoom;
      const font = Math.max(10.5, Math.min(max, fit*(short ? .9 : .82)));
      const width = (wrap ? longest : text.length)*.6 + .25;
      // A close-up can leave a fragment of a neighboring name in the
      // fade. Use its number there, based on its resting position.
      if (zoom > 1 && !waypoint && !marker && item !== active) {
        const [u,v] = onSurface(project(cell.center));
        const x = w/2 + ((u-ox)/camera.zoom - view.x*rx)*zoom;
        const y = h*.485 + ((v-oy)/camera.zoom - view.y*ry)*zoom;
        marker = Math.min(x-space.left,w-x) < width*font/2 + 20 ||
          Math.min(y,space.height-y) < font + 20;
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
    const dot = zoom >= 1.5 ? 2 : 1.45;
    // Each shared seam gets one pass from each neighboring cell.
    ctx.strokeStyle = zoom > 1.3 ? '#b6d7ef58' : '#b6d7ef42';
    ctx.lineWidth = 1;
    for (const region of regions) {
      const { cell, item } = region;
      const { polygon } = cell;
      region.area = cellPath(polygon);
      if (tour ? region.waypoint : hovered?.parts?.some(part => part.id === item.id)) {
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
    zoom = camera.zoom;
    ox = w/2 - camera.x*rx*zoom;
    oy = h*.485 - camera.y*ry*zoom;
    const shape = cloud(clock.time);
    const surface = path(circle.map(([x,y],i) => {
      const radius = radii[i] = shape.radius(x,y);
      return [ox+rx*x*radius*zoom, oy+ry*y*radius*zoom];
    }));
    radii[sides] = radii[0];
    labels();
    ctx.clearRect(0,0,w,h);
    ctx.save();
    ctx.clip(surface);
    // Defer the WebGL context and light texture until the map is in view.
    glass ??= glassRenderer();
    glass(ctx, shape.field, ox, oy, rx*zoom, ry*zoom, dpr/zoom);
    drawCells();
    if (tour || hovered?.parts) {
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
      const t = transition.progress = Math.min(1,Math.max(0,(now-start)/400));
      camera = t === 1 ? to : interpolateCamera(from,to,t);
      // Couple the blur to the camera, so a new click can reverse a move
      // without a white flash or a second animation racing the first.
      blur = t === 1 ? 0 : Math.min(1.65, transition.blur*(1-t) + 1.65*Math.sin(Math.PI*t)**2);
      plane.style.filter = t === 1 ? '' : 'blur('+blur.toFixed(2)+'px)';
      if (t === 1) {
        transition = undefined;
        container.removeAttribute('data-moving');
      }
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
    if (!playing && transition) move(transition.to, false);
    if (immediate || !visible || document.hidden) {
      clock.ramp = enabled ? 1 : 0;
      if (!enabled) {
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
      container.setAttribute('data-moving','');
      transition = {from:camera, to:view, start:performance.now(), progress:0, blur};
      schedule();
    } else {
      transition = undefined;
      container.removeAttribute('data-moving');
      blur = 0;
      plane.style.filter = '';
      camera = view;
      draw();
    }
  }

  function centered(item, level, focus = false) {
    const region = regions.find(region => region.item === item);
    const position = project(region.cell.center);
    // A bookmarked card can open before the first canvas frame.
    const angle = Math.atan2(position.y,position.x);
    const radius = cloud(clock.time).radius(Math.cos(angle), Math.sin(angle));
    const scale = 1 + position.r**2 * (radius-1);
    const x = position.x*scale, y = position.y*scale;
    if (focus) return frameTarget({x,y}, level, rx, ry, container.getBoundingClientRect(), space);
    return moveCamera({x,y,zoom:level},level);
  }

  return { layout, highlight, at, play, schedule, point, move, centered, camera:() => transition?.to || camera };
}
