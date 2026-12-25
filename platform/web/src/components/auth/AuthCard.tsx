/*
 * The centred card the password pages are drawn in: one card over the
 * blurred classroom photo, always light, as the sign-in page's focus variant
 * is (templates/layouts/login.html, pages/auth/change_password.html).
 */
import type { ReactNode } from 'react';

export const AUTH_BUTTON =
  'flex h-14 w-full items-center justify-center rounded-[10px] bg-[#0b55a0] text-[1rem] font-semibold text-white shadow-[0_10px_24px_-14px_rgba(11,85,160,0.9)] hover:bg-[#0a4d86] disabled:opacity-70';

export function AuthAlert({ tone, children }: { tone: 'danger' | 'success'; children: ReactNode }) {
  const look = tone === 'danger' ? 'border-[#fecdd3] bg-[#fff1f2] text-[#9f1239]' : 'border-[#a7e3c1] bg-[#effaf3] text-[#14613a]';
  return (
    <p role={tone === 'danger' ? 'alert' : 'status'} className={`mt-6 rounded-[10px] border px-4 py-3 text-[0.875rem] font-semibold ${look}`}>
      {children}
    </p>
  );
}

export function EdifyMark() {
  return (
    <span
      role="img"
      aria-label="Edify"
      className="mx-auto block h-[47px] w-[114px] bg-[#0b4a82] [mask-image:url(/static/images/logo.png)] [mask-repeat:no-repeat] [mask-size:contain] [mask-position:center]"
    />
  );
}

export function AuthCard({ title, lead, children }: { title: string; lead: string; children: ReactNode }) {
  return (
    <main className="light relative grid min-h-full place-items-center overflow-hidden bg-[#0a3a66] px-4 py-10">
      <div
        aria-hidden="true"
        className="absolute -inset-6 bg-cover bg-center blur-[10px]"
        style={{ backgroundImage: 'linear-gradient(rgba(0,29,57,0.45), rgba(6,40,71,0.55)), url(/static/images/login-classroom-portrait.jpg)' }}
      />
      <section className="relative w-full max-w-[462px] rounded-[16px] border border-[#d9e3ed] bg-white px-5 py-9 text-[#17232b] shadow-[0_24px_60px_-30px_rgba(18,74,112,0.35)] sm:px-11 sm:py-11">
        <header className="text-center">
          <EdifyMark />
          <h1 className="mt-5 text-[1.5rem] font-bold">{title}</h1>
          <p className="mt-2 text-[0.9375rem] text-[#4d6170]">{lead}</p>
        </header>
        {children}
      </section>
    </main>
  );
}
