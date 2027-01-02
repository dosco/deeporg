import { systemIDs } from './map-cells.js';
import { enableCamera, home } from './map-camera.js';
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
const back = panel.querySelector('[data-back]');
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
let current, items, hover, selected;
let returnID = 'plans';
let camera;
let paused = reduced.matches;
const number = i => String(i + 1).padStart(2, '0');

function setPaused(value, immediate = false) {
  paused = value;
  if (paused) player.pause();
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
  if (tour) return;
  if (item === hover) return;
  hover = item;
  scene.toggleAttribute('data-hover',!!item);
  board.highlight(hover || items[selected], !!hover);
  showPreview(current ? null : hover);
}

function layout() {
  board.layout(items, current, tour);
  if (!tour) board.highlight(hover || items[selected], !!hover);
}

function selectPart(i) {
  selected = i;
  const part = current.parts[i];
  current.parts.forEach((_, n) => items[n].button.setAttribute('aria-pressed', n === i));
  info.querySelector('h3').textContent = part.name;
  info.querySelector('.map-part-nav span').textContent = 'Capability ' + number(i) + ' / ' + number(current.parts.length - 1);
  info.querySelector('.map-part p').textContent = part.text;
  related.querySelector('span').textContent = 'Explore ' + byID.get(part.id).name;
  board.highlight(items[i], items[i] === hover);
}

function choosePart(i) {
  selectPart(i);
  setFragment('#map-' + current.id + '-' + items[i].id, true);
}

function node(item, i) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'map-node';
  const label = document.createElement('span');
  const title = document.createElement('b');
  title.textContent = item.title || item.name;
  label.append(title);
  label.dataset.number = number(current ? i : systemIDs.indexOf(item.id));
  button.setAttribute('aria-label', label.textContent);
  button.append(label);
  if (!current) button.setAttribute('aria-description', item.summary);
  button.addEventListener('click', () => {
    if (!current) return navigate(item.id);
    choosePart(i);
    if (info.getBoundingClientRect().top >= scene.getBoundingClientRect().bottom - 1) {
      info.scrollIntoView({block:'nearest'});
    }
  });
  const entry = { ...item, button };
  button.addEventListener('focus', event => {
    const keyboard = button.matches(':focus-visible');
    if (!current && !tour) {
      for (const item of items) item.button.tabIndex = item === entry ? 0 : -1;
      const view = board.camera();
      const x = parseFloat(button.style.left), y = parseFloat(button.style.top);
      const atEdge = x < 75 || x > scene.clientWidth-75 || y < 35 || y > scene.clientHeight-35;
      if (keyboard && event.relatedTarget !== finder && view.zoom > 1 && atEdge) {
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
  if (event.pointerType === 'mouse' && !camera?.dragging()) highlight(targetAt(event));
});
scene.addEventListener('pointerleave', () => highlight());
scene.addEventListener('click', event => {
  if (!event.target.closest('button')) targetAt(event)?.button.click();
});

function render(system, focus = false, part = 0, journey) {
  // Following links between cards leaves the camera on the original system.
  // Restore its tab stop as well as its position when the visitor returns.
  const leavingTour = !system && !journey ? tour : undefined;
  if (system && !current) {
    returnTour = tour && tourHash(tour);
    if (!tour && system.id !== 'hub') returnID = system.id;
  }
  if (!system) returnTour = undefined;
  tour = journey;
  current = system;
  hover = selected = undefined;
  showPreview();
  panel.toggleAttribute('data-detail', !!(system || tour));
  panel.toggleAttribute('data-tour', !!tour);
  back.querySelector('b').textContent = returnTour ? 'Back to tour' : 'All systems';
  info.querySelector('[data-close]').setAttribute('aria-label', tour ? 'Close tour' : 'Close system details');
  group.replaceChildren();
  scene.removeAttribute('data-hover');
  group.setAttribute('aria-label', system ? system.title + ' capabilities' : 'All systems');
  items = (system ? system.parts : systemIDs.map(id => byID.get(id))).map(node);
  if (!system) {
    for (const item of items) item.button.tabIndex = item.id === returnID ? 0 : -1;
  }
  info.hidden = !system && !tour;
  if (system) {
    info.querySelector('.map-serial span').textContent = system.id === 'hub'
      ? 'DeepORG / Example' : 'DeepORG / System ' + number(systemIDs.indexOf(system.id));
    info.querySelector('h2').textContent = system.title;
    info.querySelector('.map-summary').textContent = system.summary;
    info.querySelector('.map-guide a').replaceWith(system.guide.cloneNode(true));
    selected = part;
  }
  layout();
  player.start(tour);
  if (system) selectPart(part);
  if (focus) {
    const target = tour ? info.querySelector('[data-play-tour]')
      : leavingTour ? (dialog.open ? tourFinder : root.querySelector('.map-intro a[href="#journey-' + leavingTour.id + '"]'))
      : (system ? items[part] : items.find(i => i.button.tabIndex === 0))?.button;
    target?.focus({preventScroll:true});
    reveal();
    // On a stacked layout the tour links sit above the panel. Keep the
    // returning focus below the site's sticky header.
    if (leavingTour && !dialog.open) target?.scrollIntoView({block:'nearest'});
    if (!paused && !reduced.matches) {
      scene.animate([
        { opacity: .25, transform: system ? 'scale(.94)' : 'scale(1.04)' },
        { opacity: 1, transform: 'scale(1)' },
      ], { duration: 310, easing: 'cubic-bezier(.2,.7,.3,1)' });
      if (system || tour) info.animate([
        {opacity:0, transform:'translateX(-12px)'}, {opacity:1, transform:'translateX(0)'},
      ], {duration:300, easing:'ease-out'});
    }
  }
}

function reveal() {
  if (dialog.open) dialog.scrollTop = 0;
  else panel.scrollIntoView({block: panel.offsetHeight > innerHeight - 80 ? 'start' : 'center'});
}

// Only entering or leaving a system adds a Back step. The current
// capability is still shareable. Keep the map usable if a browser limits
// repeated history updates or embeds the page in a restricted frame.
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
  setFragment(id ? '#map-' + id : '#system-map');
  const target = !current && !tour && items.find(item => item.id === id);
  if (target && location.hash === '#map-' + id && !paused && !reduced.matches) {
    // Move into the selected territory before revealing the four details.
    const origin = target.button.style.left + ' ' + target.button.style.top;
    const flight = scene.querySelector('.map-plane').animate([
      {opacity:1, transform:'scale(1)', transformOrigin:origin},
      {opacity:.1, transform:'scale(1.75)', transformOrigin:origin},
    ], {duration:190, easing:'ease-in'});
    flight.onfinish = () => {
      if (location.hash === '#map-' + id && !current) render(byID.get(id),true);
    };
  } else render(byID.get(id),true);
}

function startTour(hash) {
  const journey = tourAt(tours,hash);
  if (!journey) return;
  setFragment(hash);
  render(undefined,true,0,journey);
}

function leaveCard() {
  if (returnTour) startTour(returnTour);
  else navigate();
}

function locate(id) {
  const item = items.find(item => item.id === id);
  if (!item) return;
  const level = scene.clientWidth <= 512 ? 4 : 2.5;
  camera.update(board.centered(item,level),true);
  item.button.focus({preventScroll:true});
  highlight(item);
  // On phones the finder can be on screen while the map is below the fold.
  if (!dialog.open) panel.scrollIntoView({block:'nearest'});
}

function fromHash() {
  const journey = tourAt(tours,location.hash);
  if (journey) {
    render(undefined,false,0,journey);
    reveal();
    return;
  }
  const [, id, target] = /^#map-([a-z]+)(?:-([a-z]+))?$/.exec(location.hash) || [];
  const system = byID.get(id);
  const part = target ? Math.max(0, system?.parts.findIndex(item => item.id === target || item.alias === target) ?? 0) : 0;
  if (!items || tour || system !== current || (system && selected !== part)) render(system, false, part);
  // Preserve bookmarks to the former tabs as destinations on this map.
  const legacy = {'#systems-agents':'rl', '#systems-operations':'metrics', '#systems-data':'catalog'};
  if (legacy[location.hash]) locate(legacy[location.hash]);
  if (system || legacy[location.hash]) reveal();
}

function toggleExpanded() {
  if (dialog.open) {
    dialog.close();
    root.insertBefore(panel, dialog);
    root.style.minHeight = '';
  } else {
    root.style.minHeight = root.offsetHeight + 'px';
    dialog.append(panel);
    dialog.showModal();
  }
  panel.toggleAttribute('data-expanded', dialog.open);
  expand.textContent = dialog.open ? 'Close full map' : 'Full map';
  expand.focus({preventScroll:true});
  if (!dialog.open) reveal();
}

back.addEventListener('click', leaveCard);
info.querySelector('[data-close]').addEventListener('click', leaveCard);
info.querySelector('[data-prev]').addEventListener('click', () => choosePart((selected + items.length - 1) % items.length));
info.querySelector('[data-next]').addEventListener('click', () => choosePart((selected + 1) % items.length));
related.addEventListener('click', () => navigate(tour ? tour.steps[tour.index].id : current.parts[selected].id));
expand.addEventListener('click', toggleExpanded);
// One Tab stop for the map. Arrow keys move spatially, panning on focus.
group.addEventListener('keydown', event => {
  if (tour) return;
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
  if (dialog.open) toggleExpanded();
  else if (current || tour) leaveCard();
  else camera.update(home,true);
});
dialog.addEventListener('cancel', event => {
  event.preventDefault();
  toggleExpanded();
});

if (board) {
  camera = enableCamera(panel,board,() => highlight());
  root.querySelectorAll('.map-intro a').forEach(link => link.addEventListener('click', event => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    startTour(link.hash);
  }));
  tourFinder.addEventListener('change', () => {
    startTour('#journey-' + tourFinder.value);
    tourFinder.value = '';
  });
  finder.addEventListener('change', () => {
    locate(finder.value);
    finder.value = '';
  });
  index.hidden = true;
  panel.hidden = false;
  setPaused(paused, true);
  motion.addEventListener('click', () => setPaused(!paused));
  reduced.addEventListener('change', () => setPaused(reduced.matches, true));
  window.addEventListener('hashchange', fromHash);
  fromHash();
  new ResizeObserver(layout).observe(scene);
}
