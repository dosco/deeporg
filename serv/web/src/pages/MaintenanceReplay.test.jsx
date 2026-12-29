import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { MaintenanceReplay } from "./MaintenanceReplay";

afterEach(()=>{cleanup();vi.unstubAllGlobals();});
const reports=Array.from({length:10},(_,i)=>({
  id:"saved-"+(10-i),revision:4,created_at:new Date(Date.UTC(2026,5,20-i)).toISOString(),
}));
const props={
  page:{head:4,captures:reports,has_older:true},report:{id:"doc",revision:4,capture:reports[0].id},
  rule:{metric:"orders",operator:"above",threshold:"10",investigate:true,updates:[{block:"summary"},{block:"log",cell:"A1",value:"after"}]},
  expected:"new",timezone:"America/Vancouver",onFailure:vi.fn(),
};
const point={
  ...reports[0],capture:reports[0].id,label:"Dispatch review",action:"review",outcome:"matched",
  change:{kind:"metric",changed:true,before:"8",after:"12",delta:"4",percent:"50"},
  changes:[{kind:"note",block:"summary",before:"Prior summary"},
    {kind:"input",block:"log",title:"Order log",cell:"A1",before:"8",after:"12"},
    {kind:"formula",block:"log",title:"Order log",cell:"A2",before:"16",after:"24"}],
};

it("replays a bounded sample and generates a draft solely for the chosen point",async()=>{
  const user=userEvent.setup();
  const calls=[];
  vi.stubGlobal("fetch",vi.fn(async (_,opts)=>{
    const cmd=JSON.parse(opts.body);calls.push(cmd);
    if(cmd.replay.draft) return Response.json({head:4,points:[{...point,changes:[{...point.changes[0],after:"Orders rose."},...point.changes.slice(1)]}]});
    return Response.json({head:4,points:[point,{...point,capture:"saved-9",action:"reuse",changes:[]}]});
  }));
  render(<MaintenanceReplay {...props}/>);
  await user.click(screen.getByText("Replay history"));
  expect(screen.getByLabelText("Replay baseline")).toHaveValue(reports[8].id);
  await user.selectOptions(screen.getByLabelText("Replay baseline"),reports[9].id);
  expect(screen.getAllByRole("checkbox")[8]).toBeDisabled();
  await user.selectOptions(screen.getByLabelText("Replay baseline"),reports[2].id);
  expect(calls).toHaveLength(0);
  await user.click(screen.getByText("Run replay"));
  expect(await screen.findByText("Recalculated")).toBeVisible();
  expect(screen.getByText("24")).toBeVisible();
  expect(screen.getByText("Needs approval")).toBeVisible();
  expect(screen.getByText("Reuse checkpoint")).toBeVisible();
  expect(calls[0]).toEqual({...props.report,action:"replay",replay:{
    head:4,expected:"new",timezone:props.timezone,rule:props.rule,baseline:"saved-8",captures:["saved-10","saved-9"],
  }});
  await user.click(screen.getByText("Preview note draft"));
  expect(await screen.findByText("Draft · Orders rose.")).toBeVisible();
  expect(calls).toHaveLength(2);
  expect(calls[1].replay).toEqual({...calls[0].replay,captures:[point.capture],draft:true});
  await user.click(screen.getByText("Clear"));
  expect(screen.queryByText(/Orders rose/)).toBeNull();
  expect(screen.getByText("Run replay")).toBeDisabled();
});

it("uses server-linked rolling pairs and clears stale results on access loss",async()=>{
  const user=userEvent.setup();
  const calls=[];
  vi.stubGlobal("fetch",vi.fn(async (_,opts)=>{
    const cmd=JSON.parse(opts.body);calls.push(cmd);
    if(cmd.action==="history")return Response.json({head:4,captures:[{...reports[9],id:"older"}],has_newer:true});
    if(cmd.replay.draft)return Response.json({error:"Unavailable"},{status:403});
    return Response.json({head:4,points:[point]});
  }));
  const failure=vi.fn();
  render(<MaintenanceReplay {...props} onFailure={failure} rolling="last_week"/>);
  await user.click(screen.getByText("Replay history"));
  expect(screen.queryByLabelText("Replay baseline")).toBeNull();
  await user.click(screen.getByText("Older checkpoints"));
  expect(await screen.findByText("Newer checkpoints")).toBeVisible();
  expect(calls[0].before_capture).toBe(reports[9].id);
  await user.click(screen.getByText("Run replay"));
  expect(await screen.findByText("Recalculated")).toBeVisible();
  expect(calls[1].replay.baseline).toBeUndefined();
  expect(calls[1].replay.rolling).toBe("last_week");
  await user.click(screen.getByText("Preview note draft"));
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(failure).toHaveBeenCalledWith(expect.objectContaining({status:403}));
  expect(screen.queryByText("Recalculated")).toBeNull();
});
