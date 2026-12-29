import React from "react";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { DocumentSheet } from "./DocumentSheet";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
const target = { id:"dispatch", revision:2 };
const member = "9191234567891234567";
const note = { id:"intro", kind:"markdown", title:"Handoff", text:"Original briefing" };
function view(role, revision=2, text=note.text) {
  return {
    access:{role,from_revision:2, grant:role==="owner" ? undefined : "key"},
    document:{...target, revision, title:"Operations", blocks:[{...note,text}]},
    head:revision, snapshot:{results:{},execution_id:"test",mode:role==="report"?"frozen":"live"},
    capture:role==="report" ? "pin" : undefined,
  };
}
function mount(role, handle, initial=target) {
  const calls = [];
  vi.stubGlobal("fetch",vi.fn(async (path,opts) => {
    const cmd = opts.body ? JSON.parse(opts.body) : {};
    calls.push(cmd);
    const custom = handle(cmd);
    if (custom) return custom;
    if (cmd.action==="history") return Response.json({head:cmd.revision,captures:[]});
    return Response.json(view(role));
  }));
  render(<DocumentSheet target={initial} writable onSelect={vi.fn()} onClose={vi.fn()}/>);
  return calls;
}
it("uses the reviewed audience version to grant and revoke a precise membership",async () => {
  const user = userEvent.setup();
  const calls = mount("owner",cmd => {
    if (cmd.action==="access") return Response.json({version:"v1",recipients:[]});
    if (cmd.action==="share") return Response.json({version:"v2",recipients:[{grant:"g",member,mode:"editor",revision:2}]});
    if (cmd.action==="revoke") return Response.json({version:"v3",recipients:[]});
  });
  await user.click(await screen.findByRole("button",{name:"Share"}));
  await user.type(await screen.findByLabelText("Teammate email or membership ID"),member);
  await user.selectOptions(screen.getByLabelText("Access"),"editor");
  await user.click(screen.getByText("Grant access"));
  expect(await screen.findByText(/Member 9191234567891234567/)).toBeVisible();
  expect(calls.find(c=>c.action==="share")).toEqual({...target,action:"share",sharing:{version:"v1",mode:"editor",recipient:member}});
  expect(calls).toContainEqual({...target,action:"collaborate"});
  await user.click(screen.getByText("Revoke"));
  expect(await screen.findByText("Access removed.")).toBeVisible();
  expect(calls.at(-1)).toEqual({...target,action:"revoke",sharing:{version:"v2",grant:"g"}});
});
it("opens only the pinned report from the shared list",async () => {
  const user=userEvent.setup();
  const calls=mount("report",cmd => !cmd.action ? Response.json([{...target,capture:"pin",title:"Operations",role:"report"}]):null,{});
  await user.click(await screen.findByText("Operations"));
  expect(await screen.findByText("Original briefing")).toBeVisible();
  expect(calls[1]).toEqual({...target,action:"frozen",capture:"pin"});
  for (const label of ["Share","Share report","Edit in chat","Edit text","Save report","Compare with current data","Refresh"]) expect(screen.queryByText(label)).toBeNull();
  expect(screen.getByText("Previous")).toBeDisabled();
});
it("protects an editor's unsaved text when another member advances the head",async () => {
  const user=userEvent.setup();
  const calls=mount("editor",cmd => {
    if (cmd.action==="status") return Response.json({head:3,access:view("editor").access});
    if (cmd.action==="edit") return Response.json(view("editor",4,"My revision"));
  });
  await user.click(await screen.findByText("Edit text"));
  expect(screen.queryByText("Share")).toBeNull();
  const body=screen.getByLabelText("Markdown text");
  await user.clear(body);
  await user.type(body,"My revision");
  fireEvent.focus(window);
  expect(await screen.findByText(/Revision 3 is available/)).toBeVisible();
  expect(body).toHaveValue("My revision");
  expect(screen.getByText("Latest · 3")).toBeDisabled();
  await user.click(screen.getByText("Save revision"));
  expect(await screen.findByText("My revision")).toBeVisible();
  expect(calls.find(c=>c.action==="edit")).toEqual({...target,action:"edit",patch:{put:[{...note,text:"My revision"}]}});
  await screen.findByText(/Live results · Revision 4/);
});
it("keeps a conflicting draft for recovery and clears it when access is revoked",async () => {
  const user=userEvent.setup();
  let revoked = false;
  mount("editor",cmd=>{
    if(cmd.action==="status" && !revoked) return Response.json({head:3, access:view("editor").access});
    if(cmd.action==="edit")return Response.json({error:"Already edited"},{status:409});
    if(cmd.action==="status")return Response.json({error:"No access"},{status:404});
  });
  await user.click(await screen.findByText("Edit text"));
  const field=within(screen.getByLabelText("Edit block")).getByRole("textbox",{name:"Markdown text"});
  await user.type(field," changed");
  await user.click(screen.getByText("Save revision"));
  await screen.findByText(/Already edited.*draft/);
  await screen.findByText("Latest · 3");
  revoked = true;
  expect(field).toHaveValue("Original briefing changed");
  fireEvent.focus(window);
  await waitFor(()=>expect(screen.queryByText("Operations")).toBeNull());
  expect(screen.queryByLabelText("Markdown text")).toBeNull();
  expect(screen.queryByText("Original briefing")).toBeNull();
});
it("keeps viewers read-only and clears the view on grant replacement",async () => {
  mount("viewer",cmd => cmd.action==="status" ? Response.json({head:2,access:{role:"viewer",grant:"new"}}) : null);
  await screen.findByText("Original briefing");
  for(const label of ["Save report","Edit in chat","Share","Edit text"]) expect(screen.queryByText(label)).toBeNull();
  fireEvent.focus(window);
  await screen.findByText("Document unavailable");
  expect(screen.queryByText("Original briefing")).toBeNull();
});
