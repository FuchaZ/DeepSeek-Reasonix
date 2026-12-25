import { createContext } from "react";

/** The rail header draws the scope menu at its end through this slot. */
export type RailFilter = { scope: React.ReactNode };

export const RailFilterContext = createContext<RailFilter | null>(null);
