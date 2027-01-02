// Keep the camera in disc coordinates across resizes and full-screen changes.
// The point under 'from' travels to 'to' for a two-finger pan and pinch.
export const home = { zoom:1, x:0, y:0 };
export const maxZoom = 5;

export function moveCamera(view, zoom, from = home, to = from) {
  zoom = Math.min(maxZoom, Math.max(1,zoom));
  if (zoom === 1) return home;
  const x = view.x + from.x/view.zoom - to.x/zoom;
  const y = view.y + from.y/view.zoom - to.y/zoom;
  const limit = Math.min(.94, 1.25*(1-1/zoom));
  const k = limit/Math.max(limit,Math.hypot(x,y));
  return { zoom, x:k*x, y:k*y };
}

export function enableCamera(panel, board, clearHover) {
  const scene = panel.querySelector('.map-scene');
  const out = panel.querySelector('[data-out]');
  const plus = panel.querySelector('[data-in]');
  const reset = panel.querySelector('[data-reset]');
  const readout = panel.querySelector('.map-zoom');
  const hint = panel.querySelector('.map-hint');
  const overviewHint = hint.textContent;
  const pointers = new Map();
  let dragging = false;

  function update(view, smooth = false) {
    clearHover();
    board.move(view, smooth);
    scene.toggleAttribute('data-zoomed', view.zoom > 1);
    readout.textContent = Math.round(view.zoom*100) + '%';
    hint.textContent = view.zoom === 1 ? overviewHint : 'Drag to explore the map.';
    out.disabled = reset.disabled = view.zoom === 1;
    plus.disabled = view.zoom === maxZoom;
  }

  function step(factor, item) {
    const view = board.camera();
    const level = view.zoom * factor;
    update(item ? board.centered(item, level) : moveCamera(view, level), true);
  }

  plus.addEventListener('click', () => step(1.5));
  out.addEventListener('click', () => step(1/1.5));
  reset.addEventListener('click', () => update(home, true));

  scene.addEventListener('wheel', event => {
    if (panel.hasAttribute('data-detail') || !event.deltaY) return;
    const view = board.camera();
    // At the overview, wheel down continues through the home page.
    // Zoom in over the glass, or anywhere inside the expanded map.
    const expanded = panel.hasAttribute('data-expanded');
    if (!expanded && !event.ctrlKey && view.zoom === 1 && (event.deltaY > 0 || !board.at(event))) return;
    const delta = event.deltaY * (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? 300 : 1);
    const next = moveCamera(view, view.zoom*Math.exp(-delta*(event.ctrlKey ? .01 : .0025)), board.point(event));
    if (next.zoom === view.zoom && !event.ctrlKey && !expanded) return;
    event.preventDefault();
    update(next);
  }, {passive:false});

  function gesture() {
    const [a,b] = pointers.values();
    if (!b) return {center:board.point(a), distance:0};
    return {
      center:board.point({clientX:(a.clientX+b.clientX)/2, clientY:(a.clientY+b.clientY)/2}),
      distance:Math.hypot(a.clientX-b.clientX, a.clientY-b.clientY),
    };
  }

  // At the smallest scale a single finger can still scroll the page.
  // Reserve a second finger for the map before the browser starts a pan.
  scene.addEventListener('touchmove', e => {
    if (!panel.hasAttribute('data-detail') && e.touches.length > 1 && e.cancelable) e.preventDefault();
  }, {passive:false});
  scene.addEventListener('pointerdown', e => {
    if (panel.hasAttribute('data-detail') || e.button !== 0 || pointers.size >= 2) return;
    if (!pointers.size) dragging = false;
    pointers.set(e.pointerId,e);
    if (pointers.size === 2) dragging = true;
  });
  scene.addEventListener('pointermove', e => {
    const start = pointers.get(e.pointerId);
    if (!start) return;
    if (!dragging && Math.hypot(e.clientX-start.clientX,e.clientY-start.clientY) < 5) return;
    dragging = true;
    if (pointers.size === 1 && board.camera().zoom === 1) return;
    scene.setPointerCapture(e.pointerId);
    scene.setAttribute('data-dragging','');
    const before = gesture();
    pointers.set(e.pointerId,e);
    const after = gesture();
    const ratio = before.distance ? after.distance/before.distance : 1;
    const view = board.camera();
    update(moveCamera(view, view.zoom*ratio, before.center, after.center));
  });
  function end(e) {
    if (pointers.delete(e.pointerId) && !pointers.size) scene.removeAttribute('data-dragging');
  }
  window.addEventListener('pointerup',end);
  window.addEventListener('pointercancel',end);
  // A drag ending on a label must not open that system. Keyboard and
  // programmatic activation have detail zero and remain available.
  scene.addEventListener('click', e => {
    if (dragging && e.detail && !panel.hasAttribute('data-detail')) {
      e.stopImmediatePropagation();
      e.preventDefault();
    }
  }, true);
  return { update, step, dragging:() => dragging && pointers.size > 0 };
}
