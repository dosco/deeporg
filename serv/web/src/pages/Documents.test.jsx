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
  const sort = screen.getByRole("combobox", {name:"Sort documents"});
  expect(sort).toHaveValue("Recent");
  await user.selectOptions(sort, "Title");
  expect(screen.getAllByRole("link", {name:/Board report|Forecast/})[0]).toHaveTextContent("Board report");
  await user.selectOptions(sort, "Recent");
  expect(screen.getAllByRole("link", {name:/Board report|Forecast/})[0]).toHaveTextContent("Forecast");
  await user.click(screen.getByRole("button",{name:"Shared with me"}));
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
    if(cmd.action==="timeline")return Response.json({head,points:[
      {point:"r"+head,revision:head,label:"Latest revision",source:"manual",created_at:"2026-05-01 12:00:00"},
      {point:"r1",revision:1,label:"First revision",source:"agent",created_at:"2026-05-01 12:00:00"},
    ]});
    if(cmd.action==="history")return Response.json({head,captures:[]});
    if(cmd.action==="cursor"||cmd.action==="status")return Response.json({head,access:{role:"owner"}});
    return Response.json(view(cmd.revision || head));
  }));
  render(<DocumentSheet workspace target={{id:"weekly"}} writable onClose={vi.fn()}/>);
  await screen.findByText("Editing document…");
  return {calls,advance:async(n,key)=>act(async()=>{head=n;send("",key);})};
}

it("follows the agent, holds an earlier version through another commit, and returns to live",async()=>{
  const user=userEvent.setup(),{calls,advance}=await workspace();
  const tools=screen.getByText("Tools",{exact:true});
  expect(screen.getByLabelText("Checkpoint label")).not.toBeVisible();
  await user.click(tools);
  expect(screen.getByLabelText("Checkpoint label")).not.toBeVisible();
  await user.click(screen.getByText("Save report"));
  expect(screen.getByLabelText("Checkpoint label")).toBeVisible();
  await user.keyboard("{Escape}");
  expect(screen.getByLabelText("Checkpoint label")).not.toBeVisible();
  await advance(3,"second");
  await screen.findByText("Dispatch update 3");
  const timeline=within(screen.getByRole("group",{name:"Version history"}));
  const earlier=timeline.getByRole("button",{name:/First revision/});
  const latest=timeline.getByRole("button",{name:/Version 3 · Latest revision/});
  expect(timeline.queryByText("First revision")).not.toBeInTheDocument();
  await user.hover(earlier);
  expect(timeline.getByText(/First revision/)).toBeVisible();
  earlier.focus();
  await user.keyboard("{ArrowRight}");
  expect(timeline.getByRole("button",{name:/Version 2/})).toHaveFocus();
  await user.keyboard("{ArrowRight}");
  expect(latest).toHaveFocus();
  await user.click(earlier);
  const history=within(await screen.findByRole("region",{name:"Time travel"}));
  await history.findByText("Dispatch update 1");
  const controls=screen.getByRole("navigation",{name:"Time travel controls"});
  expect(controls.closest(".doc-top")).toBeInTheDocument();
  expect(controls.closest(".doc-scroll")).toBeNull();
  expect(screen.queryByRole("combobox")).toBeNull();
  expect(screen.getByRole("heading",{level:1})).toHaveTextContent("Weekly 1");
  const liveReads=()=>calls.filter(c=>c.action==="live").length;
  const before=liveReads();
  await advance(4,"third");
  expect(liveReads()).toBe(before);
  expect(history.getByText("Dispatch update 1")).toBeInTheDocument();
  await user.click(screen.getByRole("button",{name:"Back to live"}));
  await screen.findByText("Dispatch update 4");
  await advance(4,"fourth");
  await waitFor(()=>expect(liveReads()).toBe(before+2));
  await advance(4,"fourth");
  expect(liveReads()).toBe(before+2);
  expect(calls.some(c=>["edit","create","capture"].includes(c.action))).toBe(false);
});

it("leaves a staged edit in place while the lead updates the head",async()=>{
  const user=userEvent.setup(),{advance}=await workspace();
  screen.getByLabelText("Actions for note").focus();
  await user.keyboard("{Enter}");
  screen.getByRole("button",{name:"Rename"}).focus();
  await user.keyboard("{Enter}");
  expect(screen.queryByLabelText("Actions for note")).not.toBeInTheDocument();
  const title=screen.getByLabelText("Block title");
  await user.type(title,"My unsaved heading");
  await advance(3,"second");
  expect(title).toHaveValue("My unsaved heading");
  expect(screen.queryByText("Dispatch update 3")).not.toBeInTheDocument();
  for (const button of within(screen.getByRole("group",{name:"History points"})).getAllByRole("button")) expect(button).toBeDisabled();
});

it("keeps the entire saved report visible and shares chart scales when comparing",async()=>{
  const user=userEvent.setup();
  const calls=[];
  vi.stubGlobal("fetch",vi.fn(async(_,opts)=>{
    const cmd=JSON.parse(opts.body);
    calls.push(cmd.action);
    if(cmd.action==="timeline") return Response.json({points:[]});
    if(cmd.action==="history") return Response.json({head:1,captures:["late","early"].map(id=>({id,revision:1}))});
    if(cmd.action==="collaborate") return new Response(new ReadableStream(),{headers:{"Content-Type":"text/event-stream"}});
    if(cmd.action!=="frozen") throw Error(cmd.action);
    return Response.json({head:1,access:{role:"owner"},capture:cmd.capture,
      document:{id:"queue",revision:1,title:"Support queue",blocks:[
        {id:"note",kind:"markdown",text:"Check urgent tickets first."},
        {id:"chart",title:"Ticket count",kind:"chart",source:"tickets",mark:"bar",x:"severity",y:"count"},
        {id:"trend",title:"Daily tickets",kind:"chart",source:"daily",mark:"line",x:"date",y:"count"},
      ]},
      snapshot:{mode:"frozen",checkpoint:{label:cmd.capture},results:{
        tickets:{
          columns:[{name:"severity",role:"text"},{name:"count",role:"measure"}],
          rows:[{severity:"high",count:cmd.capture==="late" ? 1 : 2},{severity:"normal",count:1}],
        },
        daily:{
          columns:[{name:"date",role:"time"},{name:"count",role:"measure"}],
          rows:[{date:"2026-05-12",count:cmd.capture==="late" ? 20 : 4},{date:"2026-05-13",count:cmd.capture==="late" ? 15 : 6}],
        },
      }},
    });
  }));
  render(<DocumentSheet workspace target={{id:"queue",revision:1,capture:"late"}} onClose={vi.fn()}/>);
  const strip=await screen.findByRole("group",{name:"History points"});
  await user.click(within(strip).getByRole("button",{current:true}));
  await user.click(await screen.findByRole("button",{name:"Compare"}));
  const history=await screen.findByRole("region",{name:"Time travel"});
  await within(history).findByText("early");
  expect(within(history).getAllByText("Check urgent tickets first.")).toHaveLength(1);
  expect([...history.querySelectorAll(".chart-bar")].map(bar=>bar.style.width)).toEqual(["100%","50%","50%","50%"]);
  const trends=within(history).getAllByRole("img",{name:/Count over date/});
  for (const trend of trends) expect(within(trend).getByText("20")).toBeInTheDocument();
  for (const button of within(history).getAllByRole("button",{name:"2D"})) await user.click(button);
  for (const trend of trends) expect(within(trend).getByText("20")).toBeInTheDocument();
  expect(screen.queryByText(/End comparison|1 of 2|Saved reports/)).toBeNull();
  await user.click(screen.getByRole("button",{name:"Compare",pressed:true}));
  expect(within(history).getAllByRole("list")).toHaveLength(1);
  expect(calls).not.toContain("live");
});

it("archives and restores the exact document revision without opening the archived copy",async()=>{
  const user=userEvent.setup(), moves=[];
  const doc={id:"mine",title:"Draft",kind:"note",role:"owner",revision:4};
  let archived=false;
  vi.stubGlobal("fetch",vi.fn(async(_,options)=>{
    if (!options.body) return Response.json(archived ? [] : [doc]);
    const op=JSON.parse(options.body);
    if (op.action==="archived") return Response.json({documents:archived ? [doc] : []});
    moves.push(op);
    archived=op.action==="archive";
    return Response.json({id:doc.id});
  }));
  render(<BrowserRouter><DocumentDirectory writable/></BrowserRouter>);
  await user.click(await screen.findByRole("button",{name:"Archive Draft"}));
  await screen.findByText("Your documents will appear here");
  await user.click(screen.getByRole("button",{name:"Archived"}));
  const restore=await screen.findByRole("button",{name:"Restore Draft"});
  expect(screen.queryByRole("link",{name:/Draft/})).toBeNull();
  await user.click(restore);
  await screen.findByText("No archived documents on this page");
  expect(moves).toEqual(["archive","unarchive"].map(action=>({action,id:"mine",revision:4})));
});
