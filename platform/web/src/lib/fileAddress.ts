/** The addresses that answer with a file the gateway makes, whatever their query. */
const FILE_PATHS =
  /^\/(ia\/analytics\/export|ia\/impact-report\/download|ia\/impact-reports\/[^/]+\/annex\.csv|ia\/impact-reports\/[^/]+\/releases\/[^/]+\/download|my-professional-development\/export|my-professional-development\/request\/[^/]+\/form\.pdf|my-professional-development\/(evidence|certificate)\/[^/]+(\/pdf)?|my-targets\/export|leave\/[^/]+\/attachment|messages\/attachments\/[^/]+|projects\/export|projects\/[^/]+\/export|team-planning-oversight\/projects\/export|team-planning-oversight\/projects\/[^/]+\/export|staff-activity\/export|work-plan\/export\.xlsx|partner-oversight\/export|accounts\/partner-invoices\/[^/]+\/download|fund-approvals\/invoices\/[^/]+\/download|schools\/upload\/template|uploads\/bulk-completion\/(visit|training)\/template|uploads\/bulk-completion\/batch\/[^/]+\/report|clusters\/[^/]+\/schools\/export|country-planning-oversight\/table-export\/[a-z-]+|team-planning-oversight\/export|country-planning-oversight\/export|country-planning-oversight\/coverage-export|country-planning-oversight\/execution\/records-export\/[a-z_-]+|country-planning-oversight\/execution\/export|budget\/export|loans\/export\.xlsx|ssa\/upload\/template|ia\/school-evidence\/learning\/template\.csv|target-distribution\/import\/template|team-targets\/export|debriefs\/weekly-report\/pdf|help\/export\/(complete|role\/[\w-]+)|regional\/reports\/export|edtech\/files\/[^/]+\/[^/]+|edtech\/(oversight|partners|programs)\/export|teacher-learning\/onboarding\/export\.(xlsx|csv)|teacher-learning\/export\/[a-z]+(\/[0-9a-f-]{36})?\.xlsx|teacher-learning\/uploads\/template|teacher-learning\/(uploads|resources)\/file\/[^/]+|regional\/meetings\/files\/[^/]+|regional\/tasks\/[^/]+\/files\/[^/]+|regional\/program\/files\/[^/]+\/[^/]+|regional\/program\/[a-z-]+(\/[a-z-]+)?\/export|regional\/program\/reports\/[^/]+\/report\.(pdf|xlsx|docx)|api\/evidence\/activity\/[^/]+\/form|api\/evidence\/[^/]+\/file)\/?$/;

/**
 * Whether a GET of this address is a file: a page's own Export
 * (?export=xlsx) or a download's address. The proxy hands it to the gateway,
 * and a link to it is a plain one: next/link would fetch the file ahead,
 * making an export nobody asked for.
 */
export function isFileAddress(pathname: string, params: URLSearchParams): boolean {
  // My Plan's Export (_export_format): export=csv|xlsx|excel, format=xlsx|excel,
  // or the Export options drawer's period fields.
  const myPlanExport =
    /^\/my-plan\/?$/.test(pathname) &&
    (['csv', 'xlsx', 'excel'].includes((params.get('export') ?? '').trim().toLowerCase()) ||
      ['xlsx', 'excel'].includes((params.get('format') ?? '').trim().toLowerCase()) ||
      ['from_month', 'to_month', 'start_date', 'end_date', 'period_type'].some((key) => params.has(key)));
  // The Weekly Advance Requests' Export (export=csv|xlsx|excel).
  const weeklyExport =
    /^\/fund-requests\/weekly\/?$/.test(pathname) &&
    ['csv', 'xlsx', 'excel'].includes((params.get('export') ?? '').trim().toLowerCase());
  // The Clusters list's and the School Directory's Export (export=csv|xlsx).
  const clustersExport =
    /^\/(clusters|schools)\/?$/.test(pathname) && ['csv', 'xlsx'].includes((params.get('export') ?? '').trim());
  // The Planning page's CSV (export=csv).
  const planningExport = /^\/planning\/?$/.test(pathname) && (params.get('export') ?? '').trim() === 'csv';
  // Special Project Analytics' Export and Download Snapshot.
  const projectAnalyticsExport =
    /^\/projects\/analytics\/?$/.test(pathname) && ['csv', 'snapshot'].includes((params.get('export') ?? '').trim());
  // The finance desks' and project planning's files, on the page's own address.
  const deskExport =
    /^\/(accounts\/batch-payments|disbursements|finance\/fund-allocation|fund-approvals|projects\/planning)\/?$/.test(pathname) && Boolean(params.get('export')?.trim());
  // The HR dashboard's report.
  const dashboardExport = /^\/dashboard\/?$/.test(pathname) && ['csv', 'xlsx', 'excel'].includes((params.get('export') ?? '').trim().toLowerCase());
  // A conversation record as a Word document.
  const recordDocument = /^\/performance-conversation\/[^/]+\/document\/[^/]+\/?$/.test(pathname) && params.get('format') === 'docx';
  return (
    recordDocument ||
      dashboardExport ||
      deskExport ||
      myPlanExport ||
      clustersExport ||
      planningExport ||
      projectAnalyticsExport ||
      weeklyExport ||
      (Boolean(params.get('export')?.trim()) &&
      /^\/ia\/(returned|partner-evidence|history|verification)\/?$/.test(pathname)) ||
      (/^\/core-schools-oversight\/?$/.test(pathname) &&
        (params.get('format') === 'csv' ||
          (params.get('format') === 'xlsx' && /^core_(visits|trainings)$/.test(params.get('tab') ?? '')))) ||
    FILE_PATHS.test(pathname)
  );
}

/** isFileAddress for a link's href; one that asks for an export is always a file. */
export function isFileHref(href: string): boolean {
  const { pathname, searchParams } = new URL(href, 'http://edify.invalid');
  if (searchParams.get('export')?.trim() || searchParams.get('format') === 'csv' || pathname.startsWith('/exports/')) return true;
  return isFileAddress(pathname, searchParams);
}
