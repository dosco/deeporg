import React from "react";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { DocumentSheet } from "./DocumentSheet";
import { ThreadDocument } from "./ThreadDocument";
import { prepareFiles } from "./DocumentMedia";
import { newRecords } from "./RecordSettings";

const ref = {id:"tickets",revision:7};
function example() {
  const table = newRecords("Support queue");
  table.records.rows = [
    {id:"a",cells:{name:{text:"Printer"},status:{tags:["Open"]}}},
    {id:"b",cells:{name:{text:"Access"},status:{tags:["Done"]}}},
  ];
  table.records.views.push({id:"open",name:"In triage",layout:"table",filter:"status",value:"Open",hidden:["person"]});
  const note = {id:"intro",kind:"markdown",text:"📦 Ready.\r\nSend labels."};
  return {document:{...ref,title:"Help desk",blocks:[note,table]},snapshot:{mode:"live",results:{}},head:7,access:{role:"editor",grant:"active"}};
}
function mockDocument(view) {
  const calls=[];
  vi.stubGlobal("fetch",vi.fn(async (_,options)=>{
    const cmd = JSON.parse(options.body);
    calls.push(cmd);
    if(cmd.action==="history")return Response.json({head:view.head});
    if(cmd.action==="edit"){
      view.head++;
      view.document.revision++;
      view.document.blocks[1]=cmd.patch.put[0];
    }
    return Response.json(view);
  }));
  return calls;
}
afterEach(()=>{cleanup();vi.unstubAllGlobals();});

it("edits by row ID in a saved view, cancels drafts and keeps the view after a commit",async()=>{
  const user=userEvent.setup();
  const calls=mockDocument(example());
  render(<DocumentSheet target={ref} writable onClose={vi.fn()}/>);
  await user.click(await screen.findByText("In triage"));
  expect(screen.queryByText("Access")).toBeNull();
  expect(screen.queryByText("Owner")).toBeNull();
  await user.click(screen.getByText("Printer"));
  await user.keyboard("discard{Escape}");
  await user.click(screen.getByText("Printer"));
  const editor=screen.getByRole("textbox",{name:/Name, row 1/});
  await user.clear(editor);
  await user.type(editor,"Laptop{Enter}");
  expect(await screen.findByText("Laptop")).toBeInTheDocument();
  const edits=calls.filter(c=>c.action==="edit");
  expect(edits).toHaveLength(1);
  expect(edits[0]).toMatchObject({...ref,patch:{put:[{kind:"records"}]}});
  expect(edits[0].patch.put[0].records.rows.map(r=>[r.id,r.cells.name.text])).toEqual([["a","Laptop"],["b","Access"]]);
  expect(screen.getByText("In triage")).toHaveAttribute("aria-pressed","true");
  await user.click(screen.getByText("Gallery"));
  expect(screen.getByText("Access")).toBeInTheDocument();
});

it("offers a whole reference and section references without handing text or file bodies to chat",async()=>{
  const user=userEvent.setup();
  const view=example(), select=vi.fn();
  view.access.role="viewer";
  mockDocument(view);
  render(<DocumentSheet target={ref} writable onClose={vi.fn()} onSelect={select}/>);
  await user.click(await screen.findByRole("button",{name:"Attach whole document"}));
  expect(select).toHaveBeenCalledWith({...ref,whole:true,grant:"active"},"Help desk");
  const table=screen.getByText("Support queue").closest("section");
  await user.click(within(table).getByText("Attach section"));
  expect(select).toHaveBeenCalledWith({...ref,block:view.document.blocks[1].id,edit:false,grant:"active"},"Help desk · Support queue");
  expect(screen.queryByText("New row")).toBeNull();
  expect(screen.queryByText("Add image")).toBeNull();
  await user.click(screen.getByText("Gallery"));
  expect(screen.getByText("Printer")).toBeInTheDocument();
});

it("limits a thread preview to the attached location, rechecks access and clears stale content",async()=>{
  const user=userEvent.setup();
  const view=example(),open=vi.fn();
  const calls=mockDocument(view);
  const note={...ref,block:"intro",start:9,end:13};
  const {rerender}=render(<ThreadDocument compact target={note} onOpen={open}/>);
  expect(await screen.findByText("Send")).toBeInTheDocument();
  expect(screen.queryByText(/Ready/)).toBeNull();
  expect(screen.queryByText(/Printer/)).toBeNull();
  await user.click(screen.getByRole("button"));
  expect(open).toHaveBeenCalledWith(note);
  rerender(<ThreadDocument compact target={{...ref,whole:true}} onOpen={open}/>);
  expect(await screen.findByText(/Ready/)).toBeInTheDocument();
  expect(calls[0]).toEqual({...ref,action:"live"});
  vi.stubGlobal("fetch",vi.fn(async()=>Response.json({error:"gone"},{status:404})));
  window.dispatchEvent(new Event("focus"));
  await waitFor(()=>expect(screen.getByText("Document unavailable")).toBeInTheDocument());
  expect(screen.queryByText(/Ready/)).toBeNull();
});

it("separates file data from immutable references and rejects excess bytes",async()=>{
  const {refs,uploads}=await prepareFiles([new File(["abc"],"plan.csv")]);
  expect(refs[0]).toEqual({id:expect.stringMatching(/^[a-f0-9]{32}$/),type:"text/csv",name:"plan.csv",size:3});
  expect(uploads[refs[0].id]).toBe("YWJj");
  await expect(prepareFiles([new File(["abc"],"plan.csv")],true)).rejects.toThrow();
  await expect(prepareFiles([{size:4*1024*1024+1,name:"large.jpg"}])).rejects.toThrow();
});

it("previews selected table rows in a reply and opens the original revision",async()=>{
  const user=userEvent.setup();
  const view=example(),open=vi.fn();
  vi.stubGlobal("IntersectionObserver",undefined);
  mockDocument(view);
  const target={...ref,block:view.document.blocks[1].id};
  render(<ThreadDocument target={target} onOpen={open}/>);
  expect(await screen.findByText("Help desk / Support queue")).toBeInTheDocument();
  expect(screen.getByText("Open")).toHaveAttribute("data-color","blue");
  expect(screen.getByText("Printer")).toBeInTheDocument();
  expect(screen.queryByText(/Ready/)).toBeNull();
  await user.click(screen.getByText("Help desk / Support queue"));
  expect(open).toHaveBeenCalledWith(target);
});
