import React, { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MessageScroller, MessageScrollerItem } from "./message-scroller";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function transcript(ids, pending = false) {
  return (
    <MessageScroller pending={pending}>
      {ids.map(id => <MessageScrollerItem id={id} key={id}>Message {id}</MessageScrollerItem>)}
    </MessageScroller>
  );
}

function setup() {
  let resize;
  const disconnect = vi.fn();
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback) { resize = () => act(callback); }
    observe() {}
    disconnect = disconnect;
  });
  const rendered = render(transcript([3, 4]));
  const view = screen.getByRole("region", { name: "Messages" });
  Object.defineProperties(view, {
    clientHeight: { value: 200 },
    scrollHeight: { value: 600, writable: true },
    scrollTop: { get() { return this.top; }, set(y) { this.top = Math.min(y, this.scrollHeight - this.clientHeight); } },
  });
  resize();
  return { ...rendered, view, resize, disconnect };
}

it("follows a growing reply until the reader scrolls away and resumes on request", () => {
  const { view, resize, unmount, disconnect } = setup();
  expect(view.scrollTop).toBe(400);
  view.scrollHeight = 660;
  // The scroll event from the previous write can arrive after content grows.
  fireEvent.scroll(view);
  resize();
  expect(view.scrollTop).toBe(460);
  fireEvent.scroll(view, { target: { scrollTop: 160 } });
  view.scrollHeight = 850;
  resize();
  expect(view.scrollTop).toBe(160);
  fireEvent.click(screen.getByRole("button", { name: "Jump to latest" }));
  expect(view.scrollTop).toBe(650);
  expect(view).toHaveFocus();
  expect(screen.queryByRole("button")).toBeNull();
  unmount();
  expect(disconnect).toHaveBeenCalledOnce();
});

it("starts welcome prompts at the top and resumes following the first reply", () => {
  const { view, rerender } = setup();
  rerender(<MessageScroller empty>Welcome</MessageScroller>);
  expect(view.scrollTop).toBe(0);
  fireEvent.scroll(view, { target: { scrollTop: 40 } });
  expect(screen.queryByRole("button")).toBeNull();
  rerender(transcript([1]));
  expect(view.scrollTop).toBe(400);
});

it("keeps the same row in view when older history is prepended", () => {
  const { view, resize, rerender } = setup();
  const first = screen.getByText("Message 3");
  Object.defineProperty(first, "offsetTop", { value: 60, writable: true });
  resize();
  fireEvent.scroll(view, { target: { scrollTop: 10 } });
  rerender(transcript([1, 2, 3, 4]));
  first.offsetTop = 450;
  view.scrollHeight = 990;
  resize();
  expect(view.scrollTop).toBe(400);
  // Newly visible rows replace their estimated heights on a later frame.
  first.offsetTop = 510;
  view.scrollHeight = 1050;
  fireEvent.scroll(view);
  resize();
  expect(view.scrollTop).toBe(460);
  rerender(transcript([1, 2, 3, 4, 5], true));
  expect(view.scrollTop).toBe(850);
});

it("restores a saved row and offset, then clears the position on jumping to latest", () => {
  const key = "test-thread-scroll";
  const { view, resize, rerender, unmount } = setup();
  const row = screen.getByText("Message 3");
  Object.defineProperties(row, {
    offsetTop: { value: 60 },
    offsetHeight: { value: 132 },
  });
  rerender(
    <MessageScroller positionKey={key} restore={{ seq: 3, offset: 19 }}>
      {[3, 4].map(id => <MessageScrollerItem id={id} seq={id} key={id}>Message {id}</MessageScrollerItem>)}
    </MessageScroller>,
  );
  expect(view.scrollTop).toBe(79);
  fireEvent.scroll(view, { target: { scrollTop: 95 } });
  resize();
  fireEvent(window, new Event("pagehide"));
  expect(JSON.parse(localStorage.getItem(key))).toEqual({ seq: 3, offset: 35 });
  fireEvent.click(screen.getByRole("button", { name: "Jump to latest" }));
  expect(view.scrollTop).toBe(400);
  unmount();
  expect(localStorage.getItem(key)).toBeNull();
});
