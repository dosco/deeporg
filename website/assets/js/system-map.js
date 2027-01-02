import { systemIDs } from './map-cells.js';
import { enableCamera, home, maxZoom } from './map-camera.js';
import { createScene } from './map-scene.js';
import { readTours, tourAt, tourControls, tourHash } from './map-tour.js';

const root = document.querySelector('#system-map');
const index = root.querySelector('.map-index');
const panel = root.querySelector('.map-console');
const dialog = root.querySelector('dialog');
const scene = panel.querySelector('.map-scene');
const group = panel.querySelector('.map-nodes');
const finder = panel.querySelector('.map-tools select');
const tourFinder = panel.querySelector('.map-journeys');
const info = panel.querySelector('.map-info');
const hint = panel.querySelector('.map-hint');
const preview = panel.querySelector('.map-preview');
const previewTitle = preview.querySelector('strong');
const previewSummary = preview.querySelector('span');
const launch = panel.querySelector('[data-launch]');
const resume = panel.querySelector('[data-return]');
const close = info.querySelector('[data-close]');
const hero = document.querySelector('.dx-hero-art a[href$="#system-map"]');
const related = panel.querySelector('[data-related]');
const expand = panel.querySelector('[data-expand]');
const motion = panel.querySelector('[data-motion]');
const reduced = matchMedia('(prefers-reduced-motion: reduce)');

// The HTML guide is also the data source, so it remains usable without JS.
const systems = Array.from(index.querySelectorAll('details'), item => ({
  id: item.id.slice(4),
  name: item.querySelector('summary').dataset.name,
  title: item.querySelector('summary').textContent,
  summary: item.querySelector('p').textContent,
  guide: item.querySelector('a'),
  parts: Array.from(item.querySelectorAll('dt'), part => ({
    id: part.dataset.to, alias: part.dataset.alias, name: part.textContent, text: part.nextElementSibling.textContent,
  })),
}));
const byID = new Map(systems.map(s => [s.id, s]));
const tours = readTours(index);
const board = createScene(scene, seconds => player.tick(seconds));
let tour, returnTour;
const player = tourControls(info, byID, {
  onStep(id) {
    const active = items.find(item => item.id === id);
    for (const item of items) item.button.tabIndex = item === active ? 0 : -1;
    board.highlight(active);
    setFragment(tourHash(tour), true);
  },
  finish: leaveCard,
  resume() { board.schedule(); },
});
let current, hover, selected, opener;
let overview = home;
let returnID = 'plans';
let camera, lastWidth, lastHeight;
let paused = reduced.matches;
const number = i => String(i + 1).padStart(2, '0');
const items = systemIDs.map(id => node(byID.get(id)));

function setPaused(value, immediate = false) {
  paused = value;
  if (paused) player.pause();
  panel.toggleAttribute('data-paused', paused);
  motion.textContent = paused ? 'Play' : 'Pause';
  motion.setAttribute('aria-label', motion.textContent + ' animation');
  board.play(!paused, immediate);
}

function showPreview(item) {
  preview.hidden = !item;
  hint.hidden = !!item;
  if (item) {
    previewTitle.textContent = item.title;
    previewSummary.textContent = item.summary;
  }
}

function highlight(item) {
  if (current || tour || item === hover) return;
  hover = item;
  scene.toggleAttribute('data-hover',!!item);
  board.highlight(hover, !!hover);
  showPreview(hover);
}

function layout(smooth = false) {
  lastWidth = scene.clientWidth;
  lastHeight = scene.clientHeight;
  const card = info.hidden ? undefined : info.getBoundingClientRect();
  board.layout(items, tour, card, smooth);
  if (tour) return;
  const id = current?.id === 'hub' ? current.parts[selected].id : current?.id;
  const active = items.find(item => item.id === id);
  board.highlight(active || hover, !!hover);
  if (active) {
    const level = Math.min(maxZoom, Math.max(overview.zoom * 1.2, scene.clientWidth <= 512 ? 2.55 : 2.1));
    board.move(board.centered(active, level, true), smooth);
  }
}

function selectPart(i) {
  const count = current.parts.length;
  selected = (i + count) % count;
  const part = current.parts[selected];
  info.querySelector('h3').textContent = part.name;
  info.querySelector('.map-part-nav span').textContent = 'Example ' + (selected+1) + ' of ' + count;
  info.querySelector('.map-part p').textContent = part.text;
  related.querySelector('span').textContent = 'Explore ' + byID.get(part.id).name;
}

function choosePart(i) {
  selectPart(i);
  if (current.id === 'hub') layout(true);
  setFragment('#map-' + current.id + '-' + current.parts[selected].id, true);
}

function node(item) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'map-node';
  const label = document.createElement('span');
  const title = document.createElement('b');
  title.textContent = item.title || item.name;
  label.append(title);
  label.dataset.number = number(systemIDs.indexOf(item.id));
  button.setAttribute('aria-label', label.textContent);
  button.append(label);
  button.setAttribute('aria-description', item.summary);
  button.addEventListener('click', () => {
    if (current === item) leaveCard();
    else navigate(item.id);
  });
  const entry = { ...item, button };
  button.addEventListener('focus', event => {
    const keyboard = button.matches(':focus-visible');
    if (!current && !tour) {
      for (const item of items) item.button.tabIndex = item === entry ? 0 : -1;
      const view = board.camera();
      const x = parseFloat(button.style.left), y = parseFloat(button.style.top);
      const atEdge = x < 75 || x > scene.clientWidth-75 || y < 35 || y > scene.clientHeight-35;
      if (keyboard && event.relatedTarget !== finder && !info.contains(event.relatedTarget) && view.zoom > 1 && atEdge) {
        camera.update(board.centered(entry,view.zoom));
      }
    }
    if (keyboard) highlight(entry);
  });
  button.addEventListener('blur', () => { if (hover === entry) highlight(); });
  group.append(button);
  return entry;
}

// Labels are native buttons. The rest of each region follows the glass.
function targetAt(event) {
  return items.find(item => item.button.contains(event.target)) || board.at(event);
}
scene.addEventListener('pointermove', event => {
  if (info.hidden && event.pointerType === 'mouse' && !camera?.dragging()) highlight(targetAt(event));
});
scene.addEventListener('pointerleave', () => highlight());
scene.addEventListener('click', event => {
  if (!dialog.open || event.target.closest('button')) return;
  // In a close-up the glass fills the screen. Leave its unlabeled areas
  // free for dismissal, while a neighboring name opens that card directly.
  const target = info.hidden && board.at(event);
  if (target) target.button.click();
  else if (current || tour) leaveCard();
});

dialog.addEventListener('click', event => {
  if (!info.hidden && !event.target.closest('button, select, .map-info, .map-scene')) leaveCard();
});

function render(system, {part = 0, journey, smooth = false} = {}) {
  const opening = info.hidden;
  const leavingTour = tour && !system && !journey;
  if (!current && !tour && (system || journey)) {
    overview = board.camera();
    if (system && system.id !== 'hub') returnID = system.id;
  }
  if (system && tour) returnTour = tourHash(tour);
  if (!system) returnTour = undefined;
  resume.hidden = !returnTour;
  current = system;
  tour = journey;
  hover = undefined;
  showPreview();
  scene.removeAttribute('data-hover');
  info.hidden = !system && !tour;
  panel.toggleAttribute('data-detail', !info.hidden);
  panel.toggleAttribute('data-tour', !!tour);
  for (const item of items) item.button.tabIndex = info.hidden && item.id === returnID ? 0 : -1;
  close.setAttribute('aria-label', tour ? 'Close tour' : 'Close system details');
  player.start(tour);
  if (system) {
    info.querySelector('.map-serial span').textContent = system.id === 'hub'
      ? 'DeepORG / Example' : 'DeepORG / System ' + number(systemIDs.indexOf(system.id));
    info.querySelector('h2').textContent = system.title;
    info.querySelector('.map-summary').textContent = system.summary;
    info.querySelector('.map-guide a').replaceWith(system.guide.cloneNode(true));
    selectPart(part);
  }
  info.scrollTop = 0;
  layout(smooth);
  if (info.hidden) {
    camera.update(overview, smooth);
    const target = leavingTour ? tourFinder : items.find(i => i.id === returnID).button;
    target.focus({preventScroll:true});
  } else {
    const target = tour ? info.querySelector('[data-play-tour]') : close;
    target.focus({preventScroll:true});
    if (smooth && !paused && !reduced.matches && !opening) {
      // Keep the shell solid when switching tiles or leaving a tour.
      info.querySelector('.map-part').animate(
        [{opacity:.65}, {opacity:1}],
        {duration:170, easing:'ease-out'});
    }
  }
}

// Examples share a history entry with their system. Keep the map usable
// if a browser limits history updates or embeds it in a restricted frame.
function setFragment(hash, replace = false) {
  if (location.hash === hash) return;
  try {
    if (replace) history.replaceState(null, '', hash);
    else history.pushState(null, '', hash);
  } catch (error) {
    if (error.name !== 'SecurityError') throw error;
  }
}

function navigate(id) {
  setFragment('#map-' + id);
  render(byID.get(id), {smooth:true});
}

function startTour(hash, trigger) {
  const journey = tourAt(tours,hash);
  if (!journey) return;
  openFull(trigger);
  setFragment(hash);
  render(undefined, {journey, smooth:true});
}

function leaveCard() {
  setFragment('#full-map', true);
  render(undefined, {smooth:true});
}

function locate(id) {
  const item = items.find(item => item.id === id);
  if (!item) return;
  const level = scene.clientWidth <= 512 ? 4 : 2.5;
  camera.update(board.centered(item,level),true);
  item.button.focus({preventScroll:true});
  highlight(item);
}

function openFull(trigger) {
  if (dialog.open) return;
  opener = trigger;
  root.style.minHeight = root.offsetHeight + 'px';
  dialog.append(panel);
  panel.setAttribute('data-expanded','');
  for (const item of items) item.button.tabIndex = item.id === returnID ? 0 : -1;
  launch.hidden = true;
  scene.querySelector('.map-plane').inert = false;
  expand.textContent = 'Close full map';
  dialog.showModal();
  layout();
  finder.focus({preventScroll:true});
}

function launchMap(event) {
  if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  event.preventDefault();
  highlight();
  openFull(event.currentTarget);
  setFragment('#full-map');
}

function closeFull(updateHash = true) {
  if (!dialog.open) return;
  if (updateHash) setFragment(opener && opener === hero ? location.pathname + location.search : '#system-map', true);
  overview = home;
  if (current || tour) render();
  camera.update(home);
  dialog.close();
  root.insertBefore(panel, dialog);
  root.style.minHeight = '';
  panel.removeAttribute('data-expanded');
  scene.querySelector('.map-plane').inert = true;
  launch.hidden = false;
  expand.textContent = 'Open full map';
  layout();
  (opener || launch).focus({preventScroll:true});
  if (!opener && updateHash) root.scrollIntoView({block:'center'});
}

function fromHash() {
  const journey = tourAt(tours,location.hash);
  const [, id, target] = /^#map-([a-z]+)(?:-([a-z]+))?$/.exec(location.hash) || [];
  const system = byID.get(id);
  const legacy = {'#systems-agents':'rl', '#systems-operations':'metrics', '#systems-data':'catalog'};
  const destination = legacy[location.hash];
  if (!journey && !system && !destination && location.hash !== '#full-map') return closeFull(false);
  openFull();
  const part = target ? Math.max(0, system?.parts.findIndex(item => item.id === target || item.alias === target) ?? 0) : 0;
  if (system || journey || current || tour) render(system, {part, journey});
  if (destination) locate(destination);
}

launch.addEventListener('click', launchMap);
expand.addEventListener('click', event => dialog.open ? closeFull() : launchMap(event));
close.addEventListener('click', leaveCard);
resume.addEventListener('click', () => startTour(returnTour));
info.querySelector('[data-prev]').addEventListener('click', () => choosePart(selected - 1));
info.querySelector('[data-next]').addEventListener('click', () => choosePart(selected + 1));
info.addEventListener('keydown', event => {
  if (!current || event.altKey || event.metaKey || event.ctrlKey) return;
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
  event.preventDefault();
  choosePart(selected + (event.key === 'ArrowLeft' ? -1 : 1));
});
related.addEventListener('click', () => navigate(tour ? tour.steps[tour.index].id : current.parts[selected].id));
// One Tab stop for the map. Arrow keys move spatially, panning on focus.
group.addEventListener('keydown', event => {
  if (current || tour) return;
  if (!event.key.startsWith('Arrow') || event.altKey || event.metaKey || event.ctrlKey) return;
  const horizontal = event.key === 'ArrowRight' || event.key === 'ArrowLeft';
  const sign = event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : -1;
  const origin = event.target;
  let next, best = Infinity;
  for (const {button} of items) {
    if (!button || button === origin) continue;
    const dx = parseFloat(button.style.left) - parseFloat(origin.style.left);
    const dy = parseFloat(button.style.top) - parseFloat(origin.style.top);
    const along = sign * (horizontal ? dx : dy);
    const across = Math.abs(horizontal ? dy : dx);
    const score = along + 2 * across;
    if (along > 0 && across <= along && score < best) {
      next = button;
      best = score;
    }
  }
  if (next) {
    event.preventDefault();
    next.focus({preventScroll:true});
  }
});
panel.addEventListener('keydown', event => {
  if (!dialog.open) return;
  if (event.key !== 'Escape') {
    if (current || tour || event.target.tagName === 'SELECT' || event.ctrlKey || event.metaKey || event.altKey) return;
    // Keep the focused system in view even when it is near the rim.
    const item = items.find(item => item.button === event.target);
    if (event.key === '+' || event.key === '=') camera.step(1.5, item);
    else if (event.key === '-') camera.step(1/1.5, item);
    else if (event.key === '0') camera.update(home, true);
    else return;
    event.preventDefault();
    if (item) highlight(item);
    return;
  }
  event.preventDefault();
  if (current || tour) leaveCard();
  else closeFull();
});
dialog.addEventListener('cancel', event => {
  event.preventDefault();
  if (current || tour) leaveCard();
  else closeFull();
});

if (board) {
  hero?.addEventListener('click', launchMap);
  camera = enableCamera(panel,board,() => highlight());
  root.querySelectorAll('.map-intro a').forEach(link => link.addEventListener('click', event => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    startTour(link.hash,link);
  }));
  tourFinder.addEventListener('change', () => {
    startTour('#journey-' + tourFinder.value);
    tourFinder.value = '';
  });
  finder.addEventListener('change', () => {
    if (current || tour) navigate(finder.value);
    else locate(finder.value);
    finder.value = '';
  });
  index.hidden = true;
  panel.hidden = false;
  setPaused(paused, true);
  motion.addEventListener('click', () => setPaused(!paused));
  reduced.addEventListener('change', () => setPaused(reduced.matches, true));
  window.addEventListener('hashchange', fromHash);
  layout();
  fromHash();
  new ResizeObserver(() => {
    // Moving the canvas into a dialog can notify again even when the
    // layout has already been measured. Don't interrupt a camera move.
    if (scene.clientWidth !== lastWidth || scene.clientHeight !== lastHeight) layout();
  }).observe(scene);
}
