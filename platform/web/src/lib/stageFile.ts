/** Sends one chosen file to the gateway, which checks it and keeps it until the drawer's save: its id, or why it was refused. */
export async function stageFile(file: File, purpose = ''): Promise<{ id: string; error: string }> {
  const form = new FormData();
  form.append('file', file);
  try {
    const res = await fetch(purpose ? `/api/files/stage?for=${encodeURIComponent(purpose)}` : '/api/files/stage', { method: 'POST', body: form });
    const answer = (await res.json().catch(() => ({}))) as { id?: string; error?: string };
    if (!res.ok || !answer.id) return { id: '', error: answer.error || 'The file could not be kept. Try again.' };
    return { id: answer.id, error: '' };
  } catch {
    return { id: '', error: 'The file could not be sent. Check your connection and try again.' };
  }
}
