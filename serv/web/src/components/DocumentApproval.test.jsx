import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { ApprovalCard } from "./ApprovalCard";

const approval = {id:"apr_doc_maintenance_123",hash:"123",preview:{kind:"document",id:"orders",revision:4}};
const before = {id:"orders",title:"Monthly orders",revision:4,blocks:[{id:"intro",text:"Old note"}]};
const after = {...before,revision:5,blocks:[{id:"intro",text:"New note"}]};

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it("shows the pinned edit and approves through the existing decision handler", async () => {
  const user = userEvent.setup();
  const decide = vi.fn(async () => ({status:"executed"}));
  const fetch = vi.fn(async () => Response.json({hash:"123",before,after}));
  vi.stubGlobal("fetch",fetch);
  render(<ApprovalCard approval={approval} onDecision={decide} />);
  expect(await screen.findByText(/Old note/)).toBeVisible();
  expect(screen.getByText(/New note/)).toBeVisible();
  expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({action:"proposal",id:"orders",revision:4,approval_id:approval.id});
  await user.click(screen.getByText("Approve edit"));
  expect(decide).toHaveBeenCalledWith("approve");
  expect(screen.getByRole("status")).toHaveTextContent("revision 5");
  expect(screen.queryByText(/Old note/)).toBeNull();
});

it("can reject but never approve a mismatched preview", async () => {
  const decide = vi.fn(async () => ({status:"rejected"}));
  vi.stubGlobal("fetch",vi.fn(async () => Response.json({hash:"wrong",before,after})));
  render(<ApprovalCard approval={approval} onDecision={decide} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("no longer available");
  expect(screen.getByText("Approve edit")).toBeDisabled();
  expect(screen.queryByText(/New note/)).toBeNull();
  await userEvent.click(screen.getByText("Reject"));
  expect(decide).toHaveBeenCalledWith("reject");
});

it("reviews the changed addresses and notes in one proposal without hiding changed metadata", async () => {
  const sheet = {id:"inputs",kind:"spreadsheet",title:"Orders",sheet:{cells:{A1:4,B1:"=A1*2"}}};
  const second = {id:"other",kind:"spreadsheet",sheet:{cells:{A1:1}}};
  vi.stubGlobal("fetch",vi.fn(async()=>Response.json({hash:"123",
    before:{...before,blocks:[...before.blocks,sheet,second]},
    after:{...after,blocks:[...after.blocks,{...sheet,sheet:{cells:{A1:8,B1:"=A1*2",C1:-3}}},
      {...second,sheet:{...second.sheet,formats:{A1:"percent"}}}]},
  })));
  const decide = vi.fn(async()=>({status:"executed"}));
  render(<ApprovalCard approval={approval} onDecision={decide}/>);
  expect(await screen.findByText("Orders · inputs!A1")).toBeVisible();
  expect(screen.getByText("Orders · inputs!C1")).toBeVisible();
  expect(screen.getByText(/New note/)).toBeVisible();
  expect(screen.getByText(/percent/)).toBeVisible();
  expect(screen.queryByText(/=A1/)).toBeNull();
  await userEvent.click(screen.getByText("Approve edit"));
  expect(decide).toHaveBeenCalledTimes(1);
});
