import { execFileSync } from "node:child_process";
import { expect, it } from "vitest";

// A fresh process makes the browser's local zone independent of the CI host.
function timesIn(zone, values) {
  const script = `import { localTime } from "./src/components/Layout/permissionWindow.js";
    console.log(JSON.stringify(JSON.parse(process.argv[1]).map(localTime)));`;
  return JSON.parse(execFileSync(process.execPath, ["--input-type=module", "-e", script, JSON.stringify(values)], {
    env: { ...process.env, TZ: zone }, encoding: "utf8",
  }));
}

it("rejects missing spring times and both interpretations of a repeated hour", () => {
  expect(timesIn("America/New_York", ["2030-03-10T02:30", "2030-11-03T01:30", "2030-11-03T02:00"]))
    .toEqual([null, null, Date.parse("2030-11-03T07:00Z") / 1000]);
});

it("checks half-hour transitions and ordinary local shifts", () => {
  expect(timesIn("Australia/Lord_Howe", ["2030-04-07T01:45", "2030-10-06T02:15"])).toEqual([null, null]);
  expect(timesIn("Asia/Kolkata", ["2030-01-15T08:00", "2030-01-15T12:00"]))
    .toEqual(["2030-01-15T02:30Z", "2030-01-15T06:30Z"].map(v => Date.parse(v) / 1000));
});
