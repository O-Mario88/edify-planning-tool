/*
 * A page (or a reader's version of a page) that this web app does not draw
 * says so, rather than drawing something that looks finished and is not.
 * Where the existing web still runs beside this one, it offers the same page
 * there; where it does not, it offers the way back.
 */
export function NotMovedYet({ href }: { href: string }) {
  const elsewhere = /^https?:\/\//.test(href);
  return (
    <div className="mx-auto max-w-[1500px] px-4 pt-5 sm:px-6" data-block="not-moved">
      <div className="card p-6">
        <h1 className="text-[length:var(--edify-text-title-size)] font-bold">This page is not available here yet</h1>
        <p className="mt-1 text-[var(--edify-text-muted)]">
          {elsewhere
            ? 'It still opens in the existing web app, with the same workflow.'
            : 'Nothing you saved is affected. If your work needs this page, ask your administrator for help.'}
        </p>
        <a href={elsewhere ? href : '/'} className="mt-4 inline-flex h-10 items-center rounded-[var(--radius-control)] bg-[var(--edify-accent)] px-4 font-semibold text-white">
          {elsewhere ? 'Open it in the existing web app' : 'Go to your home page'}
        </a>
      </div>
    </div>
  );
}
