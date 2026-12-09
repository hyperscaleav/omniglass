// The three live reads SystemDetail makes (#2595 spike), declared once each.
import { liveRead } from "../lib/live";
import { systemHealth } from "../lib/health";
import { systemSlots } from "../lib/system_slots";
import { systemMembers } from "../lib/members";

const systemTopic = (name: string) => [`system:${name}`];

export const healthRead = liveRead("system-health", (name: string) => systemHealth(name), systemTopic);
export const slotsRead = liveRead("system-slots", (name: string) => systemSlots(name), systemTopic);
export const membersRead = liveRead("system-members", (name: string) => systemMembers(name), systemTopic);
