/**
 * A small typed client for unary Connect calls (JSON over HTTPS POST).
 *
 * Requests and responses are built and parsed with the message schemas
 * generated from platform/proto, so the wire shape is the contract's and never
 * hand-written here. Plain `fetch` is all it needs, which is what React Native
 * provides on both platforms.
 */
import { create, fromBinary, fromJson, toJson } from '@bufbuild/protobuf';
import type { DescMessage, JsonValue, MessageInitShape, MessageShape } from '@bufbuild/protobuf';
import { base64Decode } from '@bufbuild/protobuf/wire';

import { ErrorDetailSchema } from '../gen/edify/common/v1/common_pb';

/** What a person reads when the phone has no signal, or the server is down. */
export const NO_CONNECTION = 'No connection to Edify. Check your signal and try again.';
export const TOO_SLOW = 'The server took too long to answer.';

/** Whether a page's error only says that Edify was not reached, which its kept copy says already. */
export function isUnreached(message: string): boolean {
  return message === NO_CONNECTION || message === TOO_SLOW;
}

export interface FetchResponse {
  readonly ok: boolean;
  readonly status: number;
  json(): Promise<unknown>;
  readonly headers: { get(name: string): string | null };
}

export type FetchLike = (
  url: string,
  init: { method: string; headers: Record<string, string>; body?: string | Uint8Array; signal?: AbortSignal },
) => Promise<FetchResponse>;

export interface ConnectTransport {
  readonly baseUrl: string;
  readonly fetch: FetchLike;
  /** The current access token, or null when signed out. */
  readonly getAccessToken: () => Promise<string | null>;
  readonly timeoutMs?: number;
  /**
   * Called when the gateway says the access token is no longer good. Resolves
   * true when a fresh one is in place and the call should be tried once more.
   */
  readonly refresh?: () => Promise<boolean>;
  /** Headers every call carries (the sign-in calls' form factor). */
  readonly headers?: Readonly<Record<string, string>>;
}

export interface UnaryMethod<I extends DescMessage, O extends DescMessage> {
  readonly name: string;
  readonly input: I;
  readonly output: O;
  readonly parent: { readonly typeName: string };
}

const DEFAULT_TIMEOUT_MS = 20_000;
const ERROR_DETAIL_TYPE = 'edify.common.v1.ErrorDetail';

/** A failed call, with the gateway's stable reason code when it sent one. */
export class ApiError extends Error {
  constructor(
    message: string,
    /** Connect code, e.g. "unauthenticated", or "network" / "timeout". */
    readonly code: string,
    /** Stable reason from edify.common.v1.ErrorDetail, e.g. "AUTH_TOKEN_EXPIRED". */
    readonly reason: string,
    /** The request id support can search the gateway logs for. */
    readonly requestId: string,
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

interface ConnectErrorBody {
  code?: unknown;
  message?: unknown;
  details?: unknown;
}

function readErrorDetail(body: ConnectErrorBody): { reason: string; requestId: string } {
  const details = Array.isArray(body.details) ? body.details : [];
  for (const detail of details) {
    if (typeof detail !== 'object' || detail === null) {
      continue;
    }
    const { type, value } = detail as { type?: unknown; value?: unknown };
    if (type !== ERROR_DETAIL_TYPE || typeof value !== 'string') {
      continue;
    }
    try {
      const parsed = fromBinary(ErrorDetailSchema, base64Decode(value));
      return { reason: parsed.code, requestId: parsed.requestId };
    } catch {
      // An unreadable detail must not hide the error it came with.
    }
  }
  return { reason: '', requestId: '' };
}

async function toApiError(response: FetchResponse): Promise<ApiError> {
  let body: ConnectErrorBody = {};
  try {
    const parsed = await response.json();
    if (typeof parsed === 'object' && parsed !== null) {
      body = parsed as ConnectErrorBody;
    }
  } catch {
    // A non-JSON error body (a proxy's HTML page, say) is reported by status.
  }
  const detail = readErrorDetail(body);
  return new ApiError(
    typeof body.message === 'string' ? body.message : `The request failed (HTTP ${response.status}).`,
    typeof body.code === 'string' ? body.code : `http_${response.status}`,
    detail.reason,
    detail.requestId || response.headers.get('X-Request-Id') || '',
  );
}

async function sendUnary<I extends DescMessage, O extends DescMessage>(
  transport: ConnectTransport,
  method: UnaryMethod<I, O>,
  request: MessageInitShape<I>,
): Promise<MessageShape<O>> {
  const headers: Record<string, string> = {
    ...transport.headers,
    'Content-Type': 'application/json',
    'Connect-Protocol-Version': '1',
  };
  const token = await transport.getAccessToken();
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }

  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), transport.timeoutMs ?? DEFAULT_TIMEOUT_MS);
  let response: FetchResponse;
  try {
    response = await transport.fetch(`${transport.baseUrl}/${method.parent.typeName}/${method.name}`, {
      method: 'POST',
      headers,
      body: JSON.stringify(toJson(method.input, create(method.input, request))),
      signal: controller.signal,
    });
  } catch {
    const timedOut = controller.signal.aborted;
    throw new ApiError(
      timedOut ? TOO_SLOW : NO_CONNECTION,
      timedOut ? 'timeout' : 'network',
      '',
      '',
    );
  } finally {
    clearTimeout(timer);
  }

  if (!response.ok) {
    throw await toApiError(response);
  }
  const body = (await response.json()) as JsonValue;
  // A newer gateway may send fields this build does not know yet.
  return fromJson(method.output, body, { ignoreUnknownFields: true });
}

/** A file as one multipart part named "file", as a browser posts it. */
export function multipart(file: { readonly name: string; readonly mimeType: string; readonly bytes: Uint8Array }, boundary: string): Uint8Array {
  // Header text is percent-encoded to ASCII, so no TextEncoder is needed on Hermes.
  const ascii = (text: string) => Uint8Array.from(text, (letter) => letter.charCodeAt(0));
  const name = file.name.replace(/[^\x20-\x7e]|["\\]/g, '_');
  const type = /^[\w.+-]+\/[\w.+-]+$/.test(file.mimeType) ? file.mimeType : 'application/octet-stream';
  const head = ascii(`--${boundary}\r\nContent-Disposition: form-data; name="file"; filename="${name}"\r\nContent-Type: ${type}\r\n\r\n`);
  const foot = ascii(`\r\n--${boundary}--\r\n`);
  const body = new Uint8Array(head.length + file.bytes.length + foot.length);
  body.set(head, 0);
  body.set(file.bytes, head.length);
  body.set(foot, head.length + file.bytes.length);
  return body;
}

/** A file is larger than a call: it gets longer on a weak signal. */
const FILE_TIMEOUT_MS = 120_000;

/** Posts one file to an address of the gateway and returns its JSON answer. */
export async function postFile(transport: ConnectTransport, path: string, file: { readonly name: string; readonly mimeType: string; readonly bytes: Uint8Array }): Promise<unknown> {
  const boundary = `edify-${Date.now().toString(36)}${Math.random().toString(36).slice(2)}`;
  const body = multipart(file, boundary);
  const send = async () => {
    const token = await transport.getAccessToken();
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), FILE_TIMEOUT_MS);
    try {
      return await transport.fetch(`${transport.baseUrl}${path}`, {
        method: 'POST',
        headers: { ...transport.headers, 'Content-Type': `multipart/form-data; boundary=${boundary}`, ...(token ? { Authorization: `Bearer ${token}` } : {}) },
        body,
        signal: controller.signal,
      });
    } catch {
      const timedOut = controller.signal.aborted;
      throw new ApiError(timedOut ? TOO_SLOW : NO_CONNECTION, timedOut ? 'timeout' : 'network', '', '');
    } finally {
      clearTimeout(timer);
    }
  };
  let response = await send();
  if (response.status === 401 && transport.refresh && (await transport.refresh())) {
    response = await send();
  }
  const answer: unknown = await response.json().catch(() => null);
  if (response.ok) return answer;
  const said = typeof answer === 'object' && answer !== null ? (answer as { error?: unknown }).error : undefined;
  const code = response.status === 401 ? 'unauthenticated' : response.status >= 500 ? 'unavailable' : 'invalid_argument';
  throw new ApiError(typeof said === 'string' ? said : `The file could not be sent (HTTP ${response.status}).`, code, '', response.headers.get('X-Request-Id') ?? '');
}

/** Asks one of the gateway's plain JSON addresses, and gives its answer. */
export async function askJson(transport: ConnectTransport, path: string, body?: unknown): Promise<unknown> {
  const send = async () => {
    const token = await transport.getAccessToken();
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), transport.timeoutMs ?? DEFAULT_TIMEOUT_MS);
    try {
      return await transport.fetch(`${transport.baseUrl}${path}`, {
        method: body === undefined ? 'GET' : 'POST',
        headers: { ...transport.headers, 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
        signal: controller.signal,
      });
    } catch {
      const timedOut = controller.signal.aborted;
      throw new ApiError(timedOut ? TOO_SLOW : NO_CONNECTION, timedOut ? 'timeout' : 'network', '', '');
    } finally {
      clearTimeout(timer);
    }
  };
  let response = await send();
  if (response.status === 401 && transport.refresh && (await transport.refresh())) {
    response = await send();
  }
  const answer: unknown = await response.json().catch(() => null);
  if (response.ok) return answer;
  const said = typeof answer === 'object' && answer !== null ? (answer as { error?: unknown }).error : undefined;
  const code = { 401: 'unauthenticated', 403: 'permission_denied', 404: 'not_found' }[response.status] ?? (response.status >= 500 ? 'unavailable' : 'invalid_argument');
  throw new ApiError(typeof said === 'string' ? said : `The request failed (HTTP ${response.status}).`, code, '', response.headers.get('X-Request-Id') ?? '');
}

/**
 * Make one unary call. Access tokens are short-lived by design, so a call
 * refused as unauthenticated is retried once after the session is refreshed.
 */
export async function callUnary<I extends DescMessage, O extends DescMessage>(
  transport: ConnectTransport,
  method: UnaryMethod<I, O>,
  request: MessageInitShape<I>,
): Promise<MessageShape<O>> {
  try {
    return await sendUnary(transport, method, request);
  } catch (error) {
    const isExpired = error instanceof ApiError && error.code === 'unauthenticated';
    if (isExpired && transport.refresh && (await transport.refresh())) {
      return sendUnary(transport, method, request);
    }
    throw error;
  }
}
