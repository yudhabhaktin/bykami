import { z } from "zod";

const slug = z.string().regex(/^[a-z0-9]+(-[a-z0-9]+)*$/);
const positive = z.int().positive();
const named = { id: slug, name: z.string().trim().min(1) };
const group = z.object({
  ...named,
  parent_id: slug.or(z.literal("")),
  note: z.string(),
  order_index: z.int().nonnegative(),
});
const fields = {
  ...named,
  package_id: slug,
  group_id: slug,
  resource: slug,
  service_line: z.enum(["self-photo", "photobox", "pas-foto", "in-studio-photographer", "outdoor-photographer", "videographer"]),
  description: z.string(),
  prints_included: z.int().nonnegative().nullable(),
  price_per_person: z.boolean(),
  price_label: z.string().min(1),
  duration_minutes: positive,
  headcount_min: positive,
  headcount_max: positive,
  backdrops: z.array(z.object(named)),
};

export const service = z.discriminatedUnion("price_display", [
  z.strictObject({
    ...fields,
    booking_mode: z.literal("chat"),
    price_display: z.literal("quote"),
    price_status: z.literal("quote"),
  }),
  z.strictObject({
    ...fields,
    booking_mode: z.enum(["web", "chat"]),
    price_display: z.literal("shown"),
    price_status: z.enum(["verified", "unverified"]),
    price_idr: positive,
  }),
]).refine(s => s.headcount_min <= s.headcount_max && s.id === s.package_id);

export const catalog = z.object({
  revision: positive,
  groups: z.array(group).min(1),
  services: z.array(service).min(1),
}).refine(({ groups, services }) => {
  const ids = new Map(groups.map(g => [g.id, g]));
  return ids.size === groups.length &&
    groups.every(g => !g.parent_id || ids.get(g.parent_id)?.parent_id === "") &&
    new Set(services.map(s => s.id)).size === services.length &&
    services.every(s => ids.has(s.group_id));
}, "Duplicate or invalid catalog relationships");
