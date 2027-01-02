import assert from 'node:assert/strict';
import test from 'node:test';
import { createCells, drift, spring, systemIDs } from '../assets/js/map-cells.js';
import { home, maxZoom, moveCamera } from '../assets/js/map-camera.js';
import { cloud } from '../assets/js/map-glass.js';
import { advanceClock } from '../assets/js/map-scene.js';
import { connections, placePin } from '../assets/js/map-paths.js';
import { advanceTour, tourAt, tourHash } from '../assets/js/map-tour.js';

test('a hover traces exactly the four destinations from the capability card', () => {
  const ids = ['worlds','engine','learning','training'];
  const source = {id:'rl',parts:ids.map(id => ({id}))};
  assert.deepEqual(connections(source),ids.map(to => ({from:'rl',to,live:true})));
  assert.deepEqual(connections(undefined),[]);
  const pin = {offset:14};
  placePin(pin,80,120,'rl','rl');
  assert.equal(pin.y,134);
  placePin(pin,80,120,'worlds','rl');
  assert.equal(pin.y,106);
});

test('the RL journey closes its loop, stops on return and can reopen at any step', () => {
  const steps = ['worlds','rl','learning','training','worlds'].map(id => ({id}));
  const tours = new Map([['rl',{id:'rl',steps}]]);
  const tour = tourAt(tours,'#journey-rl');
  assert.equal(advanceTour(tour,90),false);
  assert.equal(tour.index,0);
  tour.running = true;
  for (let i=0; i<steps.length-1; i++) {
    const links = connections(undefined,tour);
    assert.equal(links.filter(link => link.done).length,i);
    assert.equal(links.filter(link => link.live).length,1);
    assert.equal(links[i].from,steps[i].id);
    assert.equal(links[i].to,steps[i+1].id);
    assert.equal(advanceTour(tour,9.5),false);
    assert.equal(advanceTour(tour,.5),true);
    const restored = tourAt(tours,tourHash(tour));
    assert.equal(restored.index,i+1);
    assert.equal(restored.running,false);
  }
  assert.equal(tourHash(tour),'#journey-rl-5');
  assert.ok(connections(undefined,tour).every(link => link.done && !link.live));
  assert.equal(advanceTour(tour,10),false);
  assert.equal(tourAt(tours,'#journey-rl-88').index,0);
  assert.equal(tourAt(tours,'#map-rl'),undefined);
});

test('the permissions tour resumes at the review and finishes at the verified change', () => {
  const steps = ['automation','tasks','inbox','reviews','access'].map(id => ({id}));
  const tours = new Map([['permissions',{id:'permissions',steps}]]);
  const tour = tourAt(tours,'#journey-permissions-3');
  const live = () => connections(undefined,tour).find(link => link.live);
  assert.equal(live().from, 'inbox');
  assert.equal(live().to, 'reviews');
  tour.running = true;
  advanceTour(tour,10);
  assert.equal(live().to, 'access');
  advanceTour(tour,10);
  assert.equal(tourHash(tour),'#journey-permissions-5');
  assert.equal(tour.running,false);
  assert.equal(live(),undefined);

  const pin = {offset:14,halfWidth:25};
  placePin(pin,80,120,'inbox',tour.id);
  assert.equal(pin.y,134);
  placePin(pin,80,120,'reviews',tour.id);
  assert.ok(pin.x < 80-pin.halfWidth);
  assert.equal(pin.y,120);
});

test('all forty systems share one disc with a separate four-part detail view', () => {
  assert.equal(new Set(systemIDs).size, 40);
  assert.ok(systemIDs.includes('rl'));
  const cells = createCells();
  assert.equal(cells.length, systemIDs.length);
  assert.equal(createCells(true).length, 4);
  for (const cell of cells) {
    assert.ok(area(cell) > .04, systemIDs[cell.id]);
    const [x,y] = cell.center;
    assert.ok(Math.hypot(x,y) < 1);
    for (const other of cells) {
      const cost = c => (x-c.x)**2 + (y-c.y)**2 - c.weight;
      assert.ok(cost(cell) <= cost(other));
    }
  }
});

test('zoom preserves the pointer location, including a moving pinch midpoint', () => {
  const from = {x:.3,y:-.25}, to = {x:-.1,y:.1};
  const start = moveCamera(home,1.5,from);
  const end = moveCamera(start,2.5,from,to);
  for (const key of ['x','y']) {
    assert.ok(Math.abs(start[key]+from[key]/start.zoom-from[key]) < 1e-12);
    assert.ok(Math.abs(end[key]+to[key]/end.zoom-from[key]) < 1e-12);
  }
  const pan = moveCamera(end, end.zoom, to, from);
  assert.equal(pan.zoom, end.zoom);
  assert.ok(Math.abs(pan.x + from.x/pan.zoom - from.x) < 1e-12);
  const limit = moveCamera(pan,100,{x:100,y:100});
  assert.equal(limit.zoom,maxZoom);
  assert.ok(Math.hypot(limit.x,limit.y) < 1);
  assert.deepEqual(moveCamera(limit,.5),home);
});

function area(cell) {
  const points = cell.polygon;
  return points.reduce((sum,[x,y],i) => {
    const [u,v] = points[(i+1)%points.length];
    return sum + (x*v-u*y)/2;
  },0);
}

test('the glass rim tracks the contour over a full rotation', () => {
  for (let time = 0; time < 140; time += .75) {
    const shape = cloud(time);
    for (let a = 0; a < 2*Math.PI; a += .1) {
      const x = Math.cos(a), y = Math.sin(a), r = shape.radius(x,y);
      assert.ok(Math.abs(shape.field(r*x,r*y)) < 1e-12);
      assert.ok(Math.abs(r*x) < .5/.433 && Math.abs(r*y) < .485/.418);
    }
  }
});

test('all hover targets keep their neighbors and share the entire surface', () => {
  for (const [detail,rx,ry] of [
    [false,125,154], [false,450,341], [false,2200,1667], [true,125,104],
  ]) {
    const cells = createCells(detail);
    const fullArea = cells.reduce((sum,c) => sum+area(c),0);
    assert.ok(Math.abs(fullArea-Math.PI) < .002);
    for (let t = 0; t < 140; t += 3.17) {
      assert.equal(drift(cells,t,rx,ry),1);
      const original = cells.map(area);
      for (const cell of cells) {
        const [x,y] = cell.anchorPos;
        assert.ok(Math.hypot(rx*(cell.x-x),ry*(cell.y-y)) <= 16);
        cell.hover = 1;
        assert.equal(drift(cells,t,rx,ry),1, 'no topology correction needed');
        assert.ok(Math.abs(cells.reduce((sum,c) => sum+area(c),0)-fullArea) < 1e-10);
        const gain = area(cell)/original[cell.id]-1;
        assert.ok(gain > .045 && gain < .08, 'gentle area change before projection');
        cell.hover = 0;
      }
    }
  }
});

test('hover settles without overshoot and pause takes 400ms at different frame rates', () => {
  for (const frames of [4,12,24,48]) {
    const clock = {time:0,ramp:1};
    const cell = {hover:0,velocity:0};
    let previous = Infinity;
    for (let i = 0; i < frames; i++) {
      const {time} = clock, {hover} = cell;
      advanceClock(clock,.4/frames,false);
      spring(cell,1,.4/frames);
      assert.ok(cell.hover > hover && cell.hover < 1);
      assert.ok(clock.time > time && clock.time-time < previous);
      previous = clock.time-time;
    }
    assert.ok(Math.abs(clock.time-.2) < 1e-12 && clock.ramp < 1e-12);
    advanceClock(clock,1,false);
    assert.ok(Math.abs(clock.time-.2) < 1e-12);
    advanceClock(clock,1,true);
    assert.ok(Math.abs(clock.time-1) < 1e-12);
  }
});
