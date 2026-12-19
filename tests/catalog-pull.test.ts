import { createServer } from "node:http";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, it } from "vitest";
import { pullCatalog } from "../scripts/pull-catalog.mjs";
import fixture from "../packages/content/src/catalog/studio.json";

it("pulls a fresh catalog and never replaces the last file on failure", async () => {
  const dir = await mkdtemp(join(tmpdir(), "studio-"));
  const file = join(dir, "studio.json");
  let payload: unknown = fixture;
  const server = createServer((req, res) => {
    res.statusCode = !payload || req.url !== "/v1/booking/services?build=42" ? 503 : 200;
    res.end(JSON.stringify(payload));
  });
  await new Promise<void>(resolve => server.listen(0, "127.0.0.1", resolve));
  try {
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("Expected TCP listener");
    const pull = () => pullCatalog(`http://127.0.0.1:${address.port}`, "42", file);
    await pull();
    const written = await readFile(file, "utf8");
    expect(JSON.parse(written)).toEqual(fixture);
    expect(written).toEqual(JSON.stringify(JSON.parse(written), null, 2) + "\n");
    await writeFile(file, "untouched");
    const invalid = (patch: object) => ({ ...fixture, services: [{ ...fixture.services[0], ...patch }] });
    for (payload of [null, { ...fixture, groups: undefined }, { ...fixture, revision: undefined },
      invalid({ price_idr: 0 }), invalid({ price_per_person: "false" }), invalid({ group_id: "missing" }),
      { ...fixture, services: [{ ...fixture.services.at(-1), price_idr: 0 }] }]) {
      await expect(pull()).rejects.toThrow();
      expect(await readFile(file, "utf8")).toBe("untouched");
    }
  } finally {
    server.close();
    await rm(dir, { recursive: true });
  }
});
