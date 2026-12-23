// Hand-written declarations for drive.mjs (plain ESM so the capture scripts run it without a build step).
import type { Browser, BrowserContextOptions, Locator, Page } from "@playwright/test";
export { gotoSettled, settle, settleLayout } from "./settle.mjs";
export type Who = { user?: string; password?: string; base?: string };
export type PageEvent = { kind: string; text?: string; method?: string; url?: string; status?: number; ms?: number };
export function signIn(page: Page, who?: Who): Promise<void>;
export function signInState(browser: Browser, who: Who, contextOptions?: BrowserContextOptions): Promise<Awaited<ReturnType<import("@playwright/test").BrowserContext["storageState"]>>>;
export function watchPage(page: Page, emit: (event: PageEvent) => void, opts?: { miss?: boolean }): void;
export function captureErrors(page: Page): PageEvent[];
export function chooseSegment(scope: Locator, label: string, opts?: { timeout?: number }): Promise<void>;
export function launchBrowser(options?: import("@playwright/test").LaunchOptions): Promise<Browser>;
export function shortTimeouts(page: Page, ms?: number): void;
export function clickChecked(locator: Locator, opts?: { timeout?: number }): Promise<void>;
