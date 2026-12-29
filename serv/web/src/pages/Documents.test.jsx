import React from "react";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { BrowserRouter } from "@/app/router";
import { DocumentDirectory } from "./Documents";
import { DocumentSheet } from "./DocumentSheet";

afterEach(()=>{cleanup();vi.unstubAllGlobals();});

it("filters the directory and creates one private note through the document endpoint",async()=>{
  const user=userEvent.setup(),open=vi.fn(),commands=[];
  vi.stubGlobal("fetch",vi.fn(async(url,opts)=>{
    expect(url).toBe("/api/v1/agent/documents");
    if (!opts?.body) return Response.json([
      {id:"mine",title:"Forecast",kind:"spreadsheet",role:"owner",revision:4,maintained:true},
      {id:"other",title:"Board report",kind:"report",role:"report",capture:"abc",revision:3},
    ]);
    commands.push(JSON.parse(opts.body));
    return Response.json({document:{id:"new"}});
  }));
  render(<BrowserRouter><DocumentDirectory writable onOpen={open}/></BrowserRouter>);
  expect(await screen.findByText("Forecast")).toBeInTheDocument();
  await user.click(screen.getByText("Shared with me"));
  expect(screen.queryByText("Forecast")).not.toBeInTheDocument();
  expect(screen.getByRole("link",{name:/Board report/})).toHaveAttribute("href","/user/documents?id=other&revision=3&capture=abc");
  await user.click(screen.getByText("New document"));
  await user.type(screen.getByLabelText("Document title"),"Handoff");
  await user.type(screen.getByLabelText("First note"),"Check dispatch");
  await user.click(screen.getByText("Create private document"));
  expect(commands).toEqual([{action:"create",patch:{title:"Handoff",put:[{id:"intro",kind:"markdown",text:"Check dispatch"}]}}]);
  expect(open).toHaveBeenCalledWith({id:"new"});
});

async function workspace(){
  const calls=[];
  let head=2,stream;
  const view=revision=>({head,access:{role:"owner"},document:{id:"weekly",revision,title:"Weekly "+revision,
    blocks:[{id:"note",kind:"markdown",text:"Dispatch update "+revision}]},
    snapshot:{mode:"live",results:{},execution_id:"exec"+revision,finished_at:"2026-05-12T15:00:00Z"}});
  function send(agent,latest){
    stream.enqueue(new TextEncoder().encode("event: presence\ndata: "+JSON.stringify({session:"doc",head,agent,cursors:[],latest})+"\n\n"));
  }
  vi.stubGlobal("fetch",vi.fn(async(_,opts)=>{
    const cmd=JSON.parse(opts.body);
    calls.push(cmd);
    if(cmd.action==="collaborate")return new Response(new ReadableStream({start(c){stream=c;send("Editing document","first");}}),{headers:{"Content-Type":"text/event-stream"}});
    if(cmd.action==="timeline")return Response.json({head,points:[{point:"r1",revision:1,label:"First revision",source:"agent",created_at:"2026-05-01T12:00:00Z"}]});
    if(cmd.action==="history")return Response.json({head,captures:[]});
    if(cmd.action==="cursor"||cmd.action==="status")return Response.json({head,access:{role:"owner"}});
    return Response.json(view(cmd.revision || head));
  }));
  render(<DocumentSheet workspace target={{id:"weekly"}} writable onClose={vi.fn()}/>);
  await screen.findByText("Editing document…");
  return {calls,advance:async(n,key)=>act(async()=>{head=n;send("",key);})};
}

it("follows the agent, pins an earlier revision through another commit, and returns to live",async()=>{
  const user=userEvent.setup(),{calls,advance}=await workspace();
  await advance(3,"second");
  await screen.findByText("Dispatch update 3");
  await user.click(screen.getByRole("button",{name:/First revision/}));
  const history=within(await screen.findByRole("region",{name:"Time travel"}));
  await history.findByText("Dispatch update 1");
  expect(screen.getByRole("heading",{level:1})).toHaveTextContent("Weekly 1");
  const liveReads=()=>calls.filter(c=>c.action==="live").length;
  const before=liveReads();
  await advance(4,"third");
  expect(liveReads()).toBe(before);
  expect(history.getByText("Dispatch update 1")).toBeInTheDocument();
  await user.click(screen.getByText("Open revision 4"));
  await screen.findByText("Dispatch update 4");
  await advance(4,"fourth");
  await waitFor(()=>expect(liveReads()).toBe(before+2));
  await advance(4,"fourth");
  expect(liveReads()).toBe(before+2);
  expect(calls.some(c=>["edit","create","capture"].includes(c.action))).toBe(false);
});

it("leaves a staged edit in place while the lead updates the head",async()=>{
  const user=userEvent.setup(),{advance}=await workspace();
  await user.click(screen.getByText("Rename"));
  const title=screen.getByLabelText("Block title");
  await user.type(title,"My unsaved heading");
  await advance(3,"second");
  expect(title).toHaveValue("My unsaved heading");
  expect(screen.queryByText("Dispatch update 3")).not.toBeInTheDocument();
  expect(screen.getByRole("button",{name:"Time travel"})).toBeDisabled();
});
