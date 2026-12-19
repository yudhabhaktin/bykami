import { studioCatalog } from "@bykami/content";

export const prerender = true;
export const GET = () => new Response(studioCatalog.revision + "\n", {
  headers: { "Content-Type": "text/plain; charset=utf-8" },
});
