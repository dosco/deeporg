// Hugo also publishes these steps as a linked list for readers without JS.
export function readTours(index) {
  return new Map(Array.from(index.querySelectorAll('.map-script'), element => {
    const id = element.id.slice('journey-'.length);
    const steps = Array.from(element.querySelectorAll('li'), li => ({
      id: li.querySelector('a').hash.slice('#map-'.length),
      text: li.querySelector('span').textContent,
    }));
    const example = element.querySelector('.map-example');
    return [id, {id, steps, example, name:element.dataset.name, title:element.querySelector('h3').textContent}];
  }));
}

export function tourHash(tour) {
  return '#journey-' + tour.id + (tour.index ? '-' + (tour.index + 1) : '');
}

export function tourAt(tours, hash) {
  const [, id, step] = /^#journey-([a-z]+)(?:-(\d+))?$/.exec(hash) || [];
  const tour = tours.get(id);
  if (!tour) return;
  const index = step > 0 && step <= tour.steps.length ? Number(step)-1 : 0;
  return {...tour, index, elapsed:0, running:false};
}

// Count only visible time. Manual navigation always stops autoplay.
const stepSeconds = 10;
export function advanceTour(tour, seconds) {
  if (!tour.running) return false;
  tour.elapsed += seconds;
  if (tour.elapsed < stepSeconds) return false;
  tour.elapsed = 0;
  tour.index++;
  if (tour.index === tour.steps.length-1) tour.running = false;
  return true;
}

export function tourControls(info, systems, {onStep, finish, resume}) {
  const track = info.querySelector('.map-track');
  const play = info.querySelector('[data-play-tour]');
  const prev = info.querySelector('[data-rewind]');
  const next = info.querySelector('[data-continue]');
  const heading = info.querySelector('h3');
  const related = info.querySelector('[data-related]');
  const example = info.querySelector('[data-example]');
  let tour;

  function progress() {
    const fraction = (tour.index + tour.elapsed/stepSeconds) / (tour.steps.length-1);
    track.style.setProperty('--complete', (fraction*100).toFixed(2) + '%');
  }

  function clearExample() {
    if (example.hidden) return;
    example.before(related);
    related.removeAttribute('aria-label');
    example.replaceChildren();
    example.hidden = true;
  }

  function show() {
    const {steps,index} = tour;
    const last = index === steps.length-1;
    const system = systems.get(steps[index].id);
    info.querySelector('.map-part-nav span').textContent = 'Step ' + (index+1) + ' / ' + steps.length;
    // On the last step the system name opens its card, leaving the usual
    // action row for the example without moving the playback controls.
    if (last) {
      heading.replaceChildren(related);
      related.setAttribute('aria-label', 'Explore ' + system.name);
      example.replaceChildren(tour.example.cloneNode(true));
      example.hidden = false;
    } else {
      clearExample();
      heading.textContent = system.name;
    }
    related.querySelector('span').textContent = last ? system.name : 'Explore ' + system.name;
    info.querySelector('.map-part p').textContent = steps[index].text;
    Array.from(track.children).forEach((button,i) => {
      button.setAttribute('aria-current', i === index ? 'step' : 'false');
      button.toggleAttribute('data-done', i < index);
    });
    prev.disabled = !index;
    next.textContent = last ? 'Finish tour' : 'Next step →';
    play.textContent = tour.running ? 'Pause tour' : last ? 'Replay tour' : 'Play tour';
    play.toggleAttribute('data-running', tour.running);
    progress();
    onStep(system.id);
  }

  function select(index) {
    if (index < 0 || index >= tour.steps.length) return;
    tour.running = false;
    tour.elapsed = 0;
    tour.index = index;
    show();
  }

  function start(value) {
    tour = value;
    // Leave the outgoing text and controls intact during the short fade.
    if (info.hidden) return;
    info.toggleAttribute('data-tour', !!tour);
    track.hidden = !tour;
    info.querySelector('.map-player').hidden = !tour;
    track.replaceChildren();
    clearExample();
    if (!tour) return;
    track.style.setProperty('--rail', (100 - 100/tour.steps.length) + '%');
    info.querySelector('.map-serial span').textContent = 'DeepORG / ' + tour.name;
    info.querySelector('h2').textContent = tour.title;
    tour.steps.forEach((step,i) => {
      const button = document.createElement('button');
      button.type = 'button';
      button.setAttribute('aria-label', 'Step ' + (i+1) + ', ' + systems.get(step.id).name);
      button.addEventListener('click', () => select(i));
      track.append(button);
    });
    show();
  }

  prev.addEventListener('click', () => select(tour.index-1));
  next.addEventListener('click', () => {
    if (tour.index === tour.steps.length-1) finish();
    else select(tour.index+1);
  });
  play.addEventListener('click', () => {
    if (tour.index === tour.steps.length-1) select(0);
    tour.running = !tour.running;
    if (tour.running) resume();
    show();
  });
  info.addEventListener('keydown', event => {
    if (!tour || event.altKey || event.metaKey || event.ctrlKey) return;
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
    event.preventDefault();
    select(tour.index + (event.key === 'ArrowRight' ? 1 : -1));
    track.children[tour.index].focus({preventScroll:true});
  });

  return {
    start,
    tick(seconds) {
      if (!tour?.running) return;
      if (advanceTour(tour,seconds)) show();
      else progress();
    },
    pause() { if (tour?.running) { tour.running = false; show(); } },
  };
}
