// Hand-written declarations for shotmasklib.mjs (plain ESM so the capture runs it
// without a build step; shotmask.spec.ts imports it through this surface).
import type { Locator, Page } from "@playwright/test";

export type MaskEntry =
  | string
  | { selector: string; width: number; align?: "right" }
  | { selector: string; width: number; pin: true }
  | { selector: string; pad: number };
export type MaskBox = { x: number; y: number; width: number; height: number };
export type PlannedMask = {
  selector: string;
  width?: number;
  align?: "right";
  pin?: true;
  pad?: number;
  locator: Locator;
  rects: (MaskBox & { tag: string })[];
};

export const MASK_COLOR: string;
export const STANDING_MASKS: ({ selector: string; width: number; align: "right" } | { selector: string; pad: number })[];
export function normalizeMask(entry: MaskEntry): { selector: string; width?: number; align?: "right"; pin?: true; pad?: number };
export function planMasks(page: Page, entries: MaskEntry[]): Promise<PlannedMask[]>;
export function planStandingMasks(page: Page): Promise<PlannedMask[]>;
export function paintedBoxes(plan: PlannedMask[]): MaskBox[];
export function pinMasks(plan: PlannedMask[]): Promise<void>;
export function unpinMasks(page: Page): Promise<void>;
export function describeMask(mask: PlannedMask): string;
export const CAPTURE_DROPPED: RegExp;
export function withCaptureRetry<T>(page: Page, capture: () => Promise<T>, opts?: { log?: (line: string) => void }): Promise<T>;
export function shootBaseline(page: Page, plan: PlannedMask[], opts?: { path?: string; log?: (line: string) => void }): Promise<Buffer>;
