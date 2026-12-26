import { expect, it, vi } from "vitest";
import { graphqlRequest } from "./graphql";
import { fetchMissionWatches } from "./mission";

vi.mock("./graphql", () => ({ graphqlRequest: vi.fn(async () => ({ data: {} })) }));

it("loads report delivery evidence on the owner-scoped list without requesting the admin-only owner field", async () => {
  await fetchMissionWatches();
  const [ownerQuery] = graphqlRequest.mock.lastCall;
  expect(ownerQuery).toMatch(/\bevidence_json\b/);
  expect(ownerQuery).not.toMatch(/\bowner_ref\b/);

  await fetchMissionWatches(true);
  const [adminQuery] = graphqlRequest.mock.lastCall;
  expect(adminQuery).toMatch(/\bowner_ref\b/);
});
