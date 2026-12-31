import React from "react";
import { cleanup, fireEvent, render, screen, waitFor, act } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { DocumentSheet } from "./DocumentSheet";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const target = { id:"dispatch", revision:3 };
const form = { id:"route", title:"Route order", kind:"form", form:{
  table:"orders",operation:"update",key:"id",submit:"Send order",fields:[
    {column:"id",type:"integer",label:"Order number",min:1},
    {column:"status",type:"select",label:"State",options:["open","closed"],default:"closed"},
    {column:"external",type:"checkbox",label:"External",default:false},
    {column:"notes",type:"text",label:"Notes",optional:true},
  ],
}};
const table = {id:"list",title:"Queue",source:"orders",kind:"table",page_size:1,fields:["status"]};
function view(blocks=[form], first="First", execution_id="start") {
  return {document:{...target,title:"Dispatch",blocks},head:3,cursors:{orders:"opaque"},
    snapshot:{mode:"live",execution_id,finished_at:"2026-12-01",results:{orders:{
      columns:[{name:"status",role:"text"}],rows:[{status:first}],at_limit:true,limit:1,
    }}}};
}
function mount(handle, initial=view()) {
  const calls = [];
  vi.stubGlobal("fetch", vi.fn(async (url,opts={}) => {
    const body = opts.body ? JSON.parse(opts.body) : {};
    calls.push(body);
    const output = await handle(body,url,opts);
    if (output) return output;
    if (body.action==="form_access") return Response.json({allowed:true});
    return Response.json(body.action==="history" ? {head:initial.head} : initial);
  }));
  render(<DocumentSheet target={target} onClose={vi.fn()} writable/>);
  return calls;
}
it("reviews typed values locally and proposes once before the owner decides", async () => {
  const user = userEvent.setup();
  const approval = { id:"apr_doc_a",hash:"pin",summary:"Update one order",query:"mutation { orders(update:$form_fields){id} }",preview:{available:true,rows:1}};
  const calls=mount((body,url) => {
    if (body.action==="submit") return Response.json({status:"pending",actor:"38",approval});
    if (url.endsWith("approvals/apr_doc_a")) return Response.json({status:body.decision?"executed":"pending"});
  });
  const id=await screen.findByLabelText("Order number");
  await user.type(id,"0");
  await user.click(screen.getByText("Review changes"));
  expect(screen.queryByText("Send order")).toBeNull();
  await user.clear(id);await user.type(id,"12");
  await user.click(screen.getByText("Review changes"));
  const button=await screen.findByText("Send order");
  expect(calls[2].action).toBe("form_access");
  await user.click(button);
  const approve=await screen.findByText("Approve");
  expect(calls[3]).toEqual({...target,action:"submit",submission:{block:"route",request_id:expect.stringMatching(/^[0-9a-f]{32}$/),values:{id:12,status:"closed",external:false}}});
  expect(calls.some(c=>c.decision)).toBe(false);
  await user.click(approve);
  expect(await screen.findByText("Approved and applied.")).toBeInTheDocument();
  expect(calls.filter(c=>c.decision)).toEqual([{decision:"approve",hash:"pin"}]);
  expect(calls.filter(c=>c.action==="live")).toHaveLength(2);
});

it("shows when the row already satisfies a goal form", async () => {
  const user = userEvent.setup();
  const goal = { ...form, form: { ...form.form, operation:"goal", submit:"Plan change", fields:form.form.fields.slice(0, 2) } };
  const calls = mount(body => {
    if (body.action === "submit") return Response.json({ status:"satisfied", actor:"38" });
  }, view([goal]));
  await user.type(await screen.findByLabelText("Order number"), "12");
  await user.click(screen.getByText("Review changes"));
  expect(screen.getByText("Submitting prepares the steps for your approval.")).toBeInTheDocument();
  await user.click(screen.getByText("Plan change"));
  expect(await screen.findByText("The row already has the requested values.")).toBeInTheDocument();
  expect(calls.filter(call => call.action === "submit")).toHaveLength(1);
  expect(screen.queryByText("Approve")).toBeNull();
});
it("retries a lost response with the same request id and clears protected state on denial", async () => {
  const user=userEvent.setup();let count=0;
  const calls=mount(body=>body.action==="submit" ? Response.json({error:"Unavailable"},{status:++count===1?503:403}):null);
  await user.type(await screen.findByLabelText("Order number"),"32");
  await user.click(screen.getByText("Review changes"));
  await user.click(screen.getByText("Send order"));
  await screen.findByText("Unavailable");
  await user.click(screen.getByText("Send order"));
  await waitFor(()=>expect(screen.queryByText("Route order")).toBeNull());
  expect(calls[3]).toEqual(calls[4]);
});
it("keeps a blocked field out of submission when Core denies the row edit", async () => {
  const user=userEvent.setup();
  const calls=mount(body=>body.action==="form_access" ? Response.json({allowed:false,editable:["external"]}) : null);
  await user.type(await screen.findByLabelText("Order number"),"32");
  await user.click(screen.getByText("Review changes"));
  await screen.findByText(/cannot edit State/);
  expect(screen.queryByText("Send order")).toBeNull();
  expect(calls.some(c=>c.action==="submit")).toBe(false);
});
it("disables older revision actions", async () => {
  const calls=mount(()=>null,{...view(),head:4});
  expect(await screen.findByLabelText("Order number")).toBeDisabled();
  expect(screen.queryByText("Review changes")).toBeNull();
  expect(calls).toHaveLength(2);
});
it("uses the issued cursor to scroll, then resets all extra pages on refresh", async () => {
  const user=userEvent.setup();
  let reads = 0;
  const calls=mount(body => {
    if (body.action === "page") return Response.json({result:{rows:[{status:"Second"}]}});
    if (body.action === "live") return Response.json(view([table],"First","page-"+ ++reads));
  });
  const box=await screen.findByRole("region",{name:"Queue"});
  fireEvent.scroll(box);
  await screen.findByText("Second");
  expect(calls[2]).toEqual({...target,action:"page",page:{source:"orders",cursor:"opaque"}});
  expect(screen.queryByText("Load more rows")).toBeNull();
  await user.click(screen.getByText("Refresh"));
  await waitFor(()=>expect(screen.queryByText("Second")).toBeNull());
  expect(screen.getByText("Load more rows")).toBeEnabled();
});
it("consumes invalidations, refreshes once and stops on unmount", async () => {
  let stream,signal,reads=0;
  const calls=mount((body,url,opts)=>{
    if(body.action==="live")return Response.json(view([{...table,subscribe:true}],++reads===1?"First":"Fresh","exec"+reads));
    if(body.action==="subscribe"){
      signal=opts.signal;
      return new Response(new ReadableStream({start(c){stream=c;}}),{headers:{"Content-Type":"text/event-stream"}});
    }
  });
  await screen.findByText("Watching for changes");
  await waitFor(()=>expect(stream).toBeDefined());
  act(()=>stream.enqueue(new TextEncoder().encode("event: change\ndata: {}\n\nevent: change\ndata: {}\n\n")));
  await screen.findByText("Fresh");
  expect(calls.filter(c=>c.action==="subscribe")).toEqual([{...target,action:"subscribe"}]);
  expect(reads).toBe(2);
  cleanup();
  expect(signal.aborted).toBe(true);
  stream.close();
});
it("checks an unconfirmed write using the same request ID", async () => {
  const user = userEvent.setup();
  let attempts = 0;
  const calls = mount(body => body.action === "submit" ? Response.json({
    actor:"38", approval:{id:"apr_doc_a"}, status:++attempts === 1 ? "approved" : "executed",
  }) : null);
  await user.type(await screen.findByLabelText("Order number"), "12");
  await user.click(screen.getByText("Review changes"));
  await user.click(screen.getByText("Send order"));
  const check = await screen.findByText("Check status");
  expect(screen.queryByText("New submission")).toBeNull();
  await user.click(check);
  expect(await screen.findByText("Change applied.")).toBeInTheDocument();
  expect(calls[4]).toEqual(calls[3]);
});
