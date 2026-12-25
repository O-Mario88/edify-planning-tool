/** What public/field-outbox.js puts on the window. */
export interface KeptAction {
  readonly id: number;
  readonly label: string;
  readonly subject: string;
  readonly createdAt: number;
  readonly status: 'queued' | 'attention';
  readonly message: string;
}

export interface FieldOutbox {
  readonly CHANGED: string;
  readonly OWNER_KEY: string;
  /** Whether an action at this path is kept when there is no signal. */
  takes(path: string): boolean;
  list(): Promise<KeptAction[]>;
  queue(action: { path: string; subject: string; values: Readonly<Record<string, string>> }): Promise<void>;
  discard(id: number): Promise<void>;
  /** Sends what is waiting, in order; how many were sent. */
  sendAll(): Promise<number>;
}

declare global {
  interface Window {
    EdifyFieldOutbox?: FieldOutbox;
  }
}
