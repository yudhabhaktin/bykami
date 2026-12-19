import { writeFile, rename, rm } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { catalog } from "../packages/content/src/catalog/schema.ts";

export async function pullCatalog(base, build, file) {
  const url = new URL("/v1/booking/services", base);
  url.searchParams.set("build", build);
  const response = await fetch(url, { signal: AbortSignal.timeout(10000) });
  if (!response.ok) throw new Error(`Catalog HTTP ${response.status}`);
  const data = catalog.parse(await response.json());
  const temp = `${file}.${process.pid}.tmp`;
  try {
    await writeFile(temp, JSON.stringify(data, null, 2) + "\n");
    await rename(temp, file);
  } finally {
    await rm(temp, { force: true });
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  await pullCatalog(
    process.env.CATALOG_URL || "https://app.bykami.id",
    process.env.CATALOG_BUILD || Date.now(),
    fileURLToPath(new URL("../packages/content/src/catalog/studio.json", import.meta.url)),
  );
}
