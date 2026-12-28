import { readFileSync } from "node:fs";
import { expect, it } from "vitest";

it("pins runtime and build tools and locks every downloaded package by integrity", () => {
  const manifest = JSON.parse(readFileSync("package.json", "utf8"));
  const { packages } = JSON.parse(readFileSync("package-lock.json", "utf8"));
  for (const group of ["dependencies", "devDependencies"]) {
    expect(packages[""][group]).toEqual(manifest[group]);
    for (const [name, version] of Object.entries(manifest[group])) {
      expect(version, name).toMatch(/^\d+\.\d+\.\d+$/);
      expect(packages["node_modules/" + name]?.version, name).toBe(version);
    }
  }
  for (const [path, entry] of Object.entries(packages)) {
    // Bundled dependencies are covered by their parent tarball's integrity.
    if (!path || entry.inBundle) continue;
    expect(entry.resolved, path).toMatch(/^https:\/\/registry\.npmjs\.org\//);
    expect(entry.integrity, path).toMatch(/^sha512-/);
  }
});
