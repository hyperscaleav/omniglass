import { api } from "../api/client";
import type { CatalogNameRef } from "./catalog_key";
import type { NotificationTypeBody, PreviewNotificationTypeOutputBody } from "../api/api.gen";
import { query } from "@solidjs/router";

// The notification types data layer (#618): thin typed wrappers over the
// /notification-types surface. A notification type says WHAT a message about an
// alarm says, as two rules (a one-line subject and a body text) rendered
// through the same sandbox a label rule runs in, over the alarm facts. Official
// types ship with Omniglass and are read-only.

export type NotificationTypeRow = NotificationTypeBody;
export type NotificationPreview = PreviewNotificationTypeOutputBody;

export const notificationTypesQuery = query(listNotificationTypes, "notification_types");

export async function listNotificationTypes(): Promise<NotificationTypeRow[]> {
  const { data, error } = await api.GET("/notification-types");
  if (error) throw error;
  return (data?.notification_types ?? []) as NotificationTypeRow[];
}

export type CreateNotificationType = {
  name: string;
  label?: string;
  description?: string;
  subject: string;
  text: string;
};

export async function createNotificationType(body: CreateNotificationType): Promise<NotificationTypeRow> {
  const { data, error } = await api.POST("/notification-types", { body });
  if (error) throw error;
  return data as NotificationTypeRow;
}

export type UpdateNotificationType = {
  label?: string;
  description?: string;
  subject?: string;
  text?: string;
};

export async function updateNotificationType(ref: CatalogNameRef, body: UpdateNotificationType): Promise<void> {
  const { error } = await api.PATCH("/notification-types/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
}

export async function deleteNotificationType(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/notification-types/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

// A preview names a component and, optionally, the transition to render for; the
// alarm is the component's most recently raised one. Drafts of either rule
// render instead of the stored ones, so an editor previews before it saves.
export type PreviewRequest = {
  component: string;
  transition?: "raised" | "cleared";
  subject?: string;
  text?: string;
};

export async function previewNotificationType(ref: CatalogNameRef, body: PreviewRequest): Promise<NotificationPreview> {
  const { data, error } = await api.POST("/notification-types/{namespace}/{name}:preview", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
  return data as NotificationPreview;
}

