import React from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { DocumentSheet } from "./DocumentSheet";

const target = { id: "private", revision: 2 };
const period = { from: "2026-05-01", to: "2026-06-01" };
const doc = {
  ...target, title: "Southwest sales",
  blocks: [
    { id: "intro", kind: "markdown", text: "## Regional overview" },
    { id: "amount", kind: "metric", source: "total", field: "amount" },
    { id: "trend", kind: "chart", source: "daily", x: "day", y: "sales", mark: "line" },
    { id: "detail", kind: "table", source: "daily", fields: ["day", "sales"] },
  ],
};
function view(amount, frozen = false) {
  return {
    head: 2, document: doc, capture: frozen ? "report" : undefined,
    snapshot: {
      period, digest: "reviewed", execution_id: "run-" + amount, mode: frozen ? "frozen" : "live",
      started_at: "2026-06-01T06:00:00Z", finished_at: "2026-06-01T06:00:01Z",
      results: {
        total: { rows: [{ amount }] },
        daily: { columns: [{ name: "day", role: "time" }, { name: "sales", role: "measure" }], rows: [{ day: "2026-05-07", sales: 379 }, { day: "2026-05-30", sales: 120 }] },
      },
    },
  };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("renders all four blocks, freezes only reviewed results, and compares without replacing the report", async () => {
  const user = userEvent.setup();
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    expect(url).toBe("/api/v1/agent/documents");
    const request = JSON.parse(options.body);
    requests.push(request);
    if (request.action === "history") return Response.json({ head: 2, captures: [{ id: "report", revision: 2, created_at: "2026-06-01T06:00:01Z" }] });
    if (request.action === "capture") return Response.json(view(499, true));
    return Response.json(view(requests.length > 1 ? 624 : 499));
  }));
  const edit = vi.fn();
  render(<DocumentSheet target={target} onClose={vi.fn()} onSelect={edit} writable />);
  expect(await screen.findByText("499")).toBeInTheDocument();
  expect(await screen.findByText("Regional overview")).toBeInTheDocument();
  expect(screen.getByRole("table")).toBeInTheDocument();
  expect(screen.getByRole("figure")).toBeInTheDocument();
  await user.click(screen.getAllByText("Edit in chat")[2]);
  expect(edit).toHaveBeenCalledWith(expect.objectContaining({...target,block:"trend",edit:true,period}),expect.stringContaining("Southwest sales"));
  const start = screen.getByLabelText("Start");
  fireEvent.change(start, { target: { value: "2026-05-15" } });
  expect(screen.getByText("Save report")).toBeDisabled();
  fireEvent.change(start, { target: { value: period.from } });
  await user.click(screen.getByText("Save report"));
  expect(requests[2]).toEqual({ ...target, action: "capture", period, digest: "reviewed" });
  await user.click(await screen.findByText("Compare with current data"));
  expect(await screen.findByText("624")).toBeInTheDocument();
  expect(screen.getByText("499")).toBeInTheDocument();
  expect(requests.at(-1)).toEqual({ ...target, action: "compare", capture:"report" });
  expect(screen.queryByText("Edit in chat")).toBeNull();
});

it("clears private results after an access denial", async () => {
  const user = userEvent.setup();
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json(view(499)))
    .mockResolvedValueOnce(Response.json({ head: 2 })).mockResolvedValueOnce(Response.json({ error: "Unavailable" }, { status: 404 })));
  render(<DocumentSheet target={target} onClose={vi.fn()} />);
  await user.click(await screen.findByText("Refresh"));
  expect(await screen.findByRole("alert")).toHaveTextContent("Unavailable");
  expect(screen.queryByText("499")).toBeNull();
  expect(screen.queryByText(doc.title)).toBeNull();
});

const defaults = { filter_region: "East", filter_name: "", filter_paid: false, filter_units: 1, filter_price: 1.25 };
function interactive(amount, inputs = defaults, frozen = false) {
  const data = view(amount, frozen);
  const control = (title, variable, type, options) => ({
    id: variable, kind: "control", title, control: { variable, type, options, default: defaults[variable] },
  });
  data.document = { ...doc, blocks: [
    control("Region", "filter_region", "select", ["East", "West"]),
    control("Customer", "filter_name", "text"),
    control("Paid", "filter_paid", "checkbox"),
    control("Minimum units", "filter_units", "integer"),
    control("Minimum price", "filter_price", "number"),
    ...doc.blocks,
  ] };
  data.snapshot.inputs = inputs;
  return data;
}

it("coalesces changes, labels cached views, and freezes and compares the exact inputs", async () => {
  const user = userEvent.setup();
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (_, options) => {
    const cmd = JSON.parse(options.body);
    requests.push(cmd);
    if (cmd.action === "history") return Response.json({ head: 2, captures: [{ id: "report", revision: 2 }] });
    const data = interactive(cmd.inputs ? 501 : 499, cmd.inputs, cmd.action === "capture");
    if (cmd.action === "change") data.snapshot.cached_at = { daily: data.snapshot.started_at };
    if (cmd.period) data.snapshot.period = cmd.period;
    return Response.json(data);
  }));
  render(<DocumentSheet target={target} onClose={vi.fn()} writable />);
  await screen.findByText("499");
  const input = screen.getByLabelText("Customer");
  fireEvent.change(screen.getByLabelText("Region"), { target: { value: "West" } });
  fireEvent.click(screen.getByLabelText("Paid"));
  fireEvent.change(screen.getByLabelText("Minimum units"), { target: { value: "3" } });
  fireEvent.change(screen.getByLabelText("Minimum price"), { target: { value: "0.75" } });
  fireEvent.change(screen.getByLabelText("Start"), { target: { value: "2026-05-15" } });
  input.focus();
  fireEvent.change(input, { target: { value: "Acme" } });
  expect(screen.getByText("Save report")).toBeDisabled();
  expect(await screen.findByText("501")).toBeInTheDocument();
  expect(input).toHaveFocus();
  expect(screen.getAllByText(/Cached from/)).toHaveLength(2);
  const params = { ...target, period: { ...period, from: "2026-05-15" },
    inputs: { filter_region: "West", filter_name: "Acme", filter_paid: true, filter_units: 3, filter_price: 0.75 } };
  expect(requests).toHaveLength(3);
  expect(requests[2]).toEqual({ action: "change", ...params });
  await user.click(screen.getByText("Save report"));
  const compare = await screen.findByText("Compare with current data");
  expect(requests[3]).toEqual({ action: "capture", ...params, digest: "reviewed" });
  expect(screen.getByText("West")).toBeInTheDocument();
  expect(screen.queryByRole("checkbox")).toBeNull();
  await user.click(compare);
  await screen.findByText("Current data");
  expect(requests.at(-1)).toEqual({ action: "compare", ...target, capture:"report" });
});

it("aborts superseded reads and keeps invalid or failed filters from saving stale results", async () => {
  let late, firstSignal;
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (_, options) => {
    const cmd = JSON.parse(options.body);
    requests.push(cmd);
    if (cmd.action === "history") return Response.json({ head: 2 });
    if (cmd.inputs?.filter_name === "A") {
      firstSignal = options.signal;
      return new Promise((resolve) => { late = resolve; });
    }
    if (cmd.inputs?.filter_name === "ERROR") return Response.json({ error: "Read failed" }, { status: 422 });
    return Response.json(interactive(cmd.inputs ? 502 : 499, cmd.inputs));
  }));
  render(<DocumentSheet target={target} onClose={vi.fn()} writable />);
  await screen.findByText("499");
  const number = screen.getByLabelText("Minimum units");
  fireEvent.change(number, { target: { value: "1.5" } });
  expect(screen.getByRole("alert")).toHaveTextContent("whole number");
  expect(screen.getByText("Refresh")).toBeDisabled();
  fireEvent.change(number, { target: { value: "1" } });
  fireEvent.change(screen.getByLabelText("Start"), { target: { value: "2026-06-02" } });
  expect(screen.getByRole("alert")).toHaveTextContent("1 to 31 days");
  fireEvent.change(screen.getByLabelText("Start"), { target: { value: period.from } });
  const customer = screen.getByLabelText("Customer");
  fireEvent.change(customer, { target: { value: "A" } });
  await waitFor(() => expect(firstSignal).toBeDefined());
  expect(requests).toHaveLength(3);
  fireEvent.change(customer, { target: { value: "AB" } });
  expect(firstSignal.aborted).toBe(true);
  await screen.findByText("502");
  await act(async () => late(Response.json(interactive(999))));
  expect(screen.queryByText("999")).toBeNull();
  fireEvent.change(customer, { target: { value: "ERROR" } });
  expect(await screen.findByRole("alert")).toHaveTextContent("Read failed");
  expect(screen.getByText("502")).toBeInTheDocument();
  expect(screen.getByText("Save report")).toBeDisabled();
  expect(screen.getByText(/last successful results/)).toBeInTheDocument();
});

it("lets a viewer ask about the active cell without sending worksheet contents",async()=>{
  const select=vi.fn(),user=userEvent.setup();
  const initial=view(499);
  initial.access={role:"viewer",grant:"current"};
  initial.document={...doc,blocks:[{kind:"spreadsheet",id:"grid",title:"Plan",sheet:{cells:{A1:2,B2:"=A1*2"}}}]};
  initial.snapshot.sheets={grid:{values:{A1:2,B2:4}}};
  vi.stubGlobal("fetch",vi.fn(async(_,opts)=>Response.json(JSON.parse(opts.body).action==="history"?{head:2}:initial)));
  render(<DocumentSheet target={target} onClose={vi.fn()} onSelect={select} writable/>);
  await user.click(await screen.findByRole("button",{name:"B2"}));
  expect(screen.queryByText("Edit B2 in chat")).toBeNull();
  await user.click(screen.getByText("Ask about B2"));
  expect(select).toHaveBeenCalledWith({...target,block:"grid",cell:"B2",grant:"current",period,edit:false},"Southwest sales · Plan");
});

it("opens the original passage using Unicode offsets even after a line break",async()=>{
  const initial=view(499), calls=[];
  initial.document={...doc,blocks:[{kind:"markdown",title:"Shift",id:"note",text:"📦 Count.\r\nCount."}]};
  vi.stubGlobal("fetch",vi.fn(async(_,opts)=>{
    const cmd=JSON.parse(opts.body);
    calls.push(cmd);
    return Response.json(cmd.action==="history"?{head:3}:initial);
  }));
  render(<DocumentSheet target={{...target,period,block:"note",start:9,end:15,binding:"pin"}} onClose={vi.fn()} onSelect={vi.fn()} writable/>);
  const note=await screen.findByLabelText("Shift text selection");
  expect([note.selectionStart,note.selectionEnd]).toEqual([10,16]);
  expect(calls[0]).toEqual({...target,period,action:"live"});
  expect(screen.getByText("Ask about text")).toBeEnabled();
  expect(screen.queryByText("Edit selection")).toBeNull();
});

it("schedules the reviewed capture without copying its private results into the watch", async () => {
  const user = userEvent.setup();
  let input, enabled = true;
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    const cmd = JSON.parse(options.body);
    if (cmd.action === "history") return Response.json({ head: 2, can_schedule: true, captures: [{ id: "report", revision: 2 }] });
    if (cmd.action === "frozen") return Response.json(view(499, true));
    expect(url).toBe("/api/v1/graphql");
    input = cmd.variables.input;
    return Response.json({data:{gj_watch:{id:"w1",enabled,next_fire_at:"2026-06-01T12:00:00Z"}}});
  }));
  render(<DocumentSheet target={{...target,capture:"report"}} onClose={vi.fn()} writable />);
  await user.click(await screen.findByText("Schedule this report"));
  await user.selectOptions(screen.getByLabelText("Repeat"), "Weekdays");
  fireEvent.change(screen.getByLabelText("Time"), {target:{value:"08:15"}});
  fireEvent.change(screen.getByLabelText("Time zone"), {target:{value:"America/Vancouver"}});
  await user.click(screen.getByText("Save schedule"));
  expect(await screen.findByText(/Next report on/)).toBeInTheDocument();
  expect(input).toEqual({name:"Report report",schedule:{cron:"15 8 * * 1-5",timezone:"America/Vancouver"},
    delivery_json:{kind:"document", report:{...target,capture:"report"}}});
  enabled = false;
  await user.click(screen.getByText("Save schedule"));
  expect(await screen.findByText(/still paused/)).toBeInTheDocument();
  expect(screen.queryByText(/Next report on/)).toBeNull();
});

it("compares two captures and labels partial evidence", async () => {
  const user = userEvent.setup();
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (_, options) => {
    const cmd = JSON.parse(options.body);
    commands.push(cmd);
    if (cmd.action === "history") return Response.json({head:2,captures:[{id:"report",revision:2},{id:"later",revision:2},{id:"old",revision:1}]});
    if (cmd.action === "compare") return Response.json({...view(524,true),capture:"later",changes:[
      {block:"amount",kind:"metric",title:"Sales",changed:true,before:"499",after:"524",delta:"25"},
      {block:"detail",kind:"table",title:"Detail",partial:true,changed:false}
    ]});
    return Response.json(view(499,true));
  }));
  render(<DocumentSheet target={{...target,capture:"report"}} onClose={vi.fn()} />);
  const picker = await screen.findByLabelText("Compare with another saved report");
  expect(picker.options.length).toBe(2);
  await user.selectOptions(picker,"later");
  expect(await screen.findByText("499 → 524 (+25)")).toBeInTheDocument();
  expect(screen.getByText(/Only visible rows/)).toBeInTheDocument();
  expect(commands.at(-1)).toEqual({action:"compare",...target,capture:"report",compare:{...target,capture:"later"}});
});

it("freezes the exact current results before asking about a change and reopens both captures", async () => {
  const user = userEvent.setup();
  const select = vi.fn();
  const changes = [{block:"amount",kind:"metric",title:"Sales",changed:true,before:"499",after:"524",delta:"25"}];
  const commands=[];
  vi.stubGlobal("fetch",vi.fn(async (_,options)=>{
    const cmd=JSON.parse(options.body);
    commands.push(cmd);
    if (cmd.action==="history") return Response.json({head:2,captures:[]});
    if (cmd.action==="compare") return Response.json({...view(524),capture:cmd.compare?.capture,changes});
    if (cmd.action==="capture") return Response.json({...view(524,true),capture:"next"});
    return Response.json(view(499,true));
  }));
  const first=render(<DocumentSheet target={{...target,capture:"report"}} onClose={vi.fn()} onSelect={select} writable />);
  await user.click(await screen.findByText("Compare with current data"));
  await user.click(await screen.findByText("Save comparison and ask"));
  expect(commands.at(-1)).toEqual({action:"capture",...target,period,digest:"reviewed"});
  const selection={...target,capture:"report",compare:{...target,capture:"next"},block:"amount"};
  expect(select).toHaveBeenCalledWith(selection,"Southwest sales · Sales");
  first.unmount();
  render(<DocumentSheet target={selection} onClose={vi.fn()} onSelect={select} />);
  await screen.findByText("Ask about change");
  expect(commands.at(-1)).toEqual({action:"compare",...target,capture:"report",compare:selection.compare});
});

it("attaches just the two chosen metric references across owned documents", async()=>{
  const user=userEvent.setup();
  const select=vi.fn();
  vi.stubGlobal("fetch",vi.fn(async (_,options)=>{
    if (!options?.body) return Response.json([{role:"owner",id:"budget",title:"Budget"},{role:"viewer",id:"shared",title:"Other team"}]);
    const cmd=JSON.parse(options.body);
    if (cmd.action==="history") return Response.json({head:2,captures:cmd.id==="budget"?[{id:"second",revision:2}]:[]});
    if (cmd.id==="budget" || cmd.action==="compare") return Response.json({...view(650,true),capture:"second",document:{...doc,id:"budget",title:"Budget"},
      changes:[{kind:"metric",block:"amount",title:"Sales vs forecast",before:"499",after:"650",changed:true,delta:"151"}]});
    return Response.json(view(499,true));
  }));
  render(<DocumentSheet target={{...target,capture:"report"}} onClose={vi.fn()} onSelect={select}/>);
  await user.click(await screen.findByText("Compare metrics across documents"));
  await screen.findByText("Budget");
  expect(screen.queryByText("Other team")).toBeNull();
  await user.selectOptions(screen.getByLabelText("Other document"),"budget");
  await user.selectOptions(await screen.findByLabelText("Other report"),"second");
  await user.click(await screen.findByText("Compare metrics"));
  await user.click(await screen.findByText("Ask about change"));
  expect(select.mock.calls[0][0]).toEqual({...target,capture:"report",block:"amount",
    compare:{id:"budget",revision:2,capture:"second",baseline_block:"amount",block:"amount"}});
});

it("sends a metric predicate and a decision reference without giving the watch report text", async()=>{
  const user=userEvent.setup();
  let input;
  vi.stubGlobal("fetch",vi.fn(async (_,options)=>{
    const cmd=JSON.parse(options.body);
    if (cmd.action==="history") return Response.json({head:2,can_schedule:true,captures:[]});
    if (cmd.action==="frozen") return Response.json(view(499,true));
    input=cmd.variables.input;
    return Response.json({data:{gj_watch:{id:"w1",enabled:true}}});
  }));
  render(<DocumentSheet target={{...target,capture:"report"}} onClose={vi.fn()} writable />);
  await user.click(await screen.findByText("Schedule this report"));
  await user.selectOptions(screen.getByLabelText("Notify me"),"amount");
  await user.selectOptions(screen.getByLabelText("Condition"),"below");
  expect(screen.getByText("Save schedule")).toBeDisabled();
  fireEvent.change(screen.getByLabelText("Threshold"),{target:{value:"490.25"}});
  await user.selectOptions(screen.getByLabelText("Decision to review"),"intro");
  await user.click(screen.getByLabelText(/Ask the agent to investigate/));
  await user.click(screen.getByText("Save schedule"));
  await screen.findByText(/Schedule saved/);
  expect(input.delivery_json).toEqual({kind:"document",report:{...target,capture:"report",rule:{
    metric:"amount",operator:"below",threshold:"490.25",investigate:true,decision:"intro"
  }}});
});

it("opens the baseline and its scheduled outcome together",async()=>{
  const user=userEvent.setup();
  const commands=[];
  vi.stubGlobal("fetch",vi.fn(async (_,options)=>{
    const cmd=JSON.parse(options.body);
    commands.push(cmd);
    if (cmd.action==="history") return Response.json({head:2,captures:[]});
    if (cmd.capture==="baseline" && cmd.action==="frozen") return Response.json({...view(499,true),capture:"baseline"});
    const result=view(450,true);
    const change={block:"amount",kind:"metric",title:"Sales",changed:true,before:"499",after:"450",delta:"-49"};
    result.snapshot.review={baseline:"baseline",rule:{metric:"amount",operator:"below",threshold:"490.25",decision:"intro",investigate:true},
      outcome:"matched",change,finding:"Sales fell. The cause is unknown."};
    return Response.json({...result,changes:[change]});
  }));
  render(<DocumentSheet target={{...target,capture:"report"}} onClose={vi.fn()} />);
  await screen.findByText("Sales fell. The cause is unknown.");
  expect(screen.getByText("Alert condition met")).toBeInTheDocument();
  await user.click(screen.getByText("Compare with baseline"));
  await screen.findByText("What changed");
  expect(commands.at(-1)).toEqual({action:"compare",...target,capture:"baseline",compare:{...target,capture:"report"}});
});

it("reviews the proposed cadence with the existing alert and handles new recipients", async () => {
  const user = userEvent.setup();
  const plan = {...target,capture:"report",version:"v1",action:"change",cron:"15 10 * * 1-5",timezone:"America/Vancouver"};
  const rule = {metric:"amount",operator:"above",threshold:"37",investigate:true};
  let input;
  vi.stubGlobal("fetch", vi.fn(async (_, opts) => {
    const cmd = JSON.parse(opts.body);
    if (cmd.action === "history") return Response.json({head:2,can_schedule:true,schedule:{
      version:input ? "v2" : "v1",cron:"0 9 * * 1",timezone:"UTC",enabled:true,recipients:["9007199254740993"],rule,
    }});
    if (cmd.action === "frozen") return Response.json(view(499,true));
    input = cmd.variables.input;
    return Response.json({data:{gj_watch:{id:"w1",enabled:true}}});
  }));
  render(<DocumentSheet target={{...plan,schedulePlan:plan}} onClose={vi.fn()} writable/>);
  const button = await screen.findByRole("button",{name:"Confirm change"});
  expect(input).toBeUndefined();
  expect(screen.getByLabelText("Time")).toHaveValue("10:15");
  const member = screen.getByLabelText(/Teammate emails/);
  expect(member).toHaveValue("9007199254740993");
  await user.type(member,", person@example.com");
  await user.click(button);
  expect(await screen.findByText(/Schedule saved/)).toBeInTheDocument();
  expect(input.schedule).toEqual({cron:plan.cron,timezone:plan.timezone});
  expect(input.delivery_json.report).toEqual({...target,capture:"report",expected:"v1",recipients:["9007199254740993","person@example.com"],rule});
});

it("blocks a stale pause proposal", async () => {
  const plan = {...target,capture:"report",version:"v1",action:"pause"};
  vi.stubGlobal("fetch", vi.fn(async (_, opts) => Response.json(JSON.parse(opts.body).action === "history"
    ? {head:2,can_schedule:true,schedule:{version:"v2",enabled:true}} : view(499,true))));
  render(<DocumentSheet target={{...plan,schedulePlan:plan}} onClose={vi.fn()} writable/>);
  expect(await screen.findByText(/proposal is out of date/)).toBeVisible();
  expect(screen.getByText("Save schedule")).toBeDisabled();
});
