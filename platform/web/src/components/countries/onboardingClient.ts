/** The one way the "add a country" parts ask from the browser (src/app/api/onboarding). */
export async function askOnboarding<T>(path: string, body?: BodyInit): Promise<T> {
  let answer: Response;
  try {
    answer = await fetch(`/api/onboarding${path}`, body === undefined ? { cache: 'no-store' } : { method: 'POST', body });
  } catch {
    throw new Error('The platform could not be reached. Check the connection and try again.');
  }
  const said: unknown = await answer.json().catch(() => ({}));
  if (answer.ok) return said as T;
  const error = typeof said === 'object' && said !== null && 'error' in said ? said.error : '';
  // A short code is not words for a person.
  throw new Error(typeof error === 'string' && error.includes(' ') ? error : 'That did not work. Please try again.');
}
