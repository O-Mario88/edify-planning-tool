import { NextRequest } from 'next/server';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ACCESS_COOKIE } from './lib/session';
import { proxy } from './proxy';

describe('a request without a session', () => {
  it('sends a page to renew the session first', () => {
    const answer = proxy(new NextRequest('http://localhost:3000/my-plan/smart-route?date=2026-11-18'));
    expect(answer.status).toBe(307);
    expect(answer.headers.get('location')).toBe('http://localhost:3000/auth/refresh?next=%2Fmy-plan%2Fsmart-route%3Fdate%3D2026-11-18');
  });

  it('answers a save with 401, which the page renews and retries, not a redirect a POST cannot follow', async () => {
    const answer = proxy(new NextRequest('http://localhost:3000/route-planner', { method: 'POST', body: '{}' }));
    expect(answer.status).toBe(401);
    expect(await answer.json()).toEqual({ error: 'signed_out' });
  });
});

describe('the school loan application, which needs no account', () => {
  afterEach(() => vi.unstubAllEnvs());

  it('is answered by the gateway, with its forms, files and emailed links', () => {
    vi.stubEnv('EDIFY_ENV', 'development');
    vi.stubEnv('EDIFY_GATEWAY_URL', 'http://127.0.0.1:8096');
    for (const [method, path] of [
      ['GET', '/loans/apply'],
      ['POST', '/loans/apply'],
      ['GET', '/apply/static/apply.js?v=1'],
      ['GET', '/apply/school-loan/places?district=Mukono'],
      ['GET', '/loans/track/view'],
      ['POST', '/lender/code'],
      ['GET', '/loan/statement/view'],
    ] as const) {
      const answer = proxy(new NextRequest(`http://localhost:3000${path}`, method === 'POST' ? { method, body: 'a=b' } : { method }));
      expect(answer.headers.get('x-middleware-rewrite')).toBe(`http://127.0.0.1:8096${path}`);
    }
  });

  it('leaves the signed-in Loans page behind the session', () => {
    for (const path of ['/loans', '/loans/applyx', '/loan-applications']) {
      expect(proxy(new NextRequest(`http://localhost:3000${path}`)).headers.get('location')).toContain('/auth/refresh');
    }
  });

  it('sends the older address on', () => {
    expect(proxy(new NextRequest('http://localhost:3000/loan-applications/apply')).headers.get('location')).toBe('http://localhost:3000/loans/apply');
  });
});

describe('a download the gateway writes', () => {
  it("sends an impact report's evidence annex to the gateway's quick export", () => {
    const request = new NextRequest('http://localhost:3000/ia/impact-reports/cmwwi4g1600tspljcccqz/annex.csv');
    request.cookies.set(ACCESS_COOKIE, 'token');
    const answer = proxy(request);
    expect(answer.headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fia%2Fimpact-reports%2Fcmwwi4g1600tspljcccqz%2Fannex.csv',
    );
  });

  it("sends a released version's download to the gateway's quick export", () => {
    const request = new NextRequest('http://localhost:3000/ia/impact-reports/cmwwi4g1600tspljcccqz/releases/cmwwl717p008prmhldfhk/download');
    request.cookies.set(ACCESS_COOKIE, 'token');
    const answer = proxy(request);
    expect(answer.headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fia%2Fimpact-reports%2Fcmwwi4g1600tspljcccqz%2Freleases%2Fcmwwl717p008prmhldfhk%2Fdownload',
    );
  });

  it("sends the live evidence annex to the gateway's quick export with its period", () => {
    const request = new NextRequest('http://localhost:3000/ia/impact-report/download?project=p1&fy=2026&period_start=&period_end=2026-06-30');
    request.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(request).headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fia%2Fimpact-report%2Fdownload&project=p1&fy=2026&period_start=&period_end=2026-06-30',
    );
  });

  it("sends an IA queue's Export to the gateway with the queue's own query", () => {
    const request = new NextRequest('http://localhost:3000/ia/returned/?export=xlsx&format=csv');
    request.cookies.set(ACCESS_COOKIE, 'token');
    const answer = proxy(request);
    expect(answer.headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fia%2Freturned&export=xlsx&format=csv',
    );
  });

  it("sends the Verification queue's Export with its filters", () => {
    const request = new NextRequest('http://localhost:3000/ia/verification/?age=overdue&export=xlsx');
    request.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(request).headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fia%2Fverification&age=overdue&export=xlsx',
    );
  });

  it("sends the Work Plan's Export to the gateway with the page's query", () => {
    const request = new NextRequest('http://localhost:3000/work-plan/export.xlsx?fy=2027&view=month&period=11');
    request.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(request).headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fwork-plan%2Fexport.xlsx&fy=2027&view=month&period=11',
    );
  });

  it("sends Team Oversight's Special Projects export to the gateway, all projects or one", () => {
    for (const path of ['/team-planning-oversight/projects/export', '/team-planning-oversight/projects/p1/export']) {
      const request = new NextRequest(`http://localhost:3000${path}?fy=2027`);
      request.cookies.set(ACCESS_COOKIE, 'token');
      expect(proxy(request).headers.get('x-middleware-rewrite')).toBe(
        `http://localhost:3000/api/quick-export?target=${encodeURIComponent(path)}&fy=2027`,
      );
    }
  });

  it("sends the Planning page's CSV to the gateway, but not the page", () => {
    const csv = new NextRequest('http://localhost:3000/planning?tab=client&export=csv');
    csv.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(csv).headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fplanning&tab=client&export=csv',
    );
    const page = new NextRequest('http://localhost:3000/planning?tab=client');
    page.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(page).headers.get('x-middleware-rewrite') ?? '').not.toContain('quick-export');
  });

  it("sends Partner Monitoring's Export to the gateway, but not its drawer", () => {
    const request = new NextRequest('http://localhost:3000/partner-oversight/export?fy=2027&format=xlsx');
    request.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(request).headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fpartner-oversight%2Fexport&fy=2027&format=xlsx',
    );
    const drawer = new NextRequest('http://localhost:3000/partner-oversight/export-drawer');
    drawer.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(drawer).headers.get('x-middleware-rewrite') ?? '').not.toContain('quick-export');
  });

  it("sends a partner's invoice document to the gateway from Partner Payments and Fund Approvals", () => {
    for (const path of ['/accounts/partner-invoices/inv1/download', '/fund-approvals/invoices/inv1/download']) {
      const request = new NextRequest(`http://localhost:3000${path}`);
      request.cookies.set(ACCESS_COOKIE, 'token');
      expect(proxy(request).headers.get('x-middleware-rewrite')).toBe(
        `http://localhost:3000/api/quick-export?target=${encodeURIComponent(path)}`,
      );
    }
  });

  it("sends a cluster's Export schools to the gateway", () => {
    const request = new NextRequest('http://localhost:3000/clusters/cmw9p8e4900p50wekhe46/schools/export');
    request.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(request).headers.get('x-middleware-rewrite')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fclusters%2Fcmw9p8e4900p50wekhe46%2Fschools%2Fexport',
    );
  });

  it("sends Core School Oversight's CSV and its plan workbooks to the gateway, not its other tabs", () => {
    const send = (path: string) => {
      const request = new NextRequest(`http://localhost:3000${path}`);
      request.cookies.set(ACCESS_COOKIE, 'token');
      return proxy(request).headers.get('x-middleware-rewrite');
    };
    expect(send('/core-schools-oversight/?format=csv&fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcore-schools-oversight&format=csv&fy=2027',
    );
    expect(send('/core-schools-oversight/?tab=core_visits&format=xlsx')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcore-schools-oversight&tab=core_visits&format=xlsx',
    );
    expect(send('/core-schools-oversight/?tab=groups&format=xlsx')).toBeNull();
  });

  it("sends My Plan's Export to the gateway, but not the page", () => {
    const send = (path: string) => {
      const request = new NextRequest(`http://localhost:3000${path}`);
      request.cookies.set(ACCESS_COOKIE, 'token');
      return proxy(request).headers.get('x-middleware-rewrite');
    };
    expect(send('/my-plan/?export=xlsx&fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fmy-plan&export=xlsx&fy=2027',
    );
    expect(send('/my-plan?from_month=10&to_month=12&activity_type=planned')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fmy-plan&from_month=10&to_month=12&activity_type=planned',
    );
    expect(send('/my-plan?export=CSV')).toBe('http://localhost:3000/api/quick-export?target=%2Fmy-plan&export=CSV');
    expect(send('/my-plan?period=month&status=planned')).toBeNull();
    expect(send('/fund-requests/weekly?export=xlsx&fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Ffund-requests%2Fweekly&export=xlsx&fy=2027',
    );
    expect(send('/fund-requests/weekly?fy=2027')).toBeNull();
    expect(send('/my-plan?format=csv')).toBeNull();
  });

  it('sends the finance desks’ and project planning’s files to the gateway, every ticked payment with it', () => {
    const send = (path: string) => {
      const request = new NextRequest(`http://localhost:3000${path}`);
      request.cookies.set(ACCESS_COOKIE, 'token');
      return proxy(request).headers.get('x-middleware-rewrite');
    };
    expect(send('/accounts/batch-payments?export=advances&activity_ids=a1&activity_ids=a2')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Faccounts%2Fbatch-payments&export=advances&activity_ids=a1&activity_ids=a2',
    );
    for (const page of ['/disbursements', '/fund-approvals', '/projects/planning']) {
      expect(send(`${page}?export=csv`)).toBe(`http://localhost:3000/api/quick-export?target=${encodeURIComponent(page)}&export=csv`);
      expect(send(page)).toBeNull();
    }
  });

  it("sends a Country Planning Oversight table's Export and All Tables to the gateway", () => {
    const send = (path: string) => {
      const request = new NextRequest(`http://localhost:3000${path}`);
      request.cookies.set(ACCESS_COOKIE, 'token');
      return proxy(request).headers.get('x-middleware-rewrite');
    };
    expect(send('/country-planning-oversight/table-export/not-planned?fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcountry-planning-oversight%2Ftable-export%2Fnot-planned&fy=2027',
    );
    expect(send('/country-planning-oversight/table-export/all')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcountry-planning-oversight%2Ftable-export%2Fall',
    );
    expect(send('/country-planning-oversight/export?fy=2027&activity_type=planned')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcountry-planning-oversight%2Fexport&fy=2027&activity_type=planned',
    );
    expect(send('/clusters?export=csv')).toBe('http://localhost:3000/api/quick-export?target=%2Fclusters&export=csv');
    expect(send('/clusters?district=d1')).toBeNull();
    expect(send('/schools?export=xlsx&tab=clustered')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fschools&export=xlsx&tab=clustered',
    );
    expect(send('/debriefs/weekly-report/pdf?week=2026-11-02')).toBe('http://localhost:3000/api/quick-export?target=%2Fdebriefs%2Fweekly-report%2Fpdf&week=2026-11-02');
    expect(send('/team-targets/export?fy=2027')).toBe('http://localhost:3000/api/quick-export?target=%2Fteam-targets%2Fexport&fy=2027');
    expect(send('/ssa/upload/template')).toBe('http://localhost:3000/api/quick-export?target=%2Fssa%2Fupload%2Ftemplate');
    expect(send('/ia/school-evidence/learning/template.csv')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fia%2Fschool-evidence%2Flearning%2Ftemplate.csv',
    );
    expect(send('/budget/export?period_type=fy&fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fbudget%2Fexport&period_type=fy&fy=2027',
    );
    expect(send('/country-planning-oversight/execution/export?fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcountry-planning-oversight%2Fexecution%2Fexport&fy=2027',
    );
    expect(send('/country-planning-oversight/execution/records-export/due?fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcountry-planning-oversight%2Fexecution%2Frecords-export%2Fdue&fy=2027',
    );
    expect(send('/country-planning-oversight/coverage-export?fy=2027')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fcountry-planning-oversight%2Fcoverage-export&fy=2027',
    );
    expect(send('/team-planning-oversight/export/?format=csv')).toBe(
      'http://localhost:3000/api/quick-export?target=%2Fteam-planning-oversight%2Fexport&format=csv',
    );
  });

  it('leaves the queue page itself to the page', () => {
    const request = new NextRequest('http://localhost:3000/ia/history/?page=2');
    request.cookies.set(ACCESS_COOKIE, 'token');
    expect(proxy(request).headers.get('x-middleware-rewrite')).toBeNull();
  });
});
