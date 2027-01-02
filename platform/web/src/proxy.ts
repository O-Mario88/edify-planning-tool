/**
 * Every page but sign-in needs a session: without an access cookie the
 * reader goes to /auth/refresh (which renews it from the refresh cookie, or
 * ends at /login). The path is passed on so a page can send the reader back.
 * A request other than a GET without one (a save) is answered 401 instead.
 */
import { NextResponse } from 'next/server';
import type { NextRequest } from 'next/server';

import { environment } from './lib/environment';
import { isFileAddress } from './lib/fileAddress';
import { ACCESS_COOKIE } from './lib/session';

const PUBLIC = [/^\/login$/, /^\/(reset|set)-password\/?$/, /^\/offline\/?$/, /^\/sw\.js$/, /^\/manifest\.webmanifest$/, /^\/field-outbox\.js$/, /^\/auth\//, /^\/_next\//, /^\/favicon/, /^\/static\//];

/*
 * The school loan application and the pages its emailed links open. They
 * need no account: the gateway draws them, keeps their own cookies and rate
 * limits, and answers their forms.
 */
const LOAN_PORTAL = /^\/(loans\/(apply|track)|apply\/(school-loan|static)|lender|learn|loan\/(statement|agreement|track))(\/|$)/;

export function proxy(request: NextRequest) {
  const { pathname, search } = request.nextUrl;
  if (PUBLIC.some((pattern) => pattern.test(pathname))) return NextResponse.next();
  if (LOAN_PORTAL.test(pathname)) {
    return NextResponse.rewrite(new URL(pathname + search, environment().gatewayUrl));
  }
  if (/^\/loan-applications\/apply\/?$/.test(pathname)) {
    return NextResponse.redirect(new URL('/loans/apply', request.url));
  }
  const path = pathname + search;
  if (!request.cookies.get(ACCESS_COOKIE)?.value) {
    // A save or other POST cannot follow a redirect to /auth/refresh (a GET):
    // it is told it is signed out, and the page renews the session and
    // tries again.
    if (request.method !== 'GET' && request.method !== 'HEAD') {
      return NextResponse.json({ error: 'signed_out' }, { status: 401 });
    }
    const target = new URL('/auth/refresh', request.url);
    target.searchParams.set('next', path);
    return NextResponse.redirect(target);
  }
  const forwarded = new Headers(request.headers);
  forwarded.set('x-edify-path', path);
  if (request.method === 'GET' && /^\/cluster-oversight\/directory\/?$/.test(pathname)) {
    return NextResponse.redirect(new URL('/clusters', request.url));
  }
  if (request.method === 'GET' && request.nextUrl.searchParams.get('format') === 'csv') {
    const csvMatch = pathname.match(/^\/cluster-oversight\/([a-z]+)\/?$/);
    if (csvMatch?.[1]) {
      const target = new URL(`/exports/cluster-oversight/${csvMatch[1]}${search}`, request.url);
      return NextResponse.rewrite(target, { request: { headers: forwarded } });
    }
  }
  // A page's own Export (?export=xlsx) whose workbook the gateway makes.
  const params = request.nextUrl.searchParams;
  if (request.method === 'GET' && isFileAddress(pathname, params)) {
    const clean = pathname.replace(/\/$/, '');
    const target = new URL('/api/quick-export', request.url);
    target.searchParams.set('target', clean);
    // A ticked list is one key given several times.
    request.nextUrl.searchParams.forEach((v, k) => {
      if (k !== 'target') target.searchParams.append(k, v);
    });
    return NextResponse.rewrite(target, { request: { headers: forwarded } });
  }
  return NextResponse.next({ request: { headers: forwarded } });
}

export const config = { matcher: ['/((?!_next/static|_next/image|favicon.ico).*)'] };
