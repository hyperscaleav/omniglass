// The service schedule reads (#4172) every location and system page makes: the
// effective schedule of the page's owner, and the catalog the Configure tab
// lists. A test that mounts either page spreads this into its route table.
const ALWAYS = {
  id: "00000000-0000-4000-8000-0000000000aa",
  name: "always",
  label: "Always",
  namespace: "builtin",
  official: true,
  time_zone: "UTC",
  dates: [],
  weekly: Object.fromEntries(["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"].map((d) => [d, [{ from: "00:00", to: "24:00" }]])),
};

export const SERVICE_SCHEDULE_ROUTES = {
  "/service-schedules": { service_schedules: [ALWAYS] },
  "/locations/{name}/effective-service-schedule": { service_schedule: ALWAYS, source: { kind: "platform" }, assigned_here: false, candidates: [] },
  "/systems/{name}/effective-service-schedule": { service_schedule: ALWAYS, source: { kind: "platform" }, assigned_here: false, candidates: [] },
};
