/** What a new-password form is told: why it was refused, or nothing. */
export interface PasswordResult {
  readonly error: string;
}

/** The two passwords as typed: never trimmed, a space is part of one. */
export function typedPasswords(form: FormData): { password: string; confirm: string } {
  const text = (name: string) => {
    const value = form.get(name);
    return typeof value === 'string' ? value.slice(0, 512) : '';
  };
  return { password: text('password'), confirm: text('confirm') };
}

/** The policy as the pages word it (apps.core.security.validate_password). */
export const PASSWORD_RULES = ['At least 8 characters', 'Uppercase and lowercase letters', 'At least one number and one symbol'] as const;
