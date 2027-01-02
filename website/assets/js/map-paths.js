// Paths use the same projected coordinates as the cell labels. Keep the
// stroke and the travelling point in CSS pixels at every zoom level.
export function connections(item, tour) {
  if (tour) {
    return tour.steps.slice(1).map((step, i) => ({
      from: tour.steps[i].id, to: step.id,
      done: i < tour.index, live: i === tour.index,
    }));
  }
  return item ? item.parts.map(part => ({from:item.id, to:part.id, live:true})) : [];
}

// Put the tour endpoints on the side of the label facing the path.
// The dock for Documents sits between the text and its right-hand seam.
export function placePin(pin, x, y, id, tour) {
  pin.x = x;
  pin.y = y - pin.offset;
  if (tour === 'rl' && (id === 'rl' || id === 'learning')) {
    pin.y = y + pin.offset;
  } else if (tour === 'permissions') {
    if (id === 'inbox') pin.y = y + pin.offset;
    if (id === 'reviews') {
      pin.x -= pin.halfWidth + 7;
      pin.y = y;
    }
  } else if (tour === 'shipping') {
    if (id === 'automation') pin.y = y + pin.offset;
    if (id === 'access') {
      pin.x += pin.halfWidth * .85;
      pin.y = y + pin.offset;
    }
    if (id === 'docs') {
      pin.x += pin.halfWidth + 7;
      pin.y = y;
    }
  }
}

export function drawPaths(ctx, pins, links, elapsed, tour) {
  if (!links.length) return;
  ctx.save();
  ctx.lineCap = 'round';
  const marks = new Set();
  for (const [i, link] of links.entries()) {
    const a = pins.get(link.from), b = pins.get(link.to);
    const dx = b.x-a.x, dy = b.y-a.y;
    let bend = Math.min(.18, 48 / Math.max(1, Math.hypot(dx,dy)));
    // Keep the training loop between its labels and the return from
    // Approvals above the neighboring Permissions Agent label.
    if (tour === 'rl' && Math.abs(dx) > Math.abs(dy)) bend = .035;
    if (tour === 'permissions' && link.from === 'reviews') bend = -.1;
    // Pass around Automation on the way from AI bots to Permissions.
    const around = tour === 'shipping' && link.from === 'bots';
    const cx = around ? b.x + dx*.29 : (a.x+b.x)/2 + dy*bend;
    const cy = around ? a.y : (a.y+b.y)/2 - dx*bend;
    const path = new Path2D();
    path.moveTo(a.x,a.y);
    path.quadraticCurveTo(cx,cy,b.x,b.y);
    ctx.lineWidth = tour ? 1.45 : 1.05;
    ctx.strokeStyle = link.live ? '#8ffff0dd' : link.done ? '#80d8daa8' : '#bbb8fb85';
    ctx.setLineDash(link.live || link.done ? [] : [2,5]);
    ctx.stroke(path);
    marks.add(a);
    marks.add(b);
    if (!link.live) continue;
    const t = (elapsed / 5 + i * .19) % 1;
    const u = 1-t;
    const x = u*u*a.x + 2*u*t*cx + t*t*b.x;
    const y = u*u*a.y + 2*u*t*cy + t*t*b.y;
    ctx.fillStyle = '#86ffef30';
    ctx.beginPath();
    ctx.arc(x,y,4,0,Math.PI*2);
    ctx.fill();
    ctx.fillStyle = '#c6fff8';
    ctx.beginPath();
    ctx.arc(x,y,1.7,0,Math.PI*2);
    ctx.fill();
  }
  ctx.setLineDash([]);
  ctx.strokeStyle = '#a5ebe8dc';
  ctx.fillStyle = '#152737';
  ctx.lineWidth = 1;
  for (const {x,y} of marks) {
    ctx.beginPath();
    ctx.arc(x,y,tour ? 3 : 2.3,0,Math.PI*2);
    ctx.fill();
    ctx.stroke();
  }
  ctx.restore();
}
