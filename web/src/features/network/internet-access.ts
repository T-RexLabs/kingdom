import type { components } from "@/api/schema";

export type InternetAccess = components["schemas"]["InternetAccess"];

/** The three levels, as the work order and the planner chat offer them. */
export const internetAccessOptions = [
  { value: "full", label: "Full" },
  { value: "limited", label: "Limited" },
  { value: "off", label: "Off" },
] as const satisfies readonly { value: InternetAccess; label: string }[];
