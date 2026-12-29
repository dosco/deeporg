import React from "react";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { HistoryTrack } from "./DocumentHistoryTrack";
import { historyIndex, version } from "./documentTimeline";

afterEach(()=>{cleanup();vi.unstubAllGlobals();});

it("indexes a long history without allocating an entry per edit and keeps snapshots in server order",()=>{
  const reports=[{id:"first",revision:2},{id:"second",revision:2},{id:"latest",revision:9999}];
  const index=historyIndex(10000,reports);
  expect(index.length).toBe(10003);
  expect([0,1,2,3,4,10000,10001,10002].map(i=>index.at(i).key))
    .toEqual(["r1","r2","first","second","r3","r9999","latest","r10000"]);
  for (const i of [0,1,2,3,4,10000,10001,10002]) expect(index.indexOf(index.at(i))).toBe(i);
});

function strip(){
  const timeline={head:10000,reports:[],index:historyIndex(10000,[]),read:vi.fn()};
  const jump=vi.fn();
  const props={timeline,current:version(10000),onJump:jump};
  const ui=render(<HistoryTrack {...props}/>);
  const ticks=screen.getByRole("group",{name:"History points"});
  const rail=ticks.parentElement;
  Object.defineProperties(rail,{scrollWidth:{value:240000},clientWidth:{value:216}});
  rail.getBoundingClientRect=()=>({left:0,width:216});
  return {timeline,jump,rail,buttons:within(ticks),disable:()=>ui.rerender(<HistoryTrack {...props} disabled/>)};
}

it("seeks directly by keyboard, fetches only the hovered label and opens that version",async()=>{
  const user=userEvent.setup(), {buttons,timeline,jump}=strip();
  expect(buttons.getAllByRole("button").length).toBeLessThan(22);
  buttons.getByRole("button",{name:"Version 10000"}).focus();
  await user.keyboard("{Home}{ArrowRight}");
  expect(buttons.getByRole("button",{name:"Version 2"})).toHaveFocus();
  expect(await screen.findByRole("tooltip")).toHaveTextContent("Version 2");
  await vi.waitFor(()=>expect(timeline.read).toHaveBeenCalledWith({before_revision:3},expect.any(AbortSignal)));
  expect(timeline.read).toHaveBeenCalledTimes(1);
  expect(jump).not.toHaveBeenCalled();
  await user.keyboard("{Enter}");
  expect(jump).toHaveBeenCalledWith(version(2));
  await user.keyboard("{End}");
  expect(buttons.getByRole("button",{name:"Version 10000"})).toHaveFocus();
});

it("moves under a stationary pointer, reverses, and stops on center, exit and disable",()=>{
  let frame;
  vi.stubGlobal("requestAnimationFrame",fn=>{frame=fn;return 1;});
  vi.stubGlobal("cancelAnimationFrame",()=>{frame=null;});
  const {rail,disable,jump}=strip();
  const move=x=>fireEvent.pointerMove(rail,{pointerType:"mouse",clientX:x});
  const advance=()=>{
    const start=performance.now();
    for (let i=0;i<8;i++) act(()=>frame(start+850+i*20));
  };
  const start=rail.scrollLeft;
  move(2);
  advance();
  const old=rail.scrollLeft;
  expect(old).toBeLessThan(start);
  expect(screen.getByRole("tooltip")).toHaveTextContent("Version "+(Math.floor((old+2)/24)+1));
  move(100);
  expect(frame).toBeNull();
  move(210);
  advance();
  expect(rail.scrollLeft).toBeGreaterThan(old);
  fireEvent.pointerLeave(rail);
  expect(frame).toBeNull();
  expect(screen.queryByRole("tooltip")).toBeNull();
  move(1);
  disable();
  expect(frame).toBeNull();
  expect(jump).not.toHaveBeenCalled();
});
