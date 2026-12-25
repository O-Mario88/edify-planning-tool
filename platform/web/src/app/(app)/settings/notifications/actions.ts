'use server';

import { revalidatePath } from 'next/cache';
import { redirect } from 'next/navigation';

import { asReader } from '@/lib/auth';
import { GatewayHttpError, gatewayJson } from '@/lib/gatewayJson';
import { NOTIFICATION_SETTINGS_PATH, settingsFrom } from '@/lib/notificationSettings';

/** Saves the settings; what the gateway refuses is said on the page. */
export async function saveNotificationSettings(kinds: string[], _before: string, form: FormData): Promise<string> {
  try {
    await asReader((token) => gatewayJson('/api/v1/notifications/settings', token, { method: 'POST', body: settingsFrom(form, kinds) }));
  } catch (error) {
    if (error instanceof GatewayHttpError) return error.message;
    throw error;
  }
  revalidatePath(NOTIFICATION_SETTINGS_PATH);
  return 'Saved.';
}

export async function removeDevice(id: string): Promise<void> {
  await asReader((token) => gatewayJson(`/api/v1/notifications/push/devices/${encodeURIComponent(id)}/off`, token, { method: 'POST', body: {} }));
  revalidatePath(NOTIFICATION_SETTINGS_PATH);
  redirect(NOTIFICATION_SETTINGS_PATH);
}
